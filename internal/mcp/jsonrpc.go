// Package mcp implements a small Model Context Protocol server over stdio and
// local HTTP transports.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// JSONRPCVersion is the only protocol version this server speaks.
	JSONRPCVersion = "2.0"

	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Request is one decoded JSON-RPC 2.0 request or notification.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// Response is one JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func encodeResult(id json.RawMessage, result any) ([]byte, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Response{JSONRPC: JSONRPCVersion, ID: ensureID(id), Result: raw})
}

func encodeError(id json.RawMessage, code int, message string) []byte {
	out, _ := json.Marshal(Response{
		JSONRPC: JSONRPCVersion,
		ID:      ensureID(id),
		Error:   &RPCError{Code: code, Message: message},
	})
	return out
}

// decodeRequest distinguishes malformed JSON (-32700) from well-formed JSON
// that is not a request object (-32600).
func decodeRequest(raw []byte) (Request, int, string) {
	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		if !json.Valid(raw) {
			return req, CodeParseError, fmt.Sprintf("invalid JSON: %v", err)
		}
		return req, CodeInvalidRequest, fmt.Sprintf("invalid request: %v", err)
	}
	return req, 0, ""
}

func ensureID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

// Handle decodes and dispatches one JSON-RPC message. It reports whether a
// response should be sent; notifications return false.
func (s *Session) Handle(ctx context.Context, raw []byte) ([]byte, bool) {
	req, code, msg := decodeRequest(raw)
	if code != 0 {
		return encodeError(nil, code, msg), true
	}
	if req.JSONRPC != JSONRPCVersion || req.Method == "" {
		return encodeError(req.ID, CodeInvalidRequest, "invalid JSON-RPC request"), true
	}
	notification := len(req.ID) == 0
	if notification {
		s.handleNotification(req.Method)
		return nil, false
	}

	result, rpcErr := s.dispatch(ctx, req)
	if rpcErr != nil {
		return encodeError(req.ID, rpcErr.Code, rpcErr.Message), true
	}
	out, err := encodeResult(req.ID, result)
	if err != nil {
		return encodeError(req.ID, CodeInternalError, err.Error()), true
	}
	return out, true
}

func (s *Session) handleNotification(method string) {
	if method == "notifications/initialized" {
		s.mu.Lock()
		s.initialized = true
		s.mu.Unlock()
	}
}

func (s *Session) dispatch(ctx context.Context, req Request) (any, *RPCError) {
	switch strings.TrimSpace(req.Method) {
	case "initialize":
		return s.initialize(req.Params)
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return s.listTools(), nil
	case "tools/call":
		return s.callTool(ctx, req.Params)
	default:
		return nil, &RPCError{Code: CodeMethodNotFound, Message: "method not found: " + req.Method}
	}
}

// Initialized reports whether the client sent notifications/initialized.
func (s *Session) Initialized() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initialized
}
