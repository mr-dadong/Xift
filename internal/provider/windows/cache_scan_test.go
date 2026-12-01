//go:build windows

package windows

import (
	"context"
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// TestFullScanLeavesPathCacheEmpty pins the contract that a scan does not
// maintain the live-watch path cache. That cache exists only so the watcher can
// resolve parent keys for its events; a scan writing one entry per file burns
// hundreds of thousands of map inserts that are almost never read.
//
// The scan path no longer takes a cache argument at all, so this guards the
// property end to end: after a real scan, the per-volume cache the watcher
// shares for the same volume must still be empty.
func TestFullScanLeavesPathCacheEmpty(t *testing.T) {
	root := buildFixtureTree(t)
	p := newScanProvider(t, 4)

	// Take the per-volume cache the watcher would share, then scan with the same
	// provider/volume so any stray write would land in this cache.
	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	cache := p.getOrCreatePathCache(vol.VolID)

	sink := &recordSink{}
	if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
		t.Fatalf("scan: %v", err)
	}

	if n := cache.entryCount(); n != 0 {
		t.Fatalf("path cache entries after scan = %d, want 0", n)
	}
}

// TestScanSubtreeLeavesPathCacheEmpty covers the subtree entry point used for
// EventRescanDir recovery, so a live watcher sharing the volume cache is never
// disturbed by a rescan.
func TestScanSubtreeLeavesPathCacheEmpty(t *testing.T) {
	root := buildFixtureTree(t)
	p := newScanProvider(t, 2)
	vol := provider.VolumeInfo{VolID: 2, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	cache := p.getOrCreatePathCache(vol.VolID)

	sink := &recordSink{}
	if err := p.ScanSubtree(context.Background(), vol, root, 0, sink); err != nil {
		t.Fatalf("ScanSubtree: %v", err)
	}
	if n := cache.entryCount(); n != 0 {
		t.Fatalf("path cache entries after ScanSubtree = %d, want 0", n)
	}
}
