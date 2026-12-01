package filter

import (
	"testing"
)

// TestUserRuleOverridesAppDataFold proves a user whitelist beats the built-in
// AppData fold: the requested subtree is kept, and AppData itself stops being a
// folded shell so the whitelist can be reached. This is the recovery path users
// rely on after AppData is no longer indexed by default.
func TestUserRuleOverridesAppDataFold(t *testing.T) {
	eng := NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)})

	// Baseline: AppData folds.
	if got := eng.ClassifyDir("AppData", "Users/dev/AppData", 3); got != ActionFold {
		t.Fatalf("baseline ClassifyDir(AppData) = %v, want ActionFold", got)
	}

	// Keep a specific subtree inside AppData.
	if err := eng.AddUserRule(UserRule{
		ID:      "keep-mytool",
		Kind:    RuleKindPathPrefix,
		Pattern: "Users/dev/AppData/Local/MyTool",
		Action:  ActionKeep,
		Enabled: true,
	}); err != nil {
		t.Fatalf("AddUserRule: %v", err)
	}

	pruner := NewPruner(eng, nil)

	tool := pruner.EvalTopDownDir(1, 900, "MyTool", "Users/dev/AppData/Local/MyTool", 5, false, nil)
	if !tool.Keep || !tool.Descend {
		t.Fatalf("whitelisted MyTool = %+v, want Keep && Descend", tool)
	}
	if tool.Flags&FlagFolded != 0 {
		t.Fatalf("whitelisted MyTool flags = %#x, must not be folded", tool.Flags)
	}

	// The parent chain must be descended so the whitelist is reachable. AppData
	// is no longer a dead-end shell.
	appdata := pruner.EvalTopDownDir(1, 901, "AppData", "Users/dev/AppData", 3, false, nil)
	if !appdata.Keep || !appdata.Descend {
		t.Fatalf("AppData with whitelisted descendant = %+v, want Keep && Descend", appdata)
	}
}
