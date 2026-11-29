//go:build !windows

package fsatomic

import "os"

// isTransient is always false on non-Windows platforms: renaming over an
// open file and reading during a rename do not produce sharing conflicts
// there, so ReadFile/WriteFile pass through without retrying.
func isTransient(err error) bool {
	return false
}

func defaultRename(oldpath, newpath string) error {
	return os.Rename(oldpath, newpath)
}

func defaultReadFile(name string) ([]byte, error) {
	return os.ReadFile(name)
}
