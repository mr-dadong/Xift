//go:build windows

package platform

import (
	"os"
	"syscall"
)

var (
	modKernel32Attach = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole = modKernel32Attach.NewProc("AttachConsole")
	procGetFileType   = modKernel32Attach.NewProc("GetFileType")
)

const (
	attachParentProcess = 0xFFFFFFFF // ATTACH_PARENT_PROCESS
	fileTypeDisk        = 0x0001
	fileTypeChar        = 0x0002
	fileTypePipe        = 0x0003
)

// platformConsoleOps returns the real Windows console operations.
func platformConsoleOps() consoleOps {
	return consoleOps{
		KindOf: func() StdHandleKind {
			// Classify by stdout: it is the stream results go to. A pipe means
			// the parent already owns the channel and must keep it; a disk
			// handle or character device both try the console and keep the
			// inherited handle as a fallback.
			if os.Stdout == nil {
				return StdHandleInvalid
			}
			kind, _, err := procGetFileType.Call(os.Stdout.Fd())
			if err != nil {
				return StdHandleInvalid
			}
			switch kind {
			case fileTypePipe:
				return StdHandlePipe
			case fileTypeDisk:
				return StdHandleFile
			case fileTypeChar:
				return StdHandleConsole
			default:
				return StdHandleInvalid
			}
		},
		AttachParent: func() error {
			ret, _, err := procAttachConsole.Call(attachParentProcess)
			if ret == 0 {
				if err == nil || err == syscall.Errno(0) {
					return syscall.EINVAL
				}
				return err
			}
			return nil
		},
		ConsoleFiles: func() (stdout, stderr *os.File) {
			out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
			if err != nil {
				return nil, nil
			}
			errFile, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
			if err != nil {
				return out, nil
			}
			return out, errFile
		},
	}
}
