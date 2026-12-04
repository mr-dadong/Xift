//go:build windows

package windows

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// recordSink collects ScanRecords from concurrent workers.
type recordSink struct {
	mu      sync.Mutex
	records []provider.ScanRecord
}

func (s *recordSink) WriteRecord(rec provider.ScanRecord) error {
	s.mu.Lock()
	s.records = append(s.records, rec)
	s.mu.Unlock()
	return nil
}

func (s *recordSink) snapshot() []provider.ScanRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]provider.ScanRecord, len(s.records))
	copy(out, s.records)
	return out
}

// buildFixtureTree creates a tree with nested directories, ignored subtrees,
// hidden files, non-ASCII names and a foldable node_modules directory.
func buildFixtureTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel string, size int) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		for j := 0; j < 8; j++ {
			write(fmt.Sprintf("pkg%d/sub%d/file%02d.go", i, j, j), 16+j)
		}
		write(fmt.Sprintf("pkg%d/设计文档%d.md", i, i), 20)
	}
	write("app/node_modules/lodash/index.js", 10)
	write("app/src/main.go", 30)
	write(".gitignore", 8)
	write("app/.gitignore", 12)
	return root
}

func newScanProvider(t *testing.T, workers int) *Provider {
	t.Helper()
	return New(filter.NewPruner(filter.DefaultRuleEngine(), nil), provider.Options{
		DisableLowPriority: true,
		Workers:            workers,
	})
}

// recordSet renders records into a comparable string set (order independent).
func recordSet(recs []provider.ScanRecord) map[string]struct{} {
	set := make(map[string]struct{}, len(recs))
	for _, r := range recs {
		set[fmt.Sprintf("%d|%d|%s|%d|%d|%d", r.NodeKey, r.ParentKey, r.Name, r.Flags, r.Size, r.ModTime)] = struct{}{}
	}
	return set
}

// TestScanDirectoryTopDownWorkersProduceSameSet guards the concurrency rewrite:
// the record set must not depend on worker count.
func TestScanDirectoryTopDownWorkersProduceSameSet(t *testing.T) {
	root := buildFixtureTree(t)
	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}

	run := func(workers int) map[string]struct{} {
		p := newScanProvider(t, workers)
		sink := &recordSink{}
		if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
			t.Fatalf("workers=%d scan: %v", workers, err)
		}
		return recordSet(sink.snapshot())
	}

	serial := run(1)
	parallel := run(8)
	if len(serial) != len(parallel) {
		t.Fatalf("record set size differs: workers=1 -> %d, workers=8 -> %d", len(serial), len(parallel))
	}
	for k := range serial {
		if _, ok := parallel[k]; !ok {
			t.Fatalf("record missing from parallel scan: %s", k)
		}
	}
	for k := range parallel {
		if _, ok := serial[k]; !ok {
			t.Fatalf("record missing from serial scan: %s", k)
		}
	}
}

// TestScanDirectoryTopDownTiersProduceSameSet is the golden parity guard for
// the two enumeration tiers: the same tree must yield the same records via batch
// enumeration and via the per-entry fallback.
//
// Directory mtimes are excluded from the comparison. The batch tier reads the
// parent's listing entry, which can lag the authoritative directory record by a
// sub-millisecond update window, while the per-entry tier opens each directory
// and reads its live record; the two are allowed to differ (a folded shell is
// emitted straight from the listing now). Everything else — node keys, names,
// sizes, flags, and parent/child structure — must match exactly.
func TestScanDirectoryTopDownTiersProduceSameSet(t *testing.T) {
	root := buildFixtureTree(t)

	scan := func(mode provider.ScanMode) map[string]struct{} {
		p := newScanProvider(t, 4)
		sink := &recordSink{}
		vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: mode}
		if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
			t.Fatalf("mode=%s scan: %v", mode, err)
		}
		recs := sink.snapshot()
		set := make(map[string]struct{}, len(recs))
		for _, r := range recs {
			mt := r.ModTime
			if (r.Flags & storage.FlagDir) != 0 {
				mt = 0 // directory mtime may legitimately differ across tiers
			}
			set[fmt.Sprintf("%d|%d|%s|%d|%d|%d", r.NodeKey, r.ParentKey, r.Name, r.Flags, r.Size, mt)] = struct{}{}
		}
		return set
	}

	batch := scan(provider.ScanModeBatch)
	basic := scan(provider.ScanModeBasic)
	if len(batch) != len(basic) {
		t.Fatalf("record set size differs: batch -> %d, basic -> %d", len(batch), len(basic))
	}
	for k := range batch {
		if _, ok := basic[k]; !ok {
			t.Fatalf("record present only in batch tier: %s", k)
		}
	}
	for k := range basic {
		if _, ok := batch[k]; !ok {
			t.Fatalf("record present only in basic tier: %s", k)
		}
	}
}

// TestScanDirectoryTopDownParentBeforeChild asserts the ordering invariant that
// keeps ParentIdx resolution correct without a downstream reorder buffer.
func TestScanDirectoryTopDownParentBeforeChild(t *testing.T) {
	root := buildFixtureTree(t)
	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	p := newScanProvider(t, 8)
	sink := &recordSink{}
	if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
		t.Fatalf("scan: %v", err)
	}

	recs := sink.snapshot()
	seen := make(map[uint64]struct{}, len(recs))
	parentOf := make(map[uint64]uint64, len(recs))
	isDir := make(map[uint64]bool, len(recs))
	pairs := make(map[string]struct{}, len(recs))
	for i, r := range recs {
		if _, ok := seen[r.ParentKey]; !ok && r.ParentKey != r.NodeKey {
			t.Fatalf("record %d (%q) written before its parent key %d", i, r.Name, r.ParentKey)
		}
		// A flattened tree keeps every key "present" but collides on sibling
		// names, so assert the structure, not just reachability.
		pair := fmt.Sprintf("%d|%s", r.ParentKey, strings.ToLower(r.Name))
		if _, dup := pairs[pair]; dup {
			t.Fatalf("duplicate child %q under parent %d (tree flattened?)", r.Name, r.ParentKey)
		}
		pairs[pair] = struct{}{}
		seen[r.NodeKey] = struct{}{}
		parentOf[r.NodeKey] = r.ParentKey
		isDir[r.NodeKey] = r.Flags&1 != 0
	}

	// Every non-root parent must be a directory record that exists.
	for key, parent := range parentOf {
		if parent == key {
			continue
		}
		if !isDir[parent] {
			t.Fatalf("key %d hangs off non-directory parent %d", key, parent)
		}
	}

	// Every record must reach the volume root in a bounded number of hops.
	rootNodeKey := recs[0].NodeKey
	for key := range parentOf {
		cur, hops := key, 0
		for cur != rootNodeKey {
			next, ok := parentOf[cur]
			if !ok || next == cur {
				t.Fatalf("key %d does not reach the root (stuck at %d)", key, cur)
			}
			cur = next
			hops++
			if hops > len(recs) {
				t.Fatalf("parent chain from %d cycles", key)
			}
		}
	}
}

// TestScanDirectoryTopDownCancelExits asserts cancellation drains the worker
// pool promptly instead of blocking on an empty queue.
func TestScanDirectoryTopDownCancelExits(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 40; i++ {
		dir := filepath.Join(root, fmt.Sprintf("d%02d", i), strings.Repeat("x", 8))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 20; j++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.txt", j)), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	p := newScanProvider(t, 8)
	ctx, cancel := context.WithCancel(context.Background())
	sink := &recordSink{}

	done := make(chan error, 1)
	go func() {
		done <- p.scanDirectoryTopDown(ctx, vol, root, 0, true, sink)
	}()
	cancel()

	select {
	case err := <-done:
		if err != nil && err != context.Canceled {
			t.Fatalf("cancel returned %v, want nil or context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scan did not exit within 5s after cancellation")
	}
}

// TestScanDirectoryTopDownSkipsIgnoredSubtree asserts the parallel rewrite keeps
// the pruner's early-stop semantics.
func TestScanDirectoryTopDownSkipsIgnoredSubtree(t *testing.T) {
	root := buildFixtureTree(t)
	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	p := newScanProvider(t, 8)
	sink := &recordSink{}
	if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
		t.Fatalf("scan: %v", err)
	}

	names := make([]string, 0, 8)
	for _, r := range sink.snapshot() {
		if strings.Contains(strings.ToLower(r.Name), "lodash") || strings.EqualFold(r.Name, "index.js") {
			names = append(names, r.Name)
		}
	}
	sort.Strings(names)
	if len(names) != 0 {
		t.Fatalf("node_modules descendants leaked into the index: %v", names)
	}
}

// TestScanRootNodeName asserts the volume root record carries a bare name so
// path reconstruction never emits a doubled separator.
//
// Regression: filepath.Base(`D:\`) is `\`, so the old fallback
// `rootName = cleanRoot` stored `D:\` (and `D:.` for the `D:` form), which made
// every rebuilt path look like `D:\code\...` and broke explorer /select.
func TestScanRootNodeName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`D:\`, "D:"},
		{`D:`, "D:"},
		{`D:\`, "D:"},
		{`d:\`, "D:"},
		{`D:/`, "D:"},
		{`D:\work`, "work"},
		{`D:\code\github`, "github"},
	}
	for _, tc := range cases {
		if got := volumeRootNodeName(tc.in); got != tc.want {
			t.Errorf("volumeRootNodeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestRootNameHasNoSeparator guards the contract itself: whatever a caller
// passes, the stored root name must never carry a path separator or be a
// relative-reference form like "." or "..".
func TestRootNameHasNoSeparator(t *testing.T) {
	for _, in := range []string{`C:\`, `C:`, `E:\`, `E:\Users`, `E:/Users`, `E:`} {
		name := volumeRootNodeName(in)
		if name == "" {
			t.Errorf("volumeRootNodeName(%q) returned an empty name", in)
			continue
		}
		if strings.ContainsAny(name, `\/`) {
			t.Errorf("volumeRootNodeName(%q) = %q, must not contain a separator", in, name)
		}
		if name == "." || name == ".." {
			t.Errorf("volumeRootNodeName(%q) = %q, must not be a relative reference", in, name)
		}
	}
}

// TestRootNameContract checks the scandir and MFT tiers agree on the root name
// for the same drive, so the same machine never produces different paths
// depending on which tier it happened to run.
func TestRootNameContract(t *testing.T) {
	for _, in := range []string{`C:\`, `D:`, `d:\`, `E:/`, `f:`} {
		letter, ok := extractDriveLetterRoot(in)
		if !ok {
			t.Fatalf("extractDriveLetterRoot(%q) failed", in)
		}
		want := letter + ":" // mft_windows.go: rootName := driveLetter + ":"
		if got := volumeRootNodeName(in); got != want {
			t.Errorf("scandir root %q = %q, MFT root = %q; tiers must agree", in, got, want)
		}
	}
}

// TestDecodeUTF16Name verifies the ASCII fast path and UTF-16 fallback agree
// with unicode/utf16 across ASCII, CJK, emoji, embedded NUL, and long names.
func TestDecodeUTF16Name(t *testing.T) {
	cases := []struct {
		name string
		in   []uint16
		want string
	}{
		{"empty", nil, ""},
		{"ascii", utf16.Encode([]rune("main.go")), "main.go"},
		{"long_ascii", utf16.Encode([]rune(strings.Repeat("a", 300))), strings.Repeat("a", 300)},
		{"cjk", utf16.Encode([]rune("测试文档_2026.pdf")), "测试文档_2026.pdf"},
		{"emoji", utf16.Encode([]rune("notes_🚀.md")), "notes_🚀.md"},
		{"embedded_nul_ascii", []uint16{'a', 'b', 0, 'c'}, "ab"},
		{"embedded_nul_unicode", append(utf16.Encode([]rune("中文")), 0, 'x'), "中文"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeUTF16Name(tc.in); got != tc.want {
				t.Fatalf("decodeUTF16Name = %q, want %q", got, tc.want)
			}
		})
	}
}
