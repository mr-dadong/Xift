package filter

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// selfRulePatterns returns the enabled path_prefix patterns produced for dataDir,
// sorted for deterministic assertions.
func selfRulePatterns(rules []UserRule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		if r.Enabled && r.Kind == RuleKindPathPrefix && r.Action == ActionHardExclude {
			out = append(out, r.Pattern)
		}
	}
	sort.Strings(out)
	return out
}

// TestSelfDataDirRulesByVolumeRoot covers the root shapes the daemon meets on
// each platform: a Windows drive root, a POSIX filesystem root, and a nested
// data directory below a mount point.
func TestSelfDataDirRulesByVolumeRoot(t *testing.T) {
	cases := []struct {
		name    string
		dataDir string
		roots   map[uint16]string
		want    []string
	}{
		{
			name:    "windows drive root",
			dataDir: `C:\Users\x\AppData\Local\xift`,
			roots:   map[uint16]string{1: `C:\`},
			want:    []string{"Users/x/AppData/Local/xift"},
		},
		{
			name:    "windows drive root without separator",
			dataDir: `C:\Users\x\AppData\Local\xift`,
			roots:   map[uint16]string{1: `C:`},
			want:    []string{"Users/x/AppData/Local/xift"},
		},
		{
			name:    "posix root",
			dataDir: "/home/x/.cache/xift",
			roots:   map[uint16]string{1: "/"},
			want:    []string{"home/x/.cache/xift"},
		},
		{
			name:    "nested mount point",
			dataDir: "/home/x/data/xift",
			roots:   map[uint16]string{2: "/home/x/data", 1: "/"},
			want:    []string{"xift"},
		},
		{
			name:    "only the owning volume is matched",
			dataDir: `D:\cache\xift`,
			roots:   map[uint16]string{1: `C:\`, 3: `D:\`},
			want:    []string{"cache/xift"},
		},
		{
			name:    "data dir equal to the volume root is skipped",
			dataDir: `C:\`,
			roots:   map[uint16]string{1: `C:\`},
			want:    nil,
		},
		{
			name:    "data dir outside every volume is skipped",
			dataDir: `Z:\elsewhere\xift`,
			roots:   map[uint16]string{1: `C:\`},
			want:    nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := selfRulePatterns(SelfDataDirRules(tc.dataDir, tc.roots))
			if len(got) != len(tc.want) {
				t.Fatalf("patterns = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("patterns = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// TestSelfDataDirRulesAreIdempotentPerVolume pins the rule IDs so repeated daemon
// starts replace rather than accumulate rules.
func TestSelfDataDirRulesAreIdempotentPerVolume(t *testing.T) {
	roots := map[uint16]string{1: `C:\`, 2: `D:\`}
	first := SelfDataDirRules(`C:\Users\x\AppData\Local\xift`, roots)
	second := SelfDataDirRules(`C:\Users\x\AppData\Local\xift`, roots)

	if len(first) != 1 {
		t.Fatalf("rules = %d, want 1", len(first))
	}
	if first[0].ID == "" {
		t.Fatal("rule ID must be stable and non-empty")
	}
	if first[0].ID != second[0].ID {
		t.Fatalf("rule ID not stable: %q vs %q", first[0].ID, second[0].ID)
	}

	eng := NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)})
	for i := 0; i < 3; i++ {
		for _, r := range SelfDataDirRules(`C:\Users\x\AppData\Local\xift`, roots) {
			if err := eng.AddUserRule(r); err != nil {
				t.Fatalf("add rule: %v", err)
			}
		}
	}
	if got := len(eng.UserRules()); got != 1 {
		t.Fatalf("user rules after 3 adds = %d, want 1", got)
	}
}

// TestSelfDataDirRuleMatchesCaseInsensitively verifies the rule behaves like any
// other path_prefix user rule: whole-segment prefix, case-insensitive on Windows.
func TestSelfDataDirRuleMatchesCaseInsensitively(t *testing.T) {
	eng := NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)})
	for _, r := range SelfDataDirRules(`C:\Users\x\AppData\Local\xift`, map[uint16]string{1: `C:\`}) {
		if err := eng.AddUserRule(r); err != nil {
			t.Fatalf("add rule: %v", err)
		}
	}

	hit := []string{
		"Users/x/AppData/Local/xift",
		"Users/X/APPDATA/local/XIFT/index/wal.log",
		"users/x/appdata/local/xift/MANIFEST",
	}
	for _, p := range hit {
		if act := eng.ClassifyFile("wal.log", p); act != ActionHardExclude {
			t.Fatalf("ClassifyFile(%q) = %v, want hard_exclude", p, act)
		}
		if act := eng.ClassifyDir("xift", p, 0); act != ActionHardExclude {
			t.Fatalf("ClassifyDir(%q) = %v, want hard_exclude", p, act)
		}
	}

	miss := []string{
		"Users/x/AppData/Local/xift-notes/readme.md",
		"Users/x/AppData/Local/other/xift/wal.log",
		"Users/x/AppData/Local/xif",
	}
	for _, p := range miss {
		if act := eng.ClassifyFile("x", p); act == ActionHardExclude {
			t.Fatalf("ClassifyFile(%q) = hard_exclude, want keep", p)
		}
	}
}

// TestSelfDataDirRuleDrivesAllPruningStages checks the rule reaches the three
// collection entry points: live interception, top-down scan, and the two-pass
// skeleton evaluator used by the unordered MFT scan.
func TestSelfDataDirRuleDrivesAllPruningStages(t *testing.T) {
	const volID uint16 = 1
	rules := NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)})
	for _, r := range SelfDataDirRules(`C:\Users\x\AppData\Local\xift`, map[uint16]string{volID: `C:\`}) {
		if err := rules.AddUserRule(r); err != nil {
			t.Fatalf("add rule: %v", err)
		}
	}
	pruner := NewPruner(rules, nil)
	stack := NewIgnoreStack(true, false)

	const dataRel = "Users/x/AppData/Local/xift"
	// The sibling lives outside AppData: AppData is folded by default (its whole
	// subtree collapses to one shell), so a sibling *inside* it is never scanned
	// and cannot demonstrate "only the data dir is excluded".
	const notesRel = "Users/x/Pictures/xift-notes"

	// Live interception with RelPath present.
	if dec := pruner.InterceptEvent(EventInput{
		VolID: volID, Op: EventModifyMeta, NodeKey: 900, ParentKey: 800,
		Name: "wal.log", RelPath: dataRel + "/index/wal.log",
	}, stack); dec.Action != DecisionDrop {
		t.Fatalf("InterceptEvent(data dir file) = %+v, want DecisionDrop", dec)
	}
	// Directory create at the data dir itself.
	if dec := pruner.InterceptEvent(EventInput{
		VolID: volID, Op: EventCreate, NodeKey: 901, ParentKey: 800,
		Name: "xift", RelPath: dataRel, IsDir: true,
	}, stack); dec.Action != DecisionDrop {
		t.Fatalf("InterceptEvent(data dir) = %+v, want DecisionDrop", dec)
	}
	// Sibling directory keeps flowing.
	if dec := pruner.InterceptEvent(EventInput{
		VolID: volID, Op: EventCreate, NodeKey: 902, ParentKey: 800,
		Name: "xift-notes", RelPath: notesRel, IsDir: true,
	}, stack); dec.Action != DecisionPass {
		t.Fatalf("InterceptEvent(xift-notes) = %+v, want DecisionPass", dec)
	}

	// Top-down scan path.
	if dec := pruner.EvalTopDownDir(volID, 901, "xift", dataRel, 4, false, stack); dec.Keep {
		t.Fatalf("EvalTopDownDir(data dir) = %+v, want Keep=false", dec)
	}
	if dec := pruner.EvalTopDownFile("wal.log", dataRel+"/index/wal.log", false, stack); dec.Keep {
		t.Fatalf("EvalTopDownFile(data dir file) = %+v, want Keep=false", dec)
	}
	if dec := pruner.EvalTopDownDir(volID, 902, "xift-notes", notesRel, 4, false, stack); !dec.Keep {
		t.Fatalf("EvalTopDownDir(xift-notes) = %+v, want Keep=true", dec)
	}

	// Two-pass skeleton (unordered MFT scan).
	sb := NewSkeletonBuilder(volID, 5, rules)
	sb.AddDir(5, 5, "C:")
	sb.AddDir(700, 5, "Users")
	sb.AddDir(800, 700, "x")
	sb.AddDir(801, 800, "AppData")
	sb.AddDir(802, 801, "Local")
	sb.AddDir(900, 802, "xift")
	sb.AddDir(810, 800, "Pictures")
	sb.AddDir(901, 810, "xift-notes")
	eval := sb.Build()

	if dec := eval.Evaluate(Pass2Record{NodeKey: 900, ParentKey: 802, Name: "xift", IsDir: true, RelPath: dataRel}); dec.Keep {
		t.Fatalf("Pass2 dir(data dir) = %+v, want Keep=false", dec)
	}
	if dec := eval.Evaluate(Pass2Record{NodeKey: 950, ParentKey: 900, Name: "wal.log", IsDir: false, RelPath: dataRel + "/index/wal.log"}); dec.Keep {
		t.Fatalf("Pass2 file(data dir) = %+v, want Keep=false", dec)
	}
	if dec := eval.Evaluate(Pass2Record{NodeKey: 901, ParentKey: 810, Name: "xift-notes", IsDir: true, RelPath: notesRel}); !dec.Keep {
		t.Fatalf("Pass2 dir(xift-notes) = %+v, want Keep=true", dec)
	}
}

// TestSelfDataDirRulesHandleMixedSeparators guards the Windows case where the
// configured data dir mixes separators, and confirms the emitted pattern is
// always slash-normalised.
func TestSelfDataDirRulesHandleMixedSeparators(t *testing.T) {
	got := selfRulePatterns(SelfDataDirRules(`C:/Users/x\AppData/Local\xift`, map[uint16]string{1: `C:\`}))
	if len(got) != 1 {
		t.Fatalf("patterns = %v, want one", got)
	}
	if strings.ContainsAny(got[0], `\`) {
		t.Fatalf("pattern %q must use forward slashes", got[0])
	}
	if got[0] != filepath.ToSlash("Users/x/AppData/Local/xift") {
		t.Fatalf("pattern = %q, want Users/x/AppData/Local/xift", got[0])
	}
}
