package daemon

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/provider/platform"
	"github.com/mr-dadong/Xift/internal/service"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/version"
)

// newProvider opens the platform read-only scan provider. Tests replace it to
// exercise the unsupported-platform path.
var newProvider = func(pruner *filter.Pruner) (provider.FSProvider, error) {
	return platform.NewDefaultProvider(pruner, provider.Options{
		Workers:            scanWorkers(),
		DisableLowPriority: true,
	})
}

// scanWorkers picks the concurrency for daemon background scans. It defers to
// the provider's documented background policy (half the cores, clamped to
// [4,8]): on a 16-core box wall time is flat from 8 to 16 workers while process
// CPU nearly doubles, so the extra threads only steal CPU from the foreground
// UI. A scan the user explicitly starts (the one-shot elevated rebuild) can ask
// for more via `xift index --workers`.
func scanWorkers() int {
	return scanWorkersFor(runtime.GOMAXPROCS(0))
}

// scanWorkersFor is the testable form of scanWorkers with an explicit core count.
func scanWorkersFor(cores int) int {
	if cores < 1 {
		cores = 1
	}
	return provider.ResolveWorkersFor(0, cores)
}

// runDaemon starts the daemon server. Tests replace it to assert the assembled
// configuration without binding a real endpoint.
var runDaemon = Run

// DefaultOptions configures a daemon instance assembled with the same pruning
// rules, volume enumeration, live watch, and first-scan wiring as `xift daemon`.
type DefaultOptions struct {
	DataDir         string
	Endpoint        string
	EnableL2        bool
	EnableWatch     bool
	EnableFirstScan bool
	OnHealError     func(error)
}

// RunDefault builds the standard daemon configuration and runs the daemon
// until ctx is canceled.
func RunDefault(ctx context.Context, opts DefaultOptions) error {
	cfg, err := daemonConfig(ctx, opts.DataDir, opts.Endpoint, opts.EnableL2, opts.EnableWatch, opts.EnableFirstScan)
	if err != nil {
		return err
	}
	cfg.OnHealError = opts.OnHealError
	return runDaemon(ctx, cfg)
}

// RunMain runs the `xift daemon` role of the unified binary and returns a
// process exit code. It owns the daemon flag surface, the configuration
// assembly and the signal-driven startup, so the top-level CLI can route
// `xift daemon [flags]` here without duplicating any of it.
func RunMain(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var (
		dataDir     string
		endpoint    string
		allowSID    string
		runService  bool
		enableL2    bool
		enableWatch bool
		enableFirst bool
		showVersion bool
	)
	fs := flag.NewFlagSet("xift daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dataDir, "data-dir", storage.DefaultDataDir(), "index data directory")
	fs.StringVar(&endpoint, "endpoint", "", "IPC endpoint override (default: per-user local endpoint)")
	fs.StringVar(&allowSID, "allow-sid", "", "authorize one Windows user SID when running as the LocalSystem service")
	fs.BoolVar(&runService, "service", false, "run under the Windows Service Control Manager")
	fs.BoolVar(&enableL2, "l2", false, "enable the whitelisted L2 content index")
	fs.BoolVar(&enableWatch, "watch", true, "deliver live kernel file events to the index")
	fs.BoolVar(&enableFirst, "first-scan", true, "build the initial index in the background when it is empty")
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

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := daemonConfig(ctx, dataDir, endpoint, enableL2, enableWatch, enableFirst)
	if err != nil {
		fmt.Fprintf(stderr, "xift daemon: %v\n", err)
		return 1
	}
	cfg.AllowedClientSID = allowSID
	// A failed root-name heal is reported, not fatal: the index still serves.
	cfg.OnHealError = func(err error) {
		fmt.Fprintf(stderr, "xift daemon: index root name heal: %v\n", err)
	}
	execFn := func(runCtx context.Context) error {
		return runDaemon(runCtx, cfg)
	}
	if runService {
		if err := service.RunAsService(ctx, execFn); err != nil {
			fmt.Fprintf(stderr, "xift daemon: %v\n", err)
			return 1
		}
		return 0
	}
	if err := execFn(ctx); err != nil {
		fmt.Fprintf(stderr, "xift daemon: %v\n", err)
		return 1
	}
	return 0
}

// daemonConfig assembles the daemon configuration. When L2 is enabled it loads
// the same pruning rules as `xift index`, enumerates volumes, and wires the
// content-index scanner; otherwise no provider is created and no user file is
// touched.
func daemonConfig(ctx context.Context, dataDir, endpoint string, enableL2, enableWatch, enableFirstScan bool) (Config, error) {
	cfg := Config{DataDir: dataDir, Endpoint: endpoint}
	if !enableL2 && !enableWatch && !enableFirstScan {
		return cfg, nil
	}
	if dataDir == "" {
		dataDir = storage.DefaultDataDir()
		cfg.DataDir = dataDir
	}
	rules := filter.DefaultRuleEngine()
	rulesPath := filepath.Join(dataDir, "index", "rules.json")
	if err := rules.LoadUserRules(rulesPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("load pruning rules: %w", err)
	}
	// The daemon's own data directory must never be indexed: Wal/MANIFEST writes
	// would otherwise feed themselves back as live events. The rule is derived
	// from the configured data dir once the volumes are known, below.
	pruner := filter.NewPruner(rules, nil)
	prov, err := newProvider(pruner)
	if err != nil {
		if enableL2 {
			return Config{}, fmt.Errorf("initialize platform provider: %w", err)
		}
		// Watch-only installs keep serving the static index when the platform
		// has no native provider.
		cfg.Watch = &WatchConfig{Enabled: false}
		return cfg, nil
	}
	vols, err := prov.EnumerateVolumes(ctx)
	if err != nil {
		if enableL2 {
			return Config{}, fmt.Errorf("enumerate volumes: %w", err)
		}
		cfg.Watch = &WatchConfig{Enabled: false}
		return cfg, nil
	}
	if err := installSelfDataDirRules(rules, dataDir, vols); err != nil {
		return Config{}, err
	}
	if enableL2 {
		cfg.L2 = BuildL2ConfigFromVolumes(prov, vols)
	}
	if enableWatch {
		cfg.Watch = &WatchConfig{Provider: prov, Volumes: vols, Enabled: true, Pruner: pruner}
	}
	if enableFirstScan {
		cfg.FirstScan = &FirstScanConfig{Provider: prov, Volumes: vols, Enabled: true, ScanWorkers: scanWorkers()}
	}
	return cfg, nil
}

// installSelfDataDirRules adds the hard-exclusion rule for the daemon's own data
// directory to rules. The rule is derived per volume and never persisted, so a
// relocated --data-dir does not leave a stale exclusion behind in rules.json.
func installSelfDataDirRules(rules *filter.RuleEngine, dataDir string, vols []provider.VolumeInfo) error {
	if rules == nil {
		return nil
	}
	roots := make(map[uint16]string, len(vols))
	for _, vol := range vols {
		roots[vol.VolID] = vol.RootPath
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	for _, rule := range filter.SelfDataDirRules(abs, roots) {
		if err := rules.AddUserRule(rule); err != nil {
			return fmt.Errorf("install self data dir rule: %w", err)
		}
	}
	return nil
}
