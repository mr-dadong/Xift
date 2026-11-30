//go:build windows

package platform

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleWindow = modKernel32.NewProc("GetConsoleWindow")
	modUser32            = windows.NewLazySystemDLL("user32.dll")
	procShowWindow       = modUser32.NewProc("ShowWindow")
)

const swHide = 0

// HideConsoleIfShell hides the current console window when the process was
// launched by a desktop shell (double-click). Terminal launches are untouched,
// and processes without a console are a no-op.
func HideConsoleIfShell() {
	if !ShouldHideConsole(parentProcessName()) {
		return
	}
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(hwnd, swHide)
}

// parentProcessName resolves the executable name of the current process's
// parent through a Toolhelp32 snapshot.
func parentProcessName() string {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(snapshot)

	self := windows.GetCurrentProcessId()
	parentPID := findParentPID(snapshot, self)
	if parentPID == 0 {
		return ""
	}
	return findProcessName(snapshot, parentPID)
}

func findParentPID(snapshot windows.Handle, self uint32) uint32 {
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return 0
	}
	for {
		if entry.ProcessID == self {
			return entry.ParentProcessID
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			return 0
		}
	}
}

func findProcessName(snapshot windows.Handle, pid uint32) string {
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return ""
	}
	for {
		if entry.ProcessID == pid {
			return windows.UTF16ToString(entry.ExeFile[:])
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			return ""
		}
	}
}
