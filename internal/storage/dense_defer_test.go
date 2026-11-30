package storage

import "testing"

// TestApplyBatchDefersDuringDenseBuildAndFlushesOnCommit verifies mutations
// applied while a dense segment is being built are queued, then applied after
// the segment commits, avoiding both a missing-parent error and NodeID overlap.
func TestApplyBatchDefersDuringDenseBuildAndFlushesOnCommit(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	b, err := eng.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	if _, err := b.AppendDense(1, 10, RootParentIdx, "root", FlagDir, 0, 0, 1_700_000_000); err != nil {
		t.Fatalf("AppendDense: %v", err)
	}

	err = eng.ApplyBatch([]Mutation{
		{Op: OpCreate, VolID: 1, NodeKey: 11, ParentKey: 10, Name: "child.txt", Size: 3},
		{Op: OpCursorUpdate, VolID: 1, Cursor: 5, RootPath: `C:\`},
	})
	if err != nil {
		t.Fatalf("ApplyBatch during dense build: %v", err)
	}
	if got := eng.LiveCount(); got != 0 {
		t.Fatalf("live count during build = %d, want 0 (mutations deferred)", got)
	}

	meta, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := eng.CommitSegment(meta, nil); err != nil {
		t.Fatalf("CommitSegment: %v", err)
	}
	if got := eng.LiveCount(); got != 2 {
		t.Fatalf("live count after commit = %d, want root + deferred child", got)
	}
	if vc, ok := eng.VolumeCursor(1); !ok || vc.Cursor != 5 {
		t.Fatalf("cursor after commit = %+v ok=%v, want 5", vc, ok)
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
	if vc, ok := reopened.VolumeCursor(1); !ok || vc.Cursor != 5 {
		t.Fatalf("reopened cursor = %+v ok=%v, want 5", vc, ok)
	}
}

// TestApplyBatchFlushesDeferredMutationsOnAbort verifies mutations queued
// during an aborted build are applied instead of being lost.
func TestApplyBatchFlushesDeferredMutationsOnAbort(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	if err := eng.ApplyBatch([]Mutation{
		{Op: OpCreate, VolID: 1, NodeKey: 10, ParentKey: 10, Name: "root", Flags: FlagDir},
	}); err != nil {
		t.Fatalf("seed root: %v", err)
	}

	b, err := eng.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	if err := eng.ApplyBatch([]Mutation{
		{Op: OpCreate, VolID: 1, NodeKey: 11, ParentKey: 10, Name: "child.txt", Size: 3},
	}); err != nil {
		t.Fatalf("ApplyBatch during build: %v", err)
	}
	if got := eng.LiveCount(); got != 1 {
		t.Fatalf("live count during build = %d, want only the seeded root", got)
	}

	b.Abort()
	if got := eng.LiveCount(); got != 2 {
		t.Fatalf("live count after abort = %d, want the deferred child applied", got)
	}
}
