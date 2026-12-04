//go:build windows

package desktop

import (
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/service"
)

var (
	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW   = modShell32.NewProc("ShellExecuteW")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
)

type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       windows.Handle
}

// SupportsElevatedIndex reports whether this platform supports a one-shot
// UAC-elevated MFT index build that exits immediately upon completion.
func SupportsElevatedIndex() bool {
	return true
}

// RunElevatedIndex runs a one-shot elevated `xift index --rebuild` process via
// UAC (`ShellExecuteExW` with `runas`), waits until it finishes and exits, and
// returns any launch or exit failure. No persistent Windows service is installed.
//
// progressPath, when non-empty, is passed through so the child publishes live
// build progress there: elevation gives us no stdio handles, so a file is the
// only channel the desktop host can poll.
func RunElevatedIndex(dataDir, progressPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	args := []string{"index", "--rebuild"}
	if dataDir != "" {
		args = append(args, "--data-dir", quoteWindowsArg(dataDir))
	}
	if progressPath != "" {
		args = append(args, "--progress-file", quoteWindowsArg(progressPath))
	}
	return shellExecuteRunAsAndWait(exe, strings.Join(args, " "))
}

type windowsServiceBridge struct{}

func defaultServiceBridge() ServiceBridge {
	return windowsServiceBridge{}
}

func (windowsServiceBridge) Status() service.StatusInfo {
	info, err := service.QueryStatus()
	if err != nil {
		return service.StatusInfo{State: service.StateNotInstalled}
	}
	return info
}

func (windowsServiceBridge) CurrentUserSID() (string, error) {
	return service.CurrentUserSID()
}

func (windowsServiceBridge) InstallElevated(dataDir, userSID string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	args := []string{"service", "install"}
	if dataDir != "" {
		args = append(args, "--data-dir", quoteWindowsArg(dataDir))
	}
	if userSID != "" {
		args = append(args, "--user-sid", quoteWindowsArg(userSID))
	}
	return shellExecuteRunAs(exe, strings.Join(args, " "))
}

func (windowsServiceBridge) UninstallElevated() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	return shellExecuteRunAs(exe, "service uninstall")
}

func quoteWindowsArg(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func shellExecuteRunAs(exe, params string) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	// SW_HIDE = 0 so the elevated helper runs silently without flashing a console.
	r1, _, e1 := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		0,
		0,
	)
	if r1 <= 32 {
		if e1 != nil && e1 != windows.ERROR_SUCCESS {
			return fmt.Errorf("UAC 授权未完成或启动失败: %w", e1)
		}
		return fmt.Errorf("UAC 授权未完成或启动失败 (code %d)", r1)
	}
	return nil
}

func shellExecuteRunAsAndWait(exe, params string) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	info := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess | seeMaskNoAsync,
		lpVerb:       verbPtr,
		lpFile:       exePtr,
		lpParameters: paramsPtr,
		nShow:        0, // SW_HIDE
	}
	r1, _, e1 := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	if r1 == 0 {
		if e1 != nil && e1 != windows.ERROR_SUCCESS {
			return fmt.Errorf("UAC 授权已取消或启动失败: %w", e1)
		}
		return fmt.Errorf("UAC 授权已取消或启动失败")
	}
	if info.hProcess == 0 {
		return nil
	}
	defer windows.CloseHandle(info.hProcess)
	if _, err := windows.WaitForSingleObject(info.hProcess, windows.INFINITE); err != nil {
		return fmt.Errorf("等待极速索引进程失败: %w", err)
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &exitCode); err != nil {
		return fmt.Errorf("读取极速索引退出状态失败: %w", err)
	}
	if exitCode != 0 {
		return fmt.Errorf("极速索引进程异常退出 (exit code %d)", exitCode)
	}
	return nil
}
