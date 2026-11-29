package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/l2search"
	"github.com/mr-dadong/Xift/internal/storage"
)

func wiringKey(path string) uint64 {
	var h uint64 = 1469598103934665603
	for i := 0; i < len(path); i++ {
		h ^= uint64(path[i])
		h *= 1099511628211
	}
	return h
}

type wiringScanner struct{}

func (wiringScanner) ScanSubtreeWithRoot(ctx context.Context, root string, fn func(l2search.ScanRecord) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fn(l2search.ScanRecord{
		VolID: 1, NodeKey: wiringKey(root), ParentKey: wiringKey(root), Name: filepath.Base(root), IsDir: true,
	}); err != nil {
		return err
	}
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return fn(l2search.ScanRecord{
			VolID:     1,
			NodeKey:   wiringKey(path),
			ParentKey: wiringKey(filepath.Dir(path)),
			Name:      d.Name(),
			IsDir:     d.IsDir(),
		})
	})
}

// TestL2DaemonWiring drives the production path end to end: a daemon with L2
// enabled indexes a directory added through `xift l2 add --daemon`, and the
// CLI sees both the content hit and the growing status counters.
func TestL2DaemonWiring(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	file := filepath.Join(root, "wired.txt")
	if err := os.WriteFile(file, []byte("cli wiring needle"), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, wiringKey(root), storage.RootParentIdx, filepath.Base(root), storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	fileID, err := b.AppendDense(1, wiringKey(file), rootID, "wired.txt", 0, 0, 16, 1_700_000_000)
	if err != nil {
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

	ep := uniqueCLIEndpoint(t)
	dCtx, dCancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	dDone := make(chan error, 1)
	go func() {
		dDone <- daemon.Run(dCtx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			L2: &daemon.L2Config{
				VolRoots:  map[uint16]string{1: filepath.Dir(root)},
				Scanner:   wiringScanner{},
				Debounce:  30 * time.Millisecond,
				BatchDocs: 10,
			},
			OnReady: func(string) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-dDone:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon not ready")
	}
	t.Cleanup(func() {
		dCancel()
		<-dDone
	})

	if code, _, errStr := runCLI(t, "l2", "add", "--daemon", "--endpoint", ep, "--json", root); code != 0 {
		t.Fatalf("l2 add exited %d: %s", code, errStr)
	}

	found := false
	deadline := time.Now().Add(20 * time.Second)
	for !found && time.Now().Before(deadline) {
		code, out, errStr := runCLI(t, "--daemon", "--endpoint", ep, "--json", "--limit", "10", "content:\"needle\"")
		if code != 0 {
			t.Fatalf("content query exited %d: %s", code, errStr)
		}
		var payload struct {
			Results []struct {
				NodeID uint32 `json:"node_id"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err == nil {
			for _, row := range payload.Results {
				if row.NodeID == fileID {
					found = true
					break
				}
			}
		}
		if !found {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !found {
		t.Fatalf("content hit for node %d not visible within 20s", fileID)
	}

	code, statusOut, errStr := runCLI(t, "l2", "status", "--data-dir", dataDir, "--daemon", "--endpoint", ep, "--json")
	if code != 0 {
		t.Fatalf("l2 status exited %d: %s", code, errStr)
	}
	var status L2StatusOutput
	if err := json.Unmarshal([]byte(statusOut), &status); err != nil {
		t.Fatalf("decode status: %v (%s)", err, statusOut)
	}
	if status.Indexed == 0 {
		t.Fatalf("status = %+v, want indexed documents", status)
	}
	if len(status.Roots) != 1 || status.Roots[0] != root {
		t.Fatalf("roots = %v, want [%s]", status.Roots, root)
	}
}

// slowWiringScanner spaces out scan records so the daemon keeps flushing
// segments and rewriting the MANIFEST while the test polls status.
type slowWiringScanner struct {
	delay time.Duration
	base  wiringScanner
}

func (s slowWiringScanner) ScanSubtreeWithRoot(ctx context.Context, root string, fn func(l2search.ScanRecord) error) error {
	return s.base.ScanSubtreeWithRoot(ctx, root, func(rec l2search.ScanRecord) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.delay):
		}
		return fn(rec)
	})
}

// TestL2StatusDuringDaemonPersistence runs `xift l2 status --json` in local
// mode while the daemon is busy indexing and replacing the L2 MANIFEST. Every
// invocation must exit 0 and emit complete JSON, mirroring the cross-process
// read that failed on Windows before the MANIFEST moved to fsatomic.
func TestL2StatusDuringDaemonPersistence(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	const files = 200
	for i := 0; i < files; i++ {
		name := fmt.Sprintf("doc-%03d.txt", i)
		if err := os.WriteFile(filepath.Join(root, name), []byte("status race needle"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, wiringKey(root), storage.RootParentIdx, filepath.Base(root), storage.FlagDir, 0, 0, 1_700_000_000); err != nil {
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

	ep := uniqueCLIEndpoint(t)
	dCtx, dCancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	dDone := make(chan error, 1)
	go func() {
		dDone <- daemon.Run(dCtx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			L2: &daemon.L2Config{
				VolRoots:  map[uint16]string{1: filepath.Dir(root)},
				Scanner:   slowWiringScanner{delay: 3 * time.Millisecond},
				Debounce:  10 * time.Millisecond,
				BatchDocs: 4,
			},
			OnReady: func(string) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-dDone:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon not ready")
	}
	t.Cleanup(func() {
		dCancel()
		<-dDone
	})

	if code, _, errStr := runCLI(t, "l2", "add", "--daemon", "--endpoint", ep, "--json", root); code != 0 {
		t.Fatalf("l2 add exited %d: %s", code, errStr)
	}

	// Wait until the daemon has committed at least one segment. `l2 status`
	// silently skips a failed OpenStore, so the poll loop below asserts a
	// non-zero segment count to prove the MANIFEST is actually readable.
	deadline := time.Now().Add(20 * time.Second)
	for {
		code, out, errStr := runCLI(t, "l2", "status", "--data-dir", dataDir, "--json")
		if code != 0 {
			t.Fatalf("warmup l2 status exited %d: %s", code, errStr)
		}
		var status L2StatusOutput
		if err := json.Unmarshal([]byte(out), &status); err != nil {
			t.Fatalf("warmup l2 status emitted partial JSON: %v (%q)", err, out)
		}
		if status.Segments > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not persist any L2 segment within 20s")
		}
		time.Sleep(20 * time.Millisecond)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var failures atomic.Int64
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				code, out, errStr := runCLI(t, "l2", "status", "--data-dir", dataDir, "--json")
				if code != 0 {
					failures.Add(1)
					t.Errorf("l2 status exited %d: %s", code, errStr)
					continue
				}
				var status L2StatusOutput
				if err := json.Unmarshal([]byte(out), &status); err != nil {
					failures.Add(1)
					t.Errorf("l2 status emitted partial JSON: %v (%q)", err, out)
					continue
				}
				if status.Segments == 0 {
					failures.Add(1)
					t.Errorf("l2 status reported zero segments; MANIFEST read likely failed")
				}
			}
		}()
	}

	time.Sleep(1500 * time.Millisecond)
	close(stop)
	wg.Wait()

	if n := failures.Load(); n != 0 {
		t.Fatalf("%d concurrent status invocations failed", n)
	}
}
