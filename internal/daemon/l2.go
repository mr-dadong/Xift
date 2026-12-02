package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mr-dadong/Xift/internal/l2search"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/storage/lsm"
)

// L2Config configures the whitelisted content index served by the daemon.
type L2Config struct {
	// VolRoots maps a volume ID to its filesystem root so that volume-relative
	// event paths can be turned into absolute paths.
	VolRoots map[uint16]string
	// Roots are whitelisted directories indexed at startup. Roots persisted by
	// earlier `l2 add` calls are restored as well.
	Roots []string
	// Scanner drives the initial index from the L1 subtree scan so document
	// keys match L1 exactly. It is required.
	Scanner l2search.SubtreeScanner
	// Excluder mirrors L1 pruning (HardExclude / Fold) for whitelisted trees.
	Excluder     l2search.Excluder
	MaxFileBytes int64
	DiskCapBytes int64
	CacheBytes   int64
	Debounce     time.Duration
	BatchDocs    int
	// Validation decides which whitelisted roots get a pass when the pipeline
	// opens. The zero value validates every root, which is also the right answer
	// when nothing else can refresh the content index.
	Validation ValidationPolicy
}

// ValidationPolicy scopes the start-up validation pass.
//
// A root under a stale volume needs a pass: no event will ever report what
// changed while the daemon was down. A root under a volume whose index could be
// resumed does not: the downtime's events are replayed into the watcher and reach
// L2 like live ones. A root under no watched volume is validated, because there is
// nothing to prove it is current.
type ValidationPolicy struct {
	// All validates every root - used when live watch is off.
	All bool
	// StaleVolumes are the volume roots whose index could not be resumed.
	StaleVolumes []string
	// WatchedVolumes are every volume root the watcher serves.
	WatchedVolumes []string
}

// L2Pipeline routes kernel events into the L2 content index. HandleBatch only
// records paths under the whitelisted roots; all file reads and index writes
// happen on a single low-priority background worker, so L1 query latency is
// unaffected.
type L2Pipeline struct {
	store    *l2search.Store
	engine   *storage.Engine
	cache    *lsm.BlockCache
	ws       *l2search.Workspace
	volRoots map[uint16]string

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu            sync.Mutex
	indexing      map[string]bool
	skippedEvents atomic.Uint64
	indexErrors   atomic.Uint64
}

// OpenL2Pipeline opens the content index under dataDir/l2, restores the
// persisted whitelist and starts the background worker. Whitelisted roots begin
// indexing in the background; OpenL2Pipeline itself does not read user files.
func OpenL2Pipeline(parent context.Context, dataDir string, engine *storage.Engine, cfg L2Config) (*L2Pipeline, error) {
	if cfg.Scanner == nil {
		return nil, errors.New("daemon: L2 content index requires an L1 subtree scanner")
	}
	if engine == nil {
		return nil, errors.New("daemon: L2 content index requires the storage engine")
	}
	cacheBytes := cfg.CacheBytes
	if cacheBytes <= 0 {
		cacheBytes = l2search.DefaultCacheBytes
	}
	cache := lsm.NewBlockCache(cacheBytes)
	st, err := l2search.OpenStore(filepath.Join(dataDir, "l2"), cache)
	if err != nil {
		cache.Close()
		return nil, fmt.Errorf("daemon: open L2 store: %w", err)
	}
	if cfg.DiskCapBytes > 0 {
		st.SetDiskCap(cfg.DiskCapBytes)
	}
	ws := l2search.NewWorkspace(st, l2search.WSOptions{
		MaxFileBytes: cfg.MaxFileBytes,
		DiskCapBytes: cfg.DiskCapBytes,
		Debounce:     cfg.Debounce,
		BatchDocs:    cfg.BatchDocs,
		Scanner:      cfg.Scanner,
		Excluder:     cfg.Excluder,
	})
	ctx, cancel := context.WithCancel(parent)
	p := &L2Pipeline{
		store:    st,
		engine:   engine,
		cache:    cache,
		ws:       ws,
		volRoots: cfg.VolRoots,
		ctx:      ctx,
		cancel:   cancel,
		indexing: make(map[string]bool),
	}
	roots, err := l2search.LoadRoots(filepath.Join(dataDir, "l2"))
	if err != nil {
		cancel()
		_ = st.Close()
		cache.Close()
		return nil, err
	}
	for _, root := range cfg.Roots {
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		roots = appendRoot(roots, abs)
	}
	for _, root := range roots {
		ws.AddRoot(root)
	}
	ws.Start(ctx)
	p.scheduleStartupValidation(cfg.Validation)
	return p, nil
}

// ScheduleStartupValidation decides which whitelisted roots get a validation
// pass at start-up, and reports how many were scheduled.
//
// A root on a volume whose index could be resumed needs no pass: the events from
// the downtime are replayed into the watcher and reach L2 the same way live ones
// do. A root on a stale volume does - nothing will ever report those changes. A
// root that cannot be attributed to a watched volume is validated too, because
// there is nothing to prove it is current.
func (p *L2Pipeline) scheduleStartupValidation(policy ValidationPolicy) int {
	if p == nil {
		return 0
	}
	scheduled := 0
	for _, root := range p.ws.Roots() {
		if !rootNeedsValidation(root, policy) {
			continue
		}
		p.scheduleIndex(root)
		scheduled++
	}
	return scheduled
}

// rootNeedsValidation applies the three-way rule: stale wins, then watched
// volumes are trusted to their event replay, and anything unattributable is
// validated (cheap insurance against a content index stuck on old text).
func rootNeedsValidation(root string, policy ValidationPolicy) bool {
	if policy.All {
		return true
	}
	if rootUnderAny(root, policy.StaleVolumes) {
		return true
	}
	return !rootUnderAny(root, policy.WatchedVolumes)
}

func rootUnderAny(root string, volumes []string) bool {
	for _, vol := range volumes {
		if vol == "" {
			continue
		}
		if pathUnder(vol, root) {
			return true
		}
	}
	return false
}

// pathUnder reports whether child sits inside parent. filepath.Rel is used instead
// of a string prefix so C://docs2 is not treated as part of C://docs, and a root on
// another volume is rejected outright.
func pathUnder(parent, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// HandleBatch is a provider.Batcher sink: it filters events to whitelisted
// roots and appends them to the debounce queue. It never touches the disk.
func (p *L2Pipeline) HandleBatch(batch provider.EventBatch) {
	for i := range batch.Events {
		p.handleEvent(batch.Events[i])
	}
}

// AddRoot whitelists dir, persists it, and starts a background index pass.
func (p *L2Pipeline) AddRoot(dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("daemon: resolve L2 root: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("daemon: L2 root %q: %w", abs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("daemon: L2 root %q is not a directory", abs)
	}
	roots := p.ws.AddRoot(abs)
	if err := l2search.SaveRoots(p.store.Dir(), roots); err != nil {
		return roots, err
	}
	p.scheduleIndex(abs)
	return roots, nil
}

// RemoveRoot drops dir from the whitelist, purges its indexed documents and
// persists the new whitelist.
func (p *L2Pipeline) RemoveRoot(dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	roots := p.ws.RemoveRoot(abs)
	return roots, l2search.SaveRoots(p.store.Dir(), roots)
}

// CacheBytes reports the L2 block-cache budget, which is independent of L1.
func (p *L2Pipeline) CacheBytes() int64 { return p.cache.Limit() }

// Roots returns the current whitelist.
func (p *L2Pipeline) Roots() []string { return p.ws.Roots() }

// Status reports whitelist, indexing counters and disk usage.
func (p *L2Pipeline) Status() l2search.Stats {
	st := p.ws.Stats()
	st.Skipped[l2search.SkipNoPath] += int(p.skippedEvents.Load())
	st.Skipped[l2search.SkipReadError] += int(p.indexErrors.Load())
	return st
}

// Search returns the L1 node IDs whose content contains term. The second
// result reports whether the result set was truncated by budget.
func (p *L2Pipeline) Search(term []byte, budget int) ([]uint32, bool, error) {
	keys, truncated, err := p.ws.Search(term, budget)
	if err != nil {
		return nil, false, err
	}
	refs := make([]storage.NodeKeyRef, len(keys))
	for i, key := range keys {
		refs[i] = storage.NodeKeyRef{VolID: key.VolID, NodeKey: key.NodeKey}
	}
	return p.engine.LookupLiveNodeIDs(refs), truncated, nil
}

// searchKeys exposes raw document keys for tests that do not seed L1 rows.
func (p *L2Pipeline) searchKeys(term []byte, budget int) ([]l2search.DocKey, bool, error) {
	return p.ws.Search(term, budget)
}

// Close stops the worker and closes the content index.
func (p *L2Pipeline) Close() error {
	p.cancel()
	p.ws.Stop()
	p.wg.Wait()
	err := p.store.Close()
	p.cache.Close()
	return err
}

func (p *L2Pipeline) handleEvent(ev provider.FileEvent) {
	if ev.IsDir {
		return
	}
	switch ev.Type {
	case provider.EventRescanDir:
		return
	case provider.EventDelete:
		if path, ok := p.deletedPath(ev); ok {
			p.enqueue(false, path, ev)
		} else {
			p.skippedEvents.Add(1)
		}
	case provider.EventRename:
		// Renames keep the filesystem key, so the document identity (and its
		// content hit) survives; only the tracked path changes.
		if path, ok := p.currentPath(ev); ok {
			p.enqueue(true, path, ev)
		} else {
			p.skippedEvents.Add(1)
		}
	default: // create, modify
		if path, ok := p.currentPath(ev); ok {
			p.enqueue(true, path, ev)
		} else {
			p.skippedEvents.Add(1)
		}
	}
}

func (p *L2Pipeline) enqueue(index bool, path string, ev provider.FileEvent) {
	if ev.NodeKey == 0 || !p.ws.InRoot(path) {
		p.skippedEvents.Add(1)
		return
	}
	p.ws.EnqueueEvent(l2search.DocKey{VolID: ev.VolID, NodeKey: ev.NodeKey}, path, ev.ModTime, index)
}

// currentPath resolves the post-event path of ev.
func (p *L2Pipeline) currentPath(ev provider.FileEvent) (string, bool) {
	if ev.RelPath != "" {
		if root := p.volRoots[ev.VolID]; root != "" {
			return filepath.Clean(filepath.Join(root, filepath.FromSlash(ev.RelPath))), true
		}
	}
	if ev.OldPath != "" && filepath.IsAbs(ev.OldPath) {
		return filepath.Clean(ev.OldPath), true
	}
	return "", false
}

// deletedPath resolves the path that a delete or rename removed. Renames only
// qualify when the provider supplied an absolute source path.
func (p *L2Pipeline) deletedPath(ev provider.FileEvent) (string, bool) {
	if ev.OldPath != "" && filepath.IsAbs(ev.OldPath) {
		return filepath.Clean(ev.OldPath), true
	}
	if ev.Type == provider.EventDelete {
		return p.currentPath(ev)
	}
	return "", false
}

// scheduleIndex starts at most one background index pass per root. The pass is
// a plain goroutine (no query-path work) that yields before opening files.
func (p *L2Pipeline) scheduleIndex(root string) {
	p.mu.Lock()
	if p.indexing[root] {
		p.mu.Unlock()
		return
	}
	p.indexing[root] = true
	p.mu.Unlock()

	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer func() {
			p.mu.Lock()
			delete(p.indexing, root)
			p.mu.Unlock()
		}()
		runtime.Gosched()
		if err := p.ws.IndexScan(p.ctx, root); err != nil && !errors.Is(err, context.Canceled) {
			p.indexErrors.Add(1)
		}
	}()
}

func appendRoot(roots []string, root string) []string {
	for _, r := range roots {
		if r == root {
			return roots
		}
	}
	return append(roots, root)
}
