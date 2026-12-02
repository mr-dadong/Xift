package fsatomic

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// errFakeTransient is a sentinel the tests classify as transient by
// overriding isTransientFn, keeping retry behavior deterministic on every
// platform instead of depending on real sharing conflicts.
var errFakeTransient = errors.New("fake transient conflict")

type hookState struct {
	rename      func(string, string) error
	readFile    func(string) ([]byte, error)
	sleep       func(time.Duration)
	isTransient func(error) bool
	syncFile    func(*os.File) error
	syncDir     func(string)
	budget      time.Duration
	window      time.Duration
}

// overrideHooks swaps the package hooks for deterministic tests and restores
// them on cleanup. The fake classifier matches only errFakeTransient, so
// unrelated injected errors fail fast.
func overrideHooks(t *testing.T) {
	t.Helper()
	saved := hookState{
		rename:      renameFn,
		readFile:    readFileFn,
		sleep:       sleepFn,
		isTransient: isTransientFn,
		syncFile:    syncFileFn,
		syncDir:     syncDirFn,
		budget:      retryBudget,
		window:      renameWindowBudget,
	}
	t.Cleanup(func() {
		renameFn = saved.rename
		readFileFn = saved.readFile
		sleepFn = saved.sleep
		isTransientFn = saved.isTransient
		syncFileFn = saved.syncFile
		syncDirFn = saved.syncDir
		retryBudget = saved.budget
		renameWindowBudget = saved.window
	})
	sleepFn = func(time.Duration) {}
	isTransientFn = func(err error) bool { return errors.Is(err, errFakeTransient) }
	retryBudget = 50 * time.Millisecond
}

func TestWriteFileRetriesTransientRename(t *testing.T) {
	overrideHooks(t)
	dir := filepath.Join(t.TempDir(), "nested")
	path := filepath.Join(dir, "stats.json")

	calls := 0
	renameFn = func(oldname, newname string) error {
		calls++
		if calls <= 2 {
			return errFakeTransient
		}
		return os.Rename(oldname, newname)
	}

	if err := WriteFile(path, []byte("payload"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if calls != 3 {
		t.Fatalf("rename calls = %d, want 3 (two transient failures retried)", calls)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "payload" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
	assertOnlyFile(t, filepath.Dir(path), filepath.Base(path))
}

func TestWriteFileGivesUpAfterBudget(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "stats.json")

	renameFn = func(oldname, newname string) error { return errFakeTransient }

	err := WriteFile(path, []byte("x"), 0o644)
	if !errors.Is(err, errFakeTransient) {
		t.Fatalf("err = %v, want errFakeTransient", err)
	}
	if _, serr := os.Stat(path); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("target must not exist after failed write: %v", serr)
	}
	assertDirEmpty(t, filepath.Dir(path))
}

func TestWriteFileNonTransientFailFast(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "stats.json")

	permErr := errors.New("permanent failure")
	calls := 0
	renameFn = func(oldname, newname string) error {
		calls++
		return permErr
	}

	err := WriteFile(path, []byte("x"), 0o644)
	if !errors.Is(err, permErr) {
		t.Fatalf("err = %v, want permErr", err)
	}
	if calls != 1 {
		t.Fatalf("rename calls = %d, want 1 (non-transient errors must not retry)", calls)
	}
}

func TestWriteFileCreatesParentDir(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "a", "b", "stats.json")

	if err := WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "x" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
}

func TestWriteFileReplacesExisting(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "stats.json")

	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("new"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "new" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
}

func TestReadFileRetriesTransientOpen(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "stats.json")
	if err := os.WriteFile(path, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	real := os.ReadFile
	calls := 0
	readFileFn = func(name string) ([]byte, error) {
		calls++
		if calls <= 2 {
			return nil, errFakeTransient
		}
		return real(name)
	}

	got, err := ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("content = %q", got)
	}
	if calls != 3 {
		t.Fatalf("read calls = %d, want 3 (two transient failures retried)", calls)
	}
}

func TestReadFileMissingPassthrough(t *testing.T) {
	overrideHooks(t)

	real := os.ReadFile
	calls := 0
	readFileFn = func(name string) ([]byte, error) {
		calls++
		return real(name)
	}

	_, err := ReadFile(filepath.Join(t.TempDir(), "absent.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
	if calls != 1 {
		t.Fatalf("read calls = %d, want 1 (missing files must not retry)", calls)
	}
}

func TestWriteFileSyncWritesAndSyncs(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "nested", "state.json")

	var fileSyncs, dirSyncs atomic.Int64
	syncFileFn = func(f *os.File) error {
		fileSyncs.Add(1)
		return f.Sync()
	}
	syncDirFn = func(string) { dirSyncs.Add(1) }

	if err := WriteFileSync(path, []byte("payload"), 0o644); err != nil {
		t.Fatalf("WriteFileSync: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "payload" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
	assertOnlyFile(t, filepath.Dir(path), filepath.Base(path))
	if n := fileSyncs.Load(); n != 1 {
		t.Fatalf("file sync calls = %d, want 1", n)
	}
	if n := dirSyncs.Load(); n != 1 {
		t.Fatalf("dir sync calls = %d, want 1", n)
	}
}

func TestWriteFileSyncRetriesTransientRename(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "state.json")

	syncFileFn = func(f *os.File) error { return f.Sync() }
	syncDirFn = func(string) {}

	calls := 0
	renameFn = func(oldname, newname string) error {
		calls++
		if calls <= 2 {
			return errFakeTransient
		}
		return os.Rename(oldname, newname)
	}

	if err := WriteFileSync(path, []byte("payload"), 0o644); err != nil {
		t.Fatalf("WriteFileSync: %v", err)
	}
	if calls != 3 {
		t.Fatalf("rename calls = %d, want 3 (two transient failures retried)", calls)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "payload" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
	assertOnlyFile(t, filepath.Dir(path), filepath.Base(path))
}

func TestWriteFileSyncCreatesParentDirAndPerm(t *testing.T) {
	overrideHooks(t)
	syncFileFn = func(f *os.File) error { return f.Sync() }
	syncDirFn = func(string) {}

	path := filepath.Join(t.TempDir(), "a", "b", "state.json")
	if err := WriteFileSync(path, []byte("x"), 0o640); err != nil {
		t.Fatalf("WriteFileSync: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "x" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm&0o600 != 0o600 || perm&0o007 != 0 {
			t.Fatalf("perm = %o, want owner rw and no other access", perm)
		}
	}
}

func TestWriteFileSyncSyncFailureCleansUp(t *testing.T) {
	overrideHooks(t)
	path := filepath.Join(t.TempDir(), "state.json")

	syncErr := errors.New("sync failed")
	syncFileFn = func(*os.File) error { return syncErr }
	syncDirFn = func(string) {}

	err := WriteFileSync(path, []byte("payload"), 0o644)
	if !errors.Is(err, syncErr) {
		t.Fatalf("err = %v, want syncErr", err)
	}
	if _, serr := os.Stat(path); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("target must not exist after failed sync: %v", serr)
	}
	assertDirEmpty(t, filepath.Dir(path))
}

func assertOnlyFile(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("dir %s entries = %v, want only %q", dir, entryNames(entries), name)
	}
}

func assertDirEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("dir %s entries = %v, want empty", dir, entryNames(entries))
	}
}

func entryNames(entries []os.DirEntry) []string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}

func TestReadFileStableWaitsForReplacementWindow(t *testing.T) {
	overrideHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	tmp := filepath.Join(dir, ".state.json-123.tmp")
	if err := os.WriteFile(tmp, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	renameWindowBudget = 100 * time.Millisecond
	go func() {
		time.Sleep(2 * time.Millisecond)
		_ = os.Rename(tmp, path)
	}()

	got, err := ReadFileStable(path)
	if err != nil {
		t.Fatalf("ReadFileStable: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("content = %q", got)
	}
}

// TestReadFileStableWaitsWhileReplacementTempPresent pins the reader contract
// for a stalled publish: while the writer's replacement temp is visible the
// absence of the target name is expected, so it MUST NOT be reported as a
// missing file even though the bare-absence window is already spent.
func TestReadFileStableWaitsWhileReplacementTempPresent(t *testing.T) {
	overrideHooks(t)
	sleepFn = time.Sleep
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	tmp := filepath.Join(dir, ".state.json-123.tmp")
	if err := os.WriteFile(tmp, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Spend the bare-absence budget up front: only the visible replacement
	// temp may keep the reader waiting from here on.
	renameWindowBudget = 0

	go func() {
		time.Sleep(5 * time.Millisecond)
		_ = os.Rename(tmp, path)
	}()

	got, err := ReadFileStable(path)
	if err != nil {
		t.Fatalf("ReadFileStable: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("content = %q", got)
	}
}

// TestReadFileStableGivesUpOnStaleReplacementTemp pins the other side of the
// contract: a leftover temp from a crashed writer must not hang readers, so
// the in-flight wait stays bounded and the absence eventually surfaces.
func TestReadFileStableGivesUpOnStaleReplacementTemp(t *testing.T) {
	overrideHooks(t)
	sleepFn = time.Sleep
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(filepath.Join(dir, ".state.json-1.tmp"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	renameWindowBudget = 0
	replacementWaitBudget = 20 * time.Millisecond

	_, err := ReadFileStable(path)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist after the in-flight budget", err)
	}
}

func TestReadFileStableMissingWithoutTempIsImmediate(t *testing.T) {
	overrideHooks(t)
	real := os.ReadFile
	calls := 0
	readFileFn = func(name string) ([]byte, error) {
		calls++
		return real(name)
	}

	_, err := ReadFileStable(filepath.Join(t.TempDir(), "absent.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
	if calls != 2 {
		t.Fatalf("read calls = %d, want 2 (initial read plus one final check)", calls)
	}
}

// TestReadFileStableWaitsWhileTargetMovedAside pins the second shape of an
// in-flight replacement: on hosts whose file-system filter rejects the
// POSIX-semantics rename, plainReplace frees the target name by renaming it
// aside, leaving no replacement temp behind. That window is as much a
// mid-publish as a visible temp, so ReadFileStable must wait it out instead
// of reporting the file absent after the bare-absence budget.
func TestReadFileStableWaitsWhileTargetMovedAside(t *testing.T) {
	overrideHooks(t)
	sleepFn = time.Sleep
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	aside := path + ".aside"
	if err := os.Rename(path, aside); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(5 * time.Millisecond)
		_ = os.Rename(aside, path)
	}()

	got, err := ReadFileStable(path)
	if err != nil {
		t.Fatalf("ReadFileStable: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("content = %q", got)
	}
}

// TestReadFileStableGivesUpOnStaleAside pins the other side: a leftover
// ".aside" from a crashed publish must not hang readers forever.
func TestReadFileStableGivesUpOnStaleAside(t *testing.T) {
	overrideHooks(t)
	sleepFn = time.Sleep
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path+".aside", []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	renameWindowBudget = 0
	replacementWaitBudget = 20 * time.Millisecond

	_, err := ReadFileStable(path)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist after the in-flight budget", err)
	}
}
