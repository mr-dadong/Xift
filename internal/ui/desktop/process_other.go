//go:build !windows

package desktop

import "os/exec"

// configureChildProcess is a no-op on platforms without Windows console rules.
func configureChildProcess(_ *exec.Cmd) {}
