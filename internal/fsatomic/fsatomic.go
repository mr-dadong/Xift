// Package fsatomic provides file reads and atomic replace-writes that
// tolerate concurrent readers and writers on every platform.
//
// Concurrency contract: ReadFile is safe under any concurrency. WriteFile
// and WriteFileSync assume a single writer per path. Concurrent writers to
// the same path are not serialized; because the temp name is fixed, one
// writer can overwrite another's in-flight temp file, so a replacement may
// publish a mixture or the other writer's content. Callers that can write
// the same path from multiple goroutines or processes must serialize those
// writes themselves. With one writer per path, the last completed write
// wins.
//
// On Windows, replacing a file that another handle holds open fails by
// default: MoveFileEx is rejected while any reader lacks FILE_SHARE_DELETE
// (Go's os.Open never sets it), and opening a file at the instant it is
// being replaced can fail transiently. fsatomic removes both hazards for
// its own callers: readers open with FILE_SHARE_DELETE and writers replace
// with POSIX-semantics rename (NtSetInformationFile), which together let a
// replace proceed while fsatomic readers hold the old content. Residual
// conflicts with foreign handles (e.g. antivirus scanners, external tools)
// are retried within a bounded budget. On other platforms the operations
// pass through to the os package unchanged.
package fsatomic

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// retryBudget bounds the total time one call spends retrying transient
// conflicts. It is a package variable so tests can shorten it.
var retryBudget = 250 * time.Millisecond

// maxBackoff caps the exponential delay between retry attempts.
const maxBackoff = 32 * time.Millisecond

// Hooks for tests; production values are the platform defaults.
//
// Discipline: tests may overwrite these hooks only while no fsatomic call
// is in flight (sequential injection tests), and must restore them via
// t.Cleanup. Never override hooks from a t.Parallel test or a hammer test
// goroutine — that is a data race. Production code never writes them.
var (
	renameFn      = defaultRename
	readFileFn    = defaultReadFile
	sleepFn       = time.Sleep
	isTransientFn = isTransient
	syncFileFn    = func(f *os.File) error { return f.Sync() }
	syncDirFn     = syncDir
)

// WriteFile writes data to path, replacing any existing content via a
// same-directory temp file (<path>.tmp) followed by an atomic rename. The
// parent directory is created if missing. If the temp write or the rename
// fails with a transient conflict, the whole operation is retried within
// retryBudget; on permanent failure the temp file is removed and the
// original error returned.
//
// WriteFile does not fsync. Use WriteFileSync when the new content must
// survive a crash.
func WriteFile(path string, data []byte, perm fs.FileMode) error {
	return writeFile(path, data, perm, false)
}

// WriteFileSync behaves like WriteFile but also fsyncs the temp file
// before the atomic replacement and best-effort flushes the parent
// directory afterwards, so the replacement content is on stable storage
// before the call returns. Directory syncing is a no-op on platforms
// (such as Windows) that cannot fsync a directory, and its errors are
// ignored.
func WriteFileSync(path string, data []byte, perm fs.FileMode) error {
	return writeFile(path, data, perm, true)
}

func writeFile(path string, data []byte, perm fs.FileMode, durable bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	err := retryLoop(func() error {
		var werr error
		if durable {
			werr = writeFileDurable(tmp, data, perm)
		} else {
			werr = os.WriteFile(tmp, data, perm)
		}
		if werr != nil {
			return werr
		}
		return renameFn(tmp, path)
	})
	if err != nil {
		os.Remove(tmp) // best effort; a later write recreates it anyway
		return err
	}
	if durable {
		syncDirFn(filepath.Dir(path))
	}
	return nil
}

// writeFileDurable writes data to path and fsyncs it before closing.
func writeFileDurable(path string, data []byte, perm fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := syncFileFn(f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// syncDir best-effort flushes the parent directory entry after a replace.
// Opening or syncing a directory is not supported on every platform
// (notably Windows), so failures are ignored; the file fsync above still
// guarantees the content itself is durable.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// ReadFile reads the named file, retrying transient open conflicts within
// retryBudget. Its semantics otherwise match os.ReadFile, including
// returning an error wrapping os.ErrNotExist for missing files without
// retrying.
func ReadFile(name string) ([]byte, error) {
	var data []byte
	err := retryLoop(func() error {
		b, rerr := readFileFn(name)
		if rerr != nil {
			return rerr
		}
		data = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

// retryLoop runs op until it succeeds, fails non-transiently, or exhausts
// retryBudget, with exponential backoff between attempts.
func retryLoop(op func() error) error {
	deadline := time.Now().Add(retryBudget)
	delay := time.Millisecond
	for {
		err := op()
		if err == nil {
			return nil
		}
		if !isTransientFn(err) || !time.Now().Before(deadline) {
			return err
		}
		sleepFn(delay)
		if delay < maxBackoff {
			delay *= 2
		}
	}
}
