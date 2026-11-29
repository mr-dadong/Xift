// Package fsatomic provides file reads and atomic replace-writes that
// tolerate concurrent readers and writers on every platform.
//
// Concurrency contract: ReadFile is safe under any concurrency. WriteFile
// assumes a single writer per path — concurrent writers to the same path
// are not serialized and may clobber each other's temp file, with the
// last completed write winning (the same behavior as the plain
// write-temp-then-replace pattern it replaces).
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
)

// WriteFile writes data to path, replacing any existing content via a
// same-directory temp file (<path>.tmp) followed by an atomic rename. The
// parent directory is created if missing. If the temp write or the rename
// fails with a transient conflict, the whole operation is retried within
// retryBudget; on permanent failure the temp file is removed and the
// original error returned.
func WriteFile(path string, data []byte, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	err := retryLoop(func() error {
		if werr := os.WriteFile(tmp, data, perm); werr != nil {
			return werr
		}
		return renameFn(tmp, path)
	})
	if err != nil {
		os.Remove(tmp) // best effort; a later write recreates it anyway
		return err
	}
	return nil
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
