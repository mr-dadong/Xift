package filter

import (
	"testing"
)

// TestAppDataFoldsByDefault pins the governance change: the user-level
// application data root is folded, so a scan keeps a single shell node and does
// not descend into the hundreds of thousands of cache entries underneath it.
// Root-level OS directories stay soft-demoted (kept and descended) because they
// are not caches.
func TestAppDataFoldsByDefault(t *testing.T) {
	eng := NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)})

	for _, tc := range []struct {
		path  string
		depth int
	}{
		{"Users/dev/AppData", 3},
		{"Users/dev/AppData/Local/Temp", 5},
		{"AppData", 1},
	} {
		if got := eng.ClassifyDir("AppData", tc.path, tc.depth); got != ActionFold {
			t.Errorf("ClassifyDir(AppData, %q, depth=%d) = %v, want ActionFold", tc.path, tc.depth, got)
		}
	}

	// Root OS directories must stay soft-demoted, not folded.
	for _, name := range []string{"Windows", "Program Files", "ProgramData"} {
		if got := eng.ClassifyDir(name, name, 1); got != ActionSoftDemote {
			t.Errorf("root ClassifyDir(%q) = %v, want ActionSoftDemote", name, got)
		}
	}

	// A user project directory that merely contains "AppData" in its path must
	// not be folded; only the exact directory name matches.
	if got := eng.ClassifyDir("lib", "projects/myapp/lib", 3); got != ActionKeep {
		t.Errorf("ClassifyDir(projects/myapp/lib) = %v, want ActionKeep", got)
	}
}

// TestAppDataFoldStopsDescent verifies the top-down decision tells the scanner
// not to descend, and reports the folded flag, for an AppData directory.
func TestAppDataFoldStopsDescent(t *testing.T) {
	pruner := NewPruner(NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)}), nil)
	dec := pruner.EvalTopDownDir(1, 42, "AppData", "Users/dev/AppData", 3, false, nil)
	if !dec.Keep {
		t.Fatal("AppData MUST be kept as a folded shell")
	}
	if dec.Descend {
		t.Fatal("AppData MUST NOT be descended into")
	}
	if dec.Flags&FlagFolded == 0 {
		t.Fatalf("AppData folded decision flags = %#x, missing FlagFolded", dec.Flags)
	}

	// Windows is still descended.
	win := pruner.EvalTopDownDir(1, 7, "Windows", "Windows", 1, false, nil)
	if !win.Keep || !win.Descend {
		t.Fatalf("Windows decision = %+v, want Keep && Descend", win)
	}
	if win.Flags&FlagSystem == 0 {
		t.Fatalf("Windows flags = %#x, want FlagSystem", win.Flags)
	}
}
