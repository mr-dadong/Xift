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

// queryStartHook is a test seam that observes daemon query starts.
var queryStartHook func()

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

	sortCode, _ := sortOrderCode(SortMTime)
	meta, err := c.ipc.QueryStart(ctx, query, sortCode, true, byte(os.PathSeparator))
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = c.ipc.Cancel(meta.SessionID) }()
	if queryStartHook != nil {
		queryStartHook()
	}

	rows, total, truncated, err := backfillRecent(req.Limit, maxRecentScan, req.PathPrefix, func(offset, size int) (recentPage, error) {
		vp, ferr := c.ipc.FetchViewport(ctx, meta.SessionID, uint32(offset), uint16(size))
		if ferr != nil {
			return recentPage{}, mapError(ferr)
		}
		page := recentPage{
			rows:      make([]FileRow, 0, len(vp.Rows)),
			total:     int(meta.Total),
			retained:  int(meta.Retained),
			truncated: meta.Truncated,
		}
		for _, row := range vp.Rows {
			page.rows = append(page.rows, fileRowFromIPC(row))
		}
		return page, nil
	})
	if err != nil {
		return nil, err
	}
	return &RecentFilesResult{
		Total:     total,
		Returned:  len(rows),
		Days:      req.Days,
		Truncated: truncated,
		Rows:      rows,
	}, nil
}

type recentPage struct {
	rows      []FileRow
	total     int
	retained  int
	truncated bool
}

// backfillRecent pages through one query session, applying the path-prefix
// filter to every page until the limit, the retained set, or maxScan is hit.
func backfillRecent(limit, maxScan int, prefix string, fetch func(offset, size int) (recentPage, error)) ([]FileRow, int, bool, error) {
	var rows []FileRow
	offset, scanned := 0, 0
	truncated, exhausted := false, false
	total := 0
	for len(rows) < limit && scanned < maxScan {
		size := recentPageSize
		if remaining := maxScan - scanned; remaining < size {
			size = remaining
		}
		page, err := fetch(offset, size)
		if err != nil {
			return nil, 0, false, err
		}
		total = page.total
		if page.truncated {
			truncated = true
		}
		if len(page.rows) == 0 {
			exhausted = true
			break
		}
		for _, row := range page.rows {
			if row.IsDir {
				continue
			}
			if prefix == "" || pathMatchesPrefix(row.Path, prefix) {
				rows = append(rows, row)
			}
		}
		offset += len(page.rows)
		scanned += len(page.rows)
		if offset >= page.retained {
			exhausted = true
			break
		}
	}
	found := len(rows)
	if found > limit {
		rows = rows[:limit]
		truncated = true
	}
	if !exhausted {
		truncated = true
	}
	if prefix == "" {
		return rows, total, truncated || total > len(rows), nil
	}
	return rows, found, truncated, nil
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
	if queryStartHook != nil {
		queryStartHook()
	}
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
