package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
)

// TestLiveWatchInstallsRescanHandler pins the regression where production code
// never assigned WatchConfig.OnRescanDir, so degraded batches silently dropped.
func TestLiveWatchInstallsRescanHandler(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedLiveRoot(t, store)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: newFakeWatchProvider(),
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir(), RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	if w.sink == nil {
		t.Fatal("liveWatch has no sink")
	}
	// Exercise the installed handler: a rescan for an unknown volume must fail
	// rather than be treated as a silent success.
	if err := w.rescanDir(ctx, provider.FileEvent{VolID: 99, Type: provider.EventRescanDir}); err == nil {
		t.Fatal("rescanDir for unknown volume: want error, got nil")
	}
}

// TestLiveWatchRescanDirRecoversDegradedChanges proves a degraded directory
// refresh re-indexes the directory so changes dropped during the storm reappear.
func TestLiveWatchRescanDirRecoversDegradedChanges(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	root := t.TempDir()

	// Index root(1) -> src(2), plus a stale file that no longer exists on disk.
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, provider.VolumeRootNodeName(root), storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	srcID, err := b.AppendDense(1, 2, rootID, "src", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 30, srcID, "stale.txt", 0, 0, 4, 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatal(err)
	}

	prov := newFakeWatchProvider()
	prov.subtreeRecs = []provider.ScanRecord{
		{VolID: 1, NodeKey: 2, ParentKey: 1, Name: "src", Flags: storage.FlagDir},
		{VolID: 1, NodeKey: 40, ParentKey: 2, Name: "fresh.txt", Size: 9, ModTime: 1_700_000_002},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: prov,
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: root, RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	// A degraded refresh for src(2). The event carries no path, so the handler
	// must resolve it from the index.
	if err := w.rescanDir(ctx, provider.FileEvent{
		VolID: 1, Type: provider.EventRescanDir, NodeKey: 2, IsDir: true,
	}); err != nil {
		t.Fatalf("rescanDir: %v", err)
	}

	qe := query.NewEngine(store)
	res, err := qe.Search(ctx, "fresh", query.SearchOptions{Limit: 10})
	if err != nil || res.Total != 1 {
		t.Fatalf("fresh.txt after rescan: total=%d err=%v", res.Total, err)
	}
	// The stale row must be gone: a rescan means "the subtree is now this".
	res, err = qe.Search(ctx, "stale", query.SearchOptions{Limit: 10})
	if err != nil {
		t.Fatalf("Search stale: %v", err)
	}
	if res.Total != 0 {
		t.Fatalf("stale.txt still indexed after rescan: total=%d", res.Total)
	}

	prov.mu.Lock()
	calls := append([]string(nil), prov.subtreeCalls...)
	prov.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("subtree scan calls = %v, want exactly 1", calls)
	}
	if want := filepath.Join(root, "src"); calls[0] != want {
		t.Fatalf("subtree scan path = %q, want %q", calls[0], want)
	}
}

// TestLiveWatchRescanFailsVisibly verifies a failing subtree scan is reported
// instead of being swallowed, leaving the caller able to retry.
func TestLiveWatchRescanFailsVisibly(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	root := t.TempDir()
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, provider.VolumeRootNodeName(root), storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 2, rootID, "src", storage.FlagDir, 0, 0, 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatal(err)
	}

	prov := newFakeWatchProvider()
	prov.subtreeErr = context.DeadlineExceeded

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: prov,
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: root, RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	if err := w.rescanDir(ctx, provider.FileEvent{
		VolID: 1, Type: provider.EventRescanDir, NodeKey: 2, IsDir: true,
	}); err == nil {
		t.Fatal("rescanDir with failing scan: want error, got nil")
	}
}

// TestLiveWatchRescanDoesNotBlockQueries proves a slow subtree scan does not
// stall name queries: they must keep returning a consistent index view.
func TestLiveWatchRescanDoesNotBlockQueries(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	root := t.TempDir()
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, provider.VolumeRootNodeName(root), storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 2, rootID, "src", storage.FlagDir, 0, 0, 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 60, rootID, "keepalive.txt", 0, 0, 3, 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatal(err)
	}

	gate := make(chan struct{})
	prov := newFakeWatchProvider()
	prov.subtreeGate = gate

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: prov,
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: root, RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	done := make(chan error, 1)
	go func() {
		done <- w.rescanDir(ctx, provider.FileEvent{VolID: 1, Type: provider.EventRescanDir, NodeKey: 2, IsDir: true})
	}()

	// Give the scan a moment to reach its gate, then query repeatedly.
	waitForL2(t, 2*time.Second, func() bool {
		prov.mu.Lock()
		defer prov.mu.Unlock()
		return len(prov.subtreeCalls) == 1
	})

	qe := query.NewEngine(store)
	for i := 0; i < 5; i++ {
		res, qerr := qe.Search(ctx, "keepalive", query.SearchOptions{Limit: 10})
		if qerr != nil {
			t.Fatalf("query during rescan: %v", qerr)
		}
		if res.Total != 1 {
			t.Fatalf("query during rescan returned %d results, want 1", res.Total)
		}
	}
	close(gate)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("rescanDir: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("rescanDir did not finish after gate opened")
	}
}

// TestWatchStatusReportsDegradedRefresh proves a failed degraded refresh surfaces
// through the status surface: the volume keeps its cursor and reports the error.
func TestWatchStatusReportsDegradedRefresh(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedLiveRoot(t, store)
	if err := store.ApplyBatch([]storage.Mutation{{Op: storage.OpCursorUpdate, VolID: 1, Cursor: 5}}); err != nil {
		t.Fatalf("seed cursor: %v", err)
	}

	boom := context.DeadlineExceeded
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prov := newFakeWatchProvider()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider:    prov,
		Volumes:     []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir(), RootKey: 1}},
		Enabled:     true,
		Window:      20 * time.Millisecond,
		OnRescanDir: func(provider.FileEvent) error { return boom },
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	w.sink.HandleBatch(provider.EventBatch{
		Events:  []provider.FileEvent{{VolID: 1, Type: provider.EventRescanDir, NodeKey: 1, IsDir: true}},
		Cursors: map[uint16]uint64{1: 77},
	})

	if err := w.sink.LastError(); !errors.Is(err, boom) {
		t.Fatalf("sink LastError = %v, want %v", err, boom)
	}
	vc, ok := store.VolumeCursor(1)
	if !ok || vc.Cursor == 77 {
		t.Fatalf("cursor = %+v, want it to stay at 5", vc)
	}

	st := w.WatchStatus()
	if st.Enabled != true || len(st.Volumes) != 1 {
		t.Fatalf("WatchStatus = %+v", st)
	}
	if st.Volumes[0].Cursor == 77 {
		t.Fatalf("status cursor = %d, want it to stay at 5", st.Volumes[0].Cursor)
	}
}

// TestWatchStatusJSONStaysBackwardCompatible proves the existing wire fields are
// unchanged, so older clients keep parsing status after this change.
func TestWatchStatusJSONStaysBackwardCompatible(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedLiveRoot(t, store)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: newFakeWatchProvider(),
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: `C:\`, RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	raw, err := json.Marshal(w.WatchStatus())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := generic["enabled"]; !ok {
		t.Fatalf("status JSON lost the 'enabled' field: %s", raw)
	}
	vols, ok := generic["volumes"].([]any)
	if !ok || len(vols) != 1 {
		t.Fatalf("status JSON volumes = %v", generic["volumes"])
	}
	vol := vols[0].(map[string]any)
	for _, field := range []string{"vol_id", "root", "state", "cursor", "rebuilt"} {
		if _, ok := vol[field]; !ok {
			t.Fatalf("volume JSON lost field %q: %s", field, raw)
		}
	}
}

// TestPathlessEventsWithPathAreUnchanged covers platforms whose events already
// carry a path (Windows unprivileged fallback, POSIX). Resolution must be a
// no-op so their existing behaviour does not change.
func TestPathlessEventsWithPathAreUnchanged(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedPathIndex(t, store)

	w := &liveWatch{
		store:   store,
		paths:   newEventPathResolver(store),
		volByID: map[uint16]provider.VolumeInfo{1: {VolID: 1, RootPath: `C:\`, RootKey: 1}},
	}
	events := []provider.FileEvent{
		{VolID: 1, Type: provider.EventCreate, NodeKey: 70, ParentKey: 11, NewName: "a.txt", RelPath: "posix/a.txt"},
		{VolID: 1, Type: provider.EventDelete, NodeKey: 71, ParentKey: 11, RelPath: "posix/gone.txt"},
		{VolID: 1, Type: provider.EventRename, NodeKey: 72, ParentKey: 11, NewParentKey: 10, NewName: "b.txt", RelPath: "posix/b.txt"},
	}
	w.resolveBatchPaths(events)

	want := []string{"posix/a.txt", "posix/gone.txt", "posix/b.txt"}
	for i := range events {
		if events[i].RelPath != want[i] {
			t.Fatalf("event %d RelPath = %q, want %q (must not be rewritten)", i, events[i].RelPath, want[i])
		}
	}
	if got := w.unresolved.Load(); got != 0 {
		t.Fatalf("unresolved = %d, want 0", got)
	}
}

// TestLiveWatchRescanKeepsNestedDirectoryAttached guards the trap in subtree
// scanning: the scanner re-emits the directory with ParentKey == NodeKey (a
// volume-root shape), and a naive apply would detach a nested directory.
func TestLiveWatchRescanKeepsNestedDirectoryAttached(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	// One fixed base so the volume root name and the disk path agree.
	base := t.TempDir()
	root := filepath.Join(base, "vol")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, provider.VolumeRootNodeName(root), storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	srcID, err := b.AppendDense(1, 2, rootID, "src", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 30, srcID, "old.txt", 0, 0, 4, 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatal(err)
	}

	prov := newFakeWatchProvider()
	// The scanner emits the directory with ParentKey == NodeKey (a volume-root
	// shape); the daemon must restore the real parent when applying the record.
	prov.subtreeRecs = []provider.ScanRecord{
		{VolID: 1, NodeKey: 2, ParentKey: 2, Name: "src", Flags: storage.FlagDir},
		{VolID: 1, NodeKey: 40, ParentKey: 2, Name: "fresh.txt", Size: 9, ModTime: 1_700_000_002},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: prov,
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: root, RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	if err := w.rescanDir(ctx, provider.FileEvent{
		VolID: 1, Type: provider.EventRescanDir, NodeKey: 2, IsDir: true,
	}); err != nil {
		t.Fatalf("rescanDir: %v", err)
	}

	snap := store.AcquireSnapshot()
	defer snap.Release()
	id, ok := snap.LookupLiveNodeID(1, 40)
	if !ok {
		t.Fatal("fresh.txt missing after rescan")
	}
	path, err := snap.ResolvePathWithSep(id, '/')
	if err != nil {
		t.Fatalf("ResolvePath: %v (nested directory was detached)", err)
	}
	// The path is rooted at the volume's root name plus src/fresh.txt: the base
	// name on Windows, the whole mount point on POSIX. What this pins is that the
	// rescan re-attached the directory to its real parent instead of the volume root.
	want := provider.VolumeRootNodeName(root) + "/src/fresh.txt"
	if path != want {
		t.Fatalf("path = %q, want %q", path, want)
	}
}

// TestWatchStatusReportsUnresolvedEvents proves the count of events whose path
// could not be resolved reaches the status surface, so operators can tell that
// content indexing is being skipped.
func TestWatchStatusReportsUnresolvedEvents(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedLiveRoot(t, store)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: newFakeWatchProvider(),
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: `C:\`, RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	w.resolveBatchPaths([]provider.FileEvent{
		{VolID: 1, Type: provider.EventCreate, NodeKey: 5, ParentKey: 424242, NewName: "a.txt"},
		{VolID: 1, Type: provider.EventCreate, NodeKey: 6, ParentKey: 424243, NewName: "b.txt"},
	})

	if got := w.WatchStatus().UnresolvedPaths; got != 2 {
		t.Fatalf("status UnresolvedPaths = %d, want 2", got)
	}
}

// TestDispatchReportsOnlyAppliedCursors proves the reported status cursor never
// claims progress a failed degraded refresh did not make.
func TestDispatchReportsOnlyAppliedCursors(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedLiveRoot(t, store)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prov := newFakeWatchProvider()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider:    prov,
		Volumes:     []provider.VolumeInfo{{VolID: 1, RootPath: `C:\`, RootKey: 1}},
		Enabled:     true,
		Window:      20 * time.Millisecond,
		OnRescanDir: func(provider.FileEvent) error { return context.DeadlineExceeded },
	}, nil)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	w.dispatch(provider.EventBatch{
		Events:  []provider.FileEvent{{VolID: 1, Type: provider.EventRescanDir, NodeKey: 1, IsDir: true}},
		Cursors: map[uint16]uint64{1: 55},
	})
	if st := w.state(1); st == nil {
		t.Fatal("no state for volume 1")
	} else if st.Cursor == 55 {
		t.Fatal("reported cursor advanced past a failed refresh")
	}
}
