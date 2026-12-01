//go:build windows

package windows

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// TestScanIsDeterministicOnUnchangedTree proves repeated scans of an unchanged
// tree produce byte-identical records. This held before the folded-shell change
// (which re-opened each folded directory to read its authoritative timestamp);
// the property must still hold now that folded shells come straight from the
// batch listing.
func TestScanIsDeterministicOnUnchangedTree(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, body string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app/node_modules/pkg/index.js", "x")
	write("app/.git/HEAD", "ref: x")
	write("app/src/main.go", "package main")
	write("app/src/nested/deep.txt", "y")

	scan := func() []provider.ScanRecord {
		p := newScanProvider(t, 4)
		vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
		sink := &recordSink{}
		if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
			t.Fatalf("scan: %v", err)
		}
		return sink.snapshot()
	}

	key := func(r provider.ScanRecord) string {
		return fmt.Sprintf("%s|%d|%d|%d|%d|%d", r.Name, r.NodeKey, r.ParentKey, r.Flags, r.ModTime, r.Size)
	}

	first := map[string]struct{}{}
	for _, r := range scan() {
		first[key(r)] = struct{}{}
	}
	second := map[string]struct{}{}
	for _, r := range scan() {
		second[key(r)] = struct{}{}
	}

	if len(first) != len(second) {
		t.Fatalf("record count changed between scans: %d vs %d", len(first), len(second))
	}
	for k := range first {
		if _, ok := second[k]; !ok {
			t.Fatalf("record differs between scans of unchanged tree: %s", k)
		}
	}
}
