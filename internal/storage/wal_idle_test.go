package storage

import (
	"fmt"
	"testing"
	"time"
)

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

// TestIdleRotationFlushesQuietEngine proves an engine left alone with pending
// mutations flushes and resets the log after the idle threshold.
func TestIdleRotationFlushesQuietEngine(t *testing.T) {
	dataDir := t.TempDir()
	eng, err := Open(dataDir, Options{
		DisableWALSync: true,
		// A high byte watermark keeps the write path from rotating; only the
		// idle worker may fire.
		WALRotateBytes:     DefaultWALRotateBytes,
		IdleWALRotateAfter: 30 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	seedBaseSegment(t, eng, 5)

	if err := eng.ApplyBatch([]Mutation{
		{Op: OpCreate, VolID: 1, NodeKey: 2, ParentKey: 1, Name: "a.md"},
		{Op: OpCreate, VolID: 1, NodeKey: 3, ParentKey: 1, Name: "b.md"},
	}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := eng.MemTableEntryCount(); got == 0 {
		t.Fatal("expected pending MemTable entries before the idle flush")
	}
	baseline := eng.WALRotations()

	if !waitFor(t, 5*time.Second, func() bool { return eng.WALRotations() > baseline }) {
		t.Fatalf("idle rotation never fired (rotations %d)", eng.WALRotations())
	}
	if got := eng.WALBytes(); got != walFileHdrSize {
		t.Fatalf("WALBytes() = %d after idle rotation, want header only", got)
	}
	if got := eng.MemTableEntryCount(); got != 0 {
		t.Fatalf("MemTable entries = %d after idle flush, want 0", got)
	}

	// A second idle window must not flush again: nothing is pending.
	stalled := eng.WALRotations()
	time.Sleep(150 * time.Millisecond)
	if got := eng.WALRotations(); got != stalled {
		t.Fatalf("idle rotation repeated with nothing pending: %d -> %d", stalled, got)
	}
}

// TestIdleRotationLeavesActiveWritesAlone proves continuous writes below the
// watermark never trigger the idle flush.
func TestIdleRotationLeavesActiveWritesAlone(t *testing.T) {
	eng, err := Open(t.TempDir(), Options{
		DisableWALSync:     true,
		WALRotateBytes:     DefaultWALRotateBytes,
		IdleWALRotateAfter: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	seedBaseSegment(t, eng, 5)
	baseline := eng.WALRotations()

	stop := time.Now().Add(400 * time.Millisecond)
	key := uint64(100)
	for time.Now().Before(stop) {
		if err := eng.ApplyBatch([]Mutation{{Op: OpCreate, VolID: 1, NodeKey: key, ParentKey: 1, Name: fmt.Sprintf("k%d", key)}}); err != nil {
			t.Fatalf("apply: %v", err)
		}
		key++
	}
	if got := eng.WALRotations(); got != baseline {
		t.Fatalf("rotations rose to %d during continuous writes below the watermark", got)
	}
}

// TestCloseStopsIdleWorker confirms Close returns promptly and leaves nothing
// running behind it.
func TestCloseStopsIdleWorker(t *testing.T) {
	eng, err := Open(t.TempDir(), Options{
		DisableWALSync:     true,
		IdleWALRotateAfter: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- eng.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return; idle worker likely blocked")
	}

	// A second Close is a no-op, as before.
	if err := eng.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
