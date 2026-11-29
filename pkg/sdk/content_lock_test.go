package sdk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/l2search"
	"github.com/mr-dadong/Xift/internal/storage"
)

func TestSearchContentDoesNotBlockQueries(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	want := "needle here\n"
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	seedLockIndex(t, dataDir, root)

	recs := []l2search.ScanRecord{
		{VolID: 1, NodeKey: 1, ParentKey: 1, Name: filepath.Base(root), IsDir: true},
		{VolID: 1, NodeKey: 2, ParentKey: 1, Name: "notes.txt"},
	}
	ep, stop := startLockDaemon(t, dataDir, root, recs)
	defer stop()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := Dial(ctx, Options{Endpoint: ep})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	origOpen := openContentFile
	opened := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	var hookOnce sync.Once
	openContentFile = func(path string) (*os.File, error) {
		hookOnce.Do(func() { close(opened) })
		<-release
		return os.Open(path)
	}
	defer func() {
		releaseFn()
		openContentFile = origOpen
	}()

	contentDone := make(chan error, 1)
	go func() {
		_, err := client.SearchContent(ctx, SearchContentRequest{Query: "needle", Limit: 5})
		contentDone <- err
	}()
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		releaseFn()
		t.Fatal("SearchContent never started reading a snippet")
	}

	queryDone := make(chan error, 1)
	go func() {
		_, err := client.SearchFiles(ctx, SearchFilesRequest{Query: "ext:txt", Limit: 5})
		queryDone <- err
	}()
	select {
	case err := <-queryDone:
		if err != nil {
			releaseFn()
			t.Fatalf("SearchFiles: %v", err)
		}
	case <-time.After(2 * time.Second):
		releaseFn()
		t.Fatal("SearchFiles blocked while SearchContent was reading a snippet")
	}

	releaseFn()
	select {
	case err := <-contentDone:
		if err != nil {
			t.Fatalf("SearchContent: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SearchContent did not finish")
	}
}

func seedLockIndex(t *testing.T, dataDir, root string) {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, root, storage.FlagDir, 0, 0, time.Now().UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 2, rootID, "notes.txt", 0, 0, 12, time.Now().UnixNano()); err != nil {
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

type lockScanner struct {
	recs []l2search.ScanRecord
}

func (s lockScanner) ScanSubtreeWithRoot(ctx context.Context, _ string, fn func(l2search.ScanRecord) error) error {
	for _, rec := range s.recs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return nil
}

func startLockDaemon(t *testing.T, dataDir, root string, recs []l2search.ScanRecord) (string, func()) {
	t.Helper()
	ep := lockEndpoint(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	l2Ready := make(chan *daemon.L2Pipeline, 1)
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			L2: &daemon.L2Config{
				VolRoots:     map[uint16]string{1: root},
				Roots:        []string{root},
				Scanner:      lockScanner{recs: recs},
				MaxFileBytes: 4 << 20,
			},
			OnReady:   func(string) { close(ready) },
			OnL2Ready: func(p *daemon.L2Pipeline) { l2Ready <- p },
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
	var pipeline *daemon.L2Pipeline
	select {
	case pipeline = <-l2Ready:
	case err := <-done:
		cancel()
		t.Fatalf("daemon exited before L2: %v", err)
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("L2 not ready")
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if pipeline.Status().Indexed >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pipeline.Status().Indexed < 1 {
		cancel()
		t.Fatal("L2 did not index the file")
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

func lockEndpoint(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return `\\.\pipe\xift-sdk-lock-` + hex.EncodeToString(b[:])
	}
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "daemon.sock")
}
