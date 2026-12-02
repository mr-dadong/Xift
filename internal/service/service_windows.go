//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

var (
	modKernel32Svc                  = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeServerProcessId = modKernel32Svc.NewProc("GetNamedPipeServerProcessId")
)

// CurrentUserSID returns the Windows SID string of the current process user.
func CurrentUserSID() (string, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return "", fmt.Errorf("service: open process token: %w", err)
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("service: query token user: %w", err)
	}
	return tu.User.Sid.String(), nil
}

// QueryStatus inspects XiftIndexService using strictly read-only SCM access so
// unprivileged desktop UI and CLI users can query status without UAC.
func QueryStatus() (StatusInfo, error) {
	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return StatusInfo{}, fmt.Errorf("service: open SCM read-only: %w", err)
	}
	defer windows.CloseServiceHandle(hSCM)

	namePtr, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		return StatusInfo{}, err
	}
	hSvc, err := windows.OpenService(hSCM, namePtr, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return StatusInfo{State: StateNotInstalled}, nil
		}
		return StatusInfo{}, fmt.Errorf("service: open %s: %w", Name, err)
	}
	defer windows.CloseServiceHandle(hSvc)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(hSvc, &st); err != nil {
		return StatusInfo{}, fmt.Errorf("service: query status: %w", err)
	}
	info := StatusInfo{
		Installed: true,
		State:     StateStopped,
	}
	if st.CurrentState == windows.SERVICE_RUNNING || st.CurrentState == windows.SERVICE_START_PENDING {
		info.Running = true
		info.State = StateRunning
	}
	return info, nil
}

// Install registers (or updates) XiftIndexService with Windows SCM and starts it.
// Requires Administrator privileges.
func Install(cfg InstallConfig) error {
	exe := cfg.ExePath
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return fmt.Errorf("service: resolve executable: %w", err)
		}
	}
	absExe, err := filepath.Abs(exe)
	if err != nil {
		return fmt.Errorf("service: abs exe: %w", err)
	}
	cfg.ExePath = absExe

	if cfg.UserSID == "" {
		sid, err := CurrentUserSID()
		if err != nil {
			return err
		}
		cfg.UserSID = sid
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = EndpointForUserSID(cfg.UserSID)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service: connect SCM (administrator privileges required): %w", err)
	}
	defer m.Disconnect()

	args := BuildDaemonArgs(cfg)
	svcCfg := mgr.Config{
		StartType:   mgr.StartAutomatic,
		DisplayName: DisplayName,
		Description: Description,
	}

	s, err := m.OpenService(Name)
	if err == nil {
		// Service already exists: stop if running, update its binary/args, then start.
		_ = stopAndWait(s, 10*time.Second)
		s.Close()
		if s2, oErr := m.OpenService(Name); oErr == nil {
			if delErr := s2.Delete(); delErr != nil {
				s2.Close()
				return fmt.Errorf("service: recreate existing service: %w", delErr)
			}
			s2.Close()
			waitServiceDeleted(m, 5*time.Second)
		}
	}

	s, err = m.CreateService(Name, absExe, svcCfg, args...)
	if err != nil {
		return fmt.Errorf("service: create %s: %w", Name, err)
	}
	defer s.Close()

	// Release the per-user Named Pipe if an unprivileged `xift daemon` child is
	// currently holding it, otherwise the new LocalSystem service would hit
	// ErrEndpointInUse and exit immediately.
	stopCompetingPipeServer(cfg.Endpoint, 3*time.Second)

	if err := s.Start(); err != nil {
		return fmt.Errorf("service: start %s: %w", Name, err)
	}
	return nil
}

// stopCompetingPipeServer finds any existing local process listening on
// endpoint (typically the tray host's unprivileged daemon child) and stops it
// so the newly installed LocalSystem service can bind the same Named Pipe.
func stopCompetingPipeServer(endpoint string, timeout time.Duration) {
	if endpoint == "" {
		return
	}
	namePtr, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return
	}
	hPipe, err := windows.CreateFile(
		namePtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return
	}
	var pid uint32
	r1, _, _ := procGetNamedPipeServerProcessId.Call(uintptr(hPipe), uintptr(unsafe.Pointer(&pid)))
	_ = windows.CloseHandle(hPipe)
	if r1 == 0 || pid == 0 || int(pid) == os.Getpid() {
		return
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(hProc)
	_ = windows.TerminateProcess(hProc, 0)
	_, _ = windows.WaitForSingleObject(hProc, uint32(timeout.Milliseconds()))
}

// Uninstall stops and removes XiftIndexService from Windows SCM.
// Requires Administrator privileges.
func Uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service: connect SCM (administrator privileges required): %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(Name)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		return fmt.Errorf("service: open %s: %w", Name, err)
	}
	defer s.Close()

	_ = stopAndWait(s, 10*time.Second)
	if err := s.Delete(); err != nil {
		return fmt.Errorf("service: delete %s: %w", Name, err)
	}
	return nil
}

func stopAndWait(s *mgr.Service, timeout time.Duration) error {
	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return nil
	}
	_, err = s.Control(svc.Stop)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err != nil || st.State == svc.Stopped {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("service: timed out waiting for stop")
}

func waitServiceDeleted(m *mgr.Mgr, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s, err := m.OpenService(Name)
		if err != nil {
			return
		}
		s.Close()
		time.Sleep(100 * time.Millisecond)
	}
}

type scmHandler struct {
	parent context.Context
	run    func(context.Context) error
	errCh  chan error
}

func (h *scmHandler) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(h.parent)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- h.run(ctx)
	}()

	changes <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case err := <-done:
			changes <- svc.Status{State: svc.StopPending}
			h.errCh <- err
			changes <- svc.Status{State: svc.Stopped}
			if err != nil {
				return false, 1
			}
			return false, 0
		case req := <-r:
			switch req.Cmd {
			case svc.Interrogate:
				changes <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				err := <-done
				h.errCh <- err
				changes <- svc.Status{State: svc.Stopped}
				if err != nil {
					return false, 1
				}
				return false, 0
			}
		}
	}
}

// RunAsService runs fn under Windows SCM when launched by SCM, or directly
// in-process when invoked interactively (e.g. during development or tests).
func RunAsService(ctx context.Context, run func(context.Context) error) error {
	isSvc, err := svc.IsWindowsService()
	if err != nil || !isSvc {
		return run(ctx)
	}
	h := &scmHandler{
		parent: ctx,
		run:    run,
		errCh:  make(chan error, 1),
	}
	if err := svc.Run(Name, h); err != nil {
		return err
	}
	select {
	case err := <-h.errCh:
		return err
	default:
		return nil
	}
}
