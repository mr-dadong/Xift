package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/mr-dadong/Xift/internal/ipc"
)

const (
	defaultDaemonProbeTimeout = 300 * time.Millisecond
	defaultDaemonRetryBase    = time.Second
	defaultDaemonRetryMax     = 30 * time.Second
)

// DaemonProcess abstracts a daemon child process for deterministic testing.
type DaemonProcess interface {
	PID() int
	Wait() error
	Kill() error
}

// DaemonSpawner launches a daemon child process.
type DaemonSpawner func() (DaemonProcess, error)

// DaemonProbe reports whether a live daemon owns the local endpoint.
type DaemonProbe func(ctx context.Context) error

// DaemonSupervisorConfig configures the tray host's daemon supervision.
type DaemonSupervisorConfig struct {
	// ServiceOwnsEndpoint 在 Windows 判断系统服务是否已接管该端点。
	ServiceOwnsEndpoint func() (bool, error)
	Probe               DaemonProbe
	Spawn               DaemonSpawner
	ProbeTimeout        time.Duration
	RetryBase           time.Duration
	RetryMax            time.Duration
	OnError             func(error)
}

// DaemonSupervisorStats reports daemon supervision state and counters.
type DaemonSupervisorStats struct {
	Adopted    bool
	ChildAlive bool
	ChildPID   int
	Spawned    uint64
	Exited     uint64
}

// DaemonSupervisor keeps a local daemon available: it adopts an already
// listening daemon, otherwise spawns `xift daemon` and restarts it with
// exponential backoff when it exits unexpectedly. Quit terminates only the
// child this process spawned.
type DaemonSupervisor struct {
	cfg DaemonSupervisorConfig

	mu       sync.Mutex
	started  bool
	quitting bool
	adopted  bool
	child    DaemonProcess
	spawned  uint64
	exited   uint64
	cancel   context.CancelFunc
	done     chan struct{}
}

// NewDaemonSupervisor constructs a supervisor with safe defaults.
func NewDaemonSupervisor(cfg DaemonSupervisorConfig) *DaemonSupervisor {
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = defaultDaemonProbeTimeout
	}
	if cfg.RetryBase <= 0 {
		cfg.RetryBase = defaultDaemonRetryBase
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = defaultDaemonRetryMax
	}
	return &DaemonSupervisor{cfg: cfg}
}

// Start begins supervision in the background. Repeated calls are no-ops.
func (s *DaemonSupervisor) Start(parent context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.started || s.quitting {
		s.mu.Unlock()
		return
	}
	s.started = true
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.done = make(chan struct{})
	s.mu.Unlock()

	go s.run(ctx)
}

func (s *DaemonSupervisor) run(ctx context.Context) {
	defer close(s.done)

	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}

		if s.cfg.Probe != nil {
			probeCtx, cancel := context.WithTimeout(ctx, s.cfg.ProbeTimeout)
			err := s.cfg.Probe(probeCtx)
			cancel()
			s.mu.Lock()
			s.adopted = err == nil
			s.mu.Unlock()
			if err == nil {
				if s.cfg.ServiceOwnsEndpoint == nil || !sleepContext(ctx, s.cfg.RetryBase) {
					return
				}
				continue
			}
		}
		if s.cfg.ServiceOwnsEndpoint != nil {
			managed, err := s.cfg.ServiceOwnsEndpoint()
			if err != nil {
				s.report(err)
			}
			// 安装器先注册再交接。服务已注册时，即使尚未连通也要留出端点。
			if managed || err != nil {
				if !sleepContext(ctx, s.cfg.RetryBase) {
					return
				}
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}

		proc, err := s.spawn()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.report(err)
			if !sleepContext(ctx, daemonRetryDelay(attempt, s.cfg.RetryBase, s.cfg.RetryMax)) {
				return
			}
			attempt++
			continue
		}

		waitErr := proc.Wait()
		s.clearChild(proc)
		if ctx.Err() != nil {
			return
		}
		if waitErr != nil {
			s.report(waitErr)
		}
		if !sleepContext(ctx, daemonRetryDelay(attempt, s.cfg.RetryBase, s.cfg.RetryMax)) {
			return
		}
		attempt++
	}
}

func (s *DaemonSupervisor) spawn() (DaemonProcess, error) {
	s.mu.Lock()
	quitting := s.quitting
	s.mu.Unlock()
	if quitting {
		return nil, context.Canceled
	}
	if s.cfg.Spawn == nil {
		return nil, errors.New("desktop: no daemon spawner configured")
	}
	proc, err := s.cfg.Spawn()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.quitting {
		s.mu.Unlock()
		_ = proc.Kill()
		return nil, context.Canceled
	}
	s.child = proc
	s.spawned++
	s.adopted = false
	s.mu.Unlock()
	return proc, nil
}

func (s *DaemonSupervisor) clearChild(proc DaemonProcess) {
	s.mu.Lock()
	if s.child == proc {
		s.child = nil
	}
	s.exited++
	s.mu.Unlock()
}

func (s *DaemonSupervisor) report(err error) {
	if err != nil && s.cfg.OnError != nil {
		s.cfg.OnError(err)
	}
}

// Quit stops supervision and terminates the daemon child this process spawned.
// An adopted daemon is never terminated. Safe to call more than once.
func (s *DaemonSupervisor) Quit() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.quitting = true
	cancel := s.cancel
	proc := s.child
	done := s.done
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if proc != nil {
		_ = proc.Kill()
	}
	if done != nil {
		<-done
	}
}

// Stats returns a daemon supervision snapshot.
func (s *DaemonSupervisor) Stats() DaemonSupervisorStats {
	if s == nil {
		return DaemonSupervisorStats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := DaemonSupervisorStats{
		Adopted: s.adopted,
		Spawned: s.spawned,
		Exited:  s.exited,
	}
	if s.child != nil {
		st.ChildAlive = true
		st.ChildPID = s.child.PID()
	}
	return st
}

// daemonRetryDelay returns base*2^attempt capped at max.
func daemonRetryDelay(attempt int, base, max time.Duration) time.Duration {
	if base <= 0 {
		base = defaultDaemonRetryBase
	}
	if max <= 0 {
		max = defaultDaemonRetryMax
	}
	if attempt < 0 {
		attempt = 0
	}
	d := base
	for i := 0; i < attempt; i++ {
		if d >= max {
			return max
		}
		d *= 2
	}
	if d > max {
		return max
	}
	return d
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// NewIPCDaemonProbe returns a probe that dials the local daemon endpoint and
// verifies it answers a status RPC.
func NewIPCDaemonProbe(endpoint string) DaemonProbe {
	return func(ctx context.Context) error {
		cli, err := ipc.Dial(ctx, endpoint)
		if err != nil {
			return err
		}
		defer cli.Close()
		_, err = cli.Status(ctx)
		return err
	}
}

type execDaemonProcess struct {
	cmd *exec.Cmd
}

func (p *execDaemonProcess) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *execDaemonProcess) Wait() error { return p.cmd.Wait() }

func (p *execDaemonProcess) Kill() error {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Kill()
	}
	return nil
}

// NewSelfExecDaemonSpawner returns a DaemonSpawner that launches the current
// xift executable in the `daemon` role with no console window.
func NewSelfExecDaemonSpawner(endpoint string) DaemonSpawner {
	return func() (DaemonProcess, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		args := []string{"daemon"}
		if endpoint != "" {
			args = append(args, "-endpoint", endpoint)
		}
		cmd := execCommand(exe, args...)
		configureChildProcess(cmd)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &execDaemonProcess{cmd: cmd}, nil
	}
}
