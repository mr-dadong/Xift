package desktop

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeDaemonProcess struct {
	pid    int
	waitCh chan error
	killed atomic.Bool
	once   sync.Once
}

func newFakeDaemonProcess(pid int) *fakeDaemonProcess {
	return &fakeDaemonProcess{pid: pid, waitCh: make(chan error, 1)}
}

func (p *fakeDaemonProcess) PID() int { return p.pid }

func (p *fakeDaemonProcess) Wait() error { return <-p.waitCh }

func (p *fakeDaemonProcess) Kill() error {
	p.killed.Store(true)
	p.signal(nil)
	return nil
}

func (p *fakeDaemonProcess) signal(err error) {
	p.once.Do(func() { p.waitCh <- err })
}

// TestDaemonSupervisorSpawnsWhenEndpointIdle verifies an unreachable endpoint
// spawns exactly one daemon child and Quit terminates that child.
func TestDaemonSupervisorSpawnsWhenEndpointIdle(t *testing.T) {
	proc := newFakeDaemonProcess(101)
	var spawns atomic.Int32
	sup := NewDaemonSupervisor(DaemonSupervisorConfig{
		Probe:     func(context.Context) error { return errors.New("no daemon") },
		Spawn:     func() (DaemonProcess, error) { spawns.Add(1); return proc, nil },
		RetryBase: 10 * time.Millisecond,
		RetryMax:  20 * time.Millisecond,
	})

	sup.Start(context.Background())
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().Spawned == 1 })
	time.Sleep(50 * time.Millisecond)

	st := sup.Stats()
	if st.Spawned != 1 || !st.ChildAlive || st.ChildPID != 101 {
		t.Fatalf("stats = %+v, want one live child PID 101", st)
	}

	sup.Quit()
	if !proc.killed.Load() {
		t.Fatal("Quit must terminate a daemon child this process spawned")
	}
	if sup.Stats().ChildAlive {
		t.Fatal("child still marked alive after Quit")
	}
}

// TestDaemonSupervisorAdoptsExistingDaemon verifies a reachable endpoint is
// adopted without spawning and Quit leaves the adopted process untouched.
func TestDaemonSupervisorAdoptsExistingDaemon(t *testing.T) {
	var spawns atomic.Int32
	sup := NewDaemonSupervisor(DaemonSupervisorConfig{
		Probe: func(context.Context) error { return nil },
		Spawn: func() (DaemonProcess, error) {
			spawns.Add(1)
			return newFakeDaemonProcess(202), nil
		},
	})

	sup.Start(context.Background())
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().Adopted })
	time.Sleep(30 * time.Millisecond)

	if spawns.Load() != 0 || sup.Stats().Spawned != 0 {
		t.Fatalf("spawns = %d (stats %+v), want none for an adopted daemon", spawns.Load(), sup.Stats())
	}
	sup.Quit()
	if spawns.Load() != 0 {
		t.Fatal("adopted daemon must not be replaced on Quit")
	}
}

// TestDaemonSupervisorReprobesAfterFailedSpawn verifies a daemon that starts
// listening between a failed spawn and the retry is adopted instead of spawning
// a duplicate.
func TestDaemonSupervisorReprobesAfterFailedSpawn(t *testing.T) {
	var probeCalls atomic.Int32
	var spawns atomic.Int32
	sup := NewDaemonSupervisor(DaemonSupervisorConfig{
		Probe: func(context.Context) error {
			if probeCalls.Add(1) == 1 {
				return errors.New("no daemon yet")
			}
			return nil
		},
		Spawn: func() (DaemonProcess, error) {
			spawns.Add(1)
			return nil, errors.New("spawn failed")
		},
		RetryBase: 5 * time.Millisecond,
		RetryMax:  10 * time.Millisecond,
	})

	sup.Start(context.Background())
	defer sup.Quit()
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().Adopted })
	time.Sleep(30 * time.Millisecond)

	st := sup.Stats()
	if st.Spawned != 0 {
		t.Fatalf("stats = %+v, want adoption without a spawned child", st)
	}
	if spawns.Load() != 1 {
		t.Fatalf("spawn attempts = %d, want exactly the one before the daemon appeared", spawns.Load())
	}
	if probeCalls.Load() < 2 {
		t.Fatalf("probe calls = %d, want a re-probe before the retry", probeCalls.Load())
	}
}

// TestDaemonSupervisorRestartsWithBackoff verifies an unexpectedly exited child
// is restarted after the configured backoff, and Quit stops the retry loop and
// terminates the live replacement.
func TestDaemonSupervisorRestartsWithBackoff(t *testing.T) {
	var mu sync.Mutex
	var spawnTimes []time.Time
	procs := make([]*fakeDaemonProcess, 0, 2)
	first := newFakeDaemonProcess(301)
	second := newFakeDaemonProcess(302)
	secondExit := make(chan struct{})

	sup := NewDaemonSupervisor(DaemonSupervisorConfig{
		Probe: func(context.Context) error { return errors.New("no daemon") },
		Spawn: func() (DaemonProcess, error) {
			mu.Lock()
			spawnTimes = append(spawnTimes, time.Now())
			n := len(spawnTimes)
			mu.Unlock()
			switch n {
			case 1:
				procs = append(procs, first)
				return first, nil
			default:
				procs = append(procs, second)
				return second, nil
			}
		},
		RetryBase: 30 * time.Millisecond,
		RetryMax:  60 * time.Millisecond,
	})

	sup.Start(context.Background())
	// First child exits immediately and unexpectedly.
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().Spawned == 1 })
	first.signal(errors.New("daemon crashed"))
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().Spawned >= 2 })

	mu.Lock()
	times := append([]time.Time(nil), spawnTimes...)
	mu.Unlock()
	if len(times) >= 2 {
		if gap := times[1].Sub(times[0]); gap < 20*time.Millisecond {
			t.Fatalf("restart gap = %v, want at least the 30ms backoff", gap)
		}
	}

	sup.Quit()
	if !second.killed.Load() {
		t.Fatal("Quit must terminate the live replacement child")
	}
	close(secondExit)
}

// TestDaemonRetryDelay verifies the 1s-to-30s exponential backoff schedule.
func TestDaemonRetryDelay(t *testing.T) {
	base, max := time.Second, 30*time.Second
	want := []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	for attempt, w := range want {
		if got := daemonRetryDelay(attempt, base, max); got != w {
			t.Fatalf("daemonRetryDelay(%d) = %v, want %v", attempt, got, w)
		}
	}
}

// TestInProcessDaemonSpawnerLifecycle verifies the in-process spawner runs the
// daemon in a goroutine with the current PID and shuts it down gracefully via
// context cancellation on Quit.
func TestInProcessDaemonSpawnerLifecycle(t *testing.T) {
	if _, err := NewInProcessDaemonSpawner(nil)(); err == nil {
		t.Fatal("nil runner must return an error")
	}

	started := make(chan struct{}, 1)
	canceled := atomic.Bool{}
	sup := NewDaemonSupervisor(DaemonSupervisorConfig{
		Probe: func(context.Context) error { return errors.New("no external daemon") },
		Spawn: NewInProcessDaemonSpawner(func(ctx context.Context) error {
			started <- struct{}{}
			<-ctx.Done()
			canceled.Store(true)
			return nil
		}),
		RetryBase: 10 * time.Millisecond,
		RetryMax:  20 * time.Millisecond,
	})

	sup.Start(context.Background())
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-process daemon to start")
	}
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().ChildAlive })

	st := sup.Stats()
	if st.Spawned != 1 || st.ChildPID != os.Getpid() {
		t.Fatalf("stats = %+v, want 1 in-process daemon with PID %d", st, os.Getpid())
	}

	sup.Quit()
	if !canceled.Load() {
		t.Fatal("Quit must cancel the in-process daemon context for graceful shutdown")
	}
	if sup.Stats().ChildAlive {
		t.Fatal("in-process daemon still marked alive after Quit")
	}
}

// TestDaemonSupervisorPauseAllowsRestart verifies Pause cleanly stops the
// in-process daemon and allows Start to launch a fresh instance afterwards.
func TestDaemonSupervisorPauseAllowsRestart(t *testing.T) {
	var runs atomic.Int32
	started := make(chan struct{}, 2)
	sup := NewDaemonSupervisor(DaemonSupervisorConfig{
		Probe: func(context.Context) error { return errors.New("no external daemon") },
		Spawn: NewInProcessDaemonSpawner(func(ctx context.Context) error {
			runs.Add(1)
			started <- struct{}{}
			<-ctx.Done()
			return nil
		}),
		RetryBase: 10 * time.Millisecond,
		RetryMax:  20 * time.Millisecond,
	})
	defer sup.Quit()

	sup.Start(context.Background())
	<-started
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().ChildAlive })

	sup.Pause()
	if sup.Stats().ChildAlive {
		t.Fatal("daemon still alive after Pause")
	}

	sup.Start(context.Background())
	<-started
	waitForCondition(t, 2*time.Second, func() bool { return sup.Stats().ChildAlive })
	if got := runs.Load(); got != 2 {
		t.Fatalf("runs = %d, want 2 after Pause + Start", got)
	}
}
