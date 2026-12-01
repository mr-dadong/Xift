package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

// TestDaemonConfigExcludesOwnDataDir verifies the assembled daemon rules carry a
// hard-exclusion prefix for the daemon's own data directory, and that the
// exclusion is derived from the configured --data-dir rather than a fixed name.
func TestDaemonConfigExcludesOwnDataDir(t *testing.T) {
	old := newProvider
	t.Cleanup(func() { newProvider = old })

	volRoot := t.TempDir()
	dataDir := filepath.Join(volRoot, "AppData", "Local", "xift")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return fakeVolProvider{vols: []provider.VolumeInfo{{VolID: 7, RootPath: volRoot}}}, nil
	}

	cfg, err := daemonConfig(context.Background(), dataDir, "endpoint", false, true, false)
	if err != nil {
		t.Fatalf("daemonConfig: %v", err)
	}
	if cfg.Watch == nil || cfg.Watch.Pruner == nil {
		t.Fatalf("watch config = %+v, want a pruner so live events are filtered", cfg.Watch)
	}

	rel := "AppData/Local/xift"
	if got := cfg.Watch.Pruner.Rules().ClassifyDir("xift", rel, 0); got != filter.ActionHardExclude {
		t.Fatalf("ClassifyDir(%q) = %v, want hard_exclude", rel, got)
	}
	if got := cfg.Watch.Pruner.Rules().ClassifyFile("wal.log", rel+"/index/wal.log"); got != filter.ActionHardExclude {
		t.Fatalf("ClassifyFile(wal.log) = %v, want hard_exclude", got)
	}

	// The rule must not be persisted: rules.json is user-owned and must stay absent.
	if _, statErr := os.Stat(filepath.Join(dataDir, "index", "rules.json")); statErr == nil {
		t.Fatal("rules.json must not be written by the self-exclusion")
	}

	// A sibling directory with a similar name stays visible.
	if got := cfg.Watch.Pruner.Rules().ClassifyDir("xift-notes", "AppData/Local/xift-notes", 0); got == filter.ActionHardExclude {
		t.Fatal("xift-notes must not be hard-excluded")
	}
}

// TestDaemonSelfExclusionSurvivesCustomDataDir checks a --data-dir outside the
// conventional AppData location still gets its own rule.
func TestDaemonSelfExclusionSurvivesCustomDataDir(t *testing.T) {
	old := newProvider
	t.Cleanup(func() { newProvider = old })

	volRoot := t.TempDir()
	dataDir := filepath.Join(volRoot, "custom", "place")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return fakeVolProvider{vols: []provider.VolumeInfo{{VolID: 1, RootPath: volRoot}}}, nil
	}

	cfg, err := daemonConfig(context.Background(), dataDir, "endpoint", false, true, false)
	if err != nil {
		t.Fatalf("daemonConfig: %v", err)
	}
	if cfg.Watch.Pruner == nil || cfg.Watch.Pruner.Rules() == nil {
		t.Fatal("watch pruner missing")
	}
	if got := cfg.Watch.Pruner.Rules().ClassifyDir("place", "custom/place", 0); got != filter.ActionHardExclude {
		t.Fatalf("ClassifyDir(custom/place) = %v, want hard_exclude", got)
	}
}
