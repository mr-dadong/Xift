package l2search

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// scanFixture indexes three files once and hands back everything a second pass
// needs. The scan records carry no explicit ModTime, so repeated passes agree on
// the metadata unless a test changes it.
func scanFixture(t *testing.T) (*Workspace, *Store, *fakeScanner, string) {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"a.txt": "alpha old body",
		"b.txt": "beta old body",
		"c.txt": "gamma old body",
	} {
		writeFile(t, filepath.Join(root, "priv", name), body)
	}
	scanner := &fakeScanner{recs: scanRecordsFor(root, "priv", []string{"a.txt", "b.txt", "c.txt"}, 400)}
	ws, st := openWorkspace(t, WSOptions{Scanner: scanner, BatchDocs: 2})
	ws.AddRoot(root)
	if err := ws.IndexScan(context.Background(), root); err != nil {
		t.Fatalf("first IndexScan: %v", err)
	}
	if got := ws.Stats().Indexed; got != 3 {
		t.Fatalf("first pass indexed = %d, want 3", got)
	}
	return ws, st, scanner, root
}

// A second validation pass over untouched files must not read their content again;
// otherwise "incremental catch-up" is just a full reindex wearing a hat.
func TestIndexScanSkipsUnchangedDocuments(t *testing.T) {
	ws, st, _, root := scanFixture(t)

	if err := ws.IndexScan(context.Background(), root); err != nil {
		t.Fatalf("second IndexScan: %v", err)
	}
	stats := ws.Stats()
	if got := stats.Skipped[SkipUnchanged]; got != 3 {
		t.Fatalf("unchanged skips = %d, want 3", got)
	}
	if got := stats.Indexed; got != 3 {
		t.Fatalf("indexed after the second pass = %d, want 3 (no re-read)", got)
	}
	if got := st.DocCount(); got != 3 {
		t.Fatalf("documents = %d, want 3", got)
	}
}

// A file whose modification time moved must be read again, and only that file.
func TestIndexScanRereadsChangedDocument(t *testing.T) {
	ws, _, scanner, root := scanFixture(t)

	writeFile(t, filepath.Join(root, "priv", "b.txt"), "beta brandnew body")
	for i := range scanner.recs {
		if scanner.recs[i].Name == "b.txt" {
			scanner.recs[i].ModTime = 1_700_000_900
			break
		}
	}

	if err := ws.IndexScan(context.Background(), root); err != nil {
		t.Fatalf("second IndexScan: %v", err)
	}
	stats := ws.Stats()
	if got := stats.Skipped[SkipUnchanged]; got != 2 {
		t.Fatalf("unchanged skips = %d, want 2 (only b.txt changed)", got)
	}
	if got := stats.Indexed; got != 4 {
		t.Fatalf("indexed after the second pass = %d, want 4 (one re-read)", got)
	}
	keys, _, err := ws.Search([]byte("brandnew"), 0)
	if err != nil || len(keys) != 1 {
		t.Fatalf("search brandnew = %v, %v; want the re-read document", keys, err)
	}
	old, _, err := ws.Search([]byte("old body"), 0)
	if err != nil {
		t.Fatalf("search old body: %v", err)
	}
	if len(old) != 2 {
		t.Fatalf("old body hits = %d, want 2 (a.txt and c.txt only)", len(old))
	}
}

// Same node key, different name: the document moved, so the stored path no longer
// describes it and the file must be read again.
func TestIndexScanRereadsRenamedDocument(t *testing.T) {
	ws, st, scanner, root := scanFixture(t)

	if err := os.Rename(filepath.Join(root, "priv", "a.txt"), filepath.Join(root, "priv", "a-renamed.txt")); err != nil {
		t.Fatalf("rename on disk: %v", err)
	}
	for i := range scanner.recs {
		if scanner.recs[i].Name == "a.txt" {
			scanner.recs[i].Name = "a-renamed.txt"
			break
		}
	}

	if err := ws.IndexScan(context.Background(), root); err != nil {
		t.Fatalf("second IndexScan: %v", err)
	}
	stats := ws.Stats()
	if got := stats.Skipped[SkipUnchanged]; got != 2 {
		t.Fatalf("unchanged skips = %d, want 2 (the renamed file must be re-read)", got)
	}
	// DocCount counts raw records; the superseded copy is only retired from
	// search results until the next merge, so the hit count is what matters.
	if _, ok := st.Doc(0, 0); !ok {
		t.Fatal("no segment left after the rename re-index")
	}
	keys, _, err := ws.Search([]byte("alpha"), 0)
	if err != nil || len(keys) != 1 {
		t.Fatalf("search alpha = %v, %v; want the renamed document", keys, err)
	}
	ws.mu.Lock()
	path := ws.paths[keys[0]]
	ws.mu.Unlock()
	if filepath.Base(path) != "a-renamed.txt" {
		t.Fatalf("stored path = %q, want the renamed file", path)
	}
}
