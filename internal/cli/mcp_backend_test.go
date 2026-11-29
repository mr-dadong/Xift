package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/pkg/sdk"
)

func TestMCPReconnect(t *testing.T) {
	dataDir := t.TempDir()
	seedMCPIndex(t, dataDir)
	ep := uniqueCLIEndpoint(t)

	stop := startDaemonAt(t, dataDir, ep)
	backend := newSDKBackend(ep)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	search := func() (*sdk.SearchFilesResult, error) {
		return backend.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "ext:go", Limit: 5})
	}

	res, err := search()
	if err != nil || len(res.Rows) == 0 {
		t.Fatalf("initial search: rows=%d err=%v", len(res.Rows), err)
	}

	stop()
	_, err = search()
	if !errors.Is(err, sdk.ErrDaemonUnreachable) {
		t.Fatalf("search after shutdown = %v, want ErrDaemonUnreachable", err)
	}

	stop = startDaemonAt(t, dataDir, ep)
	defer stop()
	res, err = search()
	if err != nil || len(res.Rows) == 0 {
		t.Fatalf("search after restart: rows=%d err=%v (backend did not reconnect)", len(res.Rows), err)
	}
}

func startDaemonAt(t *testing.T, dataDir, ep string) func() {
	t.Helper()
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
	return func() {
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
