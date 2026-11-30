//go:build !windows

package platform

// platformConsoleOps is a no-op on platforms without a Windows console model:
// PrepareStandardStreams keeps the process streams untouched.
func platformConsoleOps() consoleOps {
	return consoleOps{}
}
