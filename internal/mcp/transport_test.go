package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStdio(t *testing.T) {
	t.Run("sequential messages", func(t *testing.T) {
		var input bytes.Buffer
		input.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n")
		input.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
		input.WriteString(`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n")
		var output, logs bytes.Buffer

		if err := ServeStdio(context.Background(), NewServer(), &input, &output, &logs); err != nil {
			t.Fatalf("ServeStdio: %v", err)
		}
		lines := nonEmptyLines(output.String())
		if len(lines) != 2 {
			t.Fatalf("responses = %d, want 2 (%q)", len(lines), output.String())
		}
		for _, line := range lines {
			var resp Response
			if err := json.Unmarshal([]byte(line), &resp); err != nil {
				t.Fatalf("stdout line is not JSON: %q (%v)", line, err)
			}
		}
		if logs.Len() != 0 {
			t.Fatalf("unexpected log output on the protocol stream: %q", logs.String())
		}
	})

	t.Run("concurrent requests keep their ids", func(t *testing.T) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- ServeStdio(ctx, NewServer(), inR, outW, io.Discard) }()

		const n = 12
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < n; i++ {
				fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":%d,"method":"ping"}`+"\n", i+1)
			}
			_ = inW.Close()
		}()

		ids := make(map[string]bool)
		scanner := bufio.NewScanner(outR)
		scanner.Buffer(make([]byte, 64*1024), 4<<20)
		for scanner.Scan() {
			var resp Response
			if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
				t.Fatalf("bad response line %q: %v", scanner.Text(), err)
			}
			ids[string(resp.ID)] = true
			if len(ids) == n {
				break
			}
		}
		wg.Wait()
		for i := 0; i < n; i++ {
			if !ids[fmt.Sprint(i+1)] {
				t.Fatalf("missing response id %d; got %v", i+1, ids)
			}
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("ServeStdio: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("ServeStdio did not stop after cancellation")
		}
	})
}

func TestHTTPStreamable(t *testing.T) {
	srv, baseURL, stop := startHTTPTestServer(t)
	defer stop()
	_ = srv

	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	resp := postJSON(t, baseURL+"/mcp", initBody, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize status = %d", resp.StatusCode)
	}
	sessionID := resp.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatal("initialize response has no Mcp-Session-Id")
	}
	body := readBody(t, resp)
	var rpcResp Response
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		t.Fatalf("initialize body: %v (%s)", err, body)
	}
	if rpcResp.Error != nil {
		t.Fatalf("initialize error: %+v", rpcResp.Error)
	}

	resp = postJSON(t, baseURL+"/mcp", `{"jsonrpc":"2.0","id":2,"method":"ping"}`, map[string]string{"Mcp-Session-Id": sessionID}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ping status = %d", resp.StatusCode)
	}
	body = readBody(t, resp)
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		t.Fatal(err)
	}
	if resp := rpcResp; resp.Error != nil || string(resp.ID) != "2" {
		t.Fatalf("ping response = %+v", resp)
	}

	t.Run("SSE negotiation", func(t *testing.T) {
		resp = postJSON(t, baseURL+"/mcp", `{"jsonrpc":"2.0","id":3,"method":"ping"}`, nil, "text/event-stream")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
			t.Fatalf("content type = %q", ct)
		}
		body := readBody(t, resp)
		if !strings.Contains(string(body), "event: message") || !strings.Contains(string(body), `"id":3`) {
			t.Fatalf("SSE body = %q", body)
		}
	})

	t.Run("GET /mcp is not allowed", func(t *testing.T) {
		resp, err := http.Get(baseURL + "/mcp")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", resp.StatusCode)
		}
	})
}

func TestHTTPOrigin(t *testing.T) {
	_, baseURL, stop := startHTTPTestServer(t)
	defer stop()

	req, _ := http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:7331")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback-origin status = %d, want 200", resp.StatusCode)
	}
}

func TestHTTPRefusesNonLoopback(t *testing.T) {
	if _, err := NewHTTPTransport(NewServer(), "0.0.0.0:0", io.Discard); err == nil {
		t.Fatal("non-loopback address was accepted")
	}
	if _, err := NewHTTPTransport(NewServer(), ":7331", io.Discard); err == nil {
		t.Fatal("wildcard address was accepted")
	}
}

func TestLegacySSE(t *testing.T) {
	_, baseURL, stop := startHTTPTestServer(t)
	defer stop()

	resp, err := http.Get(baseURL + "/sse")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
	reader := bufio.NewReader(resp.Body)
	event, data := readSSEEvent(t, reader)
	if event != "endpoint" {
		t.Fatalf("first event = %q, want endpoint", event)
	}
	endpoint := strings.TrimSpace(data)
	if !strings.Contains(endpoint, "/message?sessionId=") {
		t.Fatalf("endpoint = %q", endpoint)
	}
	if strings.HasPrefix(endpoint, "/") {
		endpoint = baseURL + endpoint
	}

	postResp, err := http.Post(endpoint, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusAccepted {
		t.Fatalf("message status = %d, want 202", postResp.StatusCode)
	}

	event, data = readSSEEvent(t, reader)
	if event != "message" {
		t.Fatalf("second event = %q, want message", event)
	}
	var rpcResp Response
	if err := json.Unmarshal([]byte(data), &rpcResp); err != nil {
		t.Fatalf("SSE payload: %v (%q)", err, data)
	}
	if string(rpcResp.ID) != "9" || rpcResp.Error != nil {
		t.Fatalf("response = %+v", rpcResp)
	}
}

func TestTransportsServeConcurrently(t *testing.T) {
	_, baseURL, stop := startHTTPTestServer(t)
	defer stop()

	var wg sync.WaitGroup
	wg.Add(2)
	errs := make(chan error, 2)
	go func() {
		defer wg.Done()
		resp, err := http.Post(baseURL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":"h","method":"ping"}`))
		if err != nil {
			errs <- err
			return
		}
		defer resp.Body.Close()
		var rpcResp Response
		if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
			errs <- err
			return
		}
		if string(rpcResp.ID) != `"h"` {
			errs <- fmt.Errorf("streamable id = %s", rpcResp.ID)
		}
	}()
	go func() {
		defer wg.Done()
		resp, err := http.Get(baseURL + "/sse")
		if err != nil {
			errs <- err
			return
		}
		defer resp.Body.Close()
		reader := bufio.NewReader(resp.Body)
		_, data := readSSEEvent(t, reader)
		endpoint := strings.TrimSpace(data)
		if strings.HasPrefix(endpoint, "/") {
			endpoint = baseURL + endpoint
		}
		postResp, err := http.Post(endpoint, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":"s","method":"ping"}`))
		if err != nil {
			errs <- err
			return
		}
		postResp.Body.Close()
		_, data = readSSEEvent(t, reader)
		var rpcResp Response
		if err := json.Unmarshal([]byte(data), &rpcResp); err != nil {
			errs <- err
			return
		}
		if string(rpcResp.ID) != `"s"` {
			errs <- fmt.Errorf("sse id = %s", rpcResp.ID)
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func startHTTPTestServer(t *testing.T) (*Server, string, func()) {
	t.Helper()
	tr, baseURL, stop := startHTTPTransport(t, nil)
	return tr.server, baseURL, stop
}

func startHTTPTransport(t *testing.T, mutate func(*HTTPTransport)) (*HTTPTransport, string, func()) {
	t.Helper()
	srv := NewServer(WithBackend(&fakeBackend{}))
	tr, err := NewHTTPTransport(srv, "127.0.0.1:0", io.Discard)
	if err != nil {
		t.Fatalf("NewHTTPTransport: %v", err)
	}
	if mutate != nil {
		mutate(tr)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- tr.Serve(ctx) }()
	return tr, "http://" + tr.Addr(), func() {
		cancel()
		_ = tr.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("HTTP serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("HTTP server did not stop")
		}
	}
}

func TestHTTPParseError(t *testing.T) {
	_, baseURL, stop := startHTTPTestServer(t)
	defer stop()
	resp := postJSON(t, baseURL+"/mcp", `{`, nil, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(string(body), "-32700") {
		t.Fatalf("body = %s, want parse error -32700", body)
	}

	resp = postJSON(t, baseURL+"/mcp", `[]`, nil, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("array status = %d, want 400", resp.StatusCode)
	}
	body = readBody(t, resp)
	if !strings.Contains(string(body), "-32600") {
		t.Fatalf("array body = %s, want invalid request -32600", body)
	}
}

func TestHTTPDeleteSession(t *testing.T) {
	_, baseURL, stop := startHTTPTestServer(t)
	defer stop()

	resp := postJSON(t, baseURL+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, nil, "")
	sessionID := resp.Header.Get("Mcp-Session-Id")
	readBody(t, resp)
	if sessionID == "" {
		t.Fatal("no session id")
	}

	req, _ := http.NewRequest(http.MethodDelete, baseURL+"/mcp", nil)
	req.Header.Set("Mcp-Session-Id", sessionID)
	delResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", delResp.StatusCode)
	}

	resp = postJSON(t, baseURL+"/mcp", `{"jsonrpc":"2.0","id":2,"method":"ping"}`, map[string]string{"Mcp-Session-Id": sessionID}, "")
	readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("ping after delete status = %d, want 404", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodDelete, baseURL+"/mcp", nil)
	req.Header.Set("Mcp-Session-Id", "missing")
	delResp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown delete status = %d, want 404", delResp.StatusCode)
	}
}

func TestHTTPSessionLimitAndExpiry(t *testing.T) {
	fixed := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	now := fixed
	tr, baseURL, stop := startHTTPTransport(t, func(tr *HTTPTransport) {
		tr.maxSessions = 2
		tr.now = func() time.Time { return now }
	})
	defer stop()
	_ = tr

	initSession := func() string {
		resp := postJSON(t, baseURL+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, nil, "")
		defer resp.Body.Close()
		return resp.Header.Get("Mcp-Session-Id")
	}
	id1 := initSession()
	id2 := initSession()
	if id1 == "" || id2 == "" || id1 == id2 {
		t.Fatalf("session ids = %q, %q", id1, id2)
	}
	resp := postJSON(t, baseURL+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, nil, "")
	readBody(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("third session status = %d, want 503", resp.StatusCode)
	}

	now = fixed.Add(31 * time.Minute)
	id3 := initSession()
	if id3 == "" {
		t.Fatal("session after pruning was not created")
	}
	resp = postJSON(t, baseURL+"/mcp", `{"jsonrpc":"2.0","id":2,"method":"ping"}`, map[string]string{"Mcp-Session-Id": id1}, "")
	readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired session ping status = %d, want 404", resp.StatusCode)
	}
}

func postJSON(t *testing.T, url, body string, headers map[string]string, accept string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return body
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func readSSEEvent(t *testing.T, reader *bufio.Reader) (event, data string) {
	t.Helper()
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		case line == "":
			if event != "" || data != "" {
				return event, data
			}
		}
	}
}
