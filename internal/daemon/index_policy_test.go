package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// TestScanWorkersFollowsBackgroundPolicy pins the concurrency the daemon uses
// for its own scans: half the cores, clamped to [4,8]. Asking for every core
// (16 on a 16-thread box) measurably doubles process CPU with no wall-time win,
// so it only steals from the foreground UI.
func TestScanWorkersFollowsBackgroundPolicy(t *testing.T) {
	cases := []struct {
		cores int
		want  int
	}{
		{cores: 1, want: 1},
		{cores: 2, want: 2},
		{cores: 4, want: 4},
		{cores: 8, want: 4},
		{cores: 12, want: 6},
		{cores: 16, want: 8},
		{cores: 32, want: 8},
		{cores: 0, want: 1},
	}
	for _, tc := range cases {
		if got := scanWorkersFor(tc.cores); got != tc.want {
			t.Errorf("scanWorkersFor(%d) = %d, want %d", tc.cores, got, tc.want)
		}
	}
}

// TestPurgeLocalIndexRemovesOnlyBookkeeping verifies the delete-index action
// drops the index tree and its markers while leaving every other file in the
// data directory (settings, user rules) untouched.
func TestPurgeLocalIndexRemovesOnlyBookkeeping(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, body string) {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	mustWrite(filepath.Join("index", "MANIFEST"), "XIFTMNF1")
	mustWrite(filepath.Join("index", "segments", "seg_000001", "data.bin"), "seg")
	mustWrite(firstScanMarkerName, "2026-12-02T14:23:33Z\n")
	mustWrite("index-build.json", `{"duration_ms":1}`)
	mustWrite("fast-progress.json", `{"phase":"done"}`)
	mustWrite("settings.json", `{"hotkey":"Alt+/"}`)
	mustWrite("rules.json", `{}`)

	if !HasLocalIndex(dir) {
		t.Fatal("HasLocalIndex = false for a directory holding a MANIFEST")
	}
	if err := PurgeLocalIndex(dir); err != nil {
		t.Fatalf("PurgeLocalIndex: %v", err)
	}
	if HasLocalIndex(dir) {
		t.Fatal("index survived the purge")
	}
	for _, gone := range []string{"index", firstScanMarkerName, "index-build.json", "fast-progress.json"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still present after purge: %v", gone, err)
		}
	}
	for _, kept := range []string{"settings.json", "rules.json"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("%s was removed by the purge: %v", kept, err)
		}
	}
}

// TestPurgeLocalIndexEmptyDataDir verifies the purge is a no-op without a path.
func TestPurgeLocalIndexEmptyDataDir(t *testing.T) {
	if err := PurgeLocalIndex(""); err != nil {
		t.Fatalf("PurgeLocalIndex(\"\") = %v, want nil", err)
	}
	if HasLocalIndex("") {
		t.Fatal("HasLocalIndex(\"\") = true")
	}
}
