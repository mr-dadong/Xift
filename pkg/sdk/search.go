package sdk

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/storage"
)

const (
	// DefaultLimit is used when a request leaves Limit unset.
	DefaultLimit = 20
	// MaxLimit caps how many rows one request may retain.
	MaxLimit = 1000
	// viewportChunk stays within the daemon's per-fetch viewport cap.
	viewportChunk = 500
	// maxRecentScan bounds how many daemon rows RecentFiles inspects.
	maxRecentScan = 10000
	// recentPageSize bounds one page of the recent-files backfill loop.
	recentPageSize = 200
)

// SearchFiles executes a metadata query through the daemon and returns typed rows.
func (c *Client) SearchFiles(ctx context.Context, req SearchFilesRequest) (*SearchFilesResult, error) {
	if c == nil || c.ipc == nil {
		return nil, ErrDaemonUnreachable
	}
	c.queryMu.Lock()
	defer c.queryMu.Unlock()
	return c.searchFilesLocked(ctx, req)
}

// RecentFiles returns files modified within the last days window, newest first.
func (c *Client) RecentFiles(ctx context.Context, req RecentFilesRequest) (*RecentFilesResult, error) {
	if c == nil || c.ipc == nil {
		return nil, ErrDaemonUnreachable
	}
	if req.Limit <= 0 {
		return nil, fmt.Errorf("sdk: recent files limit must be positive, got %d", req.Limit)
	}
	if req.Days <= 0 {
		return nil, fmt.Errorf("sdk: recent files days must be positive, got %d", req.Days)
	}
	if req.Limit > MaxLimit {
		req.Limit = MaxLimit
	}

	query := fmt.Sprintf("dm:%dd type:file", req.Days)
	if req.PathPrefix != "" {
		query += ` path:"` + escapeDSL(req.PathPrefix) + `"`
	}

	c.queryMu.Lock()
	defer c.queryMu.Unlock()

	if req.PathPrefix == "" {
		res, err := c.searchFilesLocked(ctx, SearchFilesRequest{
			Query: query, Limit: req.Limit, Sort: SortMTime, Desc: true,
		})
		if err != nil {
			return nil, err
		}
		rows := filterRecentRows(res.Rows, "")
		if len(rows) > req.Limit {
			rows = rows[:req.Limit]
		}
		return &RecentFilesResult{
			Total:     res.Total,
			Returned:  len(rows),
			Days:      req.Days,
			Truncated: res.Truncated || res.Total > len(rows),
			Rows:      rows,
		}, nil
	}

	var rows []FileRow
	offset, scanned := 0, 0
	exhausted, truncated := false, false
	for len(rows) < req.Limit && scanned < maxRecentScan {
		pageLimit := recentPageSize
		if remaining := maxRecentScan - scanned; remaining < pageLimit {
			pageLimit = remaining
		}
		res, err := c.searchFilesLocked(ctx, SearchFilesRequest{
			Query: query, Limit: pageLimit, Offset: offset, Sort: SortMTime, Desc: true,
		})
		if err != nil {
			return nil, err
		}
		if len(res.Rows) == 0 {
			exhausted = true
			break
		}
		rows = append(rows, filterRecentRows(res.Rows, req.PathPrefix)...)
		scanned += len(res.Rows)
		offset += len(res.Rows)
		if res.Truncated {
			truncated = true
			break
		}
		if offset >= res.Total {
			exhausted = true
			break
		}
	}
	total := len(rows)
	if len(rows) > req.Limit {
		rows = rows[:req.Limit]
		truncated = true
	}
	if !exhausted && scanned >= maxRecentScan {
		truncated = true
	}
	return &RecentFilesResult{
		Total:     total,
		Returned:  len(rows),
		Days:      req.Days,
		Truncated: truncated,
		Rows:      rows,
	}, nil
}

func filterRecentRows(rows []FileRow, prefix string) []FileRow {
	out := make([]FileRow, 0, len(rows))
	for _, row := range rows {
		if row.IsDir {
			continue
		}
		if prefix != "" && !pathMatchesPrefix(row.Path, prefix) {
			continue
		}
		out = append(out, row)
	}
	return out
}

func (c *Client) searchFilesLocked(ctx context.Context, req SearchFilesRequest) (*SearchFilesResult, error) {
	normalizeSearchFiles(&req)
	sortCode, err := sortOrderCode(req.Sort)
	if err != nil {
		return nil, err
	}
	meta, err := c.ipc.QueryStart(ctx, req.Query, sortCode, req.Desc, byte(os.PathSeparator))
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = c.ipc.Cancel(meta.SessionID) }()
	result := &SearchFilesResult{
		Query:     req.Query,
		Total:     int(meta.Total),
		Offset:    req.Offset,
		Limit:     req.Limit,
		Truncated: meta.Truncated,
		Warnings:  meta.Warnings,
	}
	if req.Offset >= int(meta.Retained) {
		return result, nil
	}

	cursor := req.Offset
	remaining := req.Limit
	for remaining > 0 {
		n := remaining
		if n > viewportChunk {
			n = viewportChunk
		}
		vp, err := c.ipc.FetchViewport(ctx, meta.SessionID, uint32(cursor), uint16(n))
		if err != nil {
			return nil, mapError(err)
		}
		if len(vp.Rows) == 0 {
			break
		}
		for _, row := range vp.Rows {
			result.Rows = append(result.Rows, fileRowFromIPC(row))
		}
		cursor += len(vp.Rows)
		remaining -= len(vp.Rows)
		if len(vp.Rows) < n {
			break
		}
	}
	result.Returned = len(result.Rows)
	return result, nil
}

func normalizeSearchFiles(req *SearchFilesRequest) {
	if req.Limit <= 0 {
		req.Limit = DefaultLimit
	} else if req.Limit > MaxLimit {
		req.Limit = MaxLimit
	}
	if req.Offset < 0 {
		req.Offset = 0
	}
	if req.Sort == "" {
		req.Sort = SortRelevance
	}
}

func sortOrderCode(sort SortOrder) (uint8, error) {
	switch sort {
	case SortRelevance:
		return 0, nil
	case SortName:
		return 1, nil
	case SortSize:
		return 2, nil
	case SortMTime:
		return 3, nil
	default:
		return 0, fmt.Errorf("sdk: unknown sort order %q (expected relevance, name, size, mtime)", sort)
	}
}

func fileRowFromIPC(row ipc.ViewportRow) FileRow {
	out := FileRow{
		Path:    row.Path,
		Name:    row.Name,
		IsDir:   row.Flags&storage.FlagDir != 0,
		Size:    row.Size,
		ModTime: time.Unix(0, row.ModTime),
		Score:   row.Score,
	}
	if len(row.Highlights) > 0 {
		out.Highlights = make([]Highlight, len(row.Highlights))
		for i, h := range row.Highlights {
			out.Highlights[i] = Highlight{Start: int(h.Start), End: int(h.End)}
		}
	}
	return out
}

func escapeDSL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

// pathMatchesPrefix reports whether path contains prefix at a path-segment
// boundary, case-insensitively and with either separator style.
func pathMatchesPrefix(path, prefix string) bool {
	normalizedPath := strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	normalizedPrefix := strings.ToLower(strings.ReplaceAll(prefix, `\`, "/"))
	normalizedPrefix = strings.TrimSuffix(normalizedPrefix, "/")
	if normalizedPrefix == "" {
		return true
	}
	for start := 0; start <= len(normalizedPath)-len(normalizedPrefix); start++ {
		idx := strings.Index(normalizedPath[start:], normalizedPrefix)
		if idx < 0 {
			return false
		}
		idx += start
		end := idx + len(normalizedPrefix)
		segmentStart := idx == 0 || normalizedPath[idx-1] == '/'
		segmentEnd := end == len(normalizedPath) || normalizedPath[end] == '/'
		if segmentStart && segmentEnd {
			return true
		}
		start = idx
	}
	return false
}
