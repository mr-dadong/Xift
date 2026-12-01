package daemon

import (
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// pathFixtureVolume returns the volume root the resolver tests run against, and
// the name the index must store for it. USN reports drive-letter volumes, which
// only exist on Windows; elsewhere the same scenario uses the POSIX root, because
// what stripRoot removes is the root *name*, not a platform-specific path form.
func pathFixtureVolume() (rootPath, rootName string) {
	if filepath.VolumeName(`C:\`) != "" {
		return `C:\`, "C:"
	}
	return "/", "/"
}

// seedPathIndex builds: root(1) -> dir "Users"(10) -> dir "x"(11)
func seedPathIndex(t *testing.T, store *storage.Engine) {
	_, rootName := pathFixtureVolume()
	t.Helper()
	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatalf("BeginDenseSegment: %v", err)
	}
	// AppendDense takes the PARENT NODE INDEX, not the parent node key.
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, rootName, storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatalf("append root: %v", err)
	}
	usersID, err := b.AppendDense(1, 10, rootID, "Users", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatalf("append Users: %v", err)
	}
	if _, err := b.AppendDense(1, 11, usersID, "x", storage.FlagDir, 0, 0, 1_700_000_000); err != nil {
		t.Fatalf("append x: %v", err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatalf("CommitSegment: %v", err)
	}
}

// TestResolveEventPathUSNShape proves a USN-shaped event (parent key + name, no
// RelPath) resolves to the volume-relative slash path.
func TestResolveEventPathUSNShape(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedPathIndex(t, store)

	rootPath, _ := pathFixtureVolume()
	vol := provider.VolumeInfo{VolID: 1, RootPath: rootPath, RootKey: 1}
	r := newEventPathResolver(store)
	r.begin()
	defer r.end()

	ev := provider.FileEvent{VolID: 1, Type: provider.EventCreate, NodeKey: 99, ParentKey: 11, NewName: "a.txt"}
	got, err := r.relPath(vol, ev)
	if err != nil {
		t.Fatalf("relPath: %v", err)
	}
	if want := "Users/x/a.txt"; got != want {
		t.Fatalf("relPath = %q, want %q", got, want)
	}
}

// TestResolveEventPathKeepsExisting verifies events that already carry a path
// are used verbatim and never recomputed.
func TestResolveEventPathKeepsExisting(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedPathIndex(t, store)

	rootPath, _ := pathFixtureVolume()
	vol := provider.VolumeInfo{VolID: 1, RootPath: rootPath, RootKey: 1}
	r := newEventPathResolver(store)
	r.begin()
	defer r.end()

	// ParentKey points at a directory that exists, so a recompute would yield
	// "Users/x/kept.txt"; the given path must win.
	ev := provider.FileEvent{VolID: 1, ParentKey: 11, NewName: "kept.txt", RelPath: "supplied/kept.txt"}
	got, err := r.relPath(vol, ev)
	if err != nil {
		t.Fatalf("relPath: %v", err)
	}
	if got != "supplied/kept.txt" {
		t.Fatalf("relPath = %q, want the event's own path", got)
	}
}

// TestResolveEventPathUnknownParent verifies an unresolvable parent yields an
// error rather than a guess or a panic.
func TestResolveEventPathUnknownParent(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedPathIndex(t, store)

	rootPath, _ := pathFixtureVolume()
	vol := provider.VolumeInfo{VolID: 1, RootPath: rootPath, RootKey: 1}
	r := newEventPathResolver(store)
	r.begin()
	defer r.end()

	ev := provider.FileEvent{VolID: 1, ParentKey: 424242, NewName: "ghost.txt"}
	if _, err := r.relPath(vol, ev); err == nil {
		t.Fatal("relPath with unknown parent: want error, got nil")
	}
}

// TestResolveEventPathDeleteBeforeTombstone proves the resolver still sees a
// node's path while the delete is still only pending (not yet applied to L1).
func TestResolveEventPathDeleteBeforeTombstone(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedPathIndex(t, store)

	// Index a file that the batch will then delete.
	if err := store.ApplyBatch([]storage.Mutation{{
		Op: storage.OpCreate, VolID: 1, NodeKey: 99, ParentKey: 11,
		Name: "gone.txt", Size: 8, ModTime: 1_700_000_001,
	}}); err != nil {
		t.Fatalf("ApplyBatch: %v", err)
	}

	rootPath, _ := pathFixtureVolume()
	vol := provider.VolumeInfo{VolID: 1, RootPath: rootPath, RootKey: 1}
	r := newEventPathResolver(store)
	r.begin()
	defer r.end()

	ev := provider.FileEvent{VolID: 1, Type: provider.EventDelete, NodeKey: 99, ParentKey: 11}
	got, err := r.relPath(vol, ev)
	if err != nil {
		t.Fatalf("relPath for pending delete: %v", err)
	}
	if want := "Users/x/gone.txt"; got != want {
		t.Fatalf("relPath = %q, want %q", got, want)
	}

	// Once L1 applies the delete the node is gone; a later batch must fail rather
	// than return a stale path. This pins the "resolve before tombstone" order.
	if err := store.ApplyBatch([]storage.Mutation{{
		Op: storage.OpDelete, VolID: 1, NodeKey: 99,
	}}); err != nil {
		t.Fatalf("ApplyBatch delete: %v", err)
	}
	r.begin() // a new batch takes a fresh snapshot
	if _, err := r.relPath(vol, ev); err == nil {
		t.Fatal("relPath after tombstone: want error, got nil")
	}
}

// TestResolveEventPathRenameTarget verifies a cross-directory rename resolves
// the destination path, not the source.
func TestResolveEventPathRenameTarget(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()
	seedPathIndex(t, store)

	rootPath, _ := pathFixtureVolume()
	vol := provider.VolumeInfo{VolID: 1, RootPath: rootPath, RootKey: 1}
	r := newEventPathResolver(store)
	r.begin()
	defer r.end()

	// Move "a.txt" from x(11) into Users(10) as "b.txt".
	ev := provider.FileEvent{
		VolID: 1, Type: provider.EventRename,
		NodeKey: 99, ParentKey: 11, NewParentKey: 10, NewName: "b.txt",
	}
	got, err := r.relPath(vol, ev)
	if err != nil {
		t.Fatalf("relPath rename: %v", err)
	}
	if want := "Users/b.txt"; got != want {
		t.Fatalf("relPath = %q, want destination %q", got, want)
	}
}

// TestResolveEventPathPosixRoot covers a POSIX volume whose root is "/": path
// reconstruction yields a leading separator, which must not leak into RelPath.
func TestResolveEventPathPosixRoot(t *testing.T) {
	dataDir := t.TempDir()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	b, err := store.BeginDenseSegment()
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := b.AppendDense(1, 1, storage.RootParentIdx, "/", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	homeID, err := b.AppendDense(1, 10, rootID, "home", storage.FlagDir, 0, 0, 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AppendDense(1, 11, homeID, "xu", storage.FlagDir, 0, 0, 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	meta, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitSegment(meta, nil); err != nil {
		t.Fatal(err)
	}

	// Show what the raw reconstruction looks like; the assertion below documents it.
	snap := store.AcquireSnapshot()
	homeNode, _ := snap.LookupLiveNodeID(1, 11)
	raw, _ := snap.ResolvePathWithSep(homeNode, '/')
	snap.Release()
	t.Logf("raw reconstructed path = %q", raw)

	vol := provider.VolumeInfo{VolID: 1, RootPath: "/", RootKey: 1}
	r := newEventPathResolver(store)
	r.begin()
	defer r.end()

	ev := provider.FileEvent{VolID: 1, ParentKey: 11, NewName: "notes.txt"}
	got, err := r.relPath(vol, ev)
	if err != nil {
		t.Fatalf("relPath: %v", err)
	}
	if got != "home/xu/notes.txt" {
		t.Fatalf("relPath = %q, want %q", got, "home/xu/notes.txt")
	}
}
