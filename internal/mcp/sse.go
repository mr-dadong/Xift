package mcp

import (
	"fmt"
	"io"
	"net/http"
	"strings"
)

type sseSession struct {
	id   string
	sess *Session
	ch   chan []byte
	done chan struct{}
}

func (t *HTTPTransport) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	id := newSessionID()
	session := &sseSession{
		id:   id,
		sess: t.server.NewSession(),
		ch:   make(chan []byte, 16),
		done: make(chan struct{}),
	}
	t.mu.Lock()
	t.sseSessions[id] = session
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.sseSessions, id)
		t.mu.Unlock()
		close(session.done)
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	host := r.Host
	if host == "" {
		host = t.Addr()
	}
	endpoint := "http://" + host + "/message?sessionId=" + id
	if _, err := fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpoint); err != nil {
		return
	}
	flusher.Flush()

	for {
		select {
		case msg := <-session.ch:
			if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg); err != nil {
				return
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		case <-session.done:
			return
		case <-t.done:
			return
		}
	}
}

func (t *HTTPTransport) handleSSEMessage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if id == "" {
		http.Error(w, "missing sessionId", http.StatusBadRequest)
		return
	}
	t.mu.Lock()
	session := t.sseSessions[id]
	t.mu.Unlock()
	if session == nil {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxHTTPBody))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	out, hasResponse := session.sess.Handle(r.Context(), body)
	if hasResponse {
		select {
		case session.ch <- out:
		case <-r.Context().Done():
			return
		case <-session.done:
			return
		case <-t.done:
			return
		}
	}
	w.WriteHeader(http.StatusAccepted)
}
