package provider

import (
	"path/filepath"
	"strings"
)

// VolumeRootNodeName returns the name a volume root node must carry in the
// index so path reconstruction yields the real absolute path.
//
// On Windows the name must be the bare drive letter (`D:`): path reconstruction
// joins node names with the caller's separator and stops at the volume root, so
// a name carrying its own separator would double it (`D:\\code\...`) and break
// consumers such as explorer.exe /select.
//
// On POSIX the name must be the whole mount point (`/home/xu/data`), because
// those names carry no separator and are rejoined as-is: keeping only the last
// element (`data`) would drop the `/home/xu/` prefix of every rebuilt path.
func VolumeRootNodeName(rootPath string) string {
	trimmed := strings.TrimSpace(rootPath)
	if trimmed == "" {
		return ""
	}
	cleanRoot := filepath.Clean(trimmed)

	// A drive root: D:\, D:, D:\\, d:\, D:/ and f: all normalize to the same
	// bare uppercase letter. Decided from the path's shape, not from the
	// build target, so a Windows-form path is handled the same wherever the
	// code runs. filepath.Clean has already collapsed d:/ and doubled
	// separators, and turns a bare drive (f:) into f:.
	if vol := filepath.VolumeName(cleanRoot); len(vol) == 2 && vol[1] == ':' &&
		(cleanRoot == vol || cleanRoot == vol+`\` || cleanRoot == vol+`.`) {
		return strings.ToUpper(vol)
	}
	// POSIX mount points carry the whole path: path reconstruction joins names
	// as-is, so keeping only the last element would drop the prefix of every
	// path below it (`data/code/1panel`, not `/home/xu/data/code/1panel`).
	if isPosixRoot(trimmed) {
		if trimmed == "/" {
			return "/"
		}
		return strings.TrimSuffix(trimmed, "/")
	}
	// Otherwise this is a Windows directory below a drive root; its last element
	// is what reconstructs without a doubled separator.
	if base := filepath.Base(cleanRoot); base != "" && base != "." && base != `\` && base != "/" {
		return base
	}
	return cleanRoot
}

// isPosixRoot reports whether p names a POSIX path: rooted at "/" and carrying
// no drive or UNC prefix. Windows accepts "/" as a rooted path too, so the
// check is on the original form rather than the cleaned one.
func isPosixRoot(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	return len(filepath.VolumeName(p)) == 0
}

// VolumeRootNeedsHeal reports whether a persisted root name violates the bare
// name contract, i.e. whether VolumeRootNodeName would store something else.
func VolumeRootNeedsHeal(persistedName, volumeRootPath string) bool {
	want := VolumeRootNodeName(volumeRootPath)
	return want != "" && want != persistedName
}
