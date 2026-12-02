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
	modShell32        = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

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
