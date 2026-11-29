package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/pkg/sdk"
)

type fakeBackend struct {
	filesReq    *sdk.SearchFilesRequest
	contentReq  *sdk.SearchContentRequest
	recentReq   *sdk.RecentFilesRequest
	filesResult *sdk.SearchFilesResult
	contentRes  *sdk.SearchContentResult
	recentRes   *sdk.RecentFilesResult
	filesErr    error
	contentErr  error
	recentErr   error
}

func (f *fakeBackend) SearchFiles(_ context.Context, req sdk.SearchFilesRequest) (*sdk.SearchFilesResult, error) {
	f.filesReq = &req
	if f.filesErr != nil {
		return nil, f.filesErr
	}
	if f.filesResult != nil {
		return f.filesResult, nil
	}
	return &sdk.SearchFilesResult{Query: req.Query, Limit: req.Limit, Offset: req.Offset}, nil
}

func (f *fakeBackend) SearchContent(_ context.Context, req sdk.SearchContentRequest) (*sdk.SearchContentResult, error) {
	f.contentReq = &req
	if f.contentErr != nil {
		return nil, f.contentErr
	}
	if f.contentRes != nil {
		return f.contentRes, nil
	}
	return &sdk.SearchContentResult{Query: req.Query}, nil
}

func (f *fakeBackend) RecentFiles(_ context.Context, req sdk.RecentFilesRequest) (*sdk.RecentFilesResult, error) {
	f.recentReq = &req
	if f.recentErr != nil {
		return nil, f.recentErr
	}
	if f.recentRes != nil {
		return f.recentRes, nil
	}
	return &sdk.RecentFilesResult{Days: req.Days}, nil
}

func TestToolSchemas(t *testing.T) {
	sess := NewServer().NewSession()
	resp := callRPC(t, sess, "tools/list", nil)
	if resp.Error != nil {
		t.Fatalf("tools/list error: %+v", resp.Error)
	}
	var list ListToolsResult
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := map[string]Tool{}
	for _, tool := range list.Tools {
		names[tool.Name] = tool
	}
	for _, want := range []string{"search_files", "search_content", "get_recent_files"} {
		tool, ok := names[want]
		if !ok {
			t.Fatalf("tool %q missing from %v", want, toolsNames(list.Tools))
		}
		if tool.Description == "" {
			t.Fatalf("tool %q has no description", want)
		}
		if tool.InputSchema["type"] != "object" {
			t.Fatalf("tool %q inputSchema type = %v", want, tool.InputSchema["type"])
		}
	}
	if req, _ := names["search_files"].InputSchema["required"].([]any); len(req) == 0 || req[0] != "query" {
		t.Fatalf("search_files required = %v", names["search_files"].InputSchema["required"])
	}
	if req, _ := names["search_content"].InputSchema["required"].([]any); len(req) == 0 || req[0] != "query" {
		t.Fatalf("search_content required = %v", names["search_content"].InputSchema["required"])
	}
}

func toolsNames(tools []Tool) []string {
	out := make([]string, len(tools))
	for i, tool := range tools {
		out[i] = tool.Name
	}
	return out
}

func TestSearchFilesTool(t *testing.T) {
	backend := &fakeBackend{
		filesResult: &sdk.SearchFilesResult{
			Query: "report", Total: 1, Returned: 1, Limit: 100, Offset: 0,
			Rows: []sdk.FileRow{{
				Path: "C:/docs/report.pdf", Name: "report.pdf", Size: 42,
				ModTime: time.Unix(1_700_000_000, 0),
			}},
		},
	}
	sess := NewServer(WithBackend(backend)).NewSession()

	resp := callRPC(t, sess, "tools/call", map[string]any{
		"name": "search_files",
		"arguments": map[string]any{
			"query": "report", "limit": 500, "offset": -3, "sort": "mtime", "desc": true,
		},
	})
	if resp.Error != nil {
		t.Fatalf("tools/call error: %+v", resp.Error)
	}
	var call CallToolResult
	if err := json.Unmarshal(resp.Result, &call); err != nil {
		t.Fatal(err)
	}
	if call.IsError {
		t.Fatalf("isError = true: %s", call.Content[0].Text)
	}
	if backend.filesReq == nil {
		t.Fatal("backend was not called")
	}
	if backend.filesReq.Limit != 100 || backend.filesReq.Offset != 0 {
		t.Fatalf("limit/offset = %d/%d, want 100/0", backend.filesReq.Limit, backend.filesReq.Offset)
	}
	if backend.filesReq.Sort != sdk.SortMTime || !backend.filesReq.Desc {
		t.Fatalf("sort/desc = %v/%v", backend.filesReq.Sort, backend.filesReq.Desc)
	}
	var out struct {
		Total int `json:"total"`
		Rows  []struct {
			Path  string `json:"path"`
			IsDir bool   `json:"is_dir"`
			Size  int64  `json:"size"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(call.StructuredContent, &out); err != nil {
		t.Fatalf("decode structured content: %v (%s)", err, call.StructuredContent)
	}
	if out.Total != 1 || len(out.Rows) != 1 || out.Rows[0].Path != "C:/docs/report.pdf" {
		t.Fatalf("structured content = %+v", out)
	}
	if len(call.Content) == 0 || call.Content[0].Type != "text" || !strings.Contains(call.Content[0].Text, "report.pdf") {
		t.Fatalf("text content = %+v", call.Content)
	}

	t.Run("empty result is not an error", func(t *testing.T) {
		emptyBackend := &fakeBackend{}
		emptySess := NewServer(WithBackend(emptyBackend)).NewSession()
		resp := callRPC(t, emptySess, "tools/call", map[string]any{
			"name": "search_files", "arguments": map[string]any{"query": "nomatch"},
		})
		if resp.Error != nil {
			t.Fatalf("error: %+v", resp.Error)
		}
		var call CallToolResult
		if err := json.Unmarshal(resp.Result, &call); err != nil {
			t.Fatal(err)
		}
		if call.IsError {
			t.Fatalf("empty search reported isError: %s", call.Content[0].Text)
		}
		var out struct {
			Rows []json.RawMessage `json:"rows"`
		}
		_ = json.Unmarshal(call.StructuredContent, &out)
		if len(out.Rows) != 0 {
			t.Fatalf("rows = %d, want 0", len(out.Rows))
		}
	})

	t.Run("missing query is invalid params", func(t *testing.T) {
		resp := callRPC(t, NewServer(WithBackend(backend)).NewSession(), "tools/call", map[string]any{
			"name": "search_files", "arguments": map[string]any{},
		})
		if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
			t.Fatalf("error = %+v, want -32602", resp.Error)
		}
	})

	t.Run("backend failure becomes a tool error", func(t *testing.T) {
		badSess := NewServer(WithBackend(&fakeBackend{filesErr: errors.New("daemon down")})).NewSession()
		resp := callRPC(t, badSess, "tools/call", map[string]any{
			"name": "search_files", "arguments": map[string]any{"query": "x"},
		})
		if resp.Error != nil {
			t.Fatalf("protocol error instead of tool error: %+v", resp.Error)
		}
		var call CallToolResult
		if err := json.Unmarshal(resp.Result, &call); err != nil {
			t.Fatal(err)
		}
		if !call.IsError || !strings.Contains(call.Content[0].Text, "daemon down") {
			t.Fatalf("call = %+v", call)
		}
	})
}

func TestSearchContentTool(t *testing.T) {
	backend := &fakeBackend{
		contentRes: &sdk.SearchContentResult{
			Query: "report",
			Hits: []sdk.ContentHit{{
				Path: "C:/notes.txt", Name: "notes.txt",
				Matches: []sdk.ContentMatch{{Line: 2, Column: 5, Snippet: "The Report is ready."}},
			}},
		},
	}
	sess := NewServer(WithBackend(backend)).NewSession()
	resp := callRPC(t, sess, "tools/call", map[string]any{
		"name":      "search_content",
		"arguments": map[string]any{"query": "report", "limit": 500, "context_lines": 9},
	})
	if resp.Error != nil {
		t.Fatalf("error: %+v", resp.Error)
	}
	if backend.contentReq.Limit != 50 || backend.contentReq.ContextLines != 5 {
		t.Fatalf("limit/context = %d/%d, want 50/5", backend.contentReq.Limit, backend.contentReq.ContextLines)
	}
	var call CallToolResult
	if err := json.Unmarshal(resp.Result, &call); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Hits []struct {
			Path    string `json:"path"`
			Matches []struct {
				Line    int    `json:"line"`
				Snippet string `json:"snippet"`
			} `json:"matches"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(call.StructuredContent, &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, call.StructuredContent)
	}
	if len(out.Hits) != 1 || out.Hits[0].Matches[0].Line != 2 || out.Hits[0].Matches[0].Snippet != "The Report is ready." {
		t.Fatalf("hits = %+v", out.Hits)
	}

	t.Run("default context is 2", func(t *testing.T) {
		sess := NewServer(WithBackend(backend)).NewSession()
		resp := callRPC(t, sess, "tools/call", map[string]any{
			"name": "search_content", "arguments": map[string]any{"query": "x"},
		})
		if resp.Error != nil {
			t.Fatalf("error: %+v", resp.Error)
		}
		if backend.contentReq.ContextLines != 2 || backend.contentReq.Limit != 20 {
			t.Fatalf("defaults = %d/%d", backend.contentReq.Limit, backend.contentReq.ContextLines)
		}
	})

	t.Run("L2 unavailable is an actionable tool error", func(t *testing.T) {
		badSess := NewServer(WithBackend(&fakeBackend{contentErr: fmt.Errorf("%w: start with --l2", sdk.ErrContentUnavailable)})).NewSession()
		resp := callRPC(t, badSess, "tools/call", map[string]any{
			"name": "search_content", "arguments": map[string]any{"query": "x"},
		})
		var call CallToolResult
		if err := json.Unmarshal(resp.Result, &call); err != nil {
			t.Fatal(err)
		}
		if !call.IsError || !strings.Contains(call.Content[0].Text, "--l2") {
			t.Fatalf("call = %+v", call)
		}
	})
}

func TestRecentFilesTool(t *testing.T) {
	backend := &fakeBackend{
		recentRes: &sdk.RecentFilesResult{
			Days: 7, Total: 2, Returned: 2, Truncated: true,
			Rows: []sdk.FileRow{
				{Path: "C:/src/new.go", Name: "new.go", ModTime: time.Unix(1_700_000_100, 0)},
				{Path: "C:/src/old.go", Name: "old.go", ModTime: time.Unix(1_700_000_000, 0)},
			},
		},
	}
	sess := NewServer(WithBackend(backend)).NewSession()
	resp := callRPC(t, sess, "tools/call", map[string]any{
		"name":      "get_recent_files",
		"arguments": map[string]any{"limit": 500, "days": 0, "path": "src/"},
	})
	if resp.Error != nil {
		t.Fatalf("error: %+v", resp.Error)
	}
	if backend.recentReq.Limit != 100 || backend.recentReq.Days != 1 || backend.recentReq.PathPrefix != "src/" {
		t.Fatalf("request = %+v", backend.recentReq)
	}
	var call CallToolResult
	if err := json.Unmarshal(resp.Result, &call); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Days      int  `json:"days"`
		Truncated bool `json:"truncated"`
		Rows      []struct {
			Name string `json:"name"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(call.StructuredContent, &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, call.StructuredContent)
	}
	if out.Days != 7 || !out.Truncated || len(out.Rows) != 2 || out.Rows[0].Name != "new.go" {
		t.Fatalf("out = %+v", out)
	}

	sess = NewServer(WithBackend(backend)).NewSession()
	resp = callRPC(t, sess, "tools/call", map[string]any{
		"name": "get_recent_files", "arguments": map[string]any{},
	})
	if resp.Error != nil {
		t.Fatalf("defaults error: %+v", resp.Error)
	}
	if backend.recentReq.Days != 7 || backend.recentReq.Limit != 20 {
		t.Fatalf("defaults = %+v", backend.recentReq)
	}
}

func TestToolCallValidation(t *testing.T) {
	sess := NewServer(WithBackend(&fakeBackend{})).NewSession()

	resp := callRPC(t, sess, "tools/call", map[string]any{"arguments": map[string]any{}})
	if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("missing name error = %+v", resp.Error)
	}

	resp = callRPC(t, sess, "tools/call", map[string]any{"name": "nope"})
	if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("unknown tool error = %+v", resp.Error)
	}

	resp = callRPC(t, sess, "tools/call", map[string]any{
		"name": "search_files", "arguments": map[string]any{"query": "x", "sort": "sideways"},
	})
	if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("bad sort error = %+v", resp.Error)
	}

	resp = callRPC(t, sess, "tools/call", map[string]any{
		"name": "search_files", "arguments": map[string]any{"query": "x", "limit": "many"},
	})
	if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("bad limit type error = %+v", resp.Error)
	}

	if _, ok := sess.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); ok {
		t.Fatal("notification produced a response")
	}
}

func callRPC(t *testing.T, sess *Session, method string, params any) Response {
	t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		msg["params"] = params
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	out, ok := sess.Handle(context.Background(), raw)
	if !ok {
		t.Fatalf("%s produced no response", method)
	}
	var resp Response
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("decode %s response: %v (%s)", method, err, out)
	}
	return resp
}
