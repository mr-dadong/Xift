package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// TestSelfDataDirNeverIndexedEndToEnd wires the real pruner, batcher and storage
// sink the daemon uses, replays a burst of writes under the data dir, and
// asserts nothing under it reaches the index while a trailing idle window
// collapses the log back to its header.
func TestSelfDataDirNeverIndexedEndToEnd(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Dir(dataDir)

	store, err := storage.Open(dataDir, storage.Options{
		DisableWALSync:     true,
		IdleWALRotateAfter: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	// Seed a base segment so the volume has a root to attach to.
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	const volID uint16 = 1
	rootID, err := b.AppendDense(volID, 1, storage.RootParentIdx, "C:", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatalf("append root: %v", err)
	}
	keepKey := uint64(50)
	if _, err := b.AppendDense(volID, keepKey, rootID, "keep.md", 0, 0, 10, 1_700_000_000); err != nil {
		t.Fatalf("append keep: %v", err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := store.CommitSegment(meta, &storage.VolumeCursor{VolID: volID, Cursor: 1, RootPath: root}); err != nil {
		t.Fatalf("CommitSegment: %v", err)
	}

	// Real rule engine + pruner, with the self-exclusion rule installed exactly
	// as daemonConfig does it.
	rules := filter.DefaultRuleEngine()
	volRoots := map[uint16]string{volID: root}
	abs, _ := filepath.Abs(dataDir)
	for _, r := range filter.SelfDataDirRules(abs, volRoots) {
		if err := rules.AddUserRule(r); err != nil {
			t.Fatalf("add rule: %v", err)
		}
	}
	pruner := filter.NewPruner(rules, nil)
	sink := provider.NewStorageEventSink(store, volRoots, nil)

	var dropped atomic.Int64
	batcher := provider.NewBatcher(provider.BatcherOptions{
		Window:  10 * time.Millisecond,
		Pruner:  pruner,
		OnBatch: sink.HandleBatch,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	batcher.Start(ctx)
	defer batcher.Close()

	// Derive the key of the data dir under the root as daemonConfig does, then
	// emit a storm of events under it (create/modify/delete), the way writing
	// wal.log and stats.json would.
	dataDirKey := uint64(60)
	if res := batcher.Submit(provider.FileEvent{
		VolID: volID, Type: provider.EventCreate, NodeKey: dataDirKey, ParentKey: uint64(rootID),
		NewName: filepath.Base(dataDir), RelPath: filepath.Base(dataDir), IsDir: true,
	}); res == provider.SubmitDroppedPruned {
		dropped.Add(1)
	}

	for i := 0; i < 200; i++ {
		key := uint64(1000 + i)
		res := batcher.Submit(provider.FileEvent{
			VolID: volID, Type: provider.EventCreate, NodeKey: key, ParentKey: dataDirKey,
			NewName: fmt.Sprintf("wal_%03d.log", i),
			RelPath: filepath.Join(filepath.Base(dataDir), "index", fmt.Sprintf("wal_%03d.log", i)),
			Size:    int64(i),
			ModTime: int64(1_700_000_000 + i),
		})
		if res == provider.SubmitDroppedPruned {
			dropped.Add(1)
		}
		// A visible sibling event keeps the batcher exercising the mixed path.
		if i%20 == 0 {
			batcher.Submit(provider.FileEvent{
				VolID: volID, Type: provider.EventModifyMeta, NodeKey: keepKey, ParentKey: uint64(rootID),
				NewName: "keep.md", RelPath: "keep.md", Size: int64(i), ModTime: int64(1_700_000_000 + i),
			})
		}
	}
	batcher.FlushNow()

	if dropped.Load() == 0 {
		t.Fatal("no event was dropped at the source; the self-exclusion rule did not reach the batcher")
	}

	// Nothing under the data dir may be live.
	snap := store.AcquireSnapshot()
	live := 0
	snap.ForEachLive(func(_ uint32, node storage.HotNode, name []byte) bool {
		if node.ParentIdx != storage.RootParentIdx && string(name) != "keep.md" && string(name) != "C:" {
			live++
		}
		return true
	})
	snap.Release()
	if live != 0 {
		t.Fatalf("%d unseen nodes were indexed under the excluded data dir", live)
	}

	// Idle rotation collapses the log once writes stop. The window is generous
	// because the idle worker only fires after its own quiet period; under the
	// race detector that period and the scheduling around it both stretch.
	idleWindow := 5 * time.Second
	if raceEnabled {
		idleWindow = 30 * time.Second
	}
	baseline := store.WALRotations()
	deadline := time.Now().Add(idleWindow)
	for time.Now().Before(deadline) {
		if store.WALRotations() > baseline {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if store.WALRotations() == baseline {
		t.Fatalf("idle rotation never fired (rotations %d, wal bytes %d)", store.WALRotations(), store.WALBytes())
	}
}
