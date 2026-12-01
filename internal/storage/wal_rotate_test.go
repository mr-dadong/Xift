package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// walFileLength reads wal.log's current size on disk.
func walFileLength(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat wal: %v", err)
	}
	return info.Size()
}

// TestWALRotateOptionsDefaults pins the fallback behavior for the rotation knobs
// so a zero or negative value never disables boot.
func TestWALRotateOptionsDefaults(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{"zero", Options{}},
		{"negative rotate", Options{WALRotateBytes: -1}},
		{"negative idle", Options{IdleWALRotateAfter: -time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, err := Open(t.TempDir(), tc.opts)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer eng.Close()
			if got := eng.walRotateBytes(); got != DefaultWALRotateBytes {
				t.Fatalf("walRotateBytes() = %d, want %d", got, DefaultWALRotateBytes)
			}
			if got := eng.idleRotateAfter(); got != DefaultIdleWALRotateAfter {
				t.Fatalf("idleRotateAfter() = %v, want %v", got, DefaultIdleWALRotateAfter)
			}
		})
	}
}

// TestWALRotateOptionsExplicit verifies an explicit value is kept verbatim.
func TestWALRotateOptionsExplicit(t *testing.T) {
	eng, err := Open(t.TempDir(), Options{WALRotateBytes: 4096, IdleWALRotateAfter: 25 * time.Millisecond})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	if got := eng.walRotateBytes(); got != 4096 {
		t.Fatalf("walRotateBytes() = %d, want 4096", got)
	}
	if got := eng.idleRotateAfter(); got != 25*time.Millisecond {
		t.Fatalf("idleRotateAfter() = %v, want 25ms", got)
	}
}

// TestWALStatsInitial checks the counters exposed for `status --daemon`.
func TestWALStatsInitial(t *testing.T) {
	eng, err := Open(t.TempDir(), Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	if got := eng.WALRotations(); got != 0 {
		t.Fatalf("WALRotations() = %d, want 0", got)
	}
	walPath := filepath.Join(eng.indexDir, "wal.log")
	want := walFileLength(t, walPath)
	if got := eng.WALBytes(); got != want {
		t.Fatalf("WALBytes() = %d, want %d", got, want)
	}

	// One applied batch grows the reported size.
	if err := eng.ApplyBatch([]Mutation{{Op: OpCreate, VolID: 1, NodeKey: 1, ParentKey: 0, Name: "a", Flags: FlagDir}}); err != nil {
		t.Fatalf("ApplyBatch: %v", err)
	}
	if got := eng.WALBytes(); got <= want {
		t.Fatalf("WALBytes() did not grow: %d -> %d", want, got)
	}
	if got := eng.WALBytes(); got != walFileLength(t, walPath) {
		t.Fatalf("WALBytes() = %d, file = %d", got, walFileLength(t, walPath))
	}
}
