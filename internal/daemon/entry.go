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
	return platform.NewDefaultProvider(pruner, provider.Options{})
}

// scanWorkers is the concurrency the default provider will use, for status
// reporting. The provider resolves the same rule internally; this mirrors it so
// the reported number matches the workers actually running.
func scanWorkers() int {
	return provider.ResolveWorkers(0)
}

// runDaemon starts the daemon server. Tests replace it to assert the assembled
// configuration without binding a real endpoint.
var runDaemon = Run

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

	execFn := func(runCtx context.Context, ready func()) error {
		cfg, err := daemonConfig(runCtx, dataDir, endpoint, enableL2, enableWatch, enableFirst)
		if err != nil {
			return err
		}
		cfg.AllowedClientSID = allowSID
		cfg.AllowLocalShutdown = runtime.GOOS == "windows" && !runService && allowSID == ""
		// 用 IPC 就绪回调通知 SCM，索引加载期间保持启动中。
		if ready != nil {
			cfg.OnReady = func(string) { ready() }
		}
		cfg.OnHealError = func(err error) {
			fmt.Fprintf(stderr, "xift daemon: index root name heal: %v\n", err)
		}
		return runDaemon(runCtx, cfg)
	}
	if runService {
		if err := service.RunAsService(ctx, execFn); err != nil {
			fmt.Fprintf(stderr, "xift daemon: %v\n", err)
			return 1
		}
		return 0
	}
	if err := execFn(ctx, nil); err != nil {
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
