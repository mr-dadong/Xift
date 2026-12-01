package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
)

// startWALStatusDaemon boots an in-process daemon over a seeded index and
// returns its endpoint.
func startWALStatusDaemon(t *testing.T) string {
	t.Helper()
	dataDir := t.TempDir()
	seedCLISnapshotIndex(t, dataDir)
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
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon not ready")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not shut down")
		}
	})
	return ep
}

// TestStatusDaemonReportsWAL pins the JSON field names and the plain-text lines
// for the WAL diagnostics.
func TestStatusDaemonReportsWAL(t *testing.T) {
	ep := startWALStatusDaemon(t)

	code, out, errStr := runCLI(t, "status", "--daemon", "--endpoint", ep, "--json")
	if code != 0 {
		t.Fatalf("status exited %d: %s", code, errStr)
	}
	var status DaemonStatusOutput
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		t.Fatalf("decode status: %v (%s)", err, out)
	}
	if status.WalBytes == nil {
		t.Fatalf("status JSON has no wal_bytes: %s", out)
	}
	if status.WalRotations == nil {
		t.Fatalf("status JSON has no wal_rotations: %s", out)
	}
	if *status.WalBytes <= 0 {
		t.Fatalf("wal_bytes = %d, want a live WAL length", *status.WalBytes)
	}

	code, out, errStr = runCLI(t, "status", "--daemon", "--endpoint", ep)
	if code != 0 {
		t.Fatalf("text status exited %d: %s", code, errStr)
	}
	if !strings.Contains(out, "WALBytes:") {
		t.Fatalf("text status missing WALBytes line:\n%s", out)
	}
	if !strings.Contains(out, "WALRotations:") {
		t.Fatalf("text status missing WALRotations line:\n%s", out)
	}
}
