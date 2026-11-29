package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/mcp"
	"github.com/mr-dadong/Xift/internal/storage"
)

func TestMCPCommandValidation(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := runMCP(context.Background(), []string{"--transport", "bogus"}, strings.NewReader(""), &out, &errBuf)
	if code != 2 {
		t.Fatalf("invalid transport exit = %d, want 2 (stderr=%s)", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = runMCP(context.Background(), []string{"--transport", "http", "--addr", "0.0.0.0:0"}, strings.NewReader(""), &out, &errBuf)
	if code == 0 {
		t.Fatal("non-loopback address was accepted")
	}
	if !strings.Contains(strings.ToLower(errBuf.String()), "loopback") {
		t.Fatalf("stderr does not explain the loopback rule: %q", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = runMCP(context.Background(), []string{"--help"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("help exit = %d, want 0", code)
	}
}

func TestMCPStdioE2E(t *testing.T) {
	dataDir := t.TempDir()
	seedMCPIndex(t, dataDir)
	ep, stop := startMCPDaemon(t, dataDir)
	defer stop()

	input := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search_files","arguments":{"query":"ext:go","limit":5}}}`,
	}, "\n") + "\n")

	var out, errBuf bytes.Buffer
	code := runMCP(context.Background(), []string{"--transport", "stdio", "--endpoint", ep}, input, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errBuf.String())
	}

	lines := nonBlankLines(out.String())
	if len(lines) != 3 {
		t.Fatalf("responses = %d, want 3: %q (stderr=%s)", len(lines), out.String(), errBuf.String())
	}
	byID := make(map[string]mcp.Response, len(lines))
	for _, line := range lines {
		var resp mcp.Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("stdout line is not JSON-RPC: %v (%q)", err, line)
		}
		byID[string(resp.ID)] = resp
	}
	init, ok := byID["1"]
	if !ok {
		t.Fatalf("missing initialize response: %v", byID)
	}
	if init.Error != nil {
		t.Fatalf("initialize error: %+v", init.Error)
	}

	list, ok := byID["2"]
	if !ok {
		t.Fatalf("missing tools/list response: %v", byID)
	}
	var tools mcp.ListToolsResult
	if err := json.Unmarshal(list.Result, &tools); err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 3 {
		t.Fatalf("tools = %d, want 3", len(tools.Tools))
	}

	call, ok := byID["3"]
	if !ok {
		t.Fatalf("missing tools/call response: %v", byID)
	}
	var result mcp.CallToolResult
	if err := json.Unmarshal(call.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("search_files failed: %s", result.Content[0].Text)
	}
	if !strings.Contains(string(result.StructuredContent), "alpha.go") {
		t.Fatalf("structured content missing alpha.go: %s", result.StructuredContent)
	}

	// stdout must be protocol-only; no logs may leak into it.
	for _, line := range lines {
		var probe map[string]any
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			t.Fatalf("stdout line is not JSON-RPC: %q", line)
		}
	}
}

func TestMCPWithoutDaemon(t *testing.T) {
	ep := uniqueCLIEndpoint(t)
	input := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_files","arguments":{"query":"x"}}}`,
	}, "\n") + "\n")

	var out, errBuf bytes.Buffer
	code := runMCP(context.Background(), []string{"--transport", "stdio", "--endpoint", ep}, input, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errBuf.String())
	}
	lines := nonBlankLines(out.String())
	if len(lines) != 2 {
		t.Fatalf("responses = %d, want 2: %q", len(lines), out.String())
	}
	byID := make(map[string]mcp.Response, len(lines))
	for _, line := range lines {
		var resp mcp.Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("stdout line is not JSON-RPC: %v (%q)", err, line)
		}
		byID[string(resp.ID)] = resp
	}
	call, ok := byID["2"]
	if !ok {
		t.Fatalf("missing tools/call response: %v", byID)
	}
	if call.Error != nil {
		t.Fatalf("daemon loss became a protocol error: %+v", call.Error)
	}
	var result mcp.CallToolResult
	if err := json.Unmarshal(call.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(result.Content[0].Text, ep) {
		t.Fatalf("tool result = %+v, want isError naming %s", result, ep)
	}
}

func seedMCPIndex(t *testing.T, dataDir string) {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, "repo", storage.FlagDir, 0, 0, time.Now().UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 2, rootID, "alpha.go", 0, 0, 10, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 3, rootID, "beta.go", 0, 0, 20, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 4, rootID, "notes.md", 0, 0, 30, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func startMCPDaemon(t *testing.T, dataDir string) (string, func()) {
	t.Helper()
	ep := uniqueCLIEndpoint(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			OnReady:  func(string) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("daemon did not become ready")
	}
	return ep, func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("daemon shutdown: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("daemon did not stop")
		}
	}
}

func nonBlankLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}
