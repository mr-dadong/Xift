package sdk

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/mr-dadong/Xift/pkg/querymsg"
)

const (
	// DefaultContentLimit is used when a content request leaves Limit unset.
	DefaultContentLimit = 20
	// MaxContentLimit caps how many matching files one content request returns.
	MaxContentLimit = 50
	// maxContentReadBytes bounds how much of one file is read for snippets.
	maxContentReadBytes = 1 << 20
	// maxMatchesPerFile bounds the matches extracted from one file.
	maxMatchesPerFile = 5
	// maxContentContextLines bounds requested context.
	maxContentContextLines = 5
)

// SearchContent finds files whose body contains the query and extracts
// matching lines from the original files.
func (c *Client) SearchContent(ctx context.Context, req SearchContentRequest) (*SearchContentResult, error) {
	if c == nil || c.ipc == nil {
		return nil, ErrDaemonUnreachable
	}
	trimmed := strings.TrimSpace(req.Query)
	if trimmed == "" {
		return nil, fmt.Errorf("sdk: content query must not be empty")
	}
	if utf8.RuneCountInString(trimmed) < 3 {
		return nil, fmt.Errorf("sdk: content query must be at least 3 characters; the L2 trigram index cannot answer shorter terms")
	}
	req.Query = trimmed
	if req.Limit <= 0 {
		req.Limit = DefaultContentLimit
	} else if req.Limit > MaxContentLimit {
		req.Limit = MaxContentLimit
	}
	if req.ContextLines < 0 {
		req.ContextLines = 0
	} else if req.ContextLines > maxContentContextLines {
		req.ContextLines = maxContentContextLines
	}

	c.queryMu.Lock()
	found, err := c.searchFilesLocked(ctx, SearchFilesRequest{
		Query: `content:"` + escapeDSL(req.Query) + `"`,
		Limit: req.Limit,
		Sort:  SortRelevance,
	})
	c.queryMu.Unlock()
	if err != nil {
		return nil, err
	}
	if contentIndexDisabled(found.Warnings) {
		return nil, fmt.Errorf("%w: start the daemon with --l2 and add a whitelisted root with `xift l2 add`", ErrContentUnavailable)
	}

	out := &SearchContentResult{
		Query:     req.Query,
		Truncated: found.Truncated,
		Warnings:  found.Warnings,
	}
	for _, row := range found.Rows {
		if row.IsDir {
			continue
		}
		matches := readContentMatches(row.Path, req.Query, req.ContextLines)
		if len(matches) == 0 {
			continue
		}
		out.Hits = append(out.Hits, ContentHit{
			Path:    row.Path,
			Name:    row.Name,
			Size:    row.Size,
			ModTime: row.ModTime,
			Matches: matches,
		})
	}
	return out, nil
}

func contentIndexDisabled(warnings []string) bool {
	for _, warning := range warnings {
		if warning == querymsg.ContentDisabledWarning {
			return true
		}
		if strings.Contains(warning, "full-text search is not enabled") {
			return true
		}
	}
	return false
}

// readContentMatches reads at most maxContentReadBytes from path and returns up
// to maxMatchesPerFile matching lines. Read failures yield no matches so one
// stale index entry cannot fail the whole search.
// openContentFile is a test seam for the bounded snippet reads.
var openContentFile = os.Open

func readContentMatches(path, term string, contextLines int) []ContentMatch {
	f, err := openContentFile(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxContentReadBytes))
	if err != nil {
		return nil
	}
	foldedTerm := asciiFold(term)
	if foldedTerm == "" {
		return nil
	}

	rawLines := strings.Split(string(data), "\n")
	lines := make([]string, len(rawLines))
	for i, line := range rawLines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}

	matches := make([]ContentMatch, 0, maxMatchesPerFile)
	for i, line := range lines {
		column := strings.Index(asciiFold(line), foldedTerm)
		if column < 0 {
			continue
		}
		start := i - contextLines
		if start < 0 {
			start = 0
		}
		end := i + contextLines + 1
		if end > len(lines) {
			end = len(lines)
		}
		matches = append(matches, ContentMatch{
			Line:    i + 1,
			Column:  column + 1,
			Snippet: strings.Join(lines[start:end], "\n"),
		})
		if len(matches) >= maxMatchesPerFile {
			break
		}
	}
	return matches
}

// asciiFold lower-folds ASCII letters exactly as the L2 index does.
func asciiFold(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
