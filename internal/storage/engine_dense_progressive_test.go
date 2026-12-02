package storage

import (
	"fmt"
	"testing"
	"time"
)

// buildProgressiveCorpus appends total synthetic files under one root through a
// DenseWriter capped at segMax nodes per segment, and reports whether the first
// appended node was already visible to a fresh snapshot while the build was
// still running.
func buildProgressiveCorpus(t *testing.T, total, segMax int) (segments int, elapsed time.Duration, midWriteVisible bool) {
	t.Helper()
	eng, err := Open(t.TempDir(), Options{
		DisableWALSync:               true,
		DisableBackgroundMaintenance: true,
		LowMemoryMode:                true,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	start := time.Now()
	dw, err := eng.NewDenseWriter(segMax)
	if err != nil {
		t.Fatalf("NewDenseWriter: %v", err)
	}
	if _, err := dw.Append(1, 1, RootParentIdx, "root", FlagDir, 0, 0, 1); err != nil {
		t.Fatalf("append root: %v", err)
	}
	var firstNodeID uint32
	for i := 0; i < total; i++ {
		id, err := dw.Append(1, uint64(i+2), RootParentIdx, fmt.Sprintf("f_%06d.txt", i), 0, 0, int64(i), int64(i))
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		if i == 0 {
			firstNodeID = id
		}
		if !midWriteVisible && len(dw.Segments()) > 0 {
			snap := eng.AcquireSnapshot()
			_, _, ok := snap.LookupNode(firstNodeID)
			snap.Release()
			if ok && eng.LiveCount() > 0 {
				midWriteVisible = true
			}
		}
	}
	if _, err := dw.Commit(nil); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	elapsed = time.Since(start)
	return len(dw.Segments()), elapsed, midWriteVisible
}

// TestDenseWriterRollingCommitVisible verifies a 1.13M-node build with a 200k
// cap rolls into six segments and that committed segments are queryable while
// later segments are still being built.
func TestDenseWriterRollingCommitVisible(t *testing.T) {
	const total = 1_130_000
	const segMax = 200_000

	segments, elapsed, midWriteVisible := buildProgressiveCorpus(t, total, segMax)
	if !midWriteVisible {
		t.Fatal("the first committed segment was not visible to a snapshot during the build")
	}
	if want := (total + 1 + segMax - 1) / segMax; segments != want {
		t.Fatalf("segments = %d, want %d for %d nodes at a %d cap", segments, want, total+1, segMax)
	}
	t.Logf("progressive build: %d nodes, %d segments, %v", total+1, segments, elapsed)

	singleSegments, singleElapsed, _ := buildProgressiveCorpus(t, total, total+1)
	if singleSegments != 1 {
		t.Fatalf("single-segment build produced %d segments", singleSegments)
	}
	t.Logf("single-segment build: %d nodes, %d segments, %v (extra overhead of progressive: %v)",
		total+1, singleSegments, singleElapsed, elapsed-singleElapsed)
}
