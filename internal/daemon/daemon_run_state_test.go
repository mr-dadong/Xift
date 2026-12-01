package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// seedVolumeCursor opens dataDir, appends an empty dense segment and commits a
// volume cursor, then closes the index again - the state a previous run leaves.
func seedVolumeCursor(t *testing.T, dataDir string, volID uint16, cursor uint64) {
	t.Helper()
	store, err := storage.Open(dataDir, storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	b, err := store.BeginDenseSegment()
	if err != nil {
		store.Close()
		t.Fatalf("begin segment: %v", err)
	}
	meta, err := b.Finish()
	if err != nil {
		store.Close()
		t.Fatalf("finish segment: %v", err)
	}
	if err := store.CommitSegment(meta, &storage.VolumeCursor{VolID: volID, Cursor: cursor}); err != nil {
		store.Close()
		t.Fatalf("commit cursor: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// startDaemonRun starts Run in a goroutine and returns a stop function that waits for
// a clean exit.
func startDaemonRun(t *testing.T, cfg Config) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	cfg.OnReady = func(string) { close(ready) }
	go func() {
		done <- Run(ctx, cfg)
	}()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("daemon not ready")
	}
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("daemon shutdown: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("daemon did not shut down")
		}
	}
}

func TestDaemonRunWritesCleanMarker(t *testing.T) {
	dataDir := t.TempDir()
	prov := newFakeWatchProvider()
	stop := startDaemonRun(t, Config{
		DataDir:  dataDir,
		Endpoint: uniqueDaemonEndpoint(t),
		Watch: &WatchConfig{
			Provider: prov,
			Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir()}},
			Enabled:  true,
			Window:   10 * time.Millisecond,
		},
	})

	// While serving, the marker must say "running": that is what a crash leaves.
	live, err := loadRunState(runStatePath(dataDir))
	if err != nil {
		stop()
		t.Fatalf("load running marker: %v", err)
	}
	if live.Phase != runPhaseRunning {
		stop()
		t.Fatalf("phase while serving = %q, want running", live.Phase)
	}
	if v, ok := live.previousVolume(1); !ok || v.CursorKind != cursorKindEphemeral {
		stop()
		t.Fatalf("volume entry = %+v ok=%v, want kind ephemeral", v, ok)
	}

	stop()

	after, err := loadRunState(runStatePath(dataDir))
	if err != nil {
		t.Fatalf("load clean marker: %v", err)
	}
	if after.Phase != runPhaseClean {
		t.Fatalf("phase after shutdown = %q, want clean", after.Phase)
	}
	if after.StoppedAt == nil {
		t.Fatal("stopped_at is missing after a clean stop")
	}
}

// A marker left at "running" by a killed process must turn into a stale volume
// and a compensating scan on the next start.
func TestDaemonRunMarksCrashedNonJournalVolumeStale(t *testing.T) {
	dataDir := t.TempDir()
	seedVolumeCursor(t, dataDir, 1, 900)
	crashed := newRunState("crashed", time.Now().Add(-time.Hour), []volRunInfo{
		{VolID: 1, Root: "x", Cursor: 900, Kind: cursorKindEphemeral},
	})
	crashed.Phase = runPhaseRunning
	if err := saveRunState(runStatePath(dataDir), crashed); err != nil {
		t.Fatalf("seed marker: %v", err)
	}

	prov := newFakeWatchProvider()
	stop := startDaemonRun(t, Config{
		DataDir:  dataDir,
		Endpoint: uniqueDaemonEndpoint(t),
		Watch: &WatchConfig{
			Provider: prov,
			Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir()}},
			Enabled:  true,
			Window:   10 * time.Millisecond,
		},
	})
	deadline := time.Now().Add(5 * time.Second)
	for prov.fullScanCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if prov.fullScanCount() == 0 {
		stop()
		t.Fatal("no compensating scan ran for a volume left behind by a crash")
	}
	// The compensating volume must not inherit the unproven cursor.
	prov.mu.Lock()
	since := prov.since[1]
	prov.mu.Unlock()
	if since != 0 {
		stop()
		t.Fatalf("since cursor = %d after a crash, want 0", since)
	}
	stop()
}

// A journal-backed volume with a clean marker resumes without any scan.
func TestDaemonRunResumesJournalCursor(t *testing.T) {
	dataDir := t.TempDir()
	seedVolumeCursor(t, dataDir, 1, 4242)
	clean := newRunState("prev", time.Now().Add(-time.Hour), []volRunInfo{
		{VolID: 1, Root: "x", Cursor: 4242, Kind: cursorKindJournal},
	})
	stopAt := time.Now().Add(-time.Hour)
	clean.Phase = runPhaseClean
	clean.StoppedAt = &stopAt
	if err := saveRunState(runStatePath(dataDir), clean); err != nil {
		t.Fatalf("seed marker: %v", err)
	}

	prov := newFakeWatchProvider()
	stop := startDaemonRun(t, Config{
		DataDir:  dataDir,
		Endpoint: uniqueDaemonEndpoint(t),
		Watch: &WatchConfig{
			Provider: prov,
			Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir(), SupportsJournal: true}},
			Enabled:  true,
			Window:   10 * time.Millisecond,
		},
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		prov.mu.Lock()
		_, started := prov.since[1]
		prov.mu.Unlock()
		if started {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	prov.mu.Lock()
	since := prov.since[1]
	prov.mu.Unlock()
	if since != 4242 {
		stop()
		t.Fatalf("since cursor = %d, want 4242", since)
	}
	if n := prov.fullScanCount(); n != 0 {
		stop()
		t.Fatalf("full scans = %d, want 0", n)
	}
	stop()
}

// A static index (watch disabled) must neither compensate nor claim staleness.
func TestDaemonRunWatchDisabledSkipsCatchUp(t *testing.T) {
	dataDir := t.TempDir()
	seedVolumeCursor(t, dataDir, 1, 900)
	prov := newFakeWatchProvider()
	stop := startDaemonRun(t, Config{
		DataDir:  dataDir,
		Endpoint: uniqueDaemonEndpoint(t),
		Watch: &WatchConfig{
			Provider: prov,
			Volumes:  []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir()}},
			Enabled:  false,
		},
	})
	time.Sleep(50 * time.Millisecond)
	if n := prov.fullScanCount(); n != 0 {
		stop()
		t.Fatalf("full scans = %d with watch disabled, want 0", n)
	}
	stop()
}
