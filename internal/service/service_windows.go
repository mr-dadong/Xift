//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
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

// QueryStatus 以只读权限查询 Windows 服务管理器。
func QueryStatus() (StatusInfo, error) {
	info, _, err := queryStatus("")
	return info, err
}

// QueryEndpointStatus 只返回接管了指定用户端点的服务状态。
func QueryEndpointStatus(endpoint string) (StatusInfo, error) {
	if endpoint == "" {
		sid, err := CurrentUserSID()
		if err != nil {
			return StatusInfo{}, err
		}
		endpoint = EndpointForUserSID(sid)
	}
	info, _, err := queryStatus(endpoint)
	return info, err
}

// RunningProcessID 返回 SCM 记录的 Xift 服务进程，供普通客户端验证管道身份。
func RunningProcessID() (uint32, error) {
	info, pid, err := queryStatus("")
	if !info.Running {
		return 0, err
	}
	return pid, err
}

func queryStatus(endpoint string) (StatusInfo, uint32, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return StatusInfo{}, 0, err
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		return StatusInfo{}, 0, err
	}
	access := uint32(windows.SERVICE_QUERY_STATUS)
	if endpoint != "" {
		access |= windows.SERVICE_QUERY_CONFIG
	}
	handle, err := windows.OpenService(scm, name, access)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return StatusInfo{State: StateNotInstalled}, 0, nil
	}
	if err != nil {
		return StatusInfo{}, 0, err
	}
	s := &mgr.Service{Handle: handle}
	defer s.Close()
	if endpoint != "" {
		cfg, err := s.Config()
		if err != nil {
			return StatusInfo{}, 0, err
		}
		registeredEndpoint, err := configuredEndpoint(cfg.BinaryPathName)
		if err != nil {
			return StatusInfo{}, 0, err
		}
		if !strings.EqualFold(registeredEndpoint, endpoint) {
			return StatusInfo{State: StateNotInstalled}, 0, nil
		}
	}
	status, err := s.Query()
	if err != nil {
		return StatusInfo{}, 0, err
	}
	info := StatusInfo{State: StateStopped, Installed: true}
	switch status.State {
	case svc.StartPending:
		info.State = StateStarting
	case svc.Running:
		info.State, info.Running = StateRunning, true
	}
	return info, status.ProcessId, nil
}

// Install registers (or updates) XiftIndexService with Windows SCM and starts it.
// Requires Administrator privileges.
func Install(cfg InstallConfig, releaseEndpoint func(context.Context, string) error) (result error) {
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
	if cfg.UserSID == "" {
		cfg.UserSID, err = CurrentUserSID()
		if err != nil {
			return err
		}
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = EndpointForUserSID(cfg.UserSID)
	}
	const localPipePrefix = `\\.\pipe\`
	if !strings.HasPrefix(strings.ToLower(cfg.Endpoint), localPipePrefix) || len(cfg.Endpoint) == len(localPipePrefix) {
		return errors.New("service: expected a local Windows named pipe endpoint")
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service: connect SCM (administrator privileges required): %w", err)
	}
	defer m.Disconnect()

	args := BuildDaemonArgs(cfg)
	s, err := m.OpenService(Name)
	created := errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST)
	if created {
		s, err = m.CreateService(Name, absExe, mgr.Config{
			StartType:   mgr.StartAutomatic,
			DisplayName: DisplayName,
			Description: Description,
		}, args...)
	}
	if err != nil {
		return fmt.Errorf("service: register %s: %w", Name, err)
	}
	defer s.Close()
	var previous *mgr.Config
	var wasRunning bool
	defer func() {
		if result == nil || (!created && previous == nil) {
			return
		}
		// 交接失败时恢复注册前的状态，避免托盘被失败的服务注册长期挡住。
		if err := stopAndWait(s, serviceTransitionTimeout); err != nil {
			result = errors.Join(result, err)
			return
		}
		if created {
			result = errors.Join(result, s.Delete())
			return
		}
		if err := s.UpdateConfig(*previous); err != nil {
			result = errors.Join(result, err)
			return
		}
		if wasRunning {
			result = errors.Join(result, s.Start())
		}
	}()

	if !created {
		current, err := s.Config()
		if err != nil {
			return err
		}
		registeredEndpoint, err := configuredEndpoint(current.BinaryPathName)
		if err != nil {
			return err
		}
		if !strings.EqualFold(registeredEndpoint, cfg.Endpoint) {
			return errors.New("service: XiftIndexService is registered for a different endpoint")
		}
		status, err := s.Query()
		if err != nil {
			return err
		}
		if err := stopAndWait(s, serviceTransitionTimeout); err != nil {
			return err
		}
		original := current
		previous = &original
		wasRunning = status.State == svc.Running
		current.StartType = mgr.StartAutomatic
		current.BinaryPathName = windows.ComposeCommandLine(append([]string{absExe}, args...))
		if err := s.UpdateConfig(current); err != nil {
			return fmt.Errorf("service: update configuration: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), serviceTransitionTimeout)
	defer cancel()
	if err := releaseEndpoint(ctx, cfg.Endpoint); err != nil {
		return fmt.Errorf("service: release ordinary daemon: %w", err)
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("service: start %s: %w", Name, err)
	}
	return waitForServiceRunning(s)
}

const serviceTransitionTimeout = 20 * time.Second

func waitForServiceRunning(s *mgr.Service) error {
	deadline := time.Now().Add(serviceTransitionTimeout)
	for time.Now().Before(deadline) {
		status, err := s.Query()
		if err != nil {
			return err
		}
		switch status.State {
		case svc.Running:
			return nil
		case svc.Stopped:
			return errors.New("service: XiftIndexService stopped before its index became available")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("service: timed out waiting for the index to become available")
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
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("service: open %s: %w", Name, err)
	}
	defer s.Close()

	if err := stopAndWait(s, serviceTransitionTimeout); err != nil {
		return err
	}
	return s.Delete()
}

func stopAndWait(s *mgr.Service, timeout time.Duration) error {
	status, err := s.Query()
	if err != nil {
		return err
	}
	if status.State == svc.Stopped {
		return nil
	}
	if status.State != svc.StopPending {
		_, err := s.Control(svc.Stop)
		if err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return err
		}
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := s.Query()
		if err != nil {
			return err
		}
		if status.State == svc.Stopped {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("service: timed out waiting for stop")
}

func configuredEndpoint(commandLine string) (string, error) {
	args, err := windows.DecomposeCommandLine(commandLine)
	if err != nil {
		return "", err
	}
	// 服务注册参数由 BuildDaemonArgs 生成，端点按独立参数写入。
	for i := 3; i+1 < len(args); i += 2 {
		if args[i] == "--endpoint" {
			return args[i+1], nil
		}
	}
	return "", errors.New("service: registered daemon has no endpoint")
}

type scmHandler struct {
	parent context.Context
	run    func(context.Context, func()) error
	errCh  chan error
}

func (h *scmHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(h.parent)
	defer cancel()

	// 服务进程已创建时先报告启动中，等 Daemon 的 IPC 真正就绪后再报告运行。
	current := svc.Status{State: svc.StartPending, WaitHint: uint32(serviceTransitionTimeout.Milliseconds())}
	changes <- current
	ready := make(chan struct{})
	var readySignal <-chan struct{} = ready
	done := make(chan error, 1)
	go func() {
		done <- h.run(ctx, func() { close(ready) })
	}()

	for {
		select {
		case <-readySignal:
			readySignal = nil
			current = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			changes <- current
		case err := <-done:
			h.errCh <- err
			if err != nil {
				return true, 1
			}
			return false, 0
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				changes <- current
			case svc.Stop, svc.Shutdown:
				readySignal = nil
				current = svc.Status{State: svc.StopPending, WaitHint: uint32(serviceTransitionTimeout.Milliseconds())}
				changes <- current
				cancel()
			}
		}
	}
}

// RunAsService 让 Windows SCM 管理 Daemon 的就绪和关停。
func RunAsService(ctx context.Context, run func(context.Context, func()) error) error {
	isSvc, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isSvc {
		return run(ctx, func() {})
	}
	h := &scmHandler{parent: ctx, run: run, errCh: make(chan error, 1)}
	if err := svc.Run(Name, h); err != nil {
		return err
	}
	return <-h.errCh
}
