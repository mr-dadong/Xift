package provider

import (
	"path/filepath"
	"strings"
)

// VolumeRootNodeName returns the bare name a volume root node must carry in the
// index so path reconstruction never emits a doubled separator.
//
// Path reconstruction joins node names with the caller's separator and stops at
// the volume root, so the root name itself must not carry a separator.
// filepath.Base alone is not enough: Base(`D:\`) is `\` and Base(`D:`) is `.`,
// and falling back to the cleaned path would store `D:\`, turning every rebuilt
// path into `D:\\code\...` and breaking consumers such as explorer.exe /select.
//
// Windows drive roots therefore yield the bare uppercase drive letter (`D:`,
// matching the MFT tier), any other root yields its last path element, and the
// POSIX filesystem root keeps `/`.
func VolumeRootNodeName(rootPath string) string {
	trimmed := strings.TrimSpace(rootPath)
	if trimmed == "" {
		return ""
	}
	cleanRoot := filepath.Clean(trimmed)

	// The filesystem root keeps its own separator. Check the input, not the
	// cleaned value: on Windows the OS turns "/" into `\`, and a POSIX root
	// must stay "/" so rebuilt paths begin with exactly one separator.
	if trimmed == "/" {
		return "/"
	}
	if vol := filepath.VolumeName(cleanRoot); len(vol) == 2 && vol[1] == ':' &&
		(cleanRoot == vol || cleanRoot == vol+`\` || cleanRoot == vol+`.`) {
		// A drive root: D:\, D:, D:\\, d:\, D:/ and f: all normalize to the same
		// bare uppercase letter. Clean turns a bare drive (f:) into f:.
		return strings.ToUpper(vol)
	}
	if cleanRoot == `\` {
		return `\`
	}
	if base := filepath.Base(cleanRoot); base != "" && base != "." && base != `\` && base != "/" {
		return base
	}
	// Unreachable for a real absolute path: Clean always leaves a last element.
	if vol := filepath.VolumeName(cleanRoot); vol != "" {
		return vol
	}
	return cleanRoot
}

// VolumeRootNeedsHeal reports whether a persisted root name violates the bare
// name contract, i.e. whether VolumeRootNodeName would store something else.
func VolumeRootNeedsHeal(persistedName, volumeRootPath string) bool {
	want := VolumeRootNodeName(volumeRootPath)
	return want != "" && want != persistedName
}
