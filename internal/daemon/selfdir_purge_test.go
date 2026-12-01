package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/storage"
)

// seedIndexWithSelfEntries builds an index where the volume root holds, in
// order: a visible sibling, the daemon's own data directory with a nested
// descendant, and a file outside the data dir.
//
// liveKeys maps node names to their filesystem keys so the test can assert the
// purge addresses exactly the right nodes.
func seedIndexWithSelfEntries(t *testing.T, dataDir, volRoot string) (selfDirKey, selfFileKey, siblingKey, otherFileKey uint64) {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	const volID uint16 = 1
	rootID, err := b.AppendDense(volID, 1, storage.RootParentIdx, "C:", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatalf("append root: %v", err)
	}
	siblingKey = 100
	if _, err := b.AppendDense(volID, siblingKey, rootID, "xift-notes", storage.FlagDir, 0, 0, 1_700_000_000); err != nil {
		t.Fatalf("append sibling: %v", err)
	}
	selfDirKey = 200
	selfDirID, err := b.AppendDense(volID, selfDirKey, rootID, "xift", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatalf("append self dir: %v", err)
	}
	indexKey := 201
	if _, err := b.AppendDense(volID, uint64(indexKey), selfDirID, "index", storage.FlagDir, 0, 0, 1_700_000_000); err != nil {
		t.Fatalf("append index dir: %v", err)
	}
	selfFileKey = 202
	if _, err := b.AppendDense(volID, selfFileKey, selfDirID, "wal.log", 0, 0, 128, 1_700_000_000); err != nil {
		t.Fatalf("append wal: %v", err)
	}
	otherFileKey = 300
	if _, err := b.AppendDense(volID, otherFileKey, rootID, "readme.md", 0, 0, 64, 1_700_000_000); err != nil {
		t.Fatalf("append readme: %v", err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := store.CommitSegment(meta, &storage.VolumeCursor{VolID: volID, Cursor: 1, RootPath: volRoot}); err != nil {
		t.Fatalf("CommitSegment: %v", err)
	}
	return
}

// countLiveNames returns how many live entries carry each name.
func countLiveNames(store *storage.Engine, names ...string) map[string]int {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	out := make(map[string]int, len(names))
	snap := store.AcquireSnapshot()
	defer snap.Release()
	snap.ForEachLive(func(_ uint32, _ storage.HotNode, name []byte) bool {
		if want[string(name)] {
			out[string(name)]++
		}
		return true
	})
	return out
}

// TestPurgeSelfDataDirEntries checks a pre-existing index that already contains
// the daemon's own data directory is cleaned at startup, and that the purge is
// idempotent and leaves siblings untouched.
func TestPurgeSelfDataDirEntries(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "xift")
	seedVol := t.TempDir()
	seedIndexWithSelfEntries(t, seedVol, root)

	// Open the seeded index and run the purge against the real data dir.
	store, err := storage.Open(seedVol, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("open seeded store: %v", err)
	}

	before := countLiveNames(store, "xift", "index", "wal.log", "xift-notes", "readme.md")
	if before["xift"] != 1 || before["index"] != 1 || before["wal.log"] != 1 {
		t.Fatalf("seed counts = %v, want the self subtree present", before)
	}

	if err := purgeSelfDataDirAtStartup(store, dataDir); err != nil {
		t.Fatalf("purge: %v", err)
	}

	after := countLiveNames(store, "xift", "index", "wal.log", "xift-notes", "readme.md")
	if after["xift"] != 0 || after["index"] != 0 || after["wal.log"] != 0 {
		t.Fatalf("after purge = %v, want self subtree gone", after)
	}
	if after["xift-notes"] != 1 || after["readme.md"] != 1 {
		t.Fatalf("after purge = %v, want siblings kept", after)
	}

	// Second run must write nothing.
	walPath := filepath.Join(seedVol, "index", "wal.log")
	sizeBefore := walFileSize(t, walPath)
	if err := purgeSelfDataDirAtStartup(store, dataDir); err != nil {
		t.Fatalf("second purge: %v", err)
	}
	if got := walFileSize(t, walPath); got != sizeBefore {
		t.Fatalf("second purge grew WAL %d -> %d, want no writes", sizeBefore, got)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func walFileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat wal: %v", err)
	}
	return info.Size()
}

// TestPurgeSelfDataDirSkipsWhenDataDirAbsent confirms an index without the data
// directory is left untouched.
func TestPurgeSelfDataDirSkipsWhenDataDirAbsent(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "nosuch", "xift")
	seedVol := t.TempDir()
	seedIndexWithSelfEntries(t, seedVol, root)

	store, err := storage.Open(seedVol, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	before := countLiveNames(store, "xift", "wal.log")
	walPath := filepath.Join(seedVol, "index", "wal.log")
	sizeBefore := walFileSize(t, walPath)
	if err := purgeSelfDataDirAtStartup(store, dataDir); err != nil {
		t.Fatalf("purge: %v", err)
	}
	after := countLiveNames(store, "xift", "wal.log")
	for name, want := range before {
		if after[name] != want {
			t.Fatalf("count for %q changed without a target: %d -> %d", name, want, after[name])
		}
	}
	if got := walFileSize(t, walPath); got != sizeBefore {
		t.Fatal("purge wrote to the WAL with no target present")
	}
}
