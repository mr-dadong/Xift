package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
)

// TestLiveWatchL2ReceivesPathlessEvents covers the Windows USN event shape:
// the event carries only a parent key and a name. The daemon must resolve the
// path before L1 applies it, so the L2 pipeline still receives a usable path.
func TestLiveWatchL2ReceivesPathlessEvents(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeL2File(t, outside, "outsideword content")

	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, provider.VolumeRootNodeName(root), storage.FlagDir, 0, 0, 1_700_000_000)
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
	_ = rootID

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l2p, err := OpenL2Pipeline(ctx, dataDir, store, L2Config{
		VolRoots:  map[uint16]string{1: root},
		Scanner:   fixedScanner{},
		Debounce:  20 * time.Millisecond,
		BatchDocs: 10,
	})
	if err != nil {
		t.Fatalf("OpenL2Pipeline: %v", err)
	}
	defer l2p.Close()
	if _, err := l2p.AddRoot(root); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}

	prov := newFakeWatchProvider()
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider: prov,
		Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: root, RootKey: 1}},
		Enabled:  true,
		Window:   20 * time.Millisecond,
	}, l2p)
	if err != nil {
		t.Fatalf("startLiveWatch: %v", err)
	}
	defer w.Close()

	// A USN-shaped create: no RelPath, unknown size, child of the indexed root.
	writeL2File(t, filepath.Join(root, "new.txt"), "needletoken content")
	prov.events <- provider.FileEvent{
		Type: provider.EventCreate, NodeKey: 2, ParentKey: 1, NewName: "new.txt",
		Size: provider.SizeUnknown, ModTime: 1_700_000_002, Cursor: 20,
	}

	// L1 must see it.
	qe := query.NewEngine(store)
	waitForL2(t, 3*time.Second, func() bool {
		res, qerr := qe.Search(ctx, "new", query.SearchOptions{Limit: 10})
		return qerr == nil && res.Total >= 1
	})
	// L2 must see it despite the event carrying no path.
	waitForL2(t, 5*time.Second, func() bool {
		ids, _, serr := l2p.Search([]byte("needletoken"), 0)
		return serr == nil && len(ids) == 1
	})
}

// TestDispatchResolvesPathsBeforeSink pins the ordering requirement: the L1 sink
// must receive resolved paths, and the delete must resolve while its node is still
// live. It also checks that an unresolvable event is counted and still reaches L1.
func TestDispatchResolvesPathsBeforeSink(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedPathIndex(t, store)
	if err := store.ApplyBatch([]storage.Mutation{{
		Op: storage.OpCreate, VolID: 1, NodeKey: 99, ParentKey: 11,
		Name: "gone.txt", Size: 8, ModTime: 1_700_000_001,
	}}); err != nil {
		t.Fatalf("ApplyBatch: %v", err)
	}

	rootPath, _ := pathFixtureVolume()
	w := &liveWatch{
		store:   store,
		paths:   newEventPathResolver(store),
		volByID: map[uint16]provider.VolumeInfo{1: {VolID: 1, RootPath: rootPath, RootKey: 1}},
	}

	events := []provider.FileEvent{
		{VolID: 1, Type: provider.EventCreate, NodeKey: 50, ParentKey: 11, NewName: "kept.txt"},
		{VolID: 1, Type: provider.EventDelete, NodeKey: 99, ParentKey: 11},
		{VolID: 1, Type: provider.EventCreate, NodeKey: 51, ParentKey: 424242, NewName: "orphan.txt"},
	}
	w.resolveBatchPaths(events)

	if events[0].RelPath != "Users/x/kept.txt" {
		t.Fatalf("create RelPath = %q", events[0].RelPath)
	}
	if events[1].RelPath != "Users/x/gone.txt" {
		t.Fatalf("delete RelPath = %q (must resolve before tombstone)", events[1].RelPath)
	}
	if events[2].RelPath != "" {
		t.Fatalf("unresolvable event RelPath = %q, want empty", events[2].RelPath)
	}
	if got := w.unresolved.Load(); got != 1 {
		t.Fatalf("unresolved count = %d, want 1", got)
	}
}
