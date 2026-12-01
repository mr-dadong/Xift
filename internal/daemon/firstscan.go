package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// firstScanMarkerName marks a completed first scan inside the data directory.
const firstScanMarkerName = "first-scan.done"

// FirstScanConfig configures the daemon's one-time background first scan.
type FirstScanConfig struct {
	// Enabled toggles the automatic first scan (--first-scan).
	Enabled bool
	// Provider performs the read-only full scan. Required when Enabled.
	Provider provider.FSProvider
	// Volumes is the set of volumes enumerated at start-up.
	Volumes []provider.VolumeInfo
	// ScanWorkers is the scan concurrency reported in status. Zero keeps the
	// provider's own default; this records it for observability only.
	ScanWorkers int
}

// firstScan builds the initial Tier 1 index in the background when the data
// directory has neither an index nor a completion marker.
type firstScan struct {
	cfg        FirstScanConfig
	store      *storage.Engine
	markerPath string

	scanning     atomic.Bool
	done         atomic.Bool
	indexedNodes atomic.Uint64
	elapsedMS    atomic.Int64

	mu            sync.Mutex
	currentVolume string
	lastErr       string
	started       bool
	cancel        context.CancelFunc
	wg            sync.WaitGroup

	volumes []ipc.VolumeScanStatus
}

func newFirstScan(cfg FirstScanConfig, store *storage.Engine, dataDir string) *firstScan {
	f := &firstScan{
		cfg:        cfg,
		store:      store,
		markerPath: filepath.Join(dataDir, firstScanMarkerName),
	}
	if store != nil {
		// A non-empty index is complete whether it came from a first scan or an
		// explicit `xift index`; an empty one is never done, even if a stale
		// completion marker survived.
		if store.LiveCount() > 0 {
			f.done.Store(true)
		}
		// Report the existing index size when no scan runs in this process.
		f.indexedNodes.Store(store.LiveCount())
	}
	for _, vol := range cfg.Volumes {
		f.volumes = append(f.volumes, ipc.VolumeScanStatus{
			Root:   vol.RootPath,
			Mode:   string(vol.EffectiveScanMode()),
			Reason: vol.ScanReason,
		})
	}
	return f
}

// shouldStart reports whether the current data directory still needs a first scan.
// The index itself is the source of truth: an empty or missing index always
// rebuilds, even when a stale completion marker survived. The marker is only
// used to report "done" for an index that actually holds nodes.
func (f *firstScan) shouldStart() bool {
	if f == nil || !f.cfg.Enabled || f.store == nil || f.cfg.Provider == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.started {
		return false
	}
	return f.store.LiveCount() == 0
}

// start launches the background scan exactly once. It returns true when a scan
// was started, and is a no-op when the index is already populated or disabled.
func (f *firstScan) start(parent context.Context) bool {
	if f == nil || !f.shouldStart() {
		return false
	}
	f.mu.Lock()
	if f.started {
		f.mu.Unlock()
		return false
	}
	f.started = true
	f.scanning.Store(true)
	ctx, cancel := context.WithCancel(parent)
	f.cancel = cancel
	f.mu.Unlock()

	f.wg.Add(1)
	go f.run(ctx)
	return true
}

func (f *firstScan) run(ctx context.Context) {
	defer f.wg.Done()
	start := time.Now()
	defer func() { f.elapsedMS.Store(time.Since(start).Milliseconds()) }()
	successes := 0
	for _, vol := range f.cfg.Volumes {
		if ctx.Err() != nil {
			f.scanning.Store(false)
			return
		}
		f.setCurrentVolume(vol.RootPath)
		if err := f.scanVolume(ctx, vol); err != nil {
			f.setLastError(err)
			continue
		}
		successes++
	}
	// The marker means "every fixed volume was scanned"; a partial scan keeps
	// done=false and last_error so status can report the incomplete index.
	if ctx.Err() != nil || len(f.cfg.Volumes) == 0 || successes != len(f.cfg.Volumes) {
		f.scanning.Store(false)
		return
	}
	if err := os.WriteFile(f.markerPath, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		f.setLastError(err)
		f.scanning.Store(false)
		return
	}
	f.done.Store(true)
	f.scanning.Store(false)
}

func (f *firstScan) scanVolume(ctx context.Context, vol provider.VolumeInfo) error {
	sw, err := provider.NewStorageSegmentWriter(f.store, vol)
	if err != nil {
		return err
	}
	start := f.indexedNodes.Load()
	counter := &countingSegmentWriter{
		inner: sw,
		onRecord: func() {
			f.indexedNodes.Add(1)
		},
	}
	cursor, err := f.cfg.Provider.FullScan(ctx, vol, counter)
	if err != nil {
		sw.Abort()
		f.indexedNodes.Store(start)
		return err
	}
	if _, err := sw.Commit(cursor); err != nil {
		f.indexedNodes.Store(start)
		return err
	}
	// Keep the running count: a volume larger than one dense chunk commits many
	// segments, and the last segment's NodeCount alone would move the UI
	// backwards.
	return nil
}

func (f *firstScan) setCurrentVolume(root string) {
	f.mu.Lock()
	f.currentVolume = root
	f.mu.Unlock()
}

func (f *firstScan) setLastError(err error) {
	f.mu.Lock()
	if err != nil {
		f.lastErr = err.Error()
	}
	f.mu.Unlock()
}

// IndexStatus implements ipc.AdminIndex for the daemon status RPC.
func (f *firstScan) IndexStatus() ipc.IndexStatus {
	if f == nil {
		return ipc.IndexStatus{}
	}
	f.mu.Lock()
	current, lastErr := f.currentVolume, f.lastErr
	f.mu.Unlock()
	return ipc.IndexStatus{
		Scanning:      f.scanning.Load(),
		Done:          f.done.Load(),
		IndexedNodes:  f.indexedNodes.Load(),
		CurrentVolume: current,
		LastError:     lastErr,
		Volumes:       f.volumes,
		Workers:       f.cfg.ScanWorkers,
		ElapsedMS:     f.elapsedMS.Load(),
	}
}

// Close cancels an in-flight scan and waits for it to release the storage engine.
func (f *firstScan) Close() {
	if f == nil {
		return
	}
	f.mu.Lock()
	cancel := f.cancel
	f.cancel = nil
	f.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	f.wg.Wait()
}

// countingSegmentWriter counts records accepted for the current volume so
// indexed_nodes advances while a volume is still being scanned. A failed
// volume rolls the counter back to the value captured before it started.
type countingSegmentWriter struct {
	inner    provider.SegmentWriter
	onRecord func()
}

func (w *countingSegmentWriter) WriteRecord(rec provider.ScanRecord) error {
	if err := w.inner.WriteRecord(rec); err != nil {
		return err
	}
	if w.onRecord != nil {
		w.onRecord()
	}
	return nil
}
