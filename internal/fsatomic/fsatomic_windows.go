//go:build windows

package fsatomic

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// errSharingViolation is ERROR_SHARING_VIOLATION (winerror.h 32); the
// syscall package does not export it. The value is stable Windows ABI.
const errSharingViolation = syscall.Errno(32)

// isTransient reports whether err is a transient Windows conflict:
// ERROR_SHARING_VIOLATION covers colliding with the instant a replace
// exclusively holds a name, and ERROR_ACCESS_DENIED covers a replace
// rejected because a foreign handle holds the target without
// FILE_SHARE_DELETE. Both resolve on their own once the conflicting handle
// closes, so retrying is safe; a permanent access-denied merely costs one
// budget before the same error surfaces.
func isTransient(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == errSharingViolation ||
			errno == syscall.ERROR_ACCESS_DENIED
	}
	return false
}

// defaultReadFile reads the whole file, opening it with FILE_SHARE_DELETE
// so a concurrent replace (defaultRename) is never blocked by this reader.
// If the file is replaced after the open, this reader keeps observing the
// old (complete) content until it closes.
func defaultReadFile(name string) ([]byte, error) {
	p16, err := syscall.UTF16PtrFromString(extendedPath(name))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	h, err := syscall.CreateFile(p16, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		syscall.CloseHandle(h)
		return nil, &os.PathError{Op: "open", Path: name, Err: syscall.EINVAL}
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// extendedPath mirrors os's long-path handling so defaultReadFile keeps
// os.ReadFile semantics for paths that need the extended-length prefix:
// UNC paths become \\?\UNC\server\share\..., already-extended and device
// paths pass through unchanged, and short paths are returned as-is.
func extendedPath(name string) string {
	if len(name) >= 4 {
		if strings.HasPrefix(name, `\\?\`) || strings.HasPrefix(name, `\??\`) {
			return name
		}
	}
	if len(name) >= 248 {
		if strings.HasPrefix(name, `\\.\`) { // device path: prefix would change meaning
			return name
		}
		abs, err := filepath.Abs(name)
		if err != nil {
			return name
		}
		if strings.HasPrefix(abs, `\\`) {
			return `\\?\UNC\` + abs[2:]
		}
		return `\\?\` + abs
	}
	return name
}

// POSIX-semantics replace via NtSetInformationFile: unlike MoveFileEx, the
// target may be replaced while handles opened with FILE_SHARE_DELETE (our
// readers) still hold it. Requires Windows 10 RS1+; older systems fall
// back to os.Rename permanently.
const (
	fileRenameInformationEx = 65
	flagReplaceIfExists     = 0x00000001
	flagPosixSemantics      = 0x00000002
	deleteAccess            = 0x00010000

	statusInvalidInfoClass   = 0xC0000003
	statusNotImplemented     = 0xC0000002
	statusInfoLengthMismatch = 0xC0000004
	statusInvalidParameter   = 0xC000000D
	statusNotSupported       = 0xC00000BB
	statusSharingViolation   = 0xC0000043
	statusAccessDenied       = 0xC0000022
)

var (
	modNtdll  = syscall.NewLazyDLL("ntdll.dll")
	procNtSet = modNtdll.NewProc("NtSetInformationFile")

	// posixRenameState: 0 = unknown, 1 = supported, 2 = unsupported.
	posixRenameState atomic.Int32
)

type ntStatusError struct{ status uintptr }

func (e *ntStatusError) Error() string {
	return fmt.Sprintf("fsatomic: NtSetInformationFile: 0x%x", e.status)
}

type fileRenameInfoEx struct {
	Flags          uint32
	RootDirectory  syscall.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

type ioStatusBlock struct{ Status, Info uintptr }

// defaultRename atomically replaces newpath with oldpath. For
// same-directory renames it uses POSIX-semantics rename so concurrent
// fsatomic readers never block the replace; cross-directory renames and
// systems without the API fall back to os.Rename.
func defaultRename(oldpath, newpath string) error {
	if filepath.Dir(oldpath) != filepath.Dir(newpath) ||
		posixRenameState.Load() == 2 {
		return os.Rename(oldpath, newpath)
	}
	err := posixRename(oldpath, newpath)
	if err == nil {
		posixRenameState.Store(1)
		return nil
	}
	var nerr *ntStatusError
	if errors.As(err, &nerr) && isUnsupportedRenameStatus(nerr.status) {
		// The API is unavailable or rejects our request structurally
		// (old build, unexpected flag handling): stop trying it for the
		// rest of the process and fall back to os.Rename + retry.
		posixRenameState.Store(2)
		return os.Rename(oldpath, newpath)
	}
	return err
}

// isUnsupportedRenameStatus reports NTSTATUS codes meaning the
// FileRenameInformationEx call cannot succeed on this system at all:
// the info class is unknown (pre-RS1), the API is not implemented, or
// the request structure is rejected outright (bad length, bad flags,
// not supported). Anything else may be call-specific and is surfaced.
func isUnsupportedRenameStatus(s uintptr) bool {
	switch s {
	case statusInvalidInfoClass, statusNotImplemented,
		statusInfoLengthMismatch, statusInvalidParameter, statusNotSupported:
		return true
	}
	return false
}

func posixRename(oldpath, newpath string) error {
	p16, err := syscall.UTF16PtrFromString(oldpath)
	if err != nil {
		return &os.PathError{Op: "rename", Path: oldpath, Err: err}
	}
	h, err := syscall.CreateFile(p16, deleteAccess,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return &os.LinkError{Op: "posix rename", Old: oldpath, New: newpath, Err: err}
	}
	defer syscall.CloseHandle(h)

	// The target name is interpreted relative to the source's directory.
	name, err := syscall.UTF16FromString(filepath.Base(newpath))
	if err != nil {
		return &os.LinkError{Op: "posix rename", Old: oldpath, New: newpath, Err: err}
	}
	chars := len(name) - 1
	hdr := int(unsafe.Offsetof(fileRenameInfoEx{}.FileName))
	buf := make([]byte, hdr+chars*2)
	info := (*fileRenameInfoEx)(unsafe.Pointer(&buf[0]))
	info.Flags = flagReplaceIfExists | flagPosixSemantics
	info.FileNameLength = uint32(chars * 2)
	copy(unsafe.Slice(&info.FileName[0], chars), name[:chars])

	var iosb ioStatusBlock
	r0, _, _ := procNtSet.Call(uintptr(h), uintptr(unsafe.Pointer(&iosb)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(fileRenameInformationEx))
	if r0 != 0 {
		status := r0
		// Surface as a familiar transient so the retry loop classifies it.
		var asErr error
		switch status {
		case statusSharingViolation:
			asErr = errSharingViolation
		case statusAccessDenied:
			asErr = syscall.ERROR_ACCESS_DENIED
		default:
			asErr = &ntStatusError{status: status}
		}
		return &os.LinkError{Op: "posix rename", Old: oldpath, New: newpath, Err: asErr}
	}
	return nil
}
