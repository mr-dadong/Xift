//go:build windows

package provider

import (
	"runtime"

	"golang.org/x/sys/windows"
)

// Windows thread background-mode pseudo-priority values. Passing either to
// SetThreadPriority (in place of a THREAD_PRIORITY_* level) is the documented way
// to put a thread into resource-throttled background mode, which lowers both CPU
// and IO scheduling priority so a background scanner yields to foreground work.
// THREAD_MODE_BACKGROUND_END restores the priority the thread had on entry.
const (
	threadModeBackgroundBegin uint32 = 0x00010000
	threadModeBackgroundEnd   uint32 = 0x00020000
)

var (
	modKernel32Priority   = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadPriority = modKernel32Priority.NewProc("SetThreadPriority")
	realSetThreadPriority = setThreadPrioritySyscall
)

// setThreadPriorityFn is the replaceable syscall seam. Production points it at
// the real Win32 call; tests swap in a recorder.
var setThreadPriorityFn = realSetThreadPriority

// setThreadPrioritySyscall calls SetThreadPriority and converts a zero return
// value into an error.
func setThreadPrioritySyscall(thread uintptr, priority uint32) error {
	r, _, err := procSetThreadPriority.Call(thread, uintptr(priority))
	if r == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return err
		}
		return windows.ERROR_INVALID_PARAMETER
	}
	return nil
}

// SetLowPriorityThread locks the current goroutine to its OS thread and puts
// that thread into Windows background mode (THREAD_MODE_BACKGROUND_BEGIN), which
// lowers both CPU and IO priority so a scanning thread yields to foreground
// interaction. Callers MUST invoke the returned restore function before exiting.
func SetLowPriorityThread() (restore func()) {
	runtime.LockOSThread()

	thread := uintptr(windows.CurrentThread())
	entered := setThreadPriorityFn(thread, threadModeBackgroundBegin) == nil

	restored := false
	return func() {
		if restored {
			return
		}
		restored = true
		if entered {
			_ = setThreadPriorityFn(thread, threadModeBackgroundEnd)
		}
		runtime.UnlockOSThread()
	}
}
