//go:build windows

package fsatomic

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestIsTransientClassifiesWrappedErrno locks the NTSTATUS→Errno mapping:
// sharing violations and access denied must classify as transient even
// when wrapped in *os.LinkError / *os.PathError (errors.As traversal),
// while other errors must not.
func TestIsTransientClassifiesWrappedErrno(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&os.LinkError{Op: "rename", Old: "a", New: "b", Err: errSharingViolation}, true},
		{&os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.ERROR_ACCESS_DENIED}, true},
		{&os.PathError{Op: "open", Path: "a", Err: errSharingViolation}, true},
		{&os.PathError{Op: "open", Path: "a", Err: syscall.ERROR_ACCESS_DENIED}, true},
		{&os.PathError{Op: "open", Path: "a", Err: syscall.ERROR_FILE_NOT_FOUND}, false},
		{&os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.ERROR_FILE_NOT_FOUND}, false},
		{errors.New("boom"), false},
		{nil, false},
	}
	for _, c := range cases {
		if got := isTransient(c.err); got != c.want {
			t.Errorf("isTransient(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

// TestWriteFileWithPosixRenameDisabled exercises the permanent fallback:
// with posixRenameState forced to "unsupported", WriteFile must still
// succeed via os.Rename.
func TestWriteFileWithPosixRenameDisabled(t *testing.T) {
	saved := posixRenameState.Load()
	posixRenameState.Store(2)
	t.Cleanup(func() { posixRenameState.Store(saved) })

	path := filepath.Join(t.TempDir(), "stats.json")
	if err := WriteFile(path, []byte("fallback"), 0o644); err != nil {
		t.Fatalf("WriteFile via fallback: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "fallback" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
}

// TestExtendedPath locks long-path prefix handling: UNC gets \\?\UNC\,
// local paths get \\?\, already-extended and device paths and short
// paths pass through unchanged.
func TestExtendedPath(t *testing.T) {
	pad := strings.Repeat("x", 250)

	if got, want := extendedPath(`\\server\share\`+pad), `\\?\UNC\server\share\`+pad; got != want {
		t.Errorf("UNC: got %q, want %q", got, want)
	}
	if got, want := extendedPath(`C:\dir\`+pad), `\\?\C:\dir\`+pad; got != want {
		t.Errorf("local: got %q, want %q", got, want)
	}
	already := `\\?\C:\dir\` + pad
	if got := extendedPath(already); got != already {
		t.Errorf("already extended: got %q", got)
	}
	device := `\\.\` + pad
	if got := extendedPath(device); got != device {
		t.Errorf("device path must pass through, got %q", got)
	}
	short := `\\server\share\stats.json`
	if got := extendedPath(short); got != short {
		t.Errorf("short UNC must pass through, got %q", got)
	}
}
