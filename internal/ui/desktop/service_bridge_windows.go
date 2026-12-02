//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/service"
)

var procShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

type windowsServiceBridge struct{ endpoint string }

func defaultServiceBridge(endpoint string) ServiceBridge {
	return windowsServiceBridge{endpoint: endpoint}
}

func (b windowsServiceBridge) Status() service.StatusInfo {
	info, err := service.QueryEndpointStatus(b.endpoint)
	if err != nil {
		return service.StatusInfo{State: service.StateUnknown}
	}
	return info
}

func (windowsServiceBridge) CurrentUserSID() (string, error) {
	return service.CurrentUserSID()
}

func (b windowsServiceBridge) InstallElevated(dataDir, userSID string) error {
	args := []string{"service", "install", "--data-dir", dataDir, "--user-sid", userSID}
	if b.endpoint != "" {
		args = append(args, "--endpoint", b.endpoint)
	}
	return shellExecuteRunAs(args)
}

func (windowsServiceBridge) UninstallElevated() error {
	return shellExecuteRunAs([]string{"service", "uninstall"})
}

// shellExecuteInfo 对应 Windows SHELLEXECUTEINFOW，保留提权进程的句柄以获取退出结果。
type shellExecuteInfo struct {
	size, mask uint32
	window     windows.Handle
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instance   windows.Handle
	itemIDList uintptr
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

func shellExecuteRunAs(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	parameters, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return err
	}
	const (
		keepProcessHandle  = 0x40
		waitForShellLaunch = 0x100
	)
	info := shellExecuteInfo{
		mask: keepProcessHandle | waitForShellLaunch, verb: verb, file: file, parameters: parameters,
	}
	info.size = uint32(unsafe.Sizeof(info))
	result, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	if result == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return errors.New("已取消管理员授权")
		}
		return fmt.Errorf("无法启动提权命令: %w", callErr)
	}
	if info.process == 0 {
		return errors.New("无法获取提权命令的执行结果")
	}
	defer windows.CloseHandle(info.process)
	const waitMilliseconds = 120_000
	event, err := windows.WaitForSingleObject(info.process, waitMilliseconds)
	if err != nil {
		return err
	}
	if event != windows.WAIT_OBJECT_0 {
		return errors.New("等待索引模式切换超时")
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(info.process, &exitCode); err != nil {
		return err
	}
	if exitCode != 0 {
		return fmt.Errorf("索引模式切换失败（退出码 %d）", exitCode)
	}
	return nil
}
