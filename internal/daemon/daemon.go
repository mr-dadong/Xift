package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
)

// Config configures the Core Daemon query service.
type Config struct {
	DataDir  string
	Endpoint string
	// AllowedClientSID optionally authorizes one Windows user SID in addition
	// to the daemon's own SID when running as the LocalSystem read-only service.
	AllowedClientSID string
	// AllowLocalShutdown 允许认证过的同用户客户端在模式切换时请求关停。
	AllowLocalShutdown bool
	// BlockCacheBytes caps the shared Tier 2 block cache; zero selects the
	// 128 MB default.
	BlockCacheBytes int64
	ServerOptions   ipc.ServerOptions
	// L2 optionally enables the whitelisted content index. Nil disables it.
	L2 *L2Config
	// Watch optionally enables live kernel-event delivery. Nil disables it.
	Watch *WatchConfig
	// FirstScan optionally builds the initial index in the background. Nil or
	// disabled keeps the static index only.
	FirstScan *FirstScanConfig
	// OnL2Ready is optionally invoked once the content index is open.
	OnL2Ready func(*L2Pipeline)
	// OnHealError is optionally invoked when repairing persisted volume root
	// names failed. The daemon keeps starting either way.
	OnHealError func(error)
	// OnReady is optionally invoked once the IPC listener is bound and accepting connections.
	OnReady func(endpoint string)
}

// Run opens the index directory read-only for user files, binds the per-user IPC endpoint,
// and serves viewport RPC queries until ctx is canceled. On cancellation it gracefully
// closes all client connections, releases all sessions, and closes the index.
func Run(ctx context.Context, cfg Config) error {
	if cfg.AllowLocalShutdown {
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		cfg.ServerOptions.OnShutdown = cancel
		ctx = runCtx
	}
	dataDir := cfg.DataDir
	if dataDir == "" {
		dataDir = storage.DefaultDataDir()
	}

	// Acquire the single-instance IPC endpoint first so a duplicate Daemon fails fast
	// without opening the active Daemon's index directory.
	ln, err := ipc.ListenWithOptions(ipc.ListenOptions{
		Endpoint:         cfg.Endpoint,
		AllowedClientSID: cfg.AllowedClientSID,
	})
	if err != nil {
		return err
	}

	store, err := storage.Open(dataDir, storage.Options{BlockCacheBytes: cfg.BlockCacheBytes})
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("daemon: open index %q: %w", dataDir, err)
	}
	defer store.Close()

	// The marker is what lets the next start tell "clean stop" from "killed",
	// and what kind of cursor each volume left behind.
	runPath := runStatePath(dataDir)
	prev, prevErr := loadRunState(runPath)
	prevUnusable := prevErr != nil && !errors.Is(prevErr, errNoRunState)
	var runMark *runState
	var watch *liveWatch

	// The catch-up plan is computed before the content index opens: it is the only
	// thing that knows which volumes could not be resumed, and that decides which
	// whitelisted roots still need a validation pass.
	var plan map[uint16]catchUpPlan
	var validation ValidationPolicy
	if cfg.Watch != nil {
		var mark *runState
		plan, mark = prepareCatchUp(cfg.Watch, prev, prevUnusable, store, dataDir, time.Now(), cfg.OnHealError)
		runMark = mark
		validation.WatchedVolumes = make([]string, 0, len(cfg.Watch.Volumes))
		for _, vol := range cfg.Watch.Volumes {
			validation.WatchedVolumes = append(validation.WatchedVolumes, vol.RootPath)
			if plan[vol.VolID].Stale != "" {
				validation.StaleVolumes = append(validation.StaleVolumes, vol.RootPath)
			}
		}
	} else {
		// No watcher means no staleness signal and no event replay: every root is
		// validated, which is what the zero-value policy already says.
		validation.All = true
	}

	var l2p *L2Pipeline
	if cfg.L2 != nil {
		var err error
		l2cfg := *cfg.L2
		l2cfg.Validation = validation
		l2p, err = OpenL2Pipeline(ctx, dataDir, store, l2cfg)
		if err != nil {
			_ = ln.Close()
			return err
		}
		defer l2p.Close()
		if cfg.OnL2Ready != nil {
			cfg.OnL2Ready(l2p)
		}
	}

	// Heal persisted volume root names before anything reads a path: an index
	// built by an older Windows build stored `D:\` as the root node name, which
	// makes every rebuilt path carry a doubled separator. Renaming in place
	// keeps the node graph intact, so no rescan is needed. A failure only logs;
	// it must never keep the daemon from serving.
	if err := healVolumeRootNamesAtStartup(store); err != nil && cfg.OnHealError != nil {
		cfg.OnHealError(err)
	}

	// An index built before the self-exclusion rule existed still lists the
	// daemon's own data dir; clear it once so queries stop returning the index's
	// internal files. A compliant index writes nothing.
	if err := purgeSelfDataDirAtStartup(store, dataDir); err != nil && cfg.OnHealError != nil {
		cfg.OnHealError(err)
	}

	// Decide and start the first scan before live watch: the trigger reads the
	// engine's live count, and a watch batch landing in between could otherwise
	// make the scan skip with an incomplete index.
	var first *firstScan
	if cfg.FirstScan != nil && cfg.FirstScan.Enabled {
		first = newFirstScan(*cfg.FirstScan, store, dataDir)
		first.start(ctx)
		defer first.Close()
	}

	// Stop the watchers and record a clean stop before anything else is torn
	// down. Order matters twice over: the watch fans batches out to L2, so it has
	// to be gone before the pipeline closes, and phase=clean only means "no batch
	// was still in flight" once the watchers have stopped. Durability of those
	// batches is the WAL's job, not this file's.
	defer func() {
		if watch != nil {
			watch.Close()
		}
		if runMark == nil {
			return
		}
		if err := markRunStateClean(runPath, runMark, store.VolumeCursor, time.Now()); err != nil && cfg.OnHealError != nil {
			// A marker we could not rewrite leaves phase=running, which the next
			// start reads as "unproven" - the safe direction.
			cfg.OnHealError(err)
		}
	}()

	if cfg.Watch != nil {
		wc := *cfg.Watch
		wc.CatchUp = plan
		watch, err = startLiveWatch(ctx, store, wc, l2p)
		if err != nil {
			_ = ln.Close()
			return err
		}
	}

	indexDir := filepath.Join(dataDir, "index")
	frecencyStore, err := query.OpenFrecencyStore(filepath.Join(indexDir, "frecency.db"), query.FrecencyOptions{})
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("daemon: open frecency store: %w", err)
	}
	defer frecencyStore.Close()

	rulesPath := filepath.Join(indexDir, "rules.json")
	ruleEng := filter.DefaultRuleEngine()
	if err := ruleEng.LoadUserRules(rulesPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		// Log-free graceful degradation: keep defaults if rules file cannot be loaded.
		ruleEng = filter.DefaultRuleEngine()
	}
	pruner := filter.NewPruner(ruleEng, nil)

	qeOpts := []query.EngineOption{query.WithFrecency(frecencyStore)}
	if l2p != nil {
		qeOpts = append(qeOpts, query.WithContentSearcher(l2p))
	}
	qe := query.NewEngine(store, qeOpts...)
	backendOpts := []ipc.QueryBackendOption{
		ipc.WithFrecencyStore(frecencyStore),
		ipc.WithPruner(pruner, rulesPath),
	}
	if l2p != nil {
		backendOpts = append(backendOpts, ipc.WithL2Service(l2p))
	}
	if watch != nil {
		backendOpts = append(backendOpts, ipc.WithWatchService(watch))
	}
	if first != nil {
		backendOpts = append(backendOpts, ipc.WithIndexService(first))
	}
	backend := ipc.NewQueryBackend(store, qe, backendOpts...)
	srv := ipc.NewServer(backend, cfg.ServerOptions)

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ln)
	}()

	if cfg.OnReady != nil {
		cfg.OnReady(ln.Addr())
	}

	select {
	case err := <-serveErrCh:
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		<-serveErrCh
		return nil
	}
}
