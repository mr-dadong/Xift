package mcp

import (
	"encoding/json"
	"sync"

	"github.com/mr-dadong/Xift/internal/version"
)

const (
	// ProtocolVersion20250618 and the versions below are the MCP revisions this
	// server can speak.
	ProtocolVersion20250618 = "2025-06-18"
	ProtocolVersion20250326 = "2025-03-26"
	ProtocolVersion20241105 = "2024-11-05"

	// LatestProtocolVersion is advertised when a client asks for an unknown revision.
	LatestProtocolVersion = ProtocolVersion20250618

	DefaultServerName = "xift"
)

// DefaultServerVersion follows the build version injected into the binary so
// serverInfo never reports a hardcoded version that drifts from the artifact.
var DefaultServerVersion = version.Version

var supportedVersions = map[string]bool{
	ProtocolVersion20250618: true,
	ProtocolVersion20250326: true,
	ProtocolVersion20241105: true,
}

// Server holds the transport-independent MCP configuration.
type Server struct {
	name    string
	version string
	backend Backend
}

// Option customizes a Server.
type Option func(*Server)

// WithBackend attaches the search backend used by the tools.
func WithBackend(b Backend) Option {
	return func(s *Server) {
		s.backend = b
	}
}

// WithServerInfo overrides the advertised server name and version.
func WithServerInfo(name, version string) Option {
	return func(s *Server) {
		if name != "" {
			s.name = name
		}
		if version != "" {
			s.version = version
		}
	}
}

// NewServer builds a server with the default identity.
func NewServer(opts ...Option) *Server {
	s := &Server{name: DefaultServerName, version: DefaultServerVersion}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Session carries per-connection MCP state.
type Session struct {
	server *Server

	mu          sync.Mutex
	initialized bool
}

// NewSession creates an independent session for one transport connection.
func (s *Server) NewSession() *Session {
	return &Session{server: s}
}

// InitializeParams is the client half of the initialize exchange.
type InitializeParams struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    json.RawMessage `json:"capabilities"`
	ClientInfo      ClientInfo      `json:"clientInfo"`
}

// ClientInfo describes the connecting client.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// InitializeResult is the server half of the initialize exchange.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      ServerInfo         `json:"serverInfo"`
}

// ServerCapabilities advertises optional MCP features.
type ServerCapabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

// ToolsCapability advertises the tools capability.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

// ServerInfo identifies the server.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (s *Session) initialize(params json.RawMessage) (any, *RPCError) {
	var p InitializeParams
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "invalid initialize params: " + err.Error()}
		}
	}
	version := negotiateVersion(p.ProtocolVersion)

	s.mu.Lock()
	s.initialized = false
	s.mu.Unlock()

	return InitializeResult{
		ProtocolVersion: version,
		Capabilities: ServerCapabilities{
			Tools: &ToolsCapability{ListChanged: false},
		},
		ServerInfo: ServerInfo{
			Name:    s.server.name,
			Version: s.server.version,
		},
	}, nil
}

func negotiateVersion(requested string) string {
	if supportedVersions[requested] {
		return requested
	}
	return LatestProtocolVersion
}
