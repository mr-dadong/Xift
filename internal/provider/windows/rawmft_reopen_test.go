package windows

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// TestRawMFTBuildSurvivesEngineReopen guards the contract the settings page
// relies on: whatever the privileged scan commits must remain live after the
// next process reopens the index. The elevated rebuild is written by a one-shot
// process and immediately re-read by an unprivileged daemon, so a segment the
// daemon cannot mount is silently discarded and the whole build is wasted.
func TestRawMFTBuildSurvivesEngineReopen(t *testing.T) {
	image, geom := buildScenarioImage(t)
	dir := t.TempDir()

	eng, err := storage.Open(dir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	vol := provider.VolumeInfo{VolID: 1, RootPath: `C:`}
	sw, err := provider.NewStorageSegmentWriter(eng, vol)
	if err != nil {
		t.Fatal(err)
	}
	rd := newMemRecordReader(image, geom)
	if _, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
		VolID:    1,
		RootFRN:  (5 << 48) | 5,
		RootName: "C:",
		Rules:    filter.DefaultRuleEngine(),
		Writer:   sw,
	}); err != nil {
		t.Fatalf("scanRawMFT: %v", err)
	}
	meta, err := sw.Commit(0)
	if err != nil {
		t.Fatal(err)
	}
	built := meta.NodeCount

	// The segment must carry a usable directory table: the daemon rebuilds paths
	// from it, and an empty one makes every node unreachable.
	matches, _ := filepath.Glob(filepath.Join(dir, "index", "segments", "*", "dirs.col"))
	if len(matches) == 0 {
		t.Fatal("build produced no dirs.col")
	}
	for _, m := range matches {
		st, err := os.Stat(m)
		if err != nil {
			t.Fatal(err)
		}
		if st.Size() <= 16 {
			t.Fatalf("dirs.col is empty (%d bytes): directories were written without FlagDir", st.Size())
		}
	}
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := storage.Open(dir, storage.Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	live := reopened.LiveCount()
	if live != uint64(built) {
		t.Fatalf("reopened LiveCount = %d, want %d (the committed build must stay live)", live, built)
	}
}
