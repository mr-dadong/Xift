package filter

import (
	"testing"
)

// TestAppDataFoldAndInterceptAgree proves the scan-time and live-event paths
// make the same decision for AppData: scanning folds the shell and does not
// descend, and live events inside it are dropped at the source. A divergence
// here would let AppData children leak back into the index one event at a time.
func TestAppDataFoldAndInterceptAgree(t *testing.T) {
	pruner := NewPruner(NewRuleEngine(RuleEngineConfig{CaseInsensitive: boolPtr(true)}), nil)
	const volID = 1
	const appDataKey = uint64(5000)

	// Scan-time: fold the shell, do not descend, record it as pruned.
	dec := pruner.EvalTopDownDir(volID, appDataKey, "AppData", "Users/dev/AppData", 3, false, nil)
	if dec.Descend {
		t.Fatal("scan-time AppData must not descend")
	}
	if !pruner.PrunedDirSet().IsPruned(volID, appDataKey) {
		t.Fatal("AppData must be recorded as a folded shell so events are intercepted")
	}

	// Live events: a create/modify/delete under AppData must all be dropped.
	for _, op := range []EventOp{EventCreate, EventModifyMeta, EventDelete} {
		got := pruner.InterceptEvent(EventInput{
			VolID:     volID,
			Op:        op,
			NodeKey:   appDataKey + 1,
			ParentKey: appDataKey,
			IsDir:     false,
			RelPath:   "Users/dev/AppData/Local/Temp/x.tmp",
		}, nil)
		if got.Action != DecisionDrop {
			t.Fatalf("event %v under folded AppData = %v, want DecisionDrop", op, got.Action)
		}
	}

	// A directory created directly under AppData is also dropped.
	dirEv := pruner.InterceptEvent(EventInput{
		VolID:     volID,
		Op:        EventCreate,
		NodeKey:   appDataKey + 2,
		ParentKey: appDataKey,
		IsDir:     true,
		RelPath:   "Users/dev/AppData/NewThing",
	}, nil)
	if dirEv.Action != DecisionDrop {
		t.Fatalf("dir create under folded AppData = %v, want DecisionDrop", dirEv.Action)
	}
}
