package filter

import (
	"testing"
)

// TestWhitelistUnderFoldExpandsOnlyTheChain is the contract the observation run
// turned up: a whitelist entry beneath a folded directory must not un-fold the
// whole tree. Only the ancestor chain to the target and the target's own
// subtree are indexed; every sibling stays a folded shell.
func TestWhitelistUnderFoldExpandsOnlyTheChain(t *testing.T) {
	eng := NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)})
	if err := eng.AddUserRule(UserRule{
		ID:      "keep-tool",
		Kind:    RuleKindPathPrefix,
		Pattern: "Users/dev/AppData/Local/MyTool",
		Action:  ActionKeep,
		Enabled: true,
	}); err != nil {
		t.Fatalf("AddUserRule: %v", err)
	}

	// The fold stays in force on AppData itself.
	if got := eng.ClassifyDir("AppData", "Users/dev/AppData", 3); got != ActionFold {
		t.Fatalf("ClassifyDir(AppData) = %v, want ActionFold even with a whitelist below", got)
	}

	// IsKeepTarget must cover the whole chain: target, ancestors, descendants.
	for _, p := range []string{
		"Users/dev/AppData",
		"Users/dev/AppData/Local",
		"Users/dev/AppData/Local/MyTool",
		"Users/dev/AppData/Local/MyTool/cache",
	} {
		if !eng.IsKeepTarget(p) {
			t.Errorf("IsKeepTarget(%q) = false, want true", p)
		}
	}
	for _, p := range []string{
		"Users/dev/AppData/Roaming",
		"Users/dev/AppData/Local/OtherApp",
	} {
		if eng.IsKeepTarget(p) {
			t.Errorf("IsKeepTarget(%q) = true, want false (sibling must stay folded)", p)
		}
	}
}
