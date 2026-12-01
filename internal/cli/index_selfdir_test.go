package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/storage"
)

// countLiveByName returns how many live index entries carry each of names.
func countLiveByName(store *storage.Engine, names ...string) map[string]int {
	want := make(map[string]string, len(names))
	for _, n := range names {
		want[n] = n
	}
	out := make(map[string]int, len(names))
	snap := store.AcquireSnapshot()
	defer snap.Release()
	snap.ForEachLive(func(_ uint32, node storage.HotNode, name []byte) bool {
		s := string(name)
		if _, ok := want[s]; ok {
			out[s]++
		}
		return true
	})
	return out
}

// TestIndexCommandExcludesOwnDataDir verifies `xift index` scanning a directory
// tree never records the index's own data directory, which lives inside the
// scanned tree in the explicit-target case.
func TestIndexCommandExcludesOwnDataDir(t *testing.T) {
	for _, targetMode := range []string{"explicit", "on-build"} {
		t.Run(targetMode, func(t *testing.T) {
			root := t.TempDir()
			dataDir := filepath.Join(root, "indexdata")
			if targetMode == "on-build" {
				// The data dir does not exist before the command starts; the command
				// creates it when it opens the store, so the exclusion must be
				// installed before the scan opens any directory.
				dataDir = filepath.Join(root, "newindex")
			}
			if err := os.MkdirAll(filepath.Join(dataDir, "index"), 0o755); err != nil {
				t.Fatalf("mkdir data dir: %v", err)
			}
			if err := os.WriteFile(filepath.Join(root, "keep.md"), []byte("hello"), 0o644); err != nil {
				t.Fatalf("write keep.md: %v", err)
			}

			var stdout, stderr bytes.Buffer
			code := runIndex(context.Background(), []string{
				"--data-dir", dataDir, "--json", root,
			}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("runIndex exit = %d, stderr %q", code, stderr.String())
			}

			store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer store.Close()

			counts := countLiveByName(store, "wal.log", "keep.md", "index")
			if counts["wal.log"] != 0 {
				t.Fatalf("wal.log indexed %d time(s), want 0 (own data dir must be excluded)", counts["wal.log"])
			}
			if counts["index"] != 0 {
				t.Fatalf("index/ dir indexed %d time(s), want 0", counts["index"])
			}
			if counts["keep.md"] != 1 {
				t.Fatalf("keep.md indexed %d time(s), want 1", counts["keep.md"])
			}
		})
	}
}

// TestIndexSelfExclusionRuleApplied pins that the rule the index command installs
// covers the data dir under the scanned root, without persisting rules.json.
func TestIndexSelfExclusionRuleApplied(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "cache", "xift")
	rules := filter.DefaultRuleEngine()
	roots := map[uint16]string{1: root}
	if err := installSelfDataDirRulesForCLI(rules, dataDir, roots); err != nil {
		t.Fatalf("install: %v", err)
	}
	if got := rules.ClassifyDir("xift", "cache/xift", 0); got != filter.ActionHardExclude {
		t.Fatalf("ClassifyDir(cache/xift) = %v, want hard_exclude", got)
	}
	if got := rules.ClassifyFile("wal.log", "cache/xift/index/wal.log"); got != filter.ActionHardExclude {
		t.Fatalf("ClassifyFile(wal.log) = %v, want hard_exclude", got)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "index", "rules.json")); err == nil {
		t.Fatal("rules.json must not be written")
	}
	patterns := make([]string, 0, 1)
	for _, r := range rules.UserRules() {
		patterns = append(patterns, r.Pattern)
	}
	if !strings.Contains(strings.Join(patterns, ","), "cache/xift") {
		t.Fatalf("self-exclusion rule pattern missing: %v", patterns)
	}
}
