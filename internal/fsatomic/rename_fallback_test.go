//go:build windows

package fsatomic

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// denyPosix makes the preferred POSIX-semantics replace report the status a
// system-level file filter returns on this class of host.
func denyPosix(t *testing.T) *bool {
	t.Helper()
	oldPosix := posixRenameFn
	oldState := posixRenameState.Load()
	t.Cleanup(func() {
		posixRenameFn = oldPosix
		posixRenameState.Store(oldState)
	})
	posixRenameState.Store(0)

	called := false
	posixRenameFn = func(oldpath, newpath string) error {
		called = true
		return &os.LinkError{
			Op:  "posix rename",
			Old: oldpath,
			New: newpath,
			Err: syscall.ERROR_ACCESS_DENIED,
		}
	}
	return &called
}

// TestDefaultRenameFallsBackWhenPosixDenied verifies that a host whose file
// filter rejects POSIX-semantics rename still completes the replacement through
// a plain rename instead of failing the whole write.
func TestDefaultRenameFallsBackWhenPosixDenied(t *testing.T) {
	posixCalled := denyPosix(t)

	dir := t.TempDir()
	src := filepath.Join(dir, ".state.json-1.tmp")
	dst := filepath.Join(dir, "state.json")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatalf("seed temp: %v", err)
	}

	if err := defaultRename(src, dst); err != nil {
		t.Fatalf("defaultRename = %v, want a plain-rename fallback success", err)
	}
	if !*posixCalled {
		t.Fatal("defaultRename must still prefer the POSIX-semantics replace")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != "new" {
		t.Fatalf("target content = %q, want new", got)
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp still present (stat err = %v), want it renamed away", err)
	}
	if state := posixRenameState.Load(); state == 2 {
		t.Fatal("ACCESS_DENIED must not disable the POSIX path for the whole process")
	}
}

// TestDefaultRenameSurfacesWhenFallbackFails verifies the fallback does not hide
// a genuine replacement failure: the caller still sees a rename error and the
// source file survives.
func TestDefaultRenameSurfacesWhenFallbackFails(t *testing.T) {
	denyPosix(t)

	dir := t.TempDir()
	src := filepath.Join(dir, ".state.json-2.tmp")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatalf("seed temp: %v", err)
	}
	// A destination inside a non-existent directory fails for the plain rename
	// as well, so the error must surface instead of being swallowed.
	dst := filepath.Join(dir, "missing-dir", "state.json")

	err := defaultRename(src, dst)
	if err == nil {
		t.Fatal("defaultRename = nil, want the fallback failure surfaced")
	}
	var linkErr *os.LinkError
	if !errors.As(err, &linkErr) {
		t.Fatalf("err = %v, want an *os.LinkError from the rename", err)
	}
	if _, statErr := os.Stat(src); statErr != nil {
		t.Fatalf("temp removed on failure (stat err = %v), want it kept for the retry loop", statErr)
	}
}

// openSharedForRead opens path the way fsatomic's own readers do: with
// FILE_SHARE_READ|WRITE|DELETE. Go's os.Open omits FILE_SHARE_DELETE, so a
// reader opened that way would legitimately block a rename and would not
// model the concurrency contract this package provides.
func openSharedForRead(path string) (*os.File, error) {
	p16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p16, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// TestDefaultRenameTakesHeldTargetAside verifies the second degradation tier:
// when a concurrent reader holds the target (MoveFileEx rejects the replace even
// for FILE_SHARE_DELETE handles), the target is renamed aside so the new content
// can take the name, the reader keeps its complete old content, and no aside
// copy is left behind.
func TestDefaultRenameTakesHeldTargetAside(t *testing.T) {
	denyPosix(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	reader, err := openSharedForRead(target)
	if err != nil {
		t.Fatalf("hold target: %v", err)
	}
	defer reader.Close()

	src := filepath.Join(dir, ".state.json-4.tmp")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatalf("seed temp: %v", err)
	}

	if err := defaultRename(src, target); err != nil {
		t.Fatalf("defaultRename = %v, want the held target to be taken aside", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != "new" {
		t.Fatalf("target content = %q, want new", got)
	}
	old, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	if string(old) != "old" {
		t.Fatalf("held reader saw %q, want the complete pre-replacement content", old)
	}
	if _, err := os.Stat(src + ".aside"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("aside copy left behind (stat err = %v), want best-effort cleanup", err)
	}
}

// TestDefaultRenamePrefersPosixWhenAvailable verifies hosts where the POSIX
// replace works keep it, so concurrent readers holding FILE_SHARE_DELETE handles
// still observe the pre-replacement content.
func TestDefaultRenamePrefersPosixWhenAvailable(t *testing.T) {
	oldPosix := posixRenameFn
	oldState := posixRenameState.Load()
	t.Cleanup(func() {
		posixRenameFn = oldPosix
		posixRenameState.Store(oldState)
	})
	posixRenameState.Store(0)

	posixCalls := 0
	posixRenameFn = func(oldpath, newpath string) error {
		posixCalls++
		return os.Rename(oldpath, newpath)
	}

	dir := t.TempDir()
	src := filepath.Join(dir, ".state.json-3.tmp")
	dst := filepath.Join(dir, "state.json")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatalf("seed temp: %v", err)
	}

	if err := defaultRename(src, dst); err != nil {
		t.Fatalf("defaultRename = %v", err)
	}
	if posixCalls != 1 {
		t.Fatalf("posix calls = %d, want exactly 1 when the primitive is available", posixCalls)
	}
	if state := posixRenameState.Load(); state != 1 {
		t.Fatalf("posixRenameState = %d, want 1 (supported) after a successful POSIX replace", state)
	}
}

// A directory is not a file the atomic replace may overwrite. The aside-rename
// fallback used to move the directory out of the way and publish the file under
// its name, which deletes the directory and reports success.
func TestPlainReplaceRefusesDirectoryTarget(t *testing.T) {
	denyPosix(t)

	dir := t.TempDir()
	src := filepath.Join(dir, ".state.json-1.tmp")
	dst := filepath.Join(dir, "state.json")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatalf("seed temp: %v", err)
	}
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatalf("seed directory target: %v", err)
	}

	if err := defaultRename(src, dst); err == nil {
		t.Fatal("replacing a directory target reported success")
	}
	fi, err := os.Lstat(dst)
	if err != nil {
		t.Fatalf("target disappeared after a refused replace: %v", err)
	}
	if !fi.IsDir() {
		t.Fatal("target directory was replaced by a file")
	}
}

// The refusal must not turn a normal replace into an error.
func TestPlainReplaceStillReplacesFileTarget(t *testing.T) {
	denyPosix(t)

	dir := t.TempDir()
	src := filepath.Join(dir, ".state.json-1.tmp")
	dst := filepath.Join(dir, "state.json")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatalf("seed temp: %v", err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	if err := defaultRename(src, dst); err != nil {
		t.Fatalf("replace file target: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != "new" {
		t.Fatalf("target content = %q, want new", got)
	}
}
