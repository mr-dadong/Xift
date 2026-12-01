//go:build windows

package provider

import (
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

// TestRealSetThreadPriorityBackgroundMode exercises the real Win32 call so the
// P/Invoke wiring is proven on an actual Windows host, not only against the test
// seam. Windows accepts the background pseudo-priority on any thread handle.
func TestRealSetThreadPriorityBackgroundMode(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread := uintptr(windows.CurrentThread())

	if err := realSetThreadPriority(thread, threadModeBackgroundBegin); err != nil {
		t.Fatalf("enter background mode: %v", err)
	}
	if err := realSetThreadPriority(thread, threadModeBackgroundEnd); err != nil {
		t.Fatalf("exit background mode: %v", err)
	}
}
