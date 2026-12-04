package daemon

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

type fakeVolProvider struct {
	provider.FSProvider
	vols []provider.VolumeInfo
}

func (f fakeVolProvider) EnumerateVolumes(context.Context) ([]provider.VolumeInfo, error) {
	return f.vols, nil
}

// TestDaemonFirstScanFlag verifies --first-scan defaults to on, wires the
// enumerated volumes into Config.FirstScan, and can be explicitly disabled.
func TestDaemonFirstScanFlag(t *testing.T) {
	oldRun, oldProvider := runDaemon, newProvider
	t.Cleanup(func() { runDaemon, newProvider = oldRun, oldProvider })

	var got []Config
	runDaemon = func(_ context.Context, cfg Config) error {
		got = append(got, cfg)
		return nil
	}
	vols := []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir()}}
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return fakeVolProvider{vols: vols}, nil
	}

	var stdout, stderr bytes.Buffer
	if code := RunMain(context.Background(), []string{
		"--data-dir", t.TempDir(), "--watch=false",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("default first scan exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if len(got) != 1 || got[0].FirstScan == nil || !got[0].FirstScan.Enabled {
		t.Fatalf("cfg = %+v, want first scan enabled by default", got)
	}
	if got[0].FirstScan.Provider == nil || len(got[0].FirstScan.Volumes) != 1 {
		t.Fatalf("first scan config = %+v, want provider and one volume", got[0].FirstScan)
	}
	if got[0].Watch != nil {
		t.Fatalf("watch = %+v, want disabled", got[0].Watch)
	}

	got = nil
	stdout.Reset()
	stderr.Reset()
	if code := RunMain(context.Background(), []string{
		"--data-dir", t.TempDir(), "--watch=false", "--first-scan=false",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("disabled first scan exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if len(got) != 1 || got[0].FirstScan != nil {
		t.Fatalf("cfg = %+v, want first scan disabled", got)
	}
}

// TestDaemonEntryVersionShortCircuit verifies `xift daemon --version` reports the
// unified xift identity and returns before any provider or daemon startup work.
func TestDaemonEntryVersionShortCircuit(t *testing.T) {
	oldRun, oldProvider := runDaemon, newProvider
	t.Cleanup(func() { runDaemon, newProvider = oldRun, oldProvider })

	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		t.Error("provider must not be created for --version")
		return nil, provider.ErrUnsupportedOS
	}
	runDaemon = func(context.Context, Config) error {
		t.Error("daemon must not start for --version")
		return nil
	}

	var stdout, stderr bytes.Buffer
	if code := RunMain(context.Background(), []string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "xift version ") {
		t.Fatalf("stdout = %q, want unified xift version line", out)
	}
	if strings.Contains(out, "xift-daemon") || strings.Contains(out, "xift-ui") {
		t.Fatalf("stdout = %q, want single xift program identity", out)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

// TestDaemonEntryFlagParsing verifies the daemon entry keeps the original flag
// surface: --data-dir/--endpoint overrides, --l2 wiring, --watch default and the
// illegal-argument exit path.
func TestDaemonEntryFlagParsing(t *testing.T) {
	oldRun, oldProvider := runDaemon, newProvider
	t.Cleanup(func() { runDaemon, newProvider = oldRun, oldProvider })

	var got []Config
	runDaemon = func(_ context.Context, cfg Config) error {
		got = append(got, cfg)
		return nil
	}

	dataDir := t.TempDir()
	providerCalls := 0
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		providerCalls++
		return fakeVolProvider{}, nil
	}

	var stdout, stderr bytes.Buffer
	if code := RunMain(context.Background(), []string{
		"--data-dir", dataDir, "--endpoint", "pipe://test", "--watch=false", "--first-scan=false",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if len(got) != 1 {
		t.Fatalf("daemon runs = %d, want 1", len(got))
	}
	if got[0].DataDir != dataDir || got[0].Endpoint != "pipe://test" {
		t.Fatalf("cfg = %+v, want data dir %q and endpoint pipe://test", got[0], dataDir)
	}
	if got[0].L2 != nil || got[0].Watch != nil {
		t.Fatalf("cfg = %+v, want both features disabled", got[0])
	}
	if providerCalls != 0 {
		t.Fatalf("provider calls = %d, want 0 with both features disabled", providerCalls)
	}

	got = nil
	stdout.Reset()
	stderr.Reset()
	if code := RunMain(context.Background(), []string{"--data-dir", dataDir, "--l2"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--l2 exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if len(got) != 1 || got[0].L2 == nil {
		t.Fatalf("cfg = %+v, want L2 enabled", got)
	}
	if got[0].Watch == nil || !got[0].Watch.Enabled {
		t.Fatalf("cfg.Watch = %+v, want watch enabled by default", got[0].Watch)
	}

	got = nil
	stdout.Reset()
	stderr.Reset()
	if code := RunMain(context.Background(), []string{"--nope"}, &stdout, &stderr); code != 2 {
		t.Fatalf("illegal flag exit code = %d, want 2", code)
	}
	if len(got) != 0 {
		t.Fatalf("daemon runs = %d, want 0 on illegal flag", len(got))
	}
	if !strings.Contains(strings.ToLower(stderr.String()), "nope") {
		t.Fatalf("stderr = %q, want it to name the illegal flag", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := RunMain(context.Background(), []string{"--data-dir"}, &stdout, &stderr); code != 2 {
		t.Fatalf("missing value exit code = %d, want 2", code)
	}

	stdout.Reset()
	stderr.Reset()
	if code := RunMain(context.Background(), []string{"-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("help exit code = %d, want 0", code)
	}
}

// TestDaemonEntryStartupError verifies a daemonConfig or daemon.Run failure
// surfaces on stderr with exit code 1.
func TestDaemonEntryStartupError(t *testing.T) {
	oldRun, oldProvider := runDaemon, newProvider
	t.Cleanup(func() { runDaemon, newProvider = oldRun, oldProvider })

	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return nil, provider.ErrUnsupportedOS
	}
	runDaemon = func(context.Context, Config) error { return nil }

	var stdout, stderr bytes.Buffer
	if code := RunMain(context.Background(), []string{"--l2"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "xift daemon") {
		t.Fatalf("stderr = %q, want xift daemon prefix", stderr.String())
	}

	runDaemon = func(context.Context, Config) error { return errors.New("bind failed") }
	stderr.Reset()
	if code := RunMain(context.Background(), []string{"--watch=false"}, &stdout, &stderr); code != 1 {
		t.Fatalf("run error exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "bind failed") {
		t.Fatalf("stderr = %q, want run error", stderr.String())
	}
}

// TestDaemonConfigWithoutFeatures verifies the disabled path never opens a
// provider.
func TestDaemonConfigWithoutFeatures(t *testing.T) {
	old := newProvider
	t.Cleanup(func() { newProvider = old })
	called := false
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		called = true
		return nil, errors.New("must not be called")
	}
	cfg, err := daemonConfig(context.Background(), t.TempDir(), "endpoint", false, false, false)
	if err != nil {
		t.Fatalf("daemonConfig: %v", err)
	}
	if called {
		t.Fatal("provider was opened with both features disabled")
	}
	if cfg.L2 != nil || cfg.Watch != nil {
		t.Fatalf("config = %+v, want no L2 and no watch", cfg)
	}
	if cfg.Endpoint != "endpoint" {
		t.Fatalf("Endpoint = %q, want endpoint", cfg.Endpoint)
	}
}

// TestDaemonConfigL2Unsupported verifies an unsupported platform surfaces as a
// startup error when L2 was explicitly requested.
func TestDaemonConfigL2Unsupported(t *testing.T) {
	old := newProvider
	t.Cleanup(func() { newProvider = old })
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return nil, provider.ErrUnsupportedOS
	}
	if _, err := daemonConfig(context.Background(), t.TempDir(), "endpoint", true, false, false); !errors.Is(err, provider.ErrUnsupportedOS) {
		t.Fatalf("daemonConfig err = %v, want ErrUnsupportedOS", err)
	}
}

// TestDaemonWatchFlag verifies --watch defaults to on, shares one provider
// with L2, and degrades to static serving when the platform cannot watch.
func TestDaemonWatchFlag(t *testing.T) {
	old := newProvider
	t.Cleanup(func() { newProvider = old })

	var calls atomic.Int32
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		calls.Add(1)
		return fakeVolProvider{vols: []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir()}}}, nil
	}
	cfg, err := daemonConfig(context.Background(), t.TempDir(), "endpoint", false, true, false)
	if err != nil {
		t.Fatalf("watch-only daemonConfig: %v", err)
	}
	if cfg.Watch == nil || !cfg.Watch.Enabled || len(cfg.Watch.Volumes) != 1 {
		t.Fatalf("watch config = %+v, want enabled with one volume", cfg.Watch)
	}
	if cfg.L2 != nil {
		t.Fatal("watch-only config must not enable L2")
	}

	cfg, err = daemonConfig(context.Background(), t.TempDir(), "endpoint", true, true, false)
	if err != nil {
		t.Fatalf("l2+watch daemonConfig: %v", err)
	}
	if cfg.L2 == nil || cfg.Watch == nil || !cfg.Watch.Enabled {
		t.Fatalf("config = %+v, want both L2 and watch", cfg)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("provider calls = %d, want one per daemonConfig (2 total)", got)
	}

	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return nil, provider.ErrUnsupportedOS
	}
	cfg, err = daemonConfig(context.Background(), t.TempDir(), "endpoint", false, true, false)
	if err != nil {
		t.Fatalf("unsupported watch-only daemonConfig: %v", err)
	}
	if cfg.Watch == nil || cfg.Watch.Enabled {
		t.Fatalf("watch config = %+v, want explicitly disabled", cfg.Watch)
	}
}

// TestDaemonWatchUnsupportedPlatform verifies the default watch flag degrades
// to static serving on platforms without a native provider, while an explicit
// L2 request still fails fast.
func TestDaemonWatchUnsupportedPlatform(t *testing.T) {
	old := newProvider
	t.Cleanup(func() { newProvider = old })
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return nil, provider.ErrUnsupportedOS
	}
	cfg, err := daemonConfig(context.Background(), t.TempDir(), "endpoint", false, true, false)
	if err != nil {
		t.Fatalf("watch-only on unsupported platform: %v", err)
	}
	if cfg.Watch == nil || cfg.Watch.Enabled {
		t.Fatalf("watch config = %+v, want explicitly disabled", cfg.Watch)
	}
	if _, err := daemonConfig(context.Background(), t.TempDir(), "endpoint", true, true, false); !errors.Is(err, provider.ErrUnsupportedOS) {
		t.Fatalf("l2 on unsupported platform err = %v, want ErrUnsupportedOS", err)
	}
}

// TestRunDefault verifies RunDefault wires pruning/volumes/watch/first-scan
// and forwards OnHealError into runDaemon.
func TestRunDefault(t *testing.T) {
	oldRun, oldProvider := runDaemon, newProvider
	t.Cleanup(func() { runDaemon, newProvider = oldRun, oldProvider })

	var got Config
	runDaemon = func(_ context.Context, cfg Config) error {
		got = cfg
		return nil
	}
	vols := []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir()}}
	newProvider = func(*filter.Pruner) (provider.FSProvider, error) {
		return fakeVolProvider{vols: vols}, nil
	}

	healCalled := false
	dataDir := t.TempDir()
	err := RunDefault(context.Background(), DefaultOptions{
		DataDir:         dataDir,
		Endpoint:        "pipe://inproc",
		EnableWatch:     true,
		EnableFirstScan: true,
		OnHealError:     func(error) { healCalled = true },
	})
	if err != nil {
		t.Fatalf("RunDefault: %v", err)
	}
	if got.DataDir != dataDir || got.Endpoint != "pipe://inproc" {
		t.Fatalf("cfg = %+v, want dataDir %q and endpoint pipe://inproc", got, dataDir)
	}
	if got.Watch == nil || !got.Watch.Enabled || got.FirstScan == nil || !got.FirstScan.Enabled {
		t.Fatalf("cfg = %+v, want watch and first-scan enabled", got)
	}
	if got.L2 != nil {
		t.Fatalf("cfg.L2 = %+v, want nil when EnableL2 is false", got.L2)
	}
	if got.OnHealError == nil {
		t.Fatal("OnHealError was not forwarded")
	}
	got.OnHealError(errors.New("test"))
	if !healCalled {
		t.Fatal("forwarded OnHealError did not invoke callback")
	}
}
