package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestWALRotationFailureDoesNotBlockWrites proves a rotation that cannot proceed
// (the next segment path is occupied by a regular file) leaves the engine
// writable, surfaces the failure for status, and recovers once the obstruction
// is gone.
func TestWALRotationFailureDoesNotBlockWrites(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{
		DisableWALSync:     true,
		WALRotateBytes:     2048,
		IdleWALRotateAfter: 1e9 * 1e6,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	seedBaseSegment(t, eng, 5)

	// Occupy the next segment directory with a regular file so MkdirAll fails.
	next := eng.manifest.NextSegmentID
	blocker := filepath.Join(eng.segDir, SegmentDirName(next))
	if err := os.WriteFile(blocker, []byte("occupied"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	liveBefore := eng.LiveCount()
	rotBefore := eng.WALRotations()

	// Push past the watermark. The write itself must succeed.
	for round := 0; round < 5; round++ {
		muts := make([]Mutation, 0, 16)
		for i := 0; i < 16; i++ {
			key := uint64(2000 + round*16 + i)
			muts = append(muts, Mutation{
				Op: OpCreate, VolID: 1, NodeKey: key, ParentKey: 1,
				Name: fmt.Sprintf("fail_%05d.txt", key),
			})
		}
		if err := eng.ApplyBatch(muts); err != nil {
			t.Fatalf("round %d ApplyBatch returned %v, want nil (rotation failures must not fail writes)", round, err)
		}
	}
	if got := eng.WALRotations(); got != rotBefore {
		t.Fatalf("rotations = %d, want unchanged %d while blocked", got, rotBefore)
	}
	if eng.WALRotateError() == nil {
		t.Fatal("expected a recorded rotation error while the segment path is blocked")
	}
	if got := eng.LiveCount(); got != liveBefore+80 {
		t.Fatalf("live count = %d, want %d: writes must keep applying", got, liveBefore+80)
	}

	// Clear the obstruction; the next write past the watermark rotates.
	if err := os.Remove(blocker); err != nil {
		t.Fatalf("remove blocker: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(eng.segDir, "warm"), 0o755); err != nil {
		t.Fatalf("warm dir: %v", err)
	}
	// Force another batch large enough to cross the watermark again.
	for round := 0; round < 5; round++ {
		muts := make([]Mutation, 0, 16)
		for i := 0; i < 16; i++ {
			key := uint64(4000 + round*16 + i)
			muts = append(muts, Mutation{
				Op: OpCreate, VolID: 1, NodeKey: key, ParentKey: 1,
				Name: fmt.Sprintf("ok_%05d.txt", key),
			})
		}
		if err := eng.ApplyBatch(muts); err != nil {
			t.Fatalf("recovery ApplyBatch: %v", err)
		}
	}
	if eng.WALRotations() == rotBefore {
		t.Fatal("rotation did not resume after the obstruction was removed")
	}
	if err := eng.WALRotateError(); err != nil {
		t.Fatalf("recorded rotation error not cleared: %v", err)
	}

	// Reopen replays every mutation written while rotation was blocked.
	liveNow := eng.LiveCount()
	if err := eng.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	re, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer re.Close()
	if got := re.LiveCount(); got != liveNow {
		t.Fatalf("live count after reopen = %d, want %d", got, liveNow)
	}
}
