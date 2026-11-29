package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	maxHTTPBody            = 4 << 20
	defaultMaxHTTPSessions = 256
	defaultHTTPsessionTTL  = 30 * time.Minute
)

type httpSession struct {
	sess     *Session
	lastUsed time.Time
}

// HTTPTransport serves the Streamable HTTP and legacy SSE transports from one
// loopback listener.
type HTTPTransport struct {
	server *Server
	ln     net.Listener
	log    io.Writer

	mu           sync.Mutex
	httpSessions map[string]*httpSession
	sseSessions  map[string]*sseSession

	maxSessions int
	sessionTTL  time.Duration
	now         func() time.Time

	done      chan struct{}
	closeOnce sync.Once
}

// NewHTTPTransport validates addr, binds the loopback listener, and returns a
// transport ready for Serve.
func NewHTTPTransport(srv *Server, addr string, logw io.Writer) (*HTTPTransport, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("mcp: invalid listen address %q: %w", addr, err)
	}
	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("mcp: %q is not a loopback address; only 127.0.0.1 or ::1 are allowed", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if logw == nil {
		logw = io.Discard
	}
	return &HTTPTransport{
		server:       srv,
		ln:           ln,
		log:          logw,
		httpSessions: make(map[string]*httpSession),
		sseSessions:  make(map[string]*sseSession),
		maxSessions:  defaultMaxHTTPSessions,
		sessionTTL:   defaultHTTPsessionTTL,
		now:          time.Now,
		done:         make(chan struct{}),
	}, nil
}

// Addr returns the bound listener address.
func (t *HTTPTransport) Addr() string {
	if t == nil || t.ln == nil {
		return ""
	}
	return t.ln.Addr().String()
}

// Serve accepts connections until Close or context cancellation.
func (t *HTTPTransport) Serve(ctx context.Context) error {
	httpSrv := &http.Server{Handler: t}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = httpSrv.Close()
		case <-stopped:
		}
	}()
	err := httpSrv.Serve(t.ln)
	close(stopped)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// Close releases the listener and terminates SSE streams.
func (t *HTTPTransport) Close() error {
	t.closeOnce.Do(func() {
		close(t.done)
		if t.ln != nil {
			_ = t.ln.Close()
		}
	})
	return nil
}

func (t *HTTPTransport) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originAllowed(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/mcp":
		switch r.Method {
		case http.MethodPost:
			t.handleStreamable(w, r)
		case http.MethodDelete:
			t.handleDeleteSession(w, r)
		default:
			w.Header().Set("Allow", http.MethodPost+", "+http.MethodDelete)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "/sse":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		t.handleSSE(w, r)
	case "/message":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		t.handleSSEMessage(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (t *HTTPTransport) handleStreamable(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxHTTPBody))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(encodeError(nil, CodeParseError, "invalid JSON: "+err.Error()))
		return
	}

	sessionID := r.Header.Get("Mcp-Session-Id")
	var sess *Session
	if sessionID != "" {
		t.mu.Lock()
		if hs := t.httpSessions[sessionID]; hs != nil {
			hs.lastUsed = t.now()
			sess = hs.sess
		}
		t.mu.Unlock()
		if sess == nil {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
	} else {
		sess = t.server.NewSession()
		if strings.TrimSpace(req.Method) == "initialize" {
			sessionID = newSessionID()
			now := t.now()
			t.mu.Lock()
			t.pruneSessionsLocked(now)
			if len(t.httpSessions) >= t.maxSessions {
				t.mu.Unlock()
				http.Error(w, "too many sessions", http.StatusServiceUnavailable)
				return
			}
			t.httpSessions[sessionID] = &httpSession{sess: sess, lastUsed: now}
			t.mu.Unlock()
			w.Header().Set("Mcp-Session-Id", sessionID)
		}
	}

	out, hasResponse := sess.Handle(r.Context(), body)
	if !hasResponse {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", out)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (t *HTTPTransport) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if id == "" {
		http.Error(w, "missing Mcp-Session-Id", http.StatusBadRequest)
		return
	}
	t.mu.Lock()
	_, ok := t.httpSessions[id]
	delete(t.httpSessions, id)
	t.mu.Unlock()
	if !ok {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (t *HTTPTransport) pruneSessionsLocked(now time.Time) {
	cutoff := now.Add(-t.sessionTTL)
	for id, hs := range t.httpSessions {
		if hs.lastUsed.Before(cutoff) {
			delete(t.httpSessions, id)
		}
	}
}

func originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("sess-%d", len(b))
	}
	return hex.EncodeToString(b[:])
}
