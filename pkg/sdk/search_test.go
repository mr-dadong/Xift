package sdk_test

import (
	"context"
	"fmt"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/pkg/sdk"
)

func TestSearchFilesPaging(t *testing.T) {
	dataDir := t.TempDir()
	seedIndex(t, dataDir, 250)
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "ext:go", Limit: 120})
	if err != nil {
		t.Fatalf("SearchFiles: %v", err)
	}
	if res.Total != 250 {
		t.Fatalf("Total = %d, want 250", res.Total)
	}
	if res.Returned != 120 || len(res.Rows) != 120 {
		t.Fatalf("Returned = %d (rows %d), want 120", res.Returned, len(res.Rows))
	}
	if res.Offset != 0 || res.Limit != 120 {
		t.Fatalf("Offset/Limit = %d/%d, want 0/120", res.Offset, res.Limit)
	}

	tail, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "ext:go", Limit: 20, Offset: 245})
	if err != nil {
		t.Fatalf("SearchFiles tail: %v", err)
	}
	if tail.Total != 250 || len(tail.Rows) != 5 {
		t.Fatalf("tail Total/rows = %d/%d, want 250/5", tail.Total, len(tail.Rows))
	}

	// A requested limit above the daemon's per-fetch viewport cap must still be
	// fulfilled by paging internally.
	big, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "ext:go", Limit: 600})
	if err != nil {
		t.Fatalf("SearchFiles big limit: %v", err)
	}
	if len(big.Rows) != 250 || big.Returned != 250 {
		t.Fatalf("big limit rows = %d (returned %d), want 250", len(big.Rows), big.Returned)
	}

	for _, row := range res.Rows {
		if row.IsDir {
			t.Fatalf("directory row %q returned for a file-only query", row.Path)
		}
		if !path.IsAbs(row.Path) && row.Path == "" {
			t.Fatalf("row has an empty path")
		}
	}
}

func TestSearchFilesSortAndNormalization(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Now()
	seedTree(t, dataDir, []seedEntry{
		{parent: "", name: "alpha.txt", size: 300, mtime: now.Add(-time.Hour)},
		{parent: "", name: "bravo.txt", size: 100, mtime: now.Add(-3 * time.Hour)},
		{parent: "", name: "charlie.txt", size: 200, mtime: now.Add(-2 * time.Hour)},
	})
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	names := func(rows []sdk.FileRow) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			out[i] = r.Name
		}
		return out
	}

	byTime, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "txt", Limit: 10, Sort: sdk.SortMTime, Desc: true})
	if err != nil {
		t.Fatalf("sort mtime: %v", err)
	}
	if got := names(byTime.Rows); fmt.Sprint(got) != fmt.Sprint([]string{"alpha.txt", "charlie.txt", "bravo.txt"}) {
		t.Fatalf("mtime desc rows = %v", got)
	}
	if !byTime.Rows[0].ModTime.After(byTime.Rows[1].ModTime) {
		t.Fatalf("ModTime not ordered: %v then %v", byTime.Rows[0].ModTime, byTime.Rows[1].ModTime)
	}

	byName, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "txt", Limit: 10, Sort: sdk.SortName})
	if err != nil {
		t.Fatalf("sort name: %v", err)
	}
	if got := names(byName.Rows); fmt.Sprint(got) != fmt.Sprint([]string{"alpha.txt", "bravo.txt", "charlie.txt"}) {
		t.Fatalf("name asc rows = %v", got)
	}

	bySize, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "txt", Limit: 10, Sort: sdk.SortSize, Desc: true})
	if err != nil {
		t.Fatalf("sort size: %v", err)
	}
	if got := names(bySize.Rows); fmt.Sprint(got) != fmt.Sprint([]string{"alpha.txt", "charlie.txt", "bravo.txt"}) {
		t.Fatalf("size desc rows = %v", got)
	}

	empty, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "zzz_no_match", Limit: 10})
	if err != nil {
		t.Fatalf("empty query: %v", err)
	}
	if empty.Total != 0 || len(empty.Rows) != 0 {
		t.Fatalf("empty result Total/rows = %d/%d, want 0/0", empty.Total, len(empty.Rows))
	}

	normalized, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "txt", Limit: 0, Offset: -5})
	if err != nil {
		t.Fatalf("normalization: %v", err)
	}
	if normalized.Limit != sdk.DefaultLimit || normalized.Offset != 0 {
		t.Fatalf("normalized Limit/Offset = %d/%d, want %d/0", normalized.Limit, normalized.Offset, sdk.DefaultLimit)
	}

	clamped, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "txt", Limit: 5000})
	if err != nil {
		t.Fatalf("clamp: %v", err)
	}
	if clamped.Limit != sdk.MaxLimit {
		t.Fatalf("clamped Limit = %d, want %d", clamped.Limit, sdk.MaxLimit)
	}

	if _, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "txt", Sort: sdk.SortOrder("sideways")}); err == nil {
		t.Fatal("invalid sort order was accepted")
	}
}

func TestRecentFiles(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Now()
	seedTree(t, dataDir, []seedEntry{
		{dir: "src"},
		{dir: "docs"},
		{dir: "othersrc"},
		{parent: "src", name: "new.go", mtime: now.Add(-time.Hour)},
		{parent: "src", name: "old.go", mtime: now.Add(-10 * 24 * time.Hour)},
		{parent: "docs", name: "today.md", mtime: now.Add(-30 * time.Minute)},
		{parent: "docs", name: "week.md", mtime: now.Add(-3 * 24 * time.Hour)},
		{parent: "othersrc", name: "decoy.go", mtime: now.Add(-2 * time.Hour)},
	})
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := client.RecentFiles(ctx, sdk.RecentFilesRequest{Limit: 10, Days: 7})
	if err != nil {
		t.Fatalf("RecentFiles: %v", err)
	}
	got := make([]string, len(res.Rows))
	for i, r := range res.Rows {
		got[i] = r.Name
	}
	want := []string{"today.md", "new.go", "decoy.go", "week.md"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("recent rows = %v, want %v", got, want)
	}
	if res.Days != 7 || res.Returned != len(want) {
		t.Fatalf("Days/Returned = %d/%d", res.Days, res.Returned)
	}

	filtered, err := client.RecentFiles(ctx, sdk.RecentFilesRequest{Limit: 10, Days: 7, PathPrefix: "src"})
	if err != nil {
		t.Fatalf("RecentFiles prefix: %v", err)
	}
	if len(filtered.Rows) != 1 || filtered.Rows[0].Name != "new.go" {
		t.Fatalf("prefix rows = %+v, want only src/new.go", filtered.Rows)
	}

	if _, err := client.RecentFiles(ctx, sdk.RecentFilesRequest{Limit: 10, Days: 0}); err == nil {
		t.Fatal("Days=0 was accepted")
	}
	if _, err := client.RecentFiles(ctx, sdk.RecentFilesRequest{Limit: 0, Days: 7}); err == nil {
		t.Fatal("Limit=0 was accepted")
	}
}

func dialForTest(t *testing.T, ep string) *sdk.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := sdk.Dial(ctx, sdk.Options{Endpoint: ep})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	return client
}

type seedEntry struct {
	dir    string // create a directory with this name at the root
	parent string // parent directory name for a file; empty means the root
	name   string
	size   int64
	mtime  time.Time
}

// seedTree builds a root "repo" containing optional subdirectories and files.
func seedTree(t *testing.T, dataDir string, entries []seedEntry) {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, "repo", storage.FlagDir, 0, 0, time.Now().Add(-365*24*time.Hour).UnixNano())
	if err != nil {
		t.Fatalf("AppendDense root: %v", err)
	}
	dirs := map[string]uint32{"": rootID}
	nextKey := uint64(2)
	for _, e := range entries {
		if e.dir == "" {
			continue
		}
		id, err := b.AppendDense(1, nextKey, rootID, e.dir, storage.FlagDir, 0, 0, time.Now().UnixNano())
		if err != nil {
			t.Fatalf("AppendDense dir %s: %v", e.dir, err)
		}
		dirs[e.dir] = id
		nextKey++
	}
	for _, e := range entries {
		if e.name == "" {
			continue
		}
		parent, ok := dirs[e.parent]
		if !ok {
			t.Fatalf("unknown parent %q", e.parent)
		}
		if _, err := b.AppendDense(1, nextKey, parent, e.name, 0, 0, e.size, e.mtime.UnixNano()); err != nil {
			t.Fatalf("AppendDense %s: %v", e.name, err)
		}
		nextKey++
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
}

func TestRecentFilesTotal(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Now()
	entries := make([]seedEntry, 0, 500)
	for i := 0; i < 500; i++ {
		entries = append(entries, seedEntry{name: fmt.Sprintf("f_%04d.txt", i), mtime: now.Add(-time.Duration(i) * time.Minute)})
	}
	seedTree(t, dataDir, entries)
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := client.RecentFiles(ctx, sdk.RecentFilesRequest{Limit: 10, Days: 7})
	if err != nil {
		t.Fatalf("RecentFiles: %v", err)
	}
	if res.Total != 500 || res.Returned != 10 {
		t.Fatalf("Total/Returned = %d/%d, want 500/10", res.Total, res.Returned)
	}
	if !res.Truncated {
		t.Fatal("Truncated = false with 500 matches limited to 10")
	}

	smallDir := t.TempDir()
	smallNow := time.Now()
	seedTree(t, smallDir, []seedEntry{
		{name: "a.txt", mtime: smallNow.Add(-time.Hour)},
		{name: "b.txt", mtime: smallNow.Add(-2 * time.Hour)},
		{name: "c.txt", mtime: smallNow.Add(-3 * time.Hour)},
	})
	smallEP, smallStop := startDaemon(t, smallDir)
	defer smallStop()
	smallClient := dialForTest(t, smallEP)
	defer smallClient.Close()

	res, err = smallClient.RecentFiles(ctx, sdk.RecentFilesRequest{Limit: 10, Days: 7})
	if err != nil {
		t.Fatalf("small RecentFiles: %v", err)
	}
	if res.Total != 3 || res.Truncated {
		t.Fatalf("small Total/Truncated = %d/%v, want 3/false", res.Total, res.Truncated)
	}
}

func TestRecentFilesBackfill(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Now()
	entries := []seedEntry{{dir: "src"}, {dir: "othersrc"}}
	for i := 0; i < 40; i++ {
		entries = append(entries, seedEntry{
			parent: "othersrc", name: fmt.Sprintf("decoy_%02d.txt", i),
			mtime: now.Add(-time.Duration(i+1) * time.Minute),
		})
	}
	for i := 0; i < 5; i++ {
		entries = append(entries, seedEntry{
			parent: "src", name: fmt.Sprintf("good_%02d.txt", i),
			mtime: now.Add(-time.Duration(i+1) * 2 * time.Hour),
		})
	}
	seedTree(t, dataDir, entries)
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := client.RecentFiles(ctx, sdk.RecentFilesRequest{Limit: 10, Days: 7, PathPrefix: "src"})
	if err != nil {
		t.Fatalf("RecentFiles: %v", err)
	}
	if len(res.Rows) != 5 {
		t.Fatalf("rows = %d, want the 5 src files (%+v)", len(res.Rows), res.Rows)
	}
	for _, row := range res.Rows {
		if !strings.Contains(strings.ReplaceAll(row.Path, "\\", "/"), "/src/") {
			t.Fatalf("unexpected path %q", row.Path)
		}
	}
	if res.Total != 5 || res.Truncated {
		t.Fatalf("Total/Truncated = %d/%v, want 5/false", res.Total, res.Truncated)
	}
}

func TestSearchReleasesSession(t *testing.T) {
	dataDir := t.TempDir()
	seedIndex(t, dataDir, 20)
	ep, stop := startDaemon(t, dataDir)
	defer stop()
	client := dialForTest(t, ep)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := client.SearchFiles(ctx, sdk.SearchFilesRequest{Query: "ext:go", Limit: 5}); err != nil {
		t.Fatalf("SearchFiles: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, err := client.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if st.ActiveSessions == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ActiveSessions = %d after SearchFiles returned; session was not cancelled", st.ActiveSessions)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
