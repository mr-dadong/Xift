package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/mr-dadong/Xift/pkg/sdk"
)

// Backend is the narrow search surface the MCP tools depend on. The SDK
// client satisfies it directly.
type Backend interface {
	SearchFiles(ctx context.Context, req sdk.SearchFilesRequest) (*sdk.SearchFilesResult, error)
	SearchContent(ctx context.Context, req sdk.SearchContentRequest) (*sdk.SearchContentResult, error)
	RecentFiles(ctx context.Context, req sdk.RecentFilesRequest) (*sdk.RecentFilesResult, error)
}

// Tool is one entry in the tools/list reply.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ListToolsResult is the tools/list reply.
type ListToolsResult struct {
	Tools []Tool `json:"tools"`
}

// ContentItem is one MCP content block.
type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// CallToolResult is the tools/call reply.
type CallToolResult struct {
	Content           []ContentItem   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type searchFilesArgs struct {
	Query  string  `json:"query"`
	Limit  *int    `json:"limit"`
	Offset *int    `json:"offset"`
	Sort   *string `json:"sort"`
	Desc   bool    `json:"desc"`
}

type searchContentArgs struct {
	Query        string `json:"query"`
	Limit        *int   `json:"limit"`
	ContextLines *int   `json:"context_lines"`
}

type recentFilesArgs struct {
	Limit *int   `json:"limit"`
	Days  *int   `json:"days"`
	Path  string `json:"path"`
}

func (s *Session) listTools() ListToolsResult {
	queryProp := map[string]any{"type": "string", "description": "Xift query text"}
	return ListToolsResult{Tools: []Tool{
		{
			Name:        "search_files",
			Description: "Search the local Xift index for files and directories by name, extension, path, size, age, or type.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":  queryProp,
					"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
					"offset": map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"sort": map[string]any{
						"type": "string", "enum": []string{"relevance", "name", "size", "mtime"}, "default": "relevance",
					},
					"desc": map[string]any{"type": "boolean", "default": false},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "search_content",
			Description: "Full-text search inside whitelisted L2 directories and return matching lines with snippets.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":         map[string]any{"type": "string", "description": "Plain text to find in file bodies"},
					"limit":         map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 20},
					"context_lines": map[string]any{"type": "integer", "minimum": 0, "maximum": 5, "default": 2},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "get_recent_files",
			Description: "List files modified within the last N days, newest first.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
					"days":  map[string]any{"type": "integer", "minimum": 1, "maximum": 3650, "default": 7},
					"path":  map[string]any{"type": "string", "description": "Optional path prefix filter"},
				},
			},
		},
	}}
}

func (s *Session) callTool(ctx context.Context, params json.RawMessage) (any, *RPCError) {
	var p toolCallParams
	if err := decodeJSONParams(params, &p); err != nil {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "invalid tools/call params: " + err.Error()}
	}
	if p.Name == "" {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "tools/call requires a tool name"}
	}

	switch p.Name {
	case "search_files":
		return s.callSearchFiles(ctx, p.Arguments)
	case "search_content":
		return s.callSearchContent(ctx, p.Arguments)
	case "get_recent_files":
		return s.callRecentFiles(ctx, p.Arguments)
	default:
		return nil, &RPCError{Code: CodeInvalidParams, Message: "unknown tool: " + p.Name}
	}
}

func (s *Session) callSearchFiles(ctx context.Context, raw json.RawMessage) (any, *RPCError) {
	var args searchFilesArgs
	if err := decodeJSONParams(raw, &args); err != nil {
		return nil, invalidParams("search_files", err)
	}
	if strings.TrimSpace(args.Query) == "" {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "search_files requires a non-empty query"}
	}
	sortOrder := sdk.SortRelevance
	if args.Sort != nil && *args.Sort != "" {
		switch *args.Sort {
		case "relevance":
			sortOrder = sdk.SortRelevance
		case "name":
			sortOrder = sdk.SortName
		case "size":
			sortOrder = sdk.SortSize
		case "mtime":
			sortOrder = sdk.SortMTime
		default:
			return nil, &RPCError{Code: CodeInvalidParams, Message: "search_files: unknown sort " + *args.Sort}
		}
	}
	offset := 0
	if args.Offset != nil && *args.Offset > 0 {
		offset = *args.Offset
	}
	req := sdk.SearchFilesRequest{
		Query:  args.Query,
		Limit:  clampInt(args.Limit, 20, 1, 100),
		Offset: offset,
		Sort:   sortOrder,
		Desc:   args.Desc,
	}
	if s.server.backend == nil {
		return toolErrorResult("search backend is not configured"), nil
	}
	res, err := s.server.backend.SearchFiles(ctx, req)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolResult(newSearchFilesOutput(res))
}

func (s *Session) callSearchContent(ctx context.Context, raw json.RawMessage) (any, *RPCError) {
	var args searchContentArgs
	if err := decodeJSONParams(raw, &args); err != nil {
		return nil, invalidParams("search_content", err)
	}
	if strings.TrimSpace(args.Query) == "" {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "search_content requires a non-empty query"}
	}
	req := sdk.SearchContentRequest{
		Query:        args.Query,
		Limit:        clampInt(args.Limit, 20, 1, 50),
		ContextLines: clampInt(args.ContextLines, 2, 0, 5),
	}
	if s.server.backend == nil {
		return toolErrorResult("search backend is not configured"), nil
	}
	res, err := s.server.backend.SearchContent(ctx, req)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolResult(newSearchContentOutput(res))
}

func (s *Session) callRecentFiles(ctx context.Context, raw json.RawMessage) (any, *RPCError) {
	var args recentFilesArgs
	if err := decodeJSONParams(raw, &args); err != nil {
		return nil, invalidParams("get_recent_files", err)
	}
	req := sdk.RecentFilesRequest{
		Limit:      clampInt(args.Limit, 20, 1, 100),
		Days:       clampInt(args.Days, 7, 1, 3650),
		PathPrefix: args.Path,
	}
	if s.server.backend == nil {
		return toolErrorResult("search backend is not configured"), nil
	}
	res, err := s.server.backend.RecentFiles(ctx, req)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolResult(newRecentFilesOutput(res))
}

func invalidParams(tool string, err error) *RPCError {
	return &RPCError{Code: CodeInvalidParams, Message: tool + ": invalid arguments: " + err.Error()}
}

func decodeJSONParams(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func clampInt(v *int, def, min, max int) int {
	if v == nil {
		return def
	}
	out := *v
	if out < min {
		out = min
	}
	if out > max {
		out = max
	}
	return out
}

func toolErrorResult(message string) *CallToolResult {
	return &CallToolResult{
		Content: []ContentItem{{Type: "text", Text: message}},
		IsError: true,
	}
}

func toolResult(value any) (*CallToolResult, *RPCError) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, &RPCError{Code: CodeInternalError, Message: err.Error()}
	}
	return &CallToolResult{
		Content:           []ContentItem{{Type: "text", Text: string(raw)}},
		StructuredContent: raw,
	}, nil
}

type fileRowOutput struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
	Score   float64   `json:"score"`
}

type searchFilesOutput struct {
	Query     string          `json:"query"`
	Total     int             `json:"total"`
	Returned  int             `json:"returned"`
	Offset    int             `json:"offset"`
	Limit     int             `json:"limit"`
	Truncated bool            `json:"truncated"`
	Warnings  []string        `json:"warnings,omitempty"`
	Rows      []fileRowOutput `json:"rows"`
}

type contentMatchOutput struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Snippet string `json:"snippet"`
}

type contentHitOutput struct {
	Path    string               `json:"path"`
	Name    string               `json:"name"`
	Size    int64                `json:"size"`
	ModTime time.Time            `json:"mtime"`
	Matches []contentMatchOutput `json:"matches"`
}

type searchContentOutput struct {
	Query     string             `json:"query"`
	Truncated bool               `json:"truncated"`
	Warnings  []string           `json:"warnings,omitempty"`
	Hits      []contentHitOutput `json:"hits"`
}

type recentFilesOutput struct {
	Days      int             `json:"days"`
	Total     int             `json:"total"`
	Returned  int             `json:"returned"`
	Truncated bool            `json:"truncated"`
	Rows      []fileRowOutput `json:"rows"`
}

func newSearchFilesOutput(res *sdk.SearchFilesResult) searchFilesOutput {
	out := searchFilesOutput{
		Query:     res.Query,
		Total:     res.Total,
		Returned:  res.Returned,
		Offset:    res.Offset,
		Limit:     res.Limit,
		Truncated: res.Truncated,
		Warnings:  res.Warnings,
		Rows:      make([]fileRowOutput, 0, len(res.Rows)),
	}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, fileRowOutput{
			Path: row.Path, Name: row.Name, IsDir: row.IsDir,
			Size: row.Size, ModTime: row.ModTime, Score: row.Score,
		})
	}
	return out
}

func newSearchContentOutput(res *sdk.SearchContentResult) searchContentOutput {
	out := searchContentOutput{
		Query:     res.Query,
		Truncated: res.Truncated,
		Warnings:  res.Warnings,
		Hits:      make([]contentHitOutput, 0, len(res.Hits)),
	}
	for _, hit := range res.Hits {
		item := contentHitOutput{
			Path: hit.Path, Name: hit.Name, Size: hit.Size, ModTime: hit.ModTime,
			Matches: make([]contentMatchOutput, 0, len(hit.Matches)),
		}
		for _, m := range hit.Matches {
			item.Matches = append(item.Matches, contentMatchOutput{Line: m.Line, Column: m.Column, Snippet: m.Snippet})
		}
		out.Hits = append(out.Hits, item)
	}
	return out
}

func newRecentFilesOutput(res *sdk.RecentFilesResult) recentFilesOutput {
	out := recentFilesOutput{
		Days:      res.Days,
		Total:     res.Total,
		Returned:  res.Returned,
		Truncated: res.Truncated,
		Rows:      make([]fileRowOutput, 0, len(res.Rows)),
	}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, fileRowOutput{
			Path: row.Path, Name: row.Name, IsDir: row.IsDir,
			Size: row.Size, ModTime: row.ModTime, Score: row.Score,
		})
	}
	return out
}
