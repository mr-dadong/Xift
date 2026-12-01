//go:build windows

package windows

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// TestFoldedDirDoesNotReopenHandle verifies a folded directory shell is written
// from the batch enumeration alone, without an extra CreateFile round-trip just
// to read its timestamp. On a real volume with hundreds of folded directories
// (node_modules, .git, target) that second open is pure overhead: the batch
// listing already carries the mtime.
func TestFoldedDirDoesNotReopenHandle(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// app/node_modules is folded by the default Web/Node profile.
	write("app/node_modules/pkg/index.js")
	write("app/src/main.go")

	var opens atomic.Int64
	prev := getFileKeyAndMetaHook
	getFileKeyAndMetaHook = func(string) { opens.Add(1) }
	t.Cleanup(func() { getFileKeyAndMetaHook = prev })

	p := newScanProvider(t, 2)
	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	sink := &recordSink{}
	if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
		t.Fatalf("scan: %v", err)
	}

	// The folded shell must still be emitted.
	var folded bool
	for _, r := range sink.snapshot() {
		if r.Name == "node_modules" && r.Flags != 0 {
			folded = true
		}
	}
	if !folded {
		t.Fatal("node_modules folded shell was not emitted")
	}

	// Exactly one open is allowed: the scan root's own key (emitted with
	// rootKey==0). Nothing per folded directory.
	if got := opens.Load(); got > 1 {
		t.Fatalf("per-entry handle reads during scan = %d, want <= 1 (folded dirs must not reopen)", got)
	}
}

// TestFoldedDirUsesListingMtime pins the new contract: a folded directory's
// mtime comes from the batch listing, so two scans of an unchanged tree agree.
func TestFoldedDirUsesListingMtime(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "app", "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "node_modules", "pkg", "i.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	scan := func() []provider.ScanRecord {
		p := newScanProvider(t, 2)
		vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
		sink := &recordSink{}
		if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
			t.Fatalf("scan: %v", err)
		}
		return sink.snapshot()
	}

	find := func(recs []provider.ScanRecord) (int64, bool) {
		for _, r := range recs {
			if r.Name == "node_modules" {
				return r.ModTime, true
			}
		}
		return 0, false
	}

	mt1, ok := find(scan())
	if !ok {
		t.Fatal("node_modules not found in first scan")
	}
	mt2, ok := find(scan())
	if !ok {
		t.Fatal("node_modules not found in second scan")
	}
	if mt1 != mt2 {
		t.Fatalf("folded dir mtime drifted between scans: %d vs %d", mt1, mt2)
	}
}
