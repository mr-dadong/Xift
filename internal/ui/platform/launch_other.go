//go:build !windows

package platform

// IsShellLaunch is always false on platforms without the Windows console rule.
func IsShellLaunch() bool { return false }
