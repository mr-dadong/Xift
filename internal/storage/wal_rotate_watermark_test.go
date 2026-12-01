package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// seedBaseSegment writes one dense segment with a root and n children so later
// batches have a parent to attach to.
func seedBaseSegment(t *testing.T, eng *Engine, n int) {
	t.Helper()
	b, err := eng.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	rootID, err := b.AppendDense(1, 1, RootParentIdx, "C:", FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatalf("append root: %v", err)
	}
	for i := 0; i < n; i++ {
		if _, err := b.AppendDense(1, uint64(i+2), rootID, fmt.Sprintf("f%03d", i), 0, 0, int64(i), 1_700_000_000); err != nil {
			t.Fatalf("append child: %v", err)
		}
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := eng.CommitSegment(meta, nil); err != nil {
		t.Fatalf("CommitSegment: %v", err)
	}
}

// TestWALByteWatermarkRotates proves a small watermark forces the log to be
// flushed and reset while the engine keeps serving, and that nothing reappears
// after a reopen.
func TestWALByteWatermarkRotates(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{
		DisableWALSync: true,
		WALRotateBytes: 4096,
		// Keep the idle worker out of the way; this test drives writes.
		IdleWALRotateAfter: 1e9 * 1e6,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	seedBaseSegment(t, eng, 10)

	maxSeen := int64(0)
	rotations := uint64(0)
	for round := 0; round < 40; round++ {
		muts := make([]Mutation, 0, 32)
		for i := 0; i < 32; i++ {
			key := uint64(1000 + round*32 + i)
			muts = append(muts, Mutation{
				Op: OpCreate, VolID: 1, NodeKey: key, ParentKey: 1,
				Name: fmt.Sprintf("file_%05d.txt", key), Size: int64(key), ModTime: 1_700_000_000,
			})
		}
		if err := eng.ApplyBatch(muts); err != nil {
			t.Fatalf("round %d ApplyBatch: %v", round, err)
		}
		if got := eng.WALBytes(); got > maxSeen {
			maxSeen = got
		}
		rotations = eng.WALRotations()
	}

	if rotations == 0 {
		t.Fatalf("WALRotations() = 0 after %d bytes of writes, want at least one rotation", maxSeen)
	}
	if eng.WALBytes() >= eng.walRotateBytes() {
		t.Fatalf("WALBytes() = %d still at or past the watermark %d", eng.WALBytes(), eng.walRotateBytes())
	}

	live := eng.LiveCount()
	if live != uint64(11+40*32) {
		t.Fatalf("live count = %d, want %d", live, 11+40*32)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Reopen: every mutation must still be there and the log must stay small.
	re, err := Open(dataDir, Options{DisableWALSync: true, WALRotateBytes: 4096})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer re.Close()
	if got := re.LiveCount(); got != uint64(11+40*32) {
		t.Fatalf("live count after reopen = %d, want %d", got, 11+40*32)
	}
	if got := re.OpenStats().ReplayedWALCount; got > 40*32 {
		t.Fatalf("replayed %d records after rotation, want the flushed history not to be replayed", got)
	}
	info, err := os.Stat(filepath.Join(re.indexDir, "wal.log"))
	if err != nil {
		t.Fatalf("stat wal: %v", err)
	}
	if info.Size() >= 4096 {
		t.Fatalf("reopened wal.log is %d bytes, want below the watermark", info.Size())
	}
}

// TestWALBelowWatermarkDoesNotRotate pins that ordinary traffic under the
// watermark leaves the log alone.
func TestWALBelowWatermarkDoesNotRotate(t *testing.T) {
	eng, err := Open(t.TempDir(), Options{
		DisableWALSync:     true,
		WALRotateBytes:     DefaultWALRotateBytes,
		IdleWALRotateAfter: 1e9 * 1e6,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	seedBaseSegment(t, eng, 5)

	// Committing the base segment rotates the log itself; measure only the
	// rotations the writes below the watermark cause.
	baseline := eng.WALRotations()

	for i := 0; i < 20; i++ {
		if err := eng.ApplyBatch([]Mutation{{
			Op: OpCreate, VolID: 1, NodeKey: uint64(100 + i), ParentKey: 1, Name: fmt.Sprintf("x%d", i),
		}}); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}
	if got := eng.WALRotations(); got != baseline {
		t.Fatalf("WALRotations() = %d below the watermark, want unchanged %d", got, baseline)
	}
}
