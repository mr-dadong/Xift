package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mr-dadong/Xift/internal/version"
)

func TestJSONRPC(t *testing.T) {
	srv := NewServer()
	sess := srv.NewSession()
	ctx := context.Background()

	t.Run("id is echoed", func(t *testing.T) {
		raw, ok := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","id":7,"method":"ping"}`))
		if !ok {
			t.Fatal("ping produced no response")
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("decode response: %v (%s)", err, raw)
		}
		if string(resp.ID) != "7" {
			t.Fatalf("id = %s, want 7", resp.ID)
		}
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}
		if string(resp.Result) != "{}" {
			t.Fatalf("ping result = %s, want {}", resp.Result)
		}
	})

	t.Run("string id is echoed", func(t *testing.T) {
		raw, ok := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","id":"abc","method":"ping"}`))
		if !ok {
			t.Fatal("ping produced no response")
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if string(resp.ID) != `"abc"` {
			t.Fatalf("id = %s, want \"abc\"", resp.ID)
		}
	})

	t.Run("unknown method", func(t *testing.T) {
		raw, ok := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","id":"m1","method":"resources/list"}`))
		if !ok {
			t.Fatal("unknown method produced no response")
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error == nil || resp.Error.Code != CodeMethodNotFound {
			t.Fatalf("error = %+v, want code %d", resp.Error, CodeMethodNotFound)
		}
		if string(resp.ID) != `"m1"` {
			t.Fatalf("id = %s", resp.ID)
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		raw, ok := sess.Handle(ctx, []byte(`{`))
		if !ok {
			t.Fatal("malformed request produced no response")
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error == nil || resp.Error.Code != CodeParseError {
			t.Fatalf("error = %+v, want code %d", resp.Error, CodeParseError)
		}
		if string(resp.ID) != "null" {
			t.Fatalf("id = %s, want null", resp.ID)
		}
	})

	t.Run("well-formed non-object is invalid request", func(t *testing.T) {
		raw, ok := sess.Handle(ctx, []byte(`[]`))
		if !ok {
			t.Fatal("array produced no response")
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error == nil || resp.Error.Code != CodeInvalidRequest {
			t.Fatalf("error = %+v, want code %d", resp.Error, CodeInvalidRequest)
		}
	})

	t.Run("wrong jsonrpc version", func(t *testing.T) {
		raw, _ := sess.Handle(ctx, []byte(`{"jsonrpc":"1.0","id":1,"method":"ping"}`))
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error == nil || resp.Error.Code != CodeInvalidRequest {
			t.Fatalf("error = %+v", resp.Error)
		}
	})

	t.Run("invalid params", func(t *testing.T) {
		raw, _ := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":"nope"}`))
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
			t.Fatalf("error = %+v, want code %d", resp.Error, CodeInvalidParams)
		}
	})

	t.Run("notification has no response", func(t *testing.T) {
		if _, ok := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); ok {
			t.Fatal("notification produced a response")
		}
		if _, ok := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/unknown"}`)); ok {
			t.Fatal("unknown notification produced a response")
		}
	})
}

func TestInitialize(t *testing.T) {
	srv := NewServer()
	sess := srv.NewSession()
	ctx := context.Background()

	raw, ok := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	if !ok {
		t.Fatal("initialize produced no response")
	}
	var resp Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != nil {
		t.Fatalf("initialize error: %+v", resp.Error)
	}
	var result InitializeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if result.ProtocolVersion != "2025-03-26" {
		t.Fatalf("protocolVersion = %q, want the supported client version", result.ProtocolVersion)
	}
	if result.Capabilities.Tools == nil || result.Capabilities.Tools.ListChanged {
		t.Fatalf("tools capability = %+v, want listChanged=false", result.Capabilities.Tools)
	}
	if result.ServerInfo.Name == "" || result.ServerInfo.Version == "" {
		t.Fatalf("serverInfo = %+v", result.ServerInfo)
	}
	if result.ServerInfo.Version != version.Version {
		t.Fatalf("serverInfo.version = %q, want the binary build version %q", result.ServerInfo.Version, version.Version)
	}

	// An unsupported client version falls back to the newest supported one.
	raw, _ = sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`))
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.ProtocolVersion != LatestProtocolVersion {
		t.Fatalf("fallback protocolVersion = %q, want %q", result.ProtocolVersion, LatestProtocolVersion)
	}

	if _, ok := sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); ok {
		t.Fatal("initialized notification produced a response")
	}
	if !sess.Initialized() {
		t.Fatal("session did not record the initialized notification")
	}

	// The session remains usable after initialization.
	raw, ok = sess.Handle(ctx, []byte(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
	if !ok {
		t.Fatal("ping produced no response after initialize")
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != nil {
		t.Fatalf("ping error: %+v", resp.Error)
	}
}
