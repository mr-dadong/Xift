package sdk_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/l2search"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/pkg/sdk"
)

func TestSearchContentSnippet(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	notes := filepath.Join(root, "notes.txt")
	writeFile(t, notes, "intro line\nThe Report is ready.\ntrailing line\n")

	names := seedContentIndex(t, dataDir, []seedEntry{
		{parent: "", name: "notes.txt", mtime: time.Now()},
	}, root)
	l2 := startDaemonWithL2(t, dataDir, root, names)
	defer l2.stop()
	waitL2Indexed(t, l2.pipeline, 1)
	client := dialForTest(t, l2.endpoint)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	res, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "report", Limit: 10, ContextLines: 2})
	if err != nil {
		t.Fatalf("SearchContent: %v", err)
	}
	if len(res.Hits) != 1 {
		t.Fatalf("hits = %d, want 1 (%+v)", len(res.Hits), res.Hits)
	}
	hit := res.Hits[0]
	if !strings.HasSuffix(hit.Path, "notes.txt") {
		t.Fatalf("hit path = %q", hit.Path)
	}
	if len(hit.Matches) != 1 {
		t.Fatalf("matches = %d, want 1", len(hit.Matches))
	}
	m := hit.Matches[0]
	if m.Line != 2 {
		t.Fatalf("line = %d, want 2", m.Line)
	}
	if m.Column != 5 {
		t.Fatalf("column = %d, want 5", m.Column)
	}
	if !strings.Contains(m.Snippet, "The Report is ready.") {
		t.Fatalf("snippet lost original case: %q", m.Snippet)
	}
	if !strings.Contains(m.Snippet, "intro line") || !strings.Contains(m.Snippet, "trailing line") {
		t.Fatalf("snippet missing context lines: %q", m.Snippet)
	}

	tight, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "report", Limit: 10, ContextLines: 0})
	if err != nil {
		t.Fatalf("SearchContent tight: %v", err)
	}
	if len(tight.Hits) != 1 || len(tight.Hits[0].Matches) != 1 {
		t.Fatalf("tight hits = %+v", tight.Hits)
	}
	if got := strings.TrimSpace(tight.Hits[0].Matches[0].Snippet); got != "The Report is ready." {
		t.Fatalf("context_lines=0 snippet = %q", got)
	}
}

func TestSearchContentBounded(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()

	big := filepath.Join(root, "big.txt")
	var sb strings.Builder
	sb.WriteString(strings.Repeat("x", 1<<20))
	sb.WriteString("the needle is beyond the read cap\n")
	writeFile(t, big, sb.String())

	small := filepath.Join(root, "small.txt")
	writeFile(t, small, "needle near the top\n")

	many := filepath.Join(root, "many.txt")
	var lines strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&lines, "needle line %d\n", i+1)
	}
	writeFile(t, many, lines.String())

	names := seedContentIndex(t, dataDir, []seedEntry{
		{parent: "", name: "big.txt", size: int64(len(sb.String())), mtime: time.Now()},
		{parent: "", name: "small.txt", mtime: time.Now()},
		{parent: "", name: "many.txt", mtime: time.Now()},
	}, root)
	l2 := startDaemonWithL2(t, dataDir, root, names)
	defer l2.stop()
	waitL2Indexed(t, l2.pipeline, 3)
	client := dialForTest(t, l2.endpoint)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	res, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "needle", Limit: 10, ContextLines: 0})
	if err != nil {
		t.Fatalf("SearchContent: %v", err)
	}
	byName := map[string]int{}
	for _, hit := range res.Hits {
		byName[filepath.Base(hit.Path)] = len(hit.Matches)
	}
	if _, ok := byName["big.txt"]; ok {
		t.Fatalf("big.txt was read past the 1 MiB cap: %+v", byName)
	}
	if byName["small.txt"] != 1 {
		t.Fatalf("small.txt matches = %d, want 1", byName["small.txt"])
	}
	if byName["many.txt"] != 5 {
		t.Fatalf("many.txt matches = %d, want the per-file cap of 5", byName["many.txt"])
	}
}

func TestSearchContentSkipsMissing(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	keep := filepath.Join(root, "keep.txt")
	gone := filepath.Join(root, "gone.txt")
	writeFile(t, keep, "needle stays here\n")
	writeFile(t, gone, "needle disappears\n")

	names := seedContentIndex(t, dataDir, []seedEntry{
		{parent: "", name: "keep.txt", mtime: time.Now()},
		{parent: "", name: "gone.txt", mtime: time.Now()},
	}, root)
	l2 := startDaemonWithL2(t, dataDir, root, names)
	defer l2.stop()
	waitL2Indexed(t, l2.pipeline, 2)
	client := dialForTest(t, l2.endpoint)
	defer client.Close()

	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "needle", Limit: 10})
	if err != nil {
		t.Fatalf("SearchContent: %v", err)
	}
	if len(res.Hits) != 1 || !strings.HasSuffix(res.Hits[0].Path, "keep.txt") {
		t.Fatalf("hits = %+v, want only keep.txt", res.Hits)
	}
}

func TestSearchContentUnavailable(t *testing.T) {
	dataDir := t.TempDir()
	seedIndex(t, dataDir, 3)
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "anything", Limit: 5})
	if err == nil {
		t.Fatal("SearchContent succeeded without an L2 index")
	}
	if !errors.Is(err, sdk.ErrContentUnavailable) {
		t.Fatalf("error = %v, want ErrContentUnavailable", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "l2") {
		t.Fatalf("error does not explain how to enable L2: %v", err)
	}
}

type l2Daemon struct {
	endpoint string
	pipeline *daemon.L2Pipeline
	stop     func()
}

func startDaemonWithL2(t *testing.T, dataDir, root string, names []string) l2Daemon {
	t.Helper()
	ep := uniqueEndpoint(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	l2Ready := make(chan *daemon.L2Pipeline, 1)
	done := make(chan error, 1)

	scanner := staticScanner{recs: contentScanRecords(root, names)}
	go func() {
		done <- daemon.Run(ctx, daemon.Config{
			DataDir:  dataDir,
			Endpoint: ep,
			L2: &daemon.L2Config{
				VolRoots:     map[uint16]string{1: root},
				Roots:        []string{root},
				Scanner:      scanner,
				MaxFileBytes: 4 << 20,
			},
			OnReady:   func(string) { close(ready) },
			OnL2Ready: func(p *daemon.L2Pipeline) { l2Ready <- p },
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("daemon exited before ready: %v", err)
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("daemon did not become ready")
	}
	var pipeline *daemon.L2Pipeline
	select {
	case pipeline = <-l2Ready:
	case err := <-done:
		cancel()
		t.Fatalf("daemon exited before L2 ready: %v", err)
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("L2 pipeline did not become ready")
	}
	return l2Daemon{
		endpoint: ep,
		pipeline: pipeline,
		stop: func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("daemon shutdown: %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Error("daemon did not stop")
			}
		},
	}
}

func waitL2Indexed(t *testing.T, pipeline *daemon.L2Pipeline, want int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if pipeline.Status().Indexed >= want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("L2 indexed %d docs, want %d", pipeline.Status().Indexed, want)
}

type staticScanner struct {
	recs []l2search.ScanRecord
}

func (s staticScanner) ScanSubtreeWithRoot(ctx context.Context, _ string, fn func(l2search.ScanRecord) error) error {
	for _, rec := range s.recs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return nil
}

// contentScanRecords mirrors the L1 node keys seeded by seedContentIndex.
func contentScanRecords(root string, names []string) []l2search.ScanRecord {
	recs := []l2search.ScanRecord{
		{VolID: 1, NodeKey: 1, ParentKey: 1, Name: filepath.Base(root), IsDir: true},
	}
	for i, name := range names {
		recs = append(recs, l2search.ScanRecord{VolID: 1, NodeKey: uint64(i + 2), ParentKey: 1, Name: name})
	}
	return recs
}

// seedContentIndex creates a root node plus one node per entry name, using node
// keys 1..N so contentScanRecords can mirror them.
func seedContentIndex(t *testing.T, dataDir string, entries []seedEntry, root string) []string {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, root, storage.FlagDir, 0, 0, time.Now().UnixNano())
	if err != nil {
		t.Fatalf("AppendDense root: %v", err)
	}
	for i, e := range entries {
		if _, err := b.AppendDense(1, uint64(i+2), rootID, e.name, 0, 0, e.size, e.mtime.UnixNano()); err != nil {
			t.Fatalf("AppendDense %s: %v", e.name, err)
		}
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatalf("CommitSegment: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.name
	}
	return names
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestSearchContentMinimumLength(t *testing.T) {
	dataDir := t.TempDir()
	seedIndex(t, dataDir, 3)
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "go", Limit: 5})
	if err == nil {
		t.Fatal("two-character query was accepted")
	}
	if errors.Is(err, sdk.ErrContentUnavailable) {
		t.Fatalf("length validation did not run before the daemon check: %v", err)
	}
	if !strings.Contains(err.Error(), "3") {
		t.Fatalf("error does not mention the 3-character minimum: %v", err)
	}

	if _, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "gox", Limit: 5}); !errors.Is(err, sdk.ErrContentUnavailable) {
		t.Fatalf("three-character query = %v, want ErrContentUnavailable", err)
	}
}

func TestSearchContentTrimsQuery(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "notes.txt"), "intro\nneedle here\n")

	names := seedContentIndex(t, dataDir, []seedEntry{{name: "notes.txt", mtime: time.Now()}}, root)
	l2 := startDaemonWithL2(t, dataDir, root, names)
	defer l2.stop()
	waitL2Indexed(t, l2.pipeline, 1)
	client := dialForTest(t, l2.endpoint)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := client.SearchContent(ctx, sdk.SearchContentRequest{Query: "  needle  ", Limit: 5})
	if err != nil {
		t.Fatalf("SearchContent: %v", err)
	}
	if len(res.Hits) != 1 || len(res.Hits[0].Matches) == 0 {
		t.Fatalf("trimmed query found no hits: %+v", res.Hits)
	}
	if !strings.Contains(res.Hits[0].Matches[0].Snippet, "needle here") {
		t.Fatalf("snippet = %q", res.Hits[0].Matches[0].Snippet)
	}
}
