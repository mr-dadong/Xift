// Package fsatomic provides file reads and atomic replace-writes that
// tolerate concurrent readers and writers on every platform.
//
// Concurrency contract: ReadFile is safe under any concurrency. WriteFile
// and WriteFileSync give every writer its own uniquely named temp file, so
// concurrent writers never share a temp: each replacement publishes one
// complete file and the last writer to rename wins (an earlier writer's
// update may be lost, matching the plain write-temp-then-replace pattern
// they replace). A crash before the rename can leave one hidden temp file
// per interrupted write; later writes use fresh names and do not reuse it.
// On Windows a replacement can also remove the target name for a moment, so
// readers of a file that may be replaced should use ReadFileStable, which
// retries that transient absence while a replacement temp is present.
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
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// retryBudget bounds the total time one call spends retrying transient
// conflicts. It is a package variable so tests can shorten it.
var retryBudget = 250 * time.Millisecond

// maxBackoff caps the exponential delay between retry attempts.
const maxBackoff = 32 * time.Millisecond

// renameWindowBudget bounds how long ReadFileStable waits for a target name
// that a concurrent replacement has temporarily removed. Only files with a
// matching replacement temp present are waited on.
var renameWindowBudget = 25 * time.Millisecond

// replacementWaitBudget bounds the additional wait granted while a replacement
// temp is visible: the writer is mid-publish, so the missing target name is
// expected rather than a missing file, but a crashed writer's leftover temp
// must not hang readers forever.
var replacementWaitBudget = 2 * time.Second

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
// uniquely named same-directory temp file followed by an atomic rename. The
// parent directory is created if missing. If the rename fails with a
// transient conflict, it is retried within retryBudget; on permanent failure
// the temp file is removed and the original error returned.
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
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := writeTemp(dir, filepath.Base(path), data, perm, durable)
	if err != nil {
		return err
	}
	if err := retryLoop(func() error { return renameFn(tmp, path) }); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if durable {
		syncDirFn(dir)
	}
	return nil
}

// writeTemp writes data to a new uniquely named temp file in dir. The name
// is derived from base so related leftovers are recognizable. On error the
// temp file is removed before returning.
func writeTemp(dir, base string, data []byte, perm fs.FileMode, durable bool) (string, error) {
	f, err := os.CreateTemp(dir, "."+base+"-*.tmp")
	if err != nil {
		return "", err
	}
	name := f.Name()
	fail := func(err error) (string, error) {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Chmod(perm); err != nil {
		return fail(err)
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if durable {
		if err := syncFileFn(f); err != nil {
			return fail(err)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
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

// ReadFileStable reads a file whose target may be concurrently replaced by
// WriteFile or WriteFileSync. Windows can briefly remove the target name
// while a replacement is in flight; ReadFileStable retries that transient
// os.ErrNotExist under two budgets:
//
//   - while a replacement is visible — a matching temp (".<base>-*.tmp"), or
//     the target itself moved aside (".aside") by a filter-rejected publish —
//     the writer is known to be mid-publish, so the wait is bounded by
//     renameWindowBudget+replacementWaitBudget; a file-system filter can
//     stretch the publish window far past the bare-absence window;
//   - without a visible replacement only renameWindowBudget applies, so a
//     genuinely missing file still returns after one re-read.
func ReadFileStable(name string) ([]byte, error) {
	var absenceDeadline, inflightDeadline time.Time
	delay := time.Millisecond
	wait := func() {
		sleepFn(delay)
		if delay < maxBackoff {
			delay *= 2
		}
	}
	for {
		data, err := ReadFile(name)
		if err == nil || !errors.Is(err, os.ErrNotExist) {
			return data, err
		}
		now := time.Now()
		if absenceDeadline.IsZero() {
			absenceDeadline = now.Add(renameWindowBudget)
			inflightDeadline = now.Add(renameWindowBudget + replacementWaitBudget)
		}
		if ReplacementInFlight(name) {
			if now.Before(inflightDeadline) {
				wait()
				continue
			}
			return nil, err
		}
		if !now.Before(absenceDeadline) {
			return nil, err
		}
		// The temp is gone: the replacement may have completed just after our
		// open failed, or a new one may have begun. Re-read once before
		// concluding the file is absent; keep waiting only if another
		// replacement temp is now visible.
		data, retryErr := ReadFile(name)
		if retryErr == nil || !errors.Is(retryErr, os.ErrNotExist) {
			return data, retryErr
		}
		if ReplacementInFlight(name) {
			wait()
			continue
		}
		return nil, err
	}
}

// hasReplacementTemp reports whether a same-directory replacement temp for
// name (written by writeTemp) is currently present.
// ReplacementInFlight reports whether a same-directory replacement for name looks
// underway: a temp sibling exists, or the target is currently moved aside. Callers
// use it to tell "this file is absent" from "this file is mid-replacement".
func ReplacementInFlight(name string) bool {
	if hasReplacementTemp(name) {
		return true
	}
	_, err := os.Lstat(name + ".aside")
	return err == nil
}

func hasReplacementTemp(name string) bool {
	dir := filepath.Dir(name)
	prefix := "." + filepath.Base(name) + "-"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, prefix) && strings.HasSuffix(n, ".tmp") {
			return true
		}
	}
	return false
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
