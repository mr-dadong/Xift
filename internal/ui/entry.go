package ui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/mr-dadong/Xift/internal/daemon"
	"github.com/mr-dadong/Xift/internal/indexprogress"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/ui/desktop"
	"github.com/mr-dadong/Xift/internal/ui/platform"
	"github.com/mr-dadong/Xift/internal/ui/settings"
	"github.com/mr-dadong/Xift/internal/version"
)

// requestSingleInstanceLock is the tray host's single-instance gate. Tests
// replace it to assert the lock boundary without touching the OS.
var requestSingleInstanceLock = func() bool { return mygo.App.RequestSingleInstanceLock() }

// trayRunner runs the zero-GPU tray supervisor. Tests replace it to assert
// dispatch without creating a tray icon.
var trayRunner = runTraySupervisor

// workerRunner runs the GPU window worker. Tests replace it to assert dispatch
// without creating a window.
var workerRunner = runWindowWorker

// RunMain runs the `xift ui` role of the unified binary and returns a process
// exit code. It owns the three-path dispatch that used to live in
// cmd/xift-ui/main.go:
//
//   - --version short-circuits before any lock, window or GPU initialization;
//   - -window-worker runs the GPU render subprocess and MUST bypass the
//     single-instance lock (it is spawned by the tray host that holds it);
//   - the default path is the tray supervisor, which holds the lock.
func RunMain(args []string, stdout, stderr io.Writer) int {
	var (
		endpoint     string
		startMode    string
		idleReclaim  time.Duration
		windowWorker bool
		showVersion  bool
	)
	fs := flag.NewFlagSet("xift ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&endpoint, "endpoint", "", "local Daemon IPC endpoint override (default: per-user endpoint)")
	fs.StringVar(&startMode, "mode", "launcher", "initial window mode: launcher, explorer, or tray")
	fs.DurationVar(&idleReclaim, "idle-reclaim", desktop.DefaultIdleReclaimDelay, "idle hidden duration before releasing window GPU resources")
	fs.BoolVar(&windowWorker, "window-worker", false, "internal mode: run GPU window worker controlled by tray supervisor")
	fs.BoolVar(&showVersion, "version", false, "print build version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if showVersion {
		version.Print(stdout, "xift")
		return 0
	}

	if windowWorker {
		return workerRunner(endpoint, stdout, stderr)
	}
	return trayRunner(endpoint, startMode, idleReclaim, stdout, stderr)
}

// runTraySupervisor runs the zero-GPU tray and global-hotkey host process.
// It never creates a MyGo GPU window directly; instead it spawns an on-demand
// window worker subprocess and terminates it after 30s hidden so the OS reclaims
// 100% of graphics driver memory.
func runTraySupervisor(endpoint, startMode string, idleReclaim time.Duration, stdout, stderr io.Writer) int {
	if !requestSingleInstanceLock() {
		fmt.Fprintln(stderr, "xift ui: another instance is already running")
		return 0
	}

	mygo.App.OnWindowAllClosed(func() {})

	adapter := platform.NewAdapter()
	dataDir := storage.DefaultDataDir()
	daemonProbe := desktop.NewIPCDaemonProbe(endpoint)
	daemonSupervisor := desktop.NewDaemonSupervisor(desktop.DaemonSupervisorConfig{
		Probe: daemonProbe,
		Spawn: desktop.NewInProcessDaemonSpawner(func(ctx context.Context) error {
			return daemon.RunDefault(ctx, daemon.DefaultOptions{
				DataDir:         dataDir,
				Endpoint:        endpoint,
				EnableWatch:     true,
				EnableFirstScan: true,
				OnHealError: func(err error) {
					log.Printf("xift ui: daemon index root name heal: %v", err)
				},
			})
		}),
		OnError: func(err error) {
			log.Printf("xift ui: daemon supervisor: %v", err)
		},
	})

	var fastBuildBusy atomic.Bool
	var supervisor *desktop.TraySupervisor
	runFastIndexFlow := func() {
		if !fastBuildBusy.CompareAndSwap(false, true) {
			return
		}
		defer fastBuildBusy.Store(false)

		supervisor.SetFastIndexState(true, "")
		// The elevated child is launched through ShellExecuteExW (runas), which
		// gives us no stdio, and the daemon that normally reports index.status
		// is paused below. So the child publishes progress to a file and we
		// republish it to the window worker while waiting for it to exit.
		progressPath := filepath.Join(dataDir, indexprogress.FileName)
		indexprogress.Remove(progressPath)
		pollDone := make(chan struct{})
		go func() {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-pollDone:
					return
				case <-ticker.C:
				}
				if p, err := indexprogress.Read(progressPath); err == nil {
					supervisor.SetFastIndexProgress(&p)
				}
			}
		}()
		// Release the data directory lock cleanly before the one-shot elevated
		// `xift index --rebuild` process writes the new MFT index.
		daemonSupervisor.Pause()
		err := desktop.RunElevatedIndex(dataDir, progressPath)
		close(pollDone)
		indexprogress.Remove(progressPath)
		// Publish the flag change before clearing the progress snapshot, so the
		// worker never renders a frame where the build is done but the fast card
		// still owns the anchor. The daemon restart happens right after; the
		// worker keeps dial failures quiet for a bounded start grace meanwhile.
		if err != nil {
			log.Printf("xift ui: elevated fast index: %v (falling back to normal mode)", err)
			supervisor.SetFastIndexState(false, err.Error())
		} else {
			supervisor.SetFastIndexState(false, "")
		}
		supervisor.SetFastIndexProgress(nil)
		daemonSupervisor.Start(context.Background())
	}

	// deleteIndexFlow drops the on-disk index and re-opens the first-run choice,
	// so a delete always ends in "you decide how to rebuild" rather than a
	// silent re-scan. It only removes state this app created.
	deleteIndexFlow := func() {
		if !fastBuildBusy.CompareAndSwap(false, true) {
			return
		}
		defer fastBuildBusy.Store(false)
		daemonSupervisor.Pause()
		supervisor.SetFastIndexState(false, "")
		if err := daemon.PurgeLocalIndex(dataDir); err != nil {
			log.Printf("xift ui: delete index: %v", err)
			supervisor.SetFastIndexState(false, "删除索引失败："+err.Error())
		}
		supervisor.SetFirstScanPrompt(true)
	}

	supervisor = desktop.NewTraySupervisor(desktop.TraySupervisorConfig{
		IdleDelay: idleReclaim,
		Spawner:   desktop.NewSelfExecWorkerSpawner(endpoint),
		OnError: func(err error) {
			log.Printf("xift ui: window worker error: %v", err)
		},
		// The settings page lives in the worker; the host owns the OS binding.
		HotkeyBinder: desktop.NewAdapterHotkeyBinder(adapter),
		HotkeyStore:  desktop.NewFileSettingsStore(),
		SettingsDir:  dataDir,
		ThemeSink: func(mode string) {
			mygo.Theme.SetSource(themeSourceForMode(mode))
		},
		OnFirstScanChoice: func(mode string) {
			if mode == "fast" {
				runFastIndexFlow()
				return
			}
			daemonSupervisor.Start(context.Background())
		},
		OnFastRebuild: runFastIndexFlow,
		OnDeleteIndex: deleteIndexFlow,
	})

	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		supervisor.ShowMain()
	})

	mygo.App.OnQuit(func() {
		daemonSupervisor.Quit()
		supervisor.Quit()
		adapter.Close()
	})

	mygo.App.WhenReady(func() {
		// On a fresh Windows launch with no cached index and no external daemon
		// running, prompt the user before starting the initial scan so they can
		// choose a one-shot UAC MFT build (exits immediately) or normal mode.
		trayOnly := strings.EqualFold(strings.TrimSpace(startMode), "tray") ||
			strings.EqualFold(strings.TrimSpace(startMode), "hidden")
		needFirstScanPrompt := false
		if !trayOnly && desktop.SupportsElevatedIndex() && !hasIndexCache(dataDir) {
			probeCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			err := daemonProbe(probeCtx)
			cancel()
			if err != nil {
				needFirstScanPrompt = true
			}
		}
		if needFirstScanPrompt {
			supervisor.SetFirstScanPrompt(true)
		} else {
			daemonSupervisor.Start(context.Background())
		}

		// The tray host owns the OS hotkey, so it applies the persisted value
		// before Start registers anything.
		loaded, _, loadErr := settings.Load(dataDir)
		if loadErr != nil {
			log.Printf("xift ui: settings: %v (using defaults)", loadErr)
		}
		initialHotkey := loaded.Hotkey
		adapter.SetInitialHotkey(initialHotkey)
		mygo.Theme.SetSource(themeSourceForMode(loaded.Theme))

		st := adapter.Start(platform.Callbacks{
			OnShowMain: func() {
				supervisor.ShowMain()
			},
			OnQuit: func() {
				daemonSupervisor.Quit()
				supervisor.Quit()
				adapter.Close()
				mygo.App.Quit()
			},
			OnWarningsChanged: func(warnings []string) {
				supervisor.SetWarnings(warnings)
			},
			OnHotkeyChanged: func(acc string) {
				supervisor.SetHotkey(acc)
			},
		})
		if len(st.Warnings) > 0 {
			supervisor.SetWarnings(st.Warnings)
			for _, w := range st.Warnings {
				log.Printf("xift ui: %s", w)
			}
		}

		switch strings.ToLower(strings.TrimSpace(startMode)) {
		case "tray", "hidden":
			// Stay resident in the tray with zero GPU initialization.
		default:
			supervisor.ShowMain()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Printf("xift ui: %v", err)
		return 1
	}
	return 0
}

// runWindowWorker runs the on-demand MyGo GPU window subprocess controlled over stdin/stdout.
func runWindowWorker(endpoint string, stdout, stderr io.Writer) int {
	mygo.App.OnWindowAllClosed(func() {})

	var outMu sync.Mutex
	emit := func(evt desktop.WorkerEvent) {
		outMu.Lock()
		defer outMu.Unlock()
		_ = desktop.WriteJSONLine(stdout, evt)
	}

	adapter := platform.NewAdapter()
	host := desktop.NewMyGoWindowHost()
	app := desktop.NewApp(desktop.AppConfig{
		Host:   host,
		Opener: adapter,
		Dial:   desktop.NewIPCDialer(endpoint, "xift-ui"),
		// Idle reclamation is owned by the tray supervisor, which terminates this worker.
		IdleDelay: 24 * time.Hour,
		OnQueryChanged: func(text string) {
			emit(desktop.WorkerEvent{Evt: "query", Query: text})
		},
		OnHidden: func() {
			emit(desktop.WorkerEvent{Evt: "hidden"})
		},
	})

	// The worker owns the settings page but not the OS binding: it loads the
	// persisted value and asks the tray host to rebind.
	settingsDir := storage.DefaultDataDir()
	app.LoadSettings(settingsDir, desktop.NewFileSettingsStore(), nil)
	mygo.Theme.SetSource(themeSourceForMode(app.ThemeMode()))
	app.SetThemeRequester(func(mode string) {
		emit(desktop.WorkerEvent{Evt: "theme", Theme: mode})
	})
	app.SetHotkeyRequester(func(acc string) (string, error) {
		// The tray host owns the OS bind; emit a request and let the host answer
		// with a set-hotkey command. Validation already happened above.
		emit(desktop.WorkerEvent{Evt: "set-hotkey-request", Hotkey: acc})
		return acc, nil
	})
	app.SetFirstScanChoiceHandler(func(mode string) {
		emit(desktop.WorkerEvent{Evt: "first-scan-choice", Mode: mode})
	})
	app.SetFastRebuildHandler(func() {
		emit(desktop.WorkerEvent{Evt: "rebuild-index-fast"})
	})
	app.SetDeleteIndexHandler(func() {
		emit(desktop.WorkerEvent{Evt: "delete-index"})
	})

	mygo.App.OnQuit(func() {
		app.Quit()
		st := host.GPUStats()
		emit(desktop.WorkerEvent{
			Evt:       "gpu",
			PID:       os.Getpid(),
			Created:   st.Created,
			Destroyed: st.Destroyed,
			Live:      st.Live,
		})
	})

	mygo.App.WhenReady(func() {
		emit(desktop.WorkerEvent{Evt: "ready", PID: os.Getpid()})

		go func() {
			sc := bufio.NewScanner(os.Stdin)
			sc.Buffer(make([]byte, 0, 4096), 256*1024)
			for sc.Scan() {
				var cmd desktop.WorkerCommand
				if err := json.Unmarshal(sc.Bytes(), &cmd); err != nil {
					continue
				}
				c := cmd
				switch c.Cmd {
				case "show":
					mygo.RunOnMain(func() {
						if len(c.Warnings) > 0 {
							app.SetShortcutWarnings(c.Warnings)
						}
						if c.Query != "" {
							app.SetQueryInput(c.Query)
						}
						if c.FastIndexRunning || c.Error != "" {
							app.SetFastIndexState(c.FastIndexRunning, c.Error)
						}
						if c.FastProgress != nil {
							app.SetFastIndexProgress(c.FastProgress)
						}
						if c.PromptFirstScan {
							app.SetFirstScanPrompt(true)
						}
						if c.Mode == "tray" {
							app.Hide()
						} else {
							app.ShowMain()
						}
					})
				case "first-scan-prompt":
					mygo.RunOnMain(func() {
						app.SetFirstScanPrompt(c.PromptFirstScan)
					})
				case "first-scan-state":
					mygo.RunOnMain(func() {
						app.SetFastIndexState(c.FastIndexRunning, c.Error)
						app.SetFastIndexProgress(c.FastProgress)
					})
				case "hide":
					mygo.RunOnMain(func() {
						app.Hide()
					})
				case "warnings":
					mygo.RunOnMain(func() {
						app.SetShortcutWarnings(c.Warnings)
					})
				case "quit":
					mygo.RunOnMain(func() {
						app.Quit()
						mygo.App.Quit()
					})
					return
				}
			}
			// Parent supervisor closed stdin or exited: terminate cleanly to avoid orphan processes.
			mygo.RunOnMain(func() {
				app.Quit()
				mygo.App.Quit()
			})
		}()
	})

	if err := mygo.App.Run(); err != nil {
		fmt.Fprintf(stderr, "xift ui: %v\n", err)
		return 1
	}
	return 0
}

// hasIndexCache reports whether dataDir already contains a persisted index
// MANIFEST, distinguishing a fresh first launch from subsequent starts.
func hasIndexCache(dataDir string) bool {
	return daemon.HasLocalIndex(dataDir)
}
