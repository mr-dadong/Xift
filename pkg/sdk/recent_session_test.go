package sdk

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/storage"
)

func TestRecentFilesSingleSession(t *testing.T) {
	dataDir := t.TempDir()
	seedRecentTree(t, dataDir)
	ep, stop := startRecentDaemon(t, dataDir)
	defer stop()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := Dial(ctx, Options{Endpoint: ep})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	var starts int32
	queryStartHook = func() { atomic.AddInt32(&starts, 1) }
	defer func() { queryStartHook = nil }()

	res, err := client.RecentFiles(ctx, RecentFilesRequest{Limit: 10, Days: 7, PathPrefix: "src"})
	if err != nil {
		t.Fatalf("RecentFiles: %v", err)
	}
	if got := atomic.LoadInt32(&starts); got != 1 {
		t.Fatalf("QueryStart calls = %d, want 1", got)
	}
	if len(res.Rows) != 5 {
		t.Fatalf("rows = %d, want 5 src files", len(res.Rows))
	}
}

func seedRecentTree(t *testing.T, dataDir string) {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	root, err := b.AppendDense(1, 1, storage.RootParentIdx, "repo", storage.FlagDir, 0, 0, now.Add(-30*24*time.Hour).UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.AppendDense(1, 2, root, "othersrc", storage.FlagDir, 0, 0, now.UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	src, err := b.AppendDense(1, 3, root, "src", storage.FlagDir, 0, 0, now.UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	key := uint64(4)
	for i := 0; i < 600; i++ {
		if _, err := b.AppendDense(1, key, other, fmt.Sprintf("decoy_%03d.txt", i), 0, 0, 1, now.Add(-time.Duration(i)*time.Minute).UnixNano()); err != nil {
			t.Fatal(err)
		}
		key++
	}
	for i := 0; i < 5; i++ {
		if _, err := b.AppendDense(1, key, src, fmt.Sprintf("good_%d.txt", i), 0, 0, 1, now.Add(-time.Duration(i+1)*2*time.Hour).UnixNano()); err != nil {
			t.Fatal(err)
		}
		key++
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

func startRecentDaemon(t *testing.T, dataDir string) (string, func()) {
	t.Helper()
	ep := lockEndpoint(t)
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
		t.Fatal("daemon not ready")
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
