//go:build windows

package desktop

import (
	"os/exec"
	"syscall"
)

// createNoWindow prevents a console-subsystem child from allocating a console.
const createNoWindow = 0x08000000

// configureChildProcess creates window-worker and daemon children without a
// console, so no console window flashes for subprocesses of the tray host.
func configureChildProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}
