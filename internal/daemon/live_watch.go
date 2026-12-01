package daemon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

const watchEventBuffer = 256

// WatchConfig configures the daemon's live kernel-event delivery.
type WatchConfig struct {
	// Provider supplies per-volume Watch streams. Required when Enabled.
	Provider provider.FSProvider
	// Volumes is the set of volumes enumerated at start-up.
	Volumes []provider.VolumeInfo
	// Enabled toggles live delivery. Disabled keeps the static index only.
	Enabled bool
	// Window overrides the 150ms micro-batch window (tests use a shorter one).
	Window time.Duration
	// RetryDelay is the base backoff for a failed volume stream (default 1s,
	// capped at 30s). Tests use a shorter delay.
	RetryDelay time.Duration
	// Pruner applies source-level pruning before batching.
	Pruner *filter.Pruner
	// OnRescanDir rebuilds a directory after overload degradation.
	OnRescanDir func(ev provider.FileEvent) error
	// CatchUp carries the start-up decision per volume (see planCatchUp). A nil
	// map keeps the historical behaviour: resume from the persisted cursor and
	// report every volume as current. Production assembly always supplies it.
	CatchUp map[uint16]catchUpPlan
}

type watchState string

const (
	watchStateWatching    watchState = "watching"
	watchStateRebuilding  watchState = "rebuilding"
	watchStateRetrying    watchState = "retrying"
	watchStateUnsupported watchState = "unsupported"
	watchStateDisabled    watchState = "disabled"
	// watchStateStale means the index is known to lag the disk: the changes made
	// while this process was not running cannot be replayed from the event
	// source. It is replaced by rebuilding once the compensating scan starts.
	watchStateStale watchState = "stale"
)

// volumeWatchState is the externally reported state of one volume stream.
type volumeWatchState struct {
	VolID   uint16
	Root    string
	State   watchState
	Cursor  uint64
	LastErr string
	Rebuilt uint64
	// StaleReason is non-empty while the index is known to lag the disk.
	StaleReason string
	// Compensated counts completed compensating scans for this volume.
	Compensated uint64
	mu          sync.Mutex
}

func (s *volumeWatchState) set(state watchState, err error) {
	s.mu.Lock()
	s.State = state
	if err != nil {
		s.LastErr = err.Error()
	}
	s.mu.Unlock()
}

func (s *volumeWatchState) setCursor(cursor uint64) {
	s.mu.Lock()
	if cursor > s.Cursor {
		s.Cursor = cursor
	}
	s.mu.Unlock()
}

// setStale records that this volume lags the disk, and why.
func (s *volumeWatchState) setStale(reason string) {
	s.mu.Lock()
	s.StaleReason = reason
	s.State = watchStateStale
	s.mu.Unlock()
}

// finishCompensation clears the stale marker after a successful scan: only now
// may the volume be reported as receiving events again.
func (s *volumeWatchState) finishCompensation() {
	s.mu.Lock()
	s.StaleReason = ""
	s.State = watchStateWatching
	s.Compensated++
	s.mu.Unlock()
}

// liveWatch supervises one Watch stream per volume and fans batches out to the
// L1 storage sink and the optional L2 content pipeline.
type liveWatch struct {
	store *storage.Engine
	cfg   WatchConfig
	sink  *provider.StorageEventSink
	l2    *L2Pipeline

	// paths derives volume-relative paths for events whose source only supplies a
	// parent key and a name (the Windows USN shape). Each volume has its own
	// batcher goroutine, so callers serialize through pathsMu.
	paths   *eventPathResolver
	pathsMu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	states     map[uint16]*volumeWatchState
	volByID    map[uint16]provider.VolumeInfo
	plan       map[uint16]catchUpPlan
	unresolved atomic.Uint64
}

func startLiveWatch(parent context.Context, store *storage.Engine, cfg WatchConfig, l2 *L2Pipeline) (*liveWatch, error) {
	if !cfg.Enabled {
		return &liveWatch{cfg: cfg, states: map[uint16]*volumeWatchState{}}, nil
	}
	if cfg.Provider == nil {
		return nil, errors.New("daemon: live watch requires a provider")
	}
	if store == nil {
		return nil, errors.New("daemon: live watch requires the storage engine")
	}
	volRoots := make(map[uint16]string, len(cfg.Volumes))
	volByID := make(map[uint16]provider.VolumeInfo, len(cfg.Volumes))
	for _, vol := range cfg.Volumes {
		volRoots[vol.VolID] = vol.RootPath
		volByID[vol.VolID] = vol
	}
	ctx, cancel := context.WithCancel(parent)
	w := &liveWatch{
		store:   store,
		cfg:     cfg,
		sink:    provider.NewStorageEventSink(store, volRoots, cfg.OnRescanDir),
		l2:      l2,
		paths:   newEventPathResolver(store),
		ctx:     ctx,
		cancel:  cancel,
		states:  make(map[uint16]*volumeWatchState, len(cfg.Volumes)),
		volByID: volByID,
		plan:    cfg.CatchUp,
	}
	// Degraded batches must always have a handler: without one the sink refuses to
	// advance the cursor and the changes would keep being retried, never applied.
	if w.sink != nil && cfg.OnRescanDir == nil {
		w.sink = provider.NewStorageEventSink(store, volRoots, func(ev provider.FileEvent) error {
			return w.rescanDir(ctx, ev)
		})
	}
	for _, vol := range cfg.Volumes {
		st := &volumeWatchState{VolID: vol.VolID, Root: vol.RootPath, State: watchStateWatching}
		w.states[vol.VolID] = st
		w.wg.Add(1)
		go func(vol provider.VolumeInfo, st *volumeWatchState) {
			defer w.wg.Done()
			w.runVolume(vol, st)
		}(vol, st)
	}
	return w, nil
}

func (w *liveWatch) runVolume(vol provider.VolumeInfo, st *volumeWatchState) {
	base := w.cfg.RetryDelay
	if base <= 0 {
		base = time.Second
	}
	backoff := base
	if plan, ok := w.plan[vol.VolID]; ok && plan.Stale != "" {
		// The index is known to lag the disk and no event source can replay the
		// gap, so rebuild before subscribing. Reporting "watching" here would be
		// the lie this whole change exists to remove.
		if !w.compensate(vol, st, plan.Stale, base) {
			return
		}
		backoff = base
	}
	for {
		if w.ctx.Err() != nil {
			return
		}
		err := w.watchOnce(vol, st)
		if err == nil || errors.Is(err, context.Canceled) || w.ctx.Err() != nil {
			return
		}
		if errors.Is(err, provider.ErrCursorExpired) {
			st.set(watchStateRebuilding, nil)
			if rerr := w.rebuildVolume(w.ctx, vol, st); rerr == nil {
				st.mu.Lock()
				st.Rebuilt++
				st.mu.Unlock()
				st.set(watchStateWatching, nil)
				backoff = base
				continue
			} else {
				st.set(watchStateRetrying, rerr)
			}
		} else {
			st.set(watchStateRetrying, err)
		}
		if !w.sleep(backoff) {
			return
		}
		backoff *= 2
		if cap := 30 * time.Second; backoff > cap {
			backoff = cap
		}
	}
}

func (w *liveWatch) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-w.ctx.Done():
		return false
	}
}

// watchOnce runs one Watch subscription until it fails or the daemon stops.
func (w *liveWatch) watchOnce(vol provider.VolumeInfo, st *volumeWatchState) error {
	st.set(watchStateWatching, nil)
	batcher := provider.NewBatcher(provider.BatcherOptions{
		Window:  w.cfg.Window,
		Pruner:  w.cfg.Pruner,
		OnBatch: w.dispatch,
	})
	batcher.Start(w.ctx)
	defer batcher.Close()

	since := w.sinceCursor(vol.VolID)
	st.setCursor(since)
	out := make(chan provider.FileEvent, watchEventBuffer)
	watchErr := make(chan error, 1)
	providerDone := make(chan struct{})
	go func() {
		defer close(providerDone)
		watchErr <- w.cfg.Provider.Watch(w.ctx, vol, since, out)
	}()
	// Shutdown must not return while a provider stream is still running.
	defer func() { <-providerDone }()

	for {
		select {
		case ev := <-out:
			if ev.VolID == 0 {
				ev.VolID = vol.VolID
			}
			batcher.Submit(ev)
			if ev.Cursor > 0 {
				st.setCursor(ev.Cursor)
			}
		case err := <-watchErr:
			return err
		case <-w.ctx.Done():
			// Drain events already handed to us before the last flush so the
			// final 150ms window is not lost on shutdown.
			for {
				select {
				case ev := <-out:
					if ev.VolID == 0 {
						ev.VolID = vol.VolID
					}
					batcher.Submit(ev)
				default:
					return w.ctx.Err()
				}
			}
		}
	}
}

// rescanDir rebuilds one directory subtree after an overload degradation. The
// directory is identified by node key; a zero key means the whole volume. Old
// rows under the target are invalidated first, then the subtree is rescanned so
// entries that disappeared from disk do not survive as ghosts.
func (w *liveWatch) rescanDir(ctx context.Context, ev provider.FileEvent) error {
	vol, ok := w.volByID[ev.VolID]
	if !ok {
		return fmt.Errorf("daemon: rescan for unknown volume %d", ev.VolID)
	}

	dirKey := ev.NodeKey
	if dirKey == 0 || ev.OldPath == "" && dirKey == vol.RootKey {
		// Degradation collapsed the whole volume; a full rebuild is the only
		// correct answer and it already commits its own cursor.
		return w.rebuildVolume(ctx, vol, w.state(ev.VolID))
	}

	dirPath := ev.OldPath
	if dirPath == "" {
		// Windows USN carries no path; resolve the directory from its key.
		w.pathsMu.Lock()
		w.paths.begin()
		p, err := w.paths.resolveNode(vol, dirKey)
		w.paths.end()
		w.pathsMu.Unlock()
		if err != nil {
			return fmt.Errorf("daemon: rescan dir %d: %w", dirKey, err)
		}
		if p == "" {
			dirPath = vol.RootPath
		} else {
			dirPath = filepath.Join(vol.RootPath, filepath.FromSlash(p))
		}
	}

	keys, rootParentKey, err := w.descendantKeys(ev.VolID, dirKey)
	if err != nil {
		return err
	}
	// Delete descendants only. The directory row itself is kept: ScanSubtreeWithRoot
	// re-emits it with ParentKey == NodeKey, which storage reads as "volume root",
	// and dropping the row first would detach a nested directory from its parent.
	if err := w.deleteKeys(ev.VolID, keys); err != nil {
		return err
	}

	// ScanSubtreeWithRoot marks its first record as a volume root (ParentKey ==
	// NodeKey) and resolves the key itself. Buffer the scan, then restore the
	// directory's real parent and apply through the engine: a dense segment
	// resolves parents only among its own records, so a subtree segment could not
	// reference a parent that lives in an earlier segment.
	var recs []provider.ScanRecord
	collector := provider.SegmentWriterFunc(func(rec provider.ScanRecord) error {
		recs = append(recs, rec)
		return nil
	})
	if err := w.cfg.Provider.ScanSubtreeWithRoot(ctx, vol, dirPath, collector); err != nil {
		return err
	}
	for i := range recs {
		if i == 0 && rootParentKey != 0 && recs[i].ParentKey == recs[i].NodeKey {
			recs[i].ParentKey = rootParentKey
		}
	}
	for start := 0; start < len(recs); start += 4096 {
		end := start + 4096
		if end > len(recs) {
			end = len(recs)
		}
		muts := make([]storage.Mutation, 0, end-start)
		for _, rec := range recs[start:end] {
			flags := rec.Flags
			if storage.HasNonASCII(rec.Name) {
				flags |= storage.FlagNonASCII
			}
			size := rec.Size
			if size < 0 {
				size = 0
			}
			muts = append(muts, storage.Mutation{
				Op:        storage.OpCreate,
				VolID:     ev.VolID,
				NodeKey:   rec.NodeKey,
				ParentKey: rec.ParentKey,
				Name:      rec.Name,
				Flags:     flags,
				Size:      size,
				ModTime:   rec.ModTime,
			})
		}
		if err := w.store.ApplyBatch(muts); err != nil {
			return err
		}
	}
	return nil
}

// descendantKeys returns the node keys strictly beneath dirKey, and dirKey's own
// parent node key (needed because a subtree scan re-emits the directory as if it
// were a volume root).
func (w *liveWatch) descendantKeys(volID uint16, dirKey uint64) ([]uint64, uint64, error) {
	snap := w.store.AcquireSnapshot()
	defer snap.Release()

	rootID, ok := snap.LookupLiveNodeID(volID, dirKey)
	if !ok {
		return nil, 0, nil
	}
	var rootParentKey uint64
	children := make(map[uint32][]uint32, 64)
	keysByNode := make(map[uint32]uint64, 64)
	snap.ForEachKey(func(v uint16, nodeKey uint64, nodeID uint32) bool {
		if v == volID {
			keysByNode[nodeID] = nodeKey
		}
		return true
	})
	snap.ForEachLive(func(nodeID uint32, node storage.HotNode, _ []byte) bool {
		if node.VolID == volID && node.ParentIdx != storage.RootParentIdx && node.ParentIdx != storage.OrphanParentIdx {
			children[node.ParentIdx] = append(children[node.ParentIdx], nodeID)
		}
		return true
	})
	if rootNode, _, ok := snap.LookupNode(rootID); ok {
		rootParentKey = keysByNode[rootNode.ParentIdx]
	}

	queue := append([]uint32(nil), children[rootID]...)
	ids := make(map[uint32]struct{}, len(queue))
	for head := 0; head < len(queue); head++ {
		id := queue[head]
		if _, seen := ids[id]; seen {
			continue
		}
		ids[id] = struct{}{}
		queue = append(queue, children[id]...)
	}

	keys := make([]uint64, 0, len(ids))
	for id := range ids {
		if k, ok := keysByNode[id]; ok {
			keys = append(keys, k)
		}
	}
	return keys, rootParentKey, nil
}

// deleteKeys tombstones node keys in bounded batches so a large subtree or volume
// rebuild does not build one oversized mutation slice.
func (w *liveWatch) deleteKeys(volID uint16, keys []uint64) error {
	const deleteBatch = 4096
	for start := 0; start < len(keys); start += deleteBatch {
		end := start + deleteBatch
		if end > len(keys) {
			end = len(keys)
		}
		muts := make([]storage.Mutation, 0, end-start)
		for _, k := range keys[start:end] {
			muts = append(muts, storage.Mutation{Op: storage.OpDelete, VolID: volID, NodeKey: k})
		}
		if err := w.store.ApplyBatch(muts); err != nil {
			return err
		}
	}
	return nil
}

// rebuildVolume invalidates every row of vol, rescans it from scratch, and
// commits the new journal cursor.
func (w *liveWatch) rebuildVolume(ctx context.Context, vol provider.VolumeInfo, st *volumeWatchState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var refs []storage.NodeKeyRef
	snap := w.store.AcquireSnapshot()
	snap.ForEachKey(func(volID uint16, nodeKey uint64, _ uint32) bool {
		if volID == vol.VolID {
			refs = append(refs, storage.NodeKeyRef{VolID: volID, NodeKey: nodeKey})
		}
		return true
	})
	snap.Release()

	keys := make([]uint64, len(refs))
	for i, ref := range refs {
		keys[i] = ref.NodeKey
	}
	if err := w.deleteKeys(vol.VolID, keys); err != nil {
		return err
	}

	sw, err := provider.NewStorageSegmentWriter(w.store, vol)
	if err != nil {
		return err
	}
	cursor, err := w.cfg.Provider.FullScan(ctx, vol, sw)
	if err != nil {
		sw.Abort()
		return err
	}
	if _, err := sw.Commit(cursor); err != nil {
		return err
	}
	st.setCursor(cursor)
	return nil
}

// sinceCursor returns the cursor to hand to provider.Watch.
//
// With a plan, only a volume whose persisted cursor is a real journal position
// inherits it; everything else starts at zero, because on those platforms the
// stored value is this process's own sequence number from a previous process.
func (w *liveWatch) sinceCursor(volID uint16) uint64 {
	if w.plan != nil {
		return w.plan[volID].ResumeFrom
	}
	if vc, ok := w.store.VolumeCursor(volID); ok {
		return vc.Cursor
	}
	return 0
}

// compensate rebuilds a volume that cannot be resumed from its persisted cursor,
// retrying with backoff until it succeeds or the daemon stops. It reports whether
// the volume is now current.
func (w *liveWatch) compensate(vol provider.VolumeInfo, st *volumeWatchState, reason string, base time.Duration) bool {
	st.setStale(reason)
	backoff := base
	for {
		if w.ctx.Err() != nil {
			return false
		}
		st.set(watchStateRebuilding, nil)
		if err := w.rebuildVolume(w.ctx, vol, st); err == nil {
			st.finishCompensation()
			return true
		} else {
			// The stale reason stays: the volume is still behind, and the error
			// says why the recovery has not finished.
			st.set(watchStateRetrying, err)
		}
		if !w.sleep(backoff) {
			return false
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

// dispatch delivers one coalesced batch to L1 first, then to L2.
//
// Paths are resolved BEFORE L1 applies the batch: a delete tombstones the node in
// L1, after which its key can no longer be resolved to a path. Events whose source
// already supplies a path keep it verbatim.
func (w *liveWatch) dispatch(batch provider.EventBatch) {
	w.resolveBatchPaths(batch.Events)
	// Report only cursors L1 actually persisted: a degraded volume whose refresh
	// failed must not look like it caught up.
	applied := w.sink.HandleBatchTracked(batch)
	if w.l2 != nil {
		w.l2.HandleBatch(batch)
	}
	for volID, cursor := range applied {
		if st := w.state(volID); st != nil {
			st.setCursor(cursor)
		}
	}
}

// resolveBatchPaths fills in RelPath for events that lack one. It runs before L1
// applies the batch, so a delete still resolves: once applied, its key is gone.
func (w *liveWatch) resolveBatchPaths(events []provider.FileEvent) {
	if w.paths == nil {
		return
	}
	need := false
	for i := range events {
		if events[i].RelPath == "" && events[i].Type != provider.EventRescanDir {
			need = true
			break
		}
	}
	if !need {
		return
	}
	w.pathsMu.Lock()
	defer w.pathsMu.Unlock()
	w.paths.begin()
	defer w.paths.end()

	for i := range events {
		ev := &events[i]
		if ev.RelPath != "" || ev.Type == provider.EventRescanDir {
			continue
		}
		vol, ok := w.volByID[ev.VolID]
		if !ok {
			w.unresolved.Add(1)
			continue
		}
		p, err := w.paths.relPath(vol, *ev)
		if err != nil || p == "" {
			w.unresolved.Add(1)
			continue
		}
		ev.RelPath = p
	}
}

func (w *liveWatch) state(volID uint16) *volumeWatchState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.states[volID]
}

// Close stops all watchers and flushes buffered events.
func (w *liveWatch) Close() {
	if w.cancel == nil {
		return
	}
	w.cancel()
	w.wg.Wait()
}

// Enabled reports whether live delivery is active.
func (w *liveWatch) Enabled() bool { return w != nil && w.cancel != nil }

// volumeSnapshots returns a stable copy of per-volume states for status output.
func (w *liveWatch) volumeSnapshots() []volumeStatus {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]volumeStatus, 0, len(w.states))
	for _, st := range w.states {
		st.mu.Lock()
		out = append(out, volumeStatus{
			VolID:       st.VolID,
			Root:        st.Root,
			State:       string(st.State),
			Cursor:      st.Cursor,
			LastErr:     st.LastErr,
			Rebuilt:     st.Rebuilt,
			StaleReason: st.StaleReason,
			Compensated: st.Compensated,
		})
		st.mu.Unlock()
	}
	return out
}

// WatchStatus implements ipc.AdminWatch for the daemon status RPC.
func (w *liveWatch) WatchStatus() ipc.WatchStatus {
	internal := w.status()
	out := ipc.WatchStatus{
		Enabled:         internal.Enabled,
		Volumes:         make([]ipc.VolumeWatchStatus, 0, len(internal.Volumes)),
		UnresolvedPaths: w.unresolvedLoad(),
	}
	for _, v := range internal.Volumes {
		out.Volumes = append(out.Volumes, ipc.VolumeWatchStatus{
			VolID:       v.VolID,
			Root:        v.Root,
			State:       v.State,
			Cursor:      v.Cursor,
			LastErr:     v.LastErr,
			Rebuilt:     v.Rebuilt,
			StaleReason: v.StaleReason,
			Compensated: v.Compensated,
		})
	}
	return out
}

func (w *liveWatch) unresolvedLoad() uint64 {
	if w == nil {
		return 0
	}
	return w.unresolved.Load()
}

// volumeStatus is the JSON shape of one volume's watch state.
type volumeStatus struct {
	VolID   uint16 `json:"vol_id"`
	Root    string `json:"root"`
	State   string `json:"state"`
	Cursor  uint64 `json:"cursor"`
	LastErr string `json:"last_error,omitempty"`
	Rebuilt uint64 `json:"rebuilt"`
	// StaleReason explains why the index lags the disk; empty when it does not.
	StaleReason string `json:"stale_reason,omitempty"`
	// Compensated counts completed compensating scans.
	Compensated uint64 `json:"compensated,omitempty"`
}

// watchStatus is the JSON shape of the `watch.status` admin operation.
type watchStatus struct {
	Enabled bool           `json:"enabled"`
	Volumes []volumeStatus `json:"volumes"`
}

func (w *liveWatch) status() watchStatus {
	if w == nil {
		return watchStatus{Enabled: false, Volumes: []volumeStatus{}}
	}
	vols := w.volumeSnapshots()
	if vols == nil {
		vols = []volumeStatus{}
	}
	return watchStatus{Enabled: w.Enabled(), Volumes: vols}
}
