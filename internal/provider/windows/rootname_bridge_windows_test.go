//go:build windows

package windows

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// commitScan runs a real scan of root into a fresh engine and returns the
// engine plus the resolved absolute disk paths of every indexed file.
func commitScan(t *testing.T, root string) *storage.Engine {
	t.Helper()
	eng, err := storage.Open(t.TempDir(), storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	sw, err := provider.NewStorageSegmentWriter(eng, vol)
	if err != nil {
		t.Fatalf("NewStorageSegmentWriter: %v", err)
	}
	p := New(filter.NewPruner(filter.DefaultRuleEngine(), nil), provider.Options{DisableLowPriority: true, Workers: 2})
	cursor, err := p.FullScan(context.Background(), vol, sw)
	if err != nil {
		sw.Abort()
		t.Fatalf("FullScan: %v", err)
	}
	if _, err := sw.Commit(cursor); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	return eng
}

// TestResolvePathMatchesDisk is the end-to-end guard for the doubled-separator
// regression on a real scanned tree: rebuilt paths must contain no doubled
// separator, and joining them back onto the scan root must hit a real file.
//
// A non-drive scan root yields paths relative to that root (the root node holds
// its last element), which is pre-existing behaviour shared with the POSIX
// tiers; production scans always use drive roots, covered by
// TestDriveRootRebuildsSingleSeparators.
func TestResolvePathMatchesDisk(t *testing.T) {
	root := buildFixtureTree(t)
	rootName := volumeRootNodeName(root)
	eng := commitScan(t, root)

	snap := eng.AcquireSnapshot()
	defer snap.Release()

	var checked int
	snap.ForEachLive(func(nodeID uint32, node storage.HotNode, name []byte) bool {
		if node.Flags&storage.FlagDir != 0 {
			return true
		}
		got, err := snap.ResolvePathWithSep(nodeID, byte(os.PathSeparator))
		if err != nil {
			t.Errorf("ResolvePath(%d/%s): %v", nodeID, name, err)
			return true
		}
		if strings.Contains(got, `\\`) {
			t.Errorf("rebuilt path %q contains a doubled separator", got)
			return true
		}
		rel, ok := strings.CutPrefix(got, rootName)
		if !ok {
			t.Errorf("rebuilt path %q does not start with the root name %q", got, rootName)
			return true
		}
		rel = strings.TrimPrefix(rel, `\`)
		if _, statErr := os.Stat(filepath.Join(root, rel)); statErr != nil {
			t.Errorf("rebuilt path %q maps to missing disk path: %v", got, statErr)
			return true
		}
		if !strings.HasSuffix(got, string(name)) {
			t.Errorf("rebuilt path %q does not end with indexed name %q", got, name)
		}
		checked++
		return true
	})
	if checked == 0 {
		t.Fatal("no file rows were checked")
	}
}

// TestDriveRootRebuildsSingleSeparators writes the record set a D:\ scan
// produces and asserts reconstruction yields exactly D:\code\1panel.
func TestDriveRootRebuildsSingleSeparators(t *testing.T) {
	eng, err := storage.Open(t.TempDir(), storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer eng.Close()

	vol := provider.VolumeInfo{VolID: 1, RootPath: `D:\`, FSType: "NTFS", RootKey: 5}
	sw, err := provider.NewStorageSegmentWriter(eng, vol)
	if err != nil {
		t.Fatalf("NewStorageSegmentWriter: %v", err)
	}
	records := []provider.ScanRecord{
		{VolID: 1, NodeKey: 5, ParentKey: 5, Name: volumeRootNodeName(`D:\`), Flags: storage.FlagDir},
		{VolID: 1, NodeKey: 10, ParentKey: 5, Name: "code", Flags: storage.FlagDir},
		{VolID: 1, NodeKey: 11, ParentKey: 10, Name: "1panel", Flags: 0},
	}
	for _, r := range records {
		if err := sw.WriteRecord(r); err != nil {
			t.Fatalf("WriteRecord(%+v): %v", r, err)
		}
	}
	if _, err := sw.Commit(0); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	snap := eng.AcquireSnapshot()
	defer snap.Release()

	var fileID uint32
	snap.ForEachLive(func(nodeID uint32, node storage.HotNode, name []byte) bool {
		if string(name) == "1panel" {
			fileID = nodeID
			return false
		}
		return true
	})
	if fileID == 0 {
		t.Fatal("file 1panel not found")
	}
	got, err := snap.ResolvePathWithSep(fileID, '\\')
	if err != nil {
		t.Fatalf("ResolvePathWithSep: %v", err)
	}
	if want := `D:\code\1panel`; got != want {
		t.Fatalf("rebuilt path = %q, want %q", got, want)
	}
}
