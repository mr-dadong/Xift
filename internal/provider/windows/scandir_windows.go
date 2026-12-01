//go:build windows

package windows

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// scanDirJob is one directory awaiting expansion by the scan worker pool.
type scanDirJob struct {
	diskDir      string
	relDir       string
	parentKey    uint64
	depth        int
	parentSystem bool
	ignoreStack  *filter.IgnoreStack
	// self carries this directory's own record when it was deferred from the
	// parent's expansion. Descended directories write it from their own handle
	// so the stored timestamp matches the authoritative MFT value instead of a
	// possibly-lagging directory-index entry.
	self *pendingDirRecord
}

// pendingDirRecord is a directory record awaiting its authoritative timestamp.
// parentKey is the directory's own parent; job.parentKey is the key its children
// must use, and the two differ, so both are carried explicitly.
type pendingDirRecord struct {
	key       uint64
	parentKey uint64
	name      string
	flags     uint16
	modTime   int64
}

// scannedDirEntry normalizes what the two enumeration tiers return so the
// per-entry pruning, flag and record logic stays identical for both.
// In batch mode every metadata field arrives with the directory listing; in
// basic mode they come from a per-entry read-only handle.
type scannedDirEntry struct {
	name      string
	key       uint64
	size      int64
	modTime   int64
	attrs     uint32
	isDir     bool
	isReparse bool
	metaOK    bool
}

// volumeRootNodeName is the Windows tier's view of provider.VolumeRootNodeName.
// It is kept as a thin local alias so the scandir tests and call sites read in
// the platform's own terms.
func volumeRootNodeName(rootPath string) string {
	return provider.VolumeRootNodeName(rootPath)
}

// resolveWorkers decides the scan worker count. An explicit positive request is
// honoured verbatim. The default sits at the throughput knee instead of scaling
// with every core: measured on a 16-core box, wall time is flat from 8 to 16
// workers (11.63s vs 11.64s on a 466k-entry volume) while process CPU rises from
// 48% to 91% of all cores, so the extra threads only steal CPU from the UI.
//
// The default is half the cores clamped to [4, 8] so small laptops are not
// oversubscribed and big workstations do not flood the filesystem filter stack.
func resolveWorkers(configured, gomaxprocs int) int {
	if configured > 0 {
		return configured
	}
	if gomaxprocs < 1 {
		gomaxprocs = 1
	}
	w := gomaxprocs / 2
	// Keep at least 4 workers so small machines still parallelise directory
	// opens, but never ask for more workers than there are cores.
	floor := 4
	if floor > gomaxprocs {
		floor = gomaxprocs
	}
	if w < floor {
		w = floor
	}
	if w > 8 {
		w = 8
	}
	return w
}

// scanDirectoryTopDown performs strictly read-only top-down early-stop scanning with Pruner,
// skipping directory junctions/reparse points to prevent infinite cycles.
//
// The walk runs on a bounded worker pool (default min(GOMAXPROCS, 16)). A child
// directory's own record is written by the parent's expansion before the child
// is queued, so every record's parent is always written first and ParentIdx
// resolution stays O(1) without an out-of-order buffer downstream.
func (p *Provider) scanDirectoryTopDown(
	ctx context.Context,
	vol provider.VolumeInfo,
	rootPath string,
	rootKey uint64,
	emitRoot bool,
	writer provider.SegmentWriter,
	cache *pathKeyCache,
) error {
	cleanRoot := filepath.Clean(rootPath)
	if rootKey == 0 {
		if k, _, _, _, ok := getFileKeyAndMetaReadOnly(cleanRoot); ok && k != 0 {
			rootKey = k
		} else {
			rootKey = fallbackPathHash(cleanRoot)
		}
	}

	rootName := volumeRootNodeName(rootPath)
	if emitRoot {
		if err := writer.WriteRecord(provider.ScanRecord{
			VolID:     vol.VolID,
			NodeKey:   rootKey,
			ParentKey: rootKey,
			Name:      rootName,
			Flags:     storage.FlagDir,
		}); err != nil {
			return err
		}
	}
	if cache != nil {
		cache.put("", cachedPathEntry{nodeKey: rootKey, parentKey: rootKey, isDir: true})
	}

	mode := vol.EffectiveScanMode()
	rules := p.pruner.Rules()
	rootStack := filter.NewIgnoreStack(rules.CaseInsensitive(), rules.GitignoreIgnoreFiles())

	workers := resolveWorkers(p.opts.Workers, runtime.GOMAXPROCS(0))

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		qMu      sync.Mutex
		queue    = []scanDirJob{{diskDir: cleanRoot, relDir: "", parentKey: rootKey, depth: 1, ignoreStack: rootStack}}
		inFlight = 1
		qCond    = sync.NewCond(&qMu)

		errOnce  sync.Once
		firstErr error
	)

	setErr := func(err error) {
		if err == nil {
			return
		}
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	enqueue := func(job scanDirJob) {
		qMu.Lock()
		queue = append(queue, job)
		inFlight++
		qCond.Signal()
		qMu.Unlock()
	}

	finishOne := func() {
		qMu.Lock()
		inFlight--
		if inFlight == 0 {
			qCond.Broadcast()
		}
		qMu.Unlock()
	}

	// Ensure context cancellation wakes idle workers waiting on qCond.
	stopWake := make(chan struct{})
	go func() {
		select {
		case <-scanCtx.Done():
			qMu.Lock()
			qCond.Broadcast()
			qMu.Unlock()
		case <-stopWake:
		}
	}()
	defer close(stopWake)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !p.opts.DisableLowPriority {
				restore := provider.SetLowPriorityThread()
				defer restore()
			}
			buf := newBatchDirBuf(batchDirBufSize)
			for {
				qMu.Lock()
				for len(queue) == 0 && inFlight > 0 && scanCtx.Err() == nil {
					qCond.Wait()
				}
				if scanCtx.Err() != nil || (len(queue) == 0 && inFlight == 0) {
					qMu.Unlock()
					return
				}
				job := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				qMu.Unlock()

				if err := p.processWindowsDir(scanCtx, vol, cleanRoot, mode, job, buf, writer, cache, enqueue); err != nil {
					setErr(err)
				}
				finishOne()
			}
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

// processWindowsDir expands one directory: enumerate, prune, emit, and queue
// surviving child directories.
func (p *Provider) processWindowsDir(
	ctx context.Context,
	vol provider.VolumeInfo,
	cleanRoot string,
	mode provider.ScanMode,
	job scanDirJob,
	buf []byte,
	writer provider.SegmentWriter,
	cache *pathKeyCache,
	enqueue func(scanDirJob),
) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	var entries []scannedDirEntry
	if mode == provider.ScanModeBatch {
		h, err := openBatchDir(job.diskDir)
		if err != nil {
			// The directory itself was already accepted by the parent, so keep
			// its record even when it cannot be expanded.
			if wErr := writeDeferredDir(writer, vol, job, 0); wErr != nil {
				return wErr
			}
			return tolerateDirError(job, cleanRoot, err)
		}
		defer windows.CloseHandle(h)

		if job.self != nil {
			mt, _ := dirMtimeFromHandle(h)
			if err := writeDeferredDir(writer, vol, job, mt); err != nil {
				return err
			}
		}
		raw, err := readDirBatchHandle(h, buf)
		if err != nil {
			return tolerateDirError(job, cleanRoot, err)
		}
		entries = make([]scannedDirEntry, 0, len(raw))
		for i := range raw {
			entries = append(entries, batchEntryToScanned(job.relDir, &raw[i]))
		}
	} else {
		if job.self != nil {
			if err := writeDeferredDir(writer, vol, job, 0); err != nil {
				return err
			}
		}
		ents, err := os.ReadDir(job.diskDir)
		if err != nil {
			return tolerateDirError(job, cleanRoot, err)
		}
		entries = make([]scannedDirEntry, 0, len(ents))
		for _, ent := range ents {
			entries = append(entries, basicEntryToScanned(job, ent))
		}
	}

	names := make([]string, len(entries))
	for i := range entries {
		names[i] = entries[i].name
	}
	scope := p.pruner.EnterDirIgnoreScope(job.ignoreStack, job.diskDir, job.relDir, names)
	defer job.ignoreStack.RestoreScope(scope)

	for i := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := &entries[i]
		relPath := e.name
		if job.relDir != "" {
			relPath = job.relDir + "/" + e.name
		}

		var extraFlags uint16
		if e.attrs&windows.FILE_ATTRIBUTE_HIDDEN != 0 {
			extraFlags |= storage.FlagHidden
		}
		if e.isReparse {
			extraFlags |= storage.FlagSymlink
		}

		if e.isDir {
			dec := p.pruner.EvalTopDownDir(vol.VolID, e.key, e.name, relPath, job.depth, job.parentSystem, job.ignoreStack)
			if !dec.Keep {
				continue
			}
			flags := dec.Flags | extraFlags
			if cache != nil {
				cache.put(relPath, cachedPathEntry{nodeKey: e.key, parentKey: job.parentKey, isDir: true})
			}
			// Never descend into junctions / symlinks (reparse points) to prevent cycles.
			if dec.Descend && !e.isReparse {
				// Defer the record to the child's own expansion: it then uses the
				// authoritative handle timestamp, which keeps repeated scans of an
				// unchanged tree byte-identical.
				enqueue(scanDirJob{
					diskDir:      filepath.Join(job.diskDir, e.name),
					relDir:       relPath,
					parentKey:    e.key,
					depth:        job.depth + 1,
					parentSystem: (dec.Flags & storage.FlagSystem) != 0,
					ignoreStack:  job.ignoreStack.Clone(),
					self: &pendingDirRecord{
						key:       e.key,
						parentKey: job.parentKey,
						name:      e.name,
						flags:     flags,
						modTime:   e.modTime,
					},
				})
				continue
			}
			// Folded shell or reparse point: no expansion, write it now. Batch
			// listings can lag the authoritative timestamp for directories, so
			// re-read it with a read-only handle to stay identical to the
			// per-entry tier.
			mt := e.modTime
			if mode == provider.ScanModeBatch {
				if _, _, m, _, okMeta := getFileKeyAndMetaReadOnly(filepath.Join(job.diskDir, e.name)); okMeta {
					mt = m
				}
			}
			if err := writer.WriteRecord(provider.ScanRecord{
				VolID:     vol.VolID,
				NodeKey:   e.key,
				ParentKey: job.parentKey,
				Name:      e.name,
				Flags:     flags,
				ModTime:   mt,
			}); err != nil {
				return err
			}
			continue
		}

		dec := p.pruner.EvalTopDownFile(e.name, relPath, job.parentSystem, job.ignoreStack)
		if !dec.Keep {
			continue
		}
		if err := writer.WriteRecord(provider.ScanRecord{
			VolID:     vol.VolID,
			NodeKey:   e.key,
			ParentKey: job.parentKey,
			Name:      e.name,
			Flags:     dec.Flags | extraFlags,
			Size:      e.size,
			ModTime:   e.modTime,
		}); err != nil {
			return err
		}
		if cache != nil {
			cache.put(relPath, cachedPathEntry{nodeKey: e.key, parentKey: job.parentKey, isDir: false})
		}
	}
	return nil
}

// writeDeferredDir emits a directory record that was deferred from its parent's
// expansion. mtime 0 keeps the listing value (used when the directory cannot be
// opened, or for tiers whose listing value is already authoritative).
func writeDeferredDir(writer provider.SegmentWriter, vol provider.VolumeInfo, job scanDirJob, mtime int64) error {
	if job.self == nil {
		return nil
	}
	if mtime == 0 {
		mtime = job.self.modTime
	}
	return writer.WriteRecord(provider.ScanRecord{
		VolID:     vol.VolID,
		NodeKey:   job.self.key,
		ParentKey: job.self.parentKey,
		Name:      job.self.name,
		Flags:     job.self.flags,
		ModTime:   mtime,
	})
}

// tolerateDirError keeps the historical error policy: an unreadable scan root
// fails the scan, an unreadable subdirectory is skipped silently.
func tolerateDirError(job scanDirJob, cleanRoot string, err error) error {
	if job.depth == 1 && job.diskDir == cleanRoot {
		if errors.Is(err, fs.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return provider.ErrPermissionDenied
		}
		return err
	}
	return nil
}

// batchEntryToScanned converts one batched directory record. A zero file
// reference (FAT/exFAT) falls back to the same relative-path hash the
// per-entry tier uses, keeping node keys stable across tiers.
func batchEntryToScanned(relDir string, e *batchDirEntry) scannedDirEntry {
	out := scannedDirEntry{
		name:    e.name,
		key:     e.frn,
		size:    e.size,
		modTime: e.mtime,
		attrs:   e.attrs,
		metaOK:  true,
	}
	out.isDir = e.attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	out.isReparse = e.attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	if out.key == 0 {
		relPath := e.name
		if relDir != "" {
			relPath = relDir + "/" + e.name
		}
		out.key = fallbackPathHash(relPath)
	}
	return out
}

// basicEntryToScanned converts one entry via a per-entry read-only handle,
// matching the historical fallback behaviour exactly.
func basicEntryToScanned(job scanDirJob, ent os.DirEntry) scannedDirEntry {
	name := ent.Name()
	fullPath := filepath.Join(job.diskDir, name)
	relPath := name
	if job.relDir != "" {
		relPath = job.relDir + "/" + name
	}

	key, size, modTime, attrs, okMeta := getFileKeyAndMetaReadOnly(fullPath)
	out := scannedDirEntry{
		name:    name,
		key:     key,
		size:    size,
		modTime: modTime,
		attrs:   attrs,
		metaOK:  okMeta,
		isDir:   ent.IsDir(),
		isReparse: (attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0) ||
			ent.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 ||
			(!okMeta && isReparsePointPath(fullPath)),
	}
	if okMeta {
		out.isDir = attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	}
	if !okMeta || key == 0 {
		out.key = fallbackPathHash(relPath)
		if info, iErr := ent.Info(); iErr == nil {
			out.size = info.Size()
			out.modTime = info.ModTime().UnixNano()
		}
	}
	return out
}
