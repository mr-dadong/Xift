//go:build windows

package ipc

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/service"
)

var (
	modKernel32Pipe                 = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeClientProcessId = modKernel32Pipe.NewProc("GetNamedPipeClientProcessId")
	procGetNamedPipeServerProcessId = modKernel32Pipe.NewProc("GetNamedPipeServerProcessId")
)

// getNamedPipeServerPID is the seam tests use to reproduce the narrow window
// where a server instance vanishes between CreateFile and the identity check.
// Production always calls the real API.
var getNamedPipeServerPID = func(pipe windows.Handle) (uint32, error) {
	var pid uint32
	r1, _, e1 := procGetNamedPipeServerProcessId.Call(uintptr(pipe), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return 0, e1
	}
	return pid, nil
}

func currentProcessUserSID() (string, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return "", fmt.Errorf("ipc: open current process token: %w", err)
	}
	defer tok.Close()

	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("ipc: query current token user: %w", err)
	}
	return tu.User.Sid.String(), nil
}

func processUserSID(pid uint32) (string, error) {
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", fmt.Errorf("ipc: open peer process %d: %w", pid, err)
	}
	defer windows.CloseHandle(hProc)

	var tok windows.Token
	if err := windows.OpenProcessToken(hProc, windows.TOKEN_QUERY, &tok); err != nil {
		return "", fmt.Errorf("ipc: open peer process %d token: %w", pid, err)
	}
	defer tok.Close()

	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("ipc: query peer process %d token user: %w", pid, err)
	}
	return tu.User.Sid.String(), nil
}

func namedPipeClientSID(pipe windows.Handle) (string, error) {
	var pid uint32
	r1, _, e1 := procGetNamedPipeClientProcessId.Call(uintptr(pipe), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return "", fmt.Errorf("ipc: GetNamedPipeClientProcessId: %w", e1)
	}
	return processUserSID(pid)
}

var registeredWindowsServicePID = service.RunningProcessID

func namedPipeServerSID(pipe windows.Handle) (string, error) {
	pid, err := getNamedPipeServerPID(pipe)
	if err != nil {
		return "", fmt.Errorf("ipc: GetNamedPipeServerProcessId: %w", err)
	}
	// 从已连接的管道读取所有者。普通用户可以查询这个句柄，无需访问系统进程的令牌。
	sd, err := windows.GetSecurityInfo(pipe, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", fmt.Errorf("ipc: query pipe owner: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return "", fmt.Errorf("ipc: read pipe owner: %w", err)
	}
	if owner == nil {
		return "", ErrPeerIdentityMismatch
	}
	if owner.String() != windowsLocalSystemSID {
		return processUserSID(pid)
	}
	// 管道所有者和已连接实例的 PID 必须同时匹配 Xift 的系统服务。
	servicePID, err := registeredWindowsServicePID()
	if err != nil {
		return "", fmt.Errorf("ipc: query Xift service process: %w", err)
	}
	if servicePID == 0 || pid != servicePID {
		return "", ErrPeerIdentityMismatch
	}
	return windowsLocalSystemSID, nil
}

const windowsLocalSystemSID = "S-1-5-18"

// forbiddenBroadSIDs are well-known group SIDs that must never be granted
// access via AllowedClientSID (Everyone, Anonymous, Authenticated Users, Users).
var forbiddenBroadSIDs = map[string]bool{
	"S-1-1-0":      true, // Everyone (WD)
	"S-1-5-7":      true, // Anonymous (AN)
	"S-1-5-11":     true, // Authenticated Users (AU)
	"S-1-5-32-545": true, // Builtin Users (BU)
}

// validateAllowedClientSID verifies that sidStr is a syntactically valid
// Windows SID and not a broad group principal.
func validateAllowedClientSID(sidStr string) error {
	if sidStr == "" {
		return nil
	}
	if forbiddenBroadSIDs[sidStr] {
		return fmt.Errorf("ipc: broad group SID %q is forbidden for AllowedClientSID", sidStr)
	}
	sid, err := windows.StringToSid(sidStr)
	if err != nil || sid == nil {
		return fmt.Errorf("ipc: invalid AllowedClientSID %q: %w", sidStr, err)
	}
	// Canonicalize and re-check against forbidden broad SIDs.
	canon := sid.String()
	if forbiddenBroadSIDs[canon] {
		return fmt.Errorf("ipc: broad group SID %q is forbidden for AllowedClientSID", canon)
	}
	return nil
}

func sameUserSecurityDescriptor(sidStr string) (*windows.SECURITY_DESCRIPTOR, *windows.SecurityAttributes, error) {
	return pipeSecurityDescriptor(sidStr, "")
}

// pipeSecurityDescriptor builds a protected DACL granting Generic All to
// ownerSID and, when allowedClientSID is set and distinct, Generic Read+Write
// exclusively to that single authorized user SID.
func pipeSecurityDescriptor(ownerSID, allowedClientSID string) (*windows.SECURITY_DESCRIPTOR, *windows.SecurityAttributes, error) {
	if err := validateAllowedClientSID(allowedClientSID); err != nil {
		return nil, nil, err
	}
	sddl := fmt.Sprintf("O:%sD:P(A;;GA;;;%s)", ownerSID, ownerSID)
	if allowedClientSID != "" && allowedClientSID != ownerSID {
		sddl = fmt.Sprintf("O:%sD:P(A;;GA;;;%s)(A;;GRGW;;;%s)", ownerSID, ownerSID, allowedClientSID)
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, nil, fmt.Errorf("ipc: SecurityDescriptorFromString: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	return sd, sa, nil
}

// verifyWindowsClientSID checks a connecting client SID on Windows: either the
// same user as the listener, or the single explicitly authorized client SID.
func verifyWindowsClientSID(peerSID, selfSID, allowedClientSID string, custom func(peerID, selfID string) error) error {
	if custom != nil {
		return custom(peerSID, selfSID)
	}
	if peerSID == "" || selfSID == "" {
		return ErrPeerIdentityMismatch
	}
	if peerSID == selfSID {
		return nil
	}
	if allowedClientSID != "" && peerSID == allowedClientSID {
		return nil
	}
	return ErrPeerIdentityMismatch
}

// verifyWindowsServerSID checks the listening daemon SID from a Windows client:
// either the client's own user SID or the LocalSystem service SID (S-1-5-18),
// which cannot be spoofed by an unprivileged user.
func verifyWindowsServerSID(serverSID, selfSID string, custom func(peerID, selfID string) error) error {
	if custom != nil {
		return custom(serverSID, selfSID)
	}
	if serverSID == "" || selfSID == "" {
		return ErrPeerIdentityMismatch
	}
	if serverSID == selfSID || serverSID == windowsLocalSystemSID {
		return nil
	}
	return ErrPeerIdentityMismatch
}
