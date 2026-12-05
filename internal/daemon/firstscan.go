package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mr-dadong/Xift/internal/indexmeta"
	"github.com/mr-dadong/Xift/internal/indexprogress"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// firstScanMarkerName marks a completed first scan inside the data directory.
const firstScanMarkerName = "first-scan.done"

// indexDirName is the storage tree inside the data directory.
const indexDirName = "index"

// HasLocalIndex reports whether dataDir already holds a committed index.
func HasLocalIndex(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(dataDir, indexDirName, "MANIFEST"))
	return err == nil && !st.IsDir() && st.Size() > 0
}

// PurgeLocalIndex deletes the daemon's own state for dataDir: the index tree,
// the first-scan marker, the persisted build summary and any leftover progress
// file. It never touches user files — only bookkeeping this app created. The
// caller must have stopped the daemon (and any build) first.
func PurgeLocalIndex(dataDir string) error {
	if dataDir == "" {
		return nil
	}
	indexmeta.Remove(indexmeta.Path(dataDir))
	indexprogress.Remove(filepath.Join(dataDir, indexprogress.FileName))
	// Windows can hold a segment handle for a moment after the daemon is
	// paused, so retry briefly instead of reporting a spurious failure.
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if err = os.RemoveAll(filepath.Join(dataDir, indexDirName)); err == nil {
			break
		}
		time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
	}
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dataDir, firstScanMarkerName)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// defaultFirstScanSegmentNodes caps one first-scan dense segment. It is
// deliberately below storage.DefaultDenseSegmentNodes (10M) so rolling commits
// make indexed nodes queryable during the scan while keeping intermediate
// commit/MANIFEST overhead low.
const defaultFirstScanSegmentNodes = 500_000

// defaultFirstScanQueueCapacity bounds the records buffered per volume between
// the parallel enumerators and the single segment writer. A full queue blocks
// enumeration, degrading naturally to serial instead of growing memory.
const defaultFirstScanQueueCapacity = 400_000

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
	// SegmentNodes caps one dense segment during the first scan so committed
	// chunks become queryable before the scan finishes. Zero uses
	// defaultFirstScanSegmentNodes.
	SegmentNodes int
	// GroupVolumes decides which volumes may be enumerated in parallel;
	// indexes in one group run serially. Nil uses provider.GroupVolumesByDevice.
	GroupVolumes func([]provider.VolumeInfo) [][]int
}

// firstScan builds the initial Tier 1 index in the background when the data
// directory has neither an index nor a completion marker.
type firstScan struct {
	cfg           FirstScanConfig
	store         *storage.Engine
	markerPath    string
	segmentNodes  int
	queueCapacity int

	scanning     atomic.Bool
	done         atomic.Bool
	indexedNodes atomic.Uint64
	startedAt    atomic.Int64
	elapsedMS    atomic.Int64

	mu            sync.Mutex
	currentVolume string
	lastErr       string
	started       bool
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	// dataDir locates the persisted build summary; lastBuild mirrors it so a
	// daemon restart can still answer "how long did the last build take".
	dataDir   string
	lastBuild indexmeta.BuildSummary

	volumes []ipc.VolumeScanStatus
}

func newFirstScan(cfg FirstScanConfig, store *storage.Engine, dataDir string) *firstScan {
	segmentNodes := cfg.SegmentNodes
	if segmentNodes <= 0 {
		segmentNodes = defaultFirstScanSegmentNodes
	}
	f := &firstScan{
		cfg:          cfg,
		store:        store,
		markerPath:   filepath.Join(dataDir, firstScanMarkerName),
		segmentNodes: segmentNodes,
		dataDir:      dataDir,
	}
	if summary, ok := indexmeta.ReadDir(dataDir); ok {
		f.lastBuild = summary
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

	// Report the first volume synchronously, before the scan goroutine and the
	// IPC endpoint are live, so the very first status read already names it.
	if len(f.cfg.Volumes) > 0 {
		f.setCurrentVolume(f.cfg.Volumes[0].RootPath)
	}
	f.wg.Add(1)
	go f.run(ctx)
	return true
}

// scanVolumeResult carries one volume's enumeration outcome to the writer.
type scanVolumeResult struct {
	cursor uint64
	err    error
}

// defaultFirstScanChunkSize groups records sent over the per-volume queue to
// cut channel lock/select overhead while keeping the same memory cap.
const defaultFirstScanChunkSize = 1024

// scanQueueSink forwards enumeration records in bounded chunks into a
// per-volume channel. A full channel blocks the enumerator (backpressure
// instead of unbounded memory), and cancellation unblocks it cleanly.
type scanQueueSink struct {
	ctx       context.Context
	ch        chan<- []provider.ScanRecord
	chunkSize int

	mu         sync.Mutex
	buf        []provider.ScanRecord
	flushTimer *time.Timer
}

func newScanQueueSink(ctx context.Context, ch chan<- []provider.ScanRecord, chunkSize int) *scanQueueSink {
	if chunkSize < 1 {
		chunkSize = 1
	}
	return &scanQueueSink{
		ctx:       ctx,
		ch:        ch,
		chunkSize: chunkSize,
		buf:       make([]provider.ScanRecord, 0, chunkSize),
	}
}

func (s *scanQueueSink) WriteRecord(rec provider.ScanRecord) error {
	if s.chunkSize == 1 {
		return s.sendChunk([]provider.ScanRecord{rec})
	}
	s.mu.Lock()
	s.buf = append(s.buf, rec)
	if len(s.buf) < s.chunkSize {
		if s.flushTimer == nil {
			s.flushTimer = time.AfterFunc(10*time.Millisecond, func() {
				_ = s.Flush()
			})
		}
		s.mu.Unlock()
		return nil
	}
	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}
	chunk := s.buf
	s.buf = make([]provider.ScanRecord, 0, s.chunkSize)
	s.mu.Unlock()
	return s.sendChunk(chunk)
}

func (s *scanQueueSink) WriteBatch(recs []provider.ScanRecord) error {
	if len(recs) == 0 {
		return nil
	}
	if s.chunkSize == 1 {
		for i := range recs {
			if err := s.sendChunk([]provider.ScanRecord{recs[i]}); err != nil {
				return err
			}
		}
		return nil
	}
	var ready [][]provider.ScanRecord
	s.mu.Lock()
	for len(recs) > 0 {
		space := s.chunkSize - len(s.buf)
		if space <= 0 {
			ready = append(ready, s.buf)
			s.buf = make([]provider.ScanRecord, 0, s.chunkSize)
			space = s.chunkSize
		}
		n := len(recs)
		if n > space {
			n = space
		}
		s.buf = append(s.buf, recs[:n]...)
		recs = recs[n:]
		if len(s.buf) >= s.chunkSize {
			ready = append(ready, s.buf)
			s.buf = make([]provider.ScanRecord, 0, s.chunkSize)
		}
	}
	if len(s.buf) == 0 {
		if s.flushTimer != nil {
			s.flushTimer.Stop()
			s.flushTimer = nil
		}
	} else if s.flushTimer == nil {
		s.flushTimer = time.AfterFunc(10*time.Millisecond, func() {
			_ = s.Flush()
		})
	}
	s.mu.Unlock()

	for _, chunk := range ready {
		if err := s.sendChunk(chunk); err != nil {
			return err
		}
	}
	return nil
}

func (s *scanQueueSink) Flush() error {
	s.mu.Lock()
	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}
	if len(s.buf) == 0 {
		s.mu.Unlock()
		return nil
	}
	chunk := s.buf
	s.buf = make([]provider.ScanRecord, 0, s.chunkSize)
	s.mu.Unlock()
	return s.sendChunk(chunk)
}

func (s *scanQueueSink) sendChunk(chunk []provider.ScanRecord) error {
	select {
	case s.ch <- chunk:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func firstScanChunking(queueCap int) (chunkSize, chanCap int) {
	if queueCap < 64 {
		return 1, queueCap
	}
	chunkSize = defaultFirstScanChunkSize
	if chunkSize > queueCap {
		chunkSize = queueCap
	}
	chanCap = queueCap / chunkSize
	if chanCap < 1 {
		chanCap = 1
	}
	return chunkSize, chanCap
}

func (f *firstScan) run(ctx context.Context) {
	defer f.wg.Done()
	start := time.Now()
	f.startedAt.Store(start.UnixNano())
	defer func() {
		elapsed := time.Since(start).Milliseconds()
		if elapsed < 1 {
			elapsed = 1
		}
		f.elapsedMS.Store(elapsed)
		// Persist before announcing completion: a status observer that sees
		// scanning=false must already be able to read the build summary.
		f.persistBuildSummary(elapsed)
		f.scanning.Store(false)
	}()

	vols := f.cfg.Volumes
	queueCap := f.queueCapacity
	if queueCap <= 0 {
		queueCap = defaultFirstScanQueueCapacity
	}
	chunkSize, chanCap := firstScanChunking(queueCap)
	queues := make([]chan []provider.ScanRecord, len(vols))
	results := make([]chan scanVolumeResult, len(vols))
	for i := range vols {
		queues[i] = make(chan []provider.ScanRecord, chanCap)
		results[i] = make(chan scanVolumeResult, 1)
	}

	// Enumerate volumes per device group: groups run in parallel, volumes
	// inside one group strictly serially. Every enumerator only feeds its
	// bounded queue; the single writer below owns the dense build.
	groupVolumes := f.cfg.GroupVolumes
	if groupVolumes == nil {
		groupVolumes = provider.GroupVolumesByDevice
	}
	var enumWG sync.WaitGroup
	for _, group := range groupVolumes(vols) {
		enumWG.Add(1)
		go func(indexes []int) {
			defer enumWG.Done()
			for _, i := range indexes {
				vol := vols[i]
				sink := newScanQueueSink(ctx, queues[i], chunkSize)
				cursor, err := f.cfg.Provider.FullScan(ctx, vol, sink)
				if err == nil {
					err = sink.Flush()
				}
				results[i] <- scanVolumeResult{cursor: cursor, err: err}
			}
		}(group)
	}

	successes := 0
	for i, vol := range vols {
		if ctx.Err() != nil {
			f.drainVolume(queues[i], results[i])
			continue
		}
		// current_volume names the volume the writer is indexing; it advances
		// only after the previous volume is committed, so status observers
		// never read "moved on" before the committed data is queryable.
		f.setCurrentVolume(vol.RootPath)
		sw, err := provider.NewStorageSegmentWriterWithLimit(f.store, vol, f.segmentNodes)
		if err != nil {
			f.setLastError(err)
			f.drainVolume(queues[i], results[i])
			continue
		}
		res, wrote := f.writeVolume(ctx, queues[i], results[i], sw)
		if !wrote {
			sw.Abort()
			f.drainVolume(queues[i], results[i])
			continue
		}
		// The scan may have taken a different path than the probe predicted
		// (raw $MFT first, then a fallback). Publish what actually ran.
		f.recordScanOutcome(vol)
		if res.err != nil {
			sw.Abort()
			f.setLastError(res.err)
			continue
		}
		if _, err := sw.Commit(res.cursor); err != nil {
			f.setLastError(err)
			continue
		}
		successes++
	}
	enumWG.Wait()

	// The marker means "every fixed volume was scanned"; a partial scan keeps
	// done=false and last_error so status can report the incomplete index.
	if ctx.Err() != nil || len(vols) == 0 || successes != len(vols) {
		return
	}
	if err := os.WriteFile(f.markerPath, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		f.setLastError(err)
		return
	}
	f.done.Store(true)
}

// persistBuildSummary records this run's wall time and node count so the UI can
// still report them after a restart. Best effort: a read-only data directory
// only costs the number, never the index.
func (f *firstScan) persistBuildSummary(elapsedMS int64) {
	if f.dataDir == "" {
		return
	}
	summary := indexmeta.BuildSummary{
		FinishedAtMS: time.Now().UnixMilli(),
		DurationMS:   elapsedMS,
		Nodes:        f.indexedNodes.Load(),
		Volumes:      len(f.cfg.Volumes),
		Workers:      f.cfg.ScanWorkers,
		Partial:      !f.done.Load(),
		Scans:        f.scanLines(),
	}
	_ = indexmeta.Write(indexmeta.Path(f.dataDir), summary)
	f.mu.Lock()
	f.lastBuild = summary
	f.mu.Unlock()
}

// scanLines snapshots the published per-volume collection path, so the persisted
// summary carries what this scan actually ran rather than a later re-probe.
func (f *firstScan) scanLines() []indexmeta.VolumeScan {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.volumes) == 0 {
		return nil
	}
	out := make([]indexmeta.VolumeScan, 0, len(f.volumes))
	for _, v := range f.volumes {
		out = append(out, indexmeta.VolumeScan{Root: v.Root, Mode: v.Mode, Reason: v.Reason})
	}
	return out
}

// recordScanOutcome updates the published mode/reason for vol after its scan
// when the provider can report the path it actually took. Providers that do not
// implement provider.ScanOutcomeReporter are left untouched.
func (f *firstScan) recordScanOutcome(vol provider.VolumeInfo) {
	reporter, ok := f.cfg.Provider.(provider.ScanOutcomeReporter)
	if !ok {
		return
	}
	mode, reason := reporter.ScanOutcome(vol)
	if mode == "" {
		return
	}
	f.mu.Lock()
	for i := range f.volumes {
		if f.volumes[i].Root == vol.RootPath {
			f.volumes[i].Mode = string(mode)
			f.volumes[i].Reason = reason
			break
		}
	}
	f.mu.Unlock()
}

// writeVolume drains one volume's chunked queue into its dense writer until
// the enumerator reports its result. It returns wrote=false when the scan was
// cancelled; the caller then aborts and drains the queue.
func (f *firstScan) writeVolume(ctx context.Context, queue <-chan []provider.ScanRecord, result <-chan scanVolumeResult, sw *provider.StorageSegmentWriter) (scanVolumeResult, bool) {
	writeChunk := func(chunk []provider.ScanRecord) error {
		if err := sw.WriteBatch(chunk); err != nil {
			return err
		}
		f.indexedNodes.Add(uint64(len(chunk)))
		return nil
	}
	for {
		select {
		case chunk := <-queue:
			if err := writeChunk(chunk); err != nil {
				f.setLastError(err)
				f.drainVolume(queue, result)
				return scanVolumeResult{err: err}, true
			}
		case res := <-result:
			// The enumerator finished: every remaining chunk is already
			// queued, so the final stragglers can never block.
			for {
				select {
				case chunk := <-queue:
					if err := writeChunk(chunk); err != nil {
						f.setLastError(err)
						return scanVolumeResult{err: err}, true
					}
				default:
					return res, true
				}
			}
		case <-ctx.Done():
			return scanVolumeResult{err: ctx.Err()}, false
		}
	}
}

// drainVolume discards queued chunks until the enumerator reports its result,
// keeping a failed or cancelled volume from blocking its enumerator forever.
func (f *firstScan) drainVolume(queue <-chan []provider.ScanRecord, result <-chan scanVolumeResult) {
	for {
		select {
		case <-queue:
		case <-result:
			for {
				select {
				case <-queue:
				default:
					return
				}
			}
		}
	}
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
	lastBuild := f.lastBuild
	f.mu.Unlock()
	var committed uint64
	if f.store != nil {
		committed = f.store.LiveCount()
	}
	scanning := f.scanning.Load()
	elapsed := f.elapsedMS.Load()
	if scanning {
		if started := f.startedAt.Load(); started > 0 {
			live := time.Since(time.Unix(0, started)).Milliseconds()
			if live > elapsed {
				elapsed = live
			}
		}
	}
	var lastBuildPtr *indexmeta.BuildSummary
	if lastBuild.Started() {
		lastBuildPtr = &lastBuild
	}
	return ipc.IndexStatus{
		Scanning:       scanning,
		Done:           f.done.Load(),
		IndexedNodes:   f.indexedNodes.Load(),
		CommittedNodes: committed,
		CurrentVolume:  current,
		LastError:      lastErr,
		Volumes:        f.volumes,
		Workers:        f.cfg.ScanWorkers,
		ElapsedMS:      elapsed,
		LastBuild:      lastBuildPtr,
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
