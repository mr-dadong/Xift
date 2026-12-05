package storage

import "testing"

// TestAuditKeysCountsDuplicateRows verifies the post-build audit reports the rows
// a scanner wrote twice for one filesystem key. Duplicates are invisible in
// LiveCount (every row counts), so this is the only signal that a build indexed
// the same object more than once.
func TestAuditKeysCountsDuplicateRows(t *testing.T) {
	e, err := Open(t.TempDir(), Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer e.Close()

	dw, err := e.NewDenseWriter(0)
	if err != nil {
		t.Fatalf("NewDenseWriter: %v", err)
	}
	recs := []struct {
		vol uint16
		key uint64
		nm  string
	}{
		{1, 5, "C:"},
		{1, 100, "dup.txt"}, // written twice: the duplicate case
		{1, 101, "unique.txt"},
	}
	for _, r := range append(recs, recs[1]) {
		flags := uint16(0)
		if r.key == 5 {
			flags = FlagDir
		}
		if _, err := dw.Append(r.vol, r.key, RootParentIdx, r.nm, flags, 0, 0, 0); err != nil {
			t.Fatalf("Append(%d): %v", r.key, err)
		}
	}
	if _, err := dw.Commit(nil); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	audit := e.AuditKeys(4)
	if audit.Total != 4 {
		t.Fatalf("Total = %d, want 4", audit.Total)
	}
	if audit.UniqueKeys != 3 {
		t.Fatalf("Unique = %d, want 3", audit.UniqueKeys)
	}
	if audit.SharedKeyRows != 1 {
		t.Fatalf("Duplicates = %d, want 1", audit.SharedKeyRows)
	}
	if len(audit.Samples) != 1 {
		t.Fatalf("Samples = %v, want exactly one", audit.Samples)
	}
}

// TestAuditKeysCleanBuildHasNoDuplicates is the contract a healthy scan must meet.
func TestAuditKeysCleanBuildHasNoDuplicates(t *testing.T) {
	e, err := Open(t.TempDir(), Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer e.Close()

	dw, err := e.NewDenseWriter(0)
	if err != nil {
		t.Fatalf("NewDenseWriter: %v", err)
	}
	for _, key := range []uint64{5, 100, 101} {
		if _, err := dw.Append(1, key, RootParentIdx, "n", FlagDir, 0, 0, 0); err != nil {
			t.Fatalf("Append(%d): %v", key, err)
		}
	}
	if _, err := dw.Commit(nil); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	audit := e.AuditKeys(4)
	if audit.SharedKeyRows != 0 || audit.UniqueKeys != audit.Total {
		t.Fatalf("clean build reported %d duplicates (%d unique of %d)", audit.SharedKeyRows, audit.UniqueKeys, audit.Total)
	}
}
