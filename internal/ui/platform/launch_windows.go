//go:build windows

package platform

// IsShellLaunch reports whether the current process was started by a desktop
// shell (explorer.exe and peers), which is what a double-click looks like.
// Such launches must never attach a console.
func IsShellLaunch() bool {
	return ShouldHideConsole(parentProcessName())
}
