//go:build !windows

package platform

// parentProcessName is empty on platforms without the Windows console rule.
func parentProcessName() string { return "" }
