package desktop

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/mr-dadong/Xift/internal/indexprogress"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// WorkerProcess abstracts a running window-worker subprocess for deterministic testing.
type WorkerProcess interface {
	PID() int
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Wait() error
	Kill() error
}

// WorkerSpawner launches a fresh window-worker subprocess for the requested initial mode.
type WorkerSpawner func(mode WindowMode) (WorkerProcess, error)

// TraySupervisorConfig configures the zero-GPU tray host supervisor.
type TraySupervisorConfig struct {
	IdleDelay time.Duration
	Clock     Clock
	Spawner   WorkerSpawner
	OnError   func(err error)
	// HotkeyBinder rebinds the OS shortcut when the settings page requests it.
	// A nil binder reports the request as unsupported rather than pretending.
	HotkeyBinder HotkeyBinder
	// HotkeyStore persists a successfully rebound shortcut.
	HotkeyStore SettingsStore
	// SettingsDir is where HotkeyStore writes.
	SettingsDir string
	// ThemeSink applies an appearance the worker switched to, so the tray
	// host can hand it to the OS appearance source.
	ThemeSink func(mode string)
	// OnFirstScanChoice is invoked when the user chooses "fast" or "normal" in
	// the first-run indexing choice modal.
	OnFirstScanChoice func(mode string)
	// OnFastRebuild is invoked when the user triggers a one-shot elevated MFT
	// rebuild from Settings -> Index.
	OnFastRebuild func()
	// OnDeleteIndex is invoked when the user confirms deleting the local index.
	OnDeleteIndex func()
}

// SupervisorStats reports worker subprocess lifecycle counters and current PID.
type SupervisorStats struct {
	ActiveMode     WindowMode
	WorkerAlive    bool
	WorkerPID      int
	WorkersSpawned uint64
	WorkersExited  uint64
}

type workerHandle struct {
	proc    WorkerProcess
	stdin   io.WriteCloser
	stdinMu sync.Mutex
	closed  bool
	done    chan struct{}
}

func (h *workerHandle) writeCmd(cmd WorkerCommand) error {
	if h == nil || h.stdin == nil {
		return io.ErrClosedPipe
	}
	h.stdinMu.Lock()
	defer h.stdinMu.Unlock()
	if h.closed {
		return io.ErrClosedPipe
	}
	return WriteJSONLine(h.stdin, cmd)
}

func (h *workerHandle) sendQuitAndClose() {
	if h == nil || h.stdin == nil {
		return
	}
	h.stdinMu.Lock()
	if !h.closed {
		_ = WriteJSONLine(h.stdin, WorkerCommand{Cmd: "quit"})
		_ = h.stdin.Close()
		h.closed = true
	}
	h.stdinMu.Unlock()
}

// TraySupervisor runs inside the zero-GPU tray host process. It owns the 30-second
// idle reclamation Lifecycle, retains the user's latest query text across worker
// restarts, and terminates the GPU worker subprocess on reclamation so the OS
// reclaims 100% of graphics driver memory.
type TraySupervisor struct {
	spawner           WorkerSpawner
	onError           func(error)
	hotkeyBinder      HotkeyBinder
	hotkeyStore       SettingsStore
	settingsDir       string
	themeSink         func(mode string)
	onFirstScanChoice func(mode string)
	onFastRebuild     func()
	onDeleteIndex     func()
	lifecycle         *Lifecycle

	mu                sync.Mutex
	worker            *workerHandle
	retainedQuery     string
	warnings          []string
	promptFirstScan   bool
	fastIndexRunning  bool
	fastIndexError    string
	fastIndexProgress *indexprogress.Progress
	workersSpawned    uint64
	workersExited     uint64
}

// NewTraySupervisor constructs a TraySupervisor that manages on-demand window workers.
func NewTraySupervisor(cfg TraySupervisorConfig) *TraySupervisor {
	s := &TraySupervisor{
		spawner:           cfg.Spawner,
		onError:           cfg.OnError,
		hotkeyBinder:      cfg.HotkeyBinder,
		hotkeyStore:       cfg.HotkeyStore,
		settingsDir:       cfg.SettingsDir,
		themeSink:         cfg.ThemeSink,
		onFirstScanChoice: cfg.OnFirstScanChoice,
		onFastRebuild:     cfg.OnFastRebuild,
		onDeleteIndex:     cfg.OnDeleteIndex,
	}

	s.lifecycle = NewLifecycle(LifecycleConfig{
		IdleDelay: cfg.IdleDelay,
		Clock:     cfg.Clock,
		Callbacks: ResourceCallbacks{
			OnShowWindow: func(mode WindowMode, recreated bool) {
				s.handleShow(mode, recreated)
			},
			OnHideWindow: func(mode WindowMode) {
				s.handleHide()
			},
			OnReclaimResources: func() {
				s.stopWorker()
			},
		},
	})

	return s
}

// ShowMain displays or focuses the single main window.
func (s *TraySupervisor) ShowMain() {
	s.lifecycle.Show(ModeMain)
}

// Hide hides the active window and arms the 30-second idle worker reclamation timer.
func (s *TraySupervisor) Hide() {
	s.lifecycle.Hide()
}

// Quit stops timers and shuts down any live window worker subprocess.
func (s *TraySupervisor) Quit() {
	s.lifecycle.Quit()
}

// ActiveMode returns the currently visible window mode.
func (s *TraySupervisor) ActiveMode() WindowMode {
	return s.lifecycle.ActiveMode()
}

// RetainedQuery returns the latest query text retained across hide/reclaim cycles.
func (s *TraySupervisor) RetainedQuery() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retainedQuery
}

// SetHotkey asks the live worker to rebind, so its settings page reflects the
// binding the tray host owns.
func (s *TraySupervisor) SetHotkey(acc string) {
	s.mu.Lock()
	h := s.worker
	s.mu.Unlock()
	if h != nil {
		_ = h.writeCmd(WorkerCommand{Cmd: "set-hotkey", Hotkey: acc})
	}
}

// handleHotkeyRequest rebinds, persists, and answers the worker.
//
// The worker validated the combination already; a failed bind must leave the
// previous binding in place, so nothing is persisted until Bind succeeds.
func (s *TraySupervisor) handleHotkeyRequest(h *workerHandle, acc string) {
	if s.hotkeyBinder == nil {
		_ = h.writeCmd(WorkerCommand{Cmd: "set-hotkey", Hotkey: acc, Error: "当前平台不支持修改快捷键"})
		return
	}
	if err := s.hotkeyBinder.Bind(acc); err != nil {
		_ = h.writeCmd(WorkerCommand{Cmd: "set-hotkey", Hotkey: acc, Error: err.Error()})
		return
	}
	if s.hotkeyStore != nil && s.settingsDir != "" {
		if err := s.hotkeyStore.Update(s.settingsDir, func(cur *settings.Settings) error {
			cur.Hotkey = acc
			return nil
		}); err != nil {
			// The binding works for this session; report the persistence failure.
			_ = h.writeCmd(WorkerCommand{Cmd: "set-hotkey", Hotkey: acc, Error: "已生效但保存失败: " + err.Error()})
			return
		}
	}
	_ = h.writeCmd(WorkerCommand{Cmd: "set-hotkey", Hotkey: acc})
}

// SetWarnings updates platform shortcut/tray warnings and pushes them to any live worker.
func (s *TraySupervisor) SetWarnings(warnings []string) {
	s.mu.Lock()
	s.warnings = append([]string(nil), warnings...)
	h := s.worker
	ws := append([]string(nil), s.warnings...)
	s.mu.Unlock()

	if h != nil {
		_ = h.writeCmd(WorkerCommand{Cmd: "warnings", Warnings: ws})
	}
}

// Stats returns a snapshot of worker process lifecycle state.
func (s *TraySupervisor) Stats() SupervisorStats {
	// Read lifecycle state before acquiring s.mu to preserve strict lock ordering
	// (Lifecycle.mu -> TraySupervisor.mu) and avoid AB-BA deadlocks.
	activeMode := s.lifecycle.ActiveMode()

	s.mu.Lock()
	defer s.mu.Unlock()
	pid := 0
	if s.worker != nil && s.worker.proc != nil {
		pid = s.worker.proc.PID()
	}
	return SupervisorStats{
		ActiveMode:     activeMode,
		WorkerAlive:    s.worker != nil,
		WorkerPID:      pid,
		WorkersSpawned: s.workersSpawned,
		WorkersExited:  s.workersExited,
	}
}

func (s *TraySupervisor) handleShow(mode WindowMode, recreated bool) {
	s.mu.Lock()
	h := s.worker
	query := s.retainedQuery
	warnings := append([]string(nil), s.warnings...)
	s.mu.Unlock()

	if recreated && h != nil {
		s.stopWorker()
		h = nil
	}

	spawned := false
	if h == nil {
		var err error
		h, err = s.spawnWorker(mode)
		if err != nil {
			if s.onError != nil {
				s.onError(err)
			}
			return
		}
		spawned = true
	}

	// Only restore retainedQuery when spawning a fresh worker; an already-running
	// worker owns the authoritative live query text and must not be clobbered by an
	// older asynchronous stdout snapshot.
	showQuery := ""
	if spawned {
		showQuery = query
	}

	s.mu.Lock()
	promptFirst := s.promptFirstScan
	fastRunning := s.fastIndexRunning
	fastErr := s.fastIndexError
	fastProg := s.fastIndexProgress
	s.mu.Unlock()

	if err := h.writeCmd(WorkerCommand{
		Cmd:              "show",
		Mode:             mode.String(),
		Query:            showQuery,
		Warnings:         warnings,
		PromptFirstScan:  promptFirst,
		FastIndexRunning: fastRunning,
		Error:            fastErr,
		FastProgress:     fastProg,
	}); err != nil {
		// Worker pipe broke; respawn once cleanly and restore retainedQuery.
		s.stopWorker()
		h2, serr := s.spawnWorker(mode)
		if serr != nil {
			if s.onError != nil {
				s.onError(serr)
			}
			return
		}
		s.mu.Lock()
		latestQuery := s.retainedQuery
		latestWarnings := append([]string(nil), s.warnings...)
		promptFirst = s.promptFirstScan
		fastRunning = s.fastIndexRunning
		fastErr = s.fastIndexError
		fastProg = s.fastIndexProgress
		s.mu.Unlock()
		_ = h2.writeCmd(WorkerCommand{
			Cmd:              "show",
			Mode:             mode.String(),
			Query:            latestQuery,
			Warnings:         latestWarnings,
			PromptFirstScan:  promptFirst,
			FastIndexRunning: fastRunning,
			Error:            fastErr,
			FastProgress:     fastProg,
		})
	}
}

// SetFirstScanPrompt toggles the first-run indexing choice prompt and forwards
// it to any running window worker.
func (s *TraySupervisor) SetFirstScanPrompt(open bool) {
	s.mu.Lock()
	s.promptFirstScan = open
	h := s.worker
	s.mu.Unlock()
	if h != nil {
		_ = h.writeCmd(WorkerCommand{Cmd: "first-scan-prompt", PromptFirstScan: open})
	}
}

// SetFastIndexState updates the one-shot elevated MFT index build indicator on
// the tray supervisor and any active window worker.
func (s *TraySupervisor) SetFastIndexState(running bool, errMsg string) {
	s.mu.Lock()
	s.fastIndexRunning = running
	s.fastIndexError = errMsg
	if running {
		s.promptFirstScan = false
	}
	h := s.worker
	progress := s.fastIndexProgress
	s.mu.Unlock()
	if h != nil {
		_ = h.writeCmd(WorkerCommand{
			Cmd:              "first-scan-state",
			FastIndexRunning: running,
			Error:            errMsg,
			FastProgress:     progress,
		})
	}
}

// SetFastIndexProgress republishes the elevated build's live progress to any
// active window worker. A nil progress clears it (build finished or aborted).
func (s *TraySupervisor) SetFastIndexProgress(p *indexprogress.Progress) {
	s.mu.Lock()
	s.fastIndexProgress = p
	running := s.fastIndexRunning
	errMsg := s.fastIndexError
	h := s.worker
	s.mu.Unlock()
	if h == nil {
		return
	}
	_ = h.writeCmd(WorkerCommand{
		Cmd:              "first-scan-state",
		FastIndexRunning: running,
		Error:            errMsg,
		FastProgress:     p,
	})
}

func (s *TraySupervisor) handleHide() {
	s.mu.Lock()
	h := s.worker
	s.mu.Unlock()
	if h != nil {
		_ = h.writeCmd(WorkerCommand{Cmd: "hide"})
	}
}

func (s *TraySupervisor) spawnWorker(mode WindowMode) (*workerHandle, error) {
	if s.spawner == nil {
		return nil, io.ErrClosedPipe
	}
	proc, err := s.spawner(mode)
	if err != nil {
		return nil, err
	}

	h := &workerHandle{
		proc:  proc,
		stdin: proc.Stdin(),
		done:  make(chan struct{}),
	}
	s.mu.Lock()
	s.worker = h
	s.workersSpawned++
	s.mu.Unlock()

	go s.monitorWorker(h)
	return h, nil
}

func (s *TraySupervisor) monitorWorker(h *workerHandle) {
	defer close(h.done)

	sc := bufio.NewScanner(h.proc.Stdout())
	sc.Buffer(make([]byte, 0, 4096), 256*1024)
	for sc.Scan() {
		var evt WorkerEvent
		if err := unmarshalJSONLine(sc.Bytes(), &evt); err != nil {
			continue
		}
		switch evt.Evt {
		case "query":
			s.mu.Lock()
			s.retainedQuery = evt.Query
			s.mu.Unlock()
		case "hidden":
			// Dispatch asynchronously so monitorWorker never blocks on Lifecycle.mu
			// while stopWorker waits for h.done under Lifecycle.mu.
			go s.lifecycle.Hide()
		case "theme":
			if s.themeSink != nil {
				s.themeSink(evt.Theme)
			}
		case "set-hotkey-request":
			// Rebinding must not run on the worker's stdout scanner: it touches
			// the OS and may block.
			go s.handleHotkeyRequest(h, evt.Hotkey)
		case "first-scan-choice":
			s.mu.Lock()
			s.promptFirstScan = false
			cb := s.onFirstScanChoice
			s.mu.Unlock()
			if cb != nil {
				go cb(evt.Mode)
			}
		case "rebuild-index-fast":
			if s.onFastRebuild != nil {
				go s.onFastRebuild()
			}
		case "delete-index":
			// Deletes a multi-hundred-file index tree: never on the scanner.
			if s.onDeleteIndex != nil {
				go s.onDeleteIndex()
			}
		}
	}

	_ = h.proc.Wait()

	s.mu.Lock()
	if s.worker == h {
		s.worker = nil
	}
	s.workersExited++
	s.mu.Unlock()
}

func (s *TraySupervisor) stopWorker() {
	s.mu.Lock()
	h := s.worker
	s.worker = nil
	s.mu.Unlock()

	if h == nil {
		return
	}

	h.sendQuitAndClose()

	if h.done != nil {
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
			_ = h.proc.Kill()
			<-h.done
		}
	}
}

type execWorkerProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

func (p *execWorkerProc) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *execWorkerProc) Stdin() io.WriteCloser { return p.stdin }
func (p *execWorkerProc) Stdout() io.ReadCloser { return p.stdout }
func (p *execWorkerProc) Wait() error           { return p.cmd.Wait() }
func (p *execWorkerProc) Kill() error {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Kill()
	}
	return nil
}

// execCommand builds the window-worker subprocess. Tests replace it to assert
// the respawn arguments without launching a GPU window.
var execCommand = exec.Command

// NewSelfExecWorkerSpawner returns a WorkerSpawner that launches the current xift
// executable in the `ui -window-worker` role with stdin/stdout JSON-line control
// pipes.
func NewSelfExecWorkerSpawner(endpoint string) WorkerSpawner {
	return func(mode WindowMode) (WorkerProcess, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		args := []string{"ui", "-window-worker", "-mode", mode.String()}
		if endpoint != "" {
			args = append(args, "-endpoint", endpoint)
		}
		cmd := execCommand(exe, args...)
		configureChildProcess(cmd)
		cmd.Stderr = os.Stderr
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			_ = stdin.Close()
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		return &execWorkerProc{cmd: cmd, stdin: stdin, stdout: stdout}, nil
	}
}
