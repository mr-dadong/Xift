package storage

import "testing"

// TestApplyBatchDropsUnplaceableCreateWithoutPoisoningWAL verifies a create
// whose parent directory is not indexed is skipped instead of being written to
// the WAL, so a later Open still succeeds.
func TestApplyBatchDropsUnplaceableCreateWithoutPoisoningWAL(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	err = eng.ApplyBatch([]Mutation{{
		Op:        OpCreate,
		VolID:     1,
		NodeKey:   100,
		ParentKey: 999,
		Name:      "orphan.txt",
		Size:      7,
	}})
	if err != nil {
		t.Fatalf("ApplyBatch with an unknown parent: %v, want the mutation to be skipped", err)
	}
	if got := eng.LiveCount(); got != 0 {
		t.Fatalf("live count = %d, want 0 (unplaceable node dropped)", got)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("reopen after an unplaceable create: %v", err)
	}
	defer reopened.Close()
	if got := reopened.LiveCount(); got != 0 {
		t.Fatalf("reopened live count = %d, want 0", got)
	}
}

// TestApplyBatchDropsUnplaceableRenameAndMoveDirWithoutPoisoningWAL verifies
// rename and directory-move mutations whose new parent is not indexed are
// skipped before reaching the WAL.
func TestApplyBatchDropsUnplaceableRenameAndMoveDirWithoutPoisoningWAL(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := eng.ApplyBatch([]Mutation{
		{Op: OpCreate, VolID: 1, NodeKey: 10, ParentKey: 10, Name: "root", Flags: FlagDir},
		{Op: OpCreate, VolID: 1, NodeKey: 11, ParentKey: 10, Name: "sub", Flags: FlagDir},
		{Op: OpCreate, VolID: 1, NodeKey: 12, ParentKey: 11, Name: "file.txt", Size: 5},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	err = eng.ApplyBatch([]Mutation{
		{Op: OpRename, VolID: 1, NodeKey: 12, NewParentKey: 999, Name: "moved.txt"},
		{Op: OpMoveDir, VolID: 1, NodeKey: 11, NewParentKey: 999},
	})
	if err != nil {
		t.Fatalf("rename/move with an unknown parent: %v, want the mutations to be skipped", err)
	}
	if got := eng.LiveCount(); got != 3 {
		t.Fatalf("live count = %d, want the three seeded nodes", got)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("reopen after unplaceable rename/move: %v", err)
	}
	defer reopened.Close()
	if got := reopened.LiveCount(); got != 3 {
		t.Fatalf("reopened live count = %d, want 3", got)
	}
}

// TestOpenSkipsUnplaceableWALRecords verifies a WAL written by an older build
// (which logged an unplaceable create before apply failed) still opens, with
// the bad record skipped and counted.
func TestOpenSkipsUnplaceableWALRecords(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	eng.mu.Lock()
	err = eng.wal.AppendBatch([]Mutation{{
		Op:        OpCreate,
		VolID:     1,
		NodeKey:   100,
		ParentKey: 999,
		Name:      "poisoned.txt",
	}})
	eng.mu.Unlock()
	if err != nil {
		t.Fatalf("append poisoned WAL: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open after a poisoned WAL: %v", err)
	}
	defer reopened.Close()
	if got := reopened.LiveCount(); got != 0 {
		t.Fatalf("live count = %d, want 0", got)
	}
	if got := reopened.OpenStats().SkippedWALReplay; got != 1 {
		t.Fatalf("skipped WAL records = %d, want 1", got)
	}
}

// TestApplyBatchSkipsOneBadCreateButKeepsTheRest verifies the batch still
// applies placeable creates, later creates under them, and the cursor update,
// and that the accepted mutations survive a reopen.
func TestApplyBatchSkipsOneBadCreateButKeepsTheRest(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	muts := []Mutation{
		{Op: OpCreate, VolID: 1, NodeKey: 1, ParentKey: 1, Name: "root", Flags: FlagDir},
		{Op: OpCreate, VolID: 1, NodeKey: 2, ParentKey: 1, Name: "a.txt", Size: 10},
		{Op: OpCreate, VolID: 1, NodeKey: 3, ParentKey: 777, Name: "lonely.txt", Size: 20},
		{Op: OpCreate, VolID: 1, NodeKey: 4, ParentKey: 2, Name: "child.txt", Size: 30},
		{Op: OpCursorUpdate, VolID: 1, Cursor: 42, RootPath: `C:\`},
	}
	if err := eng.ApplyBatch(muts); err != nil {
		t.Fatalf("ApplyBatch: %v", err)
	}
	if got := eng.LiveCount(); got != 2 {
		t.Fatalf("live count = %d, want 2 (root + a.txt)", got)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if got := reopened.LiveCount(); got != 2 {
		t.Fatalf("reopened live count = %d, want 2", got)
	}
	if vc, ok := reopened.VolumeCursor(1); !ok || vc.Cursor != 42 {
		t.Fatalf("cursor = %+v ok=%v, want 42", vc, ok)
	}
}
