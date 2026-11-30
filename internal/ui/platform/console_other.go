//go:build !windows

package platform

// HideConsoleIfShell is a no-op on platforms without the Windows console rule.
func HideConsoleIfShell() {}
