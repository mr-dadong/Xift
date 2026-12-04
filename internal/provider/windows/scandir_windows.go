//go:build windows

package windows

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
	// foldBoundary marks a subtree that is folded but was opened only to reach a
	// user whitelist deeper down. Inside it only ancestors of the whitelisted
	// path may descend; every sibling is emitted as a folded shell.
	foldBoundary bool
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

// scanDirectoryTopDown performs strictly read-only top-down early-stop scanning with Pruner,
// skipping directory junctions/reparse points to prevent infinite cycles.
//
// The walk runs on a bounded worker pool (see resolveWorkers). A child
// directory's own record is written by the parent's expansion before the child
// is queued, so every record's parent is always written first and ParentIdx
// resolution stays O(1) without an out-of-order buffer downstream.
//
// A full scan does not populate the live-watch path cache: the watcher resolves
// parent keys for its own events, and a scan writing one entry per file only
// burns map inserts nobody reads.
func (p *Provider) scanDirectoryTopDown(
	ctx context.Context,
	vol provider.VolumeInfo,
	rootPath string,
	rootKey uint64,
	emitRoot bool,
	writer provider.SegmentWriter,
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
	mode := vol.EffectiveScanMode()
	workers := provider.ResolveWorkers(p.opts.Workers)

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		qMu      sync.Mutex
		queue    = []scanDirJob{{diskDir: cleanRoot, relDir: "", parentKey: rootKey, depth: 1}}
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

	enqueueBatch := func(jobs []scanDirJob) {
		if len(jobs) == 0 {
			return
		}
		qMu.Lock()
		queue = append(queue, jobs...)
		inFlight += len(jobs)
		if len(jobs) == 1 {
			qCond.Signal()
		} else {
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
			scratch := workerScratch{
				buf:       newBatchDirBuf(batchDirBufSize),
				raw:       make([]batchDirEntry, 0, 128),
				entries:   make([]scannedDirEntry, 0, 128),
				names:     make([]string, 0, 128),
				childJobs: make([]scanDirJob, 0, 32),
				outRecs:   make([]provider.ScanRecord, 0, 128),
			}
			hasPrev := false
			for {
				qMu.Lock()
				if hasPrev {
					inFlight--
					if inFlight == 0 {
						qCond.Broadcast()
					}
					hasPrev = false
				}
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

				if err := p.processWindowsDir(scanCtx, vol, cleanRoot, mode, job, &scratch, writer, enqueueBatch); err != nil {
					setErr(err)
				}
				hasPrev = true
			}
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

// workerScratch holds per-worker reusable slices so hot-path directory
// expansion avoids allocating fresh entry/name/child slices on every directory.
type workerScratch struct {
	buf       []byte
	raw       []batchDirEntry
	entries   []scannedDirEntry
	names     []string
	childJobs []scanDirJob
	outRecs   []provider.ScanRecord
}

func dirNeedsIgnoreScope(names []string, caseInsensitive bool) bool {
	if filter.DetectProjectRoot(names, caseInsensitive) {
		return true
	}
	for _, n := range names {
		if caseInsensitive {
			if strings.EqualFold(n, ".gitignore") || strings.EqualFold(n, ".xiftignore") {
				return true
			}
		} else if n == ".gitignore" || n == ".xiftignore" {
			return true
		}
	}
	return false
}

// processWindowsDir expands one directory: enumerate, prune, emit, and batch-queue
// surviving child directories.
func (p *Provider) processWindowsDir(
	ctx context.Context,
	vol provider.VolumeInfo,
	cleanRoot string,
	mode provider.ScanMode,
	job scanDirJob,
	scratch *workerScratch,
	writer provider.SegmentWriter,
	enqueueBatch func([]scanDirJob),
) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	outRecs := scratch.outRecs[:0]
	defer func() {
		clear(outRecs)
		scratch.outRecs = outRecs[:0]
	}()
	emitRec := func(rec provider.ScanRecord) {
		outRecs = append(outRecs, rec)
	}
	flushRecs := func() error {
		if len(outRecs) == 0 {
			return nil
		}
		if bw, ok := writer.(provider.BatchSegmentWriter); ok {
			err := bw.WriteBatch(outRecs)
			clear(outRecs)
			outRecs = outRecs[:0]
			return err
		}
		for i := range outRecs {
			if err := writer.WriteRecord(outRecs[i]); err != nil {
				clear(outRecs)
				outRecs = outRecs[:0]
				return err
			}
		}
		clear(outRecs)
		outRecs = outRecs[:0]
		return nil
	}

	entries := scratch.entries[:0]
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
			emitRec(deferredDirRecord(vol, job, mt))
		}
		raw, err := readDirBatchHandleInto(h, scratch.buf, scratch.raw)
		scratch.raw = raw
		if err != nil {
			clear(raw)
			if wErr := flushRecs(); wErr != nil {
				return wErr
			}
			return tolerateDirError(job, cleanRoot, err)
		}
		for i := range raw {
			entries = append(entries, batchEntryToScanned(job.relDir, &raw[i]))
		}
		clear(raw)
	} else {
		if job.self != nil {
			emitRec(deferredDirRecord(vol, job, 0))
		}
		ents, err := os.ReadDir(job.diskDir)
		if err != nil {
			if wErr := flushRecs(); wErr != nil {
				return wErr
			}
			return tolerateDirError(job, cleanRoot, err)
		}
		for _, ent := range ents {
			entries = append(entries, basicEntryToScanned(job, ent))
		}
	}
	scratch.entries = entries
	defer clear(entries)

	names := scratch.names[:0]
	for i := range entries {
		names = append(names, entries[i].name)
	}
	scratch.names = names
	defer clear(names)

	stack := job.ignoreStack
	rules := p.pruner.Rules()
	if stack == nil && dirNeedsIgnoreScope(names, rules.CaseInsensitive()) {
		stack = filter.NewIgnoreStack(rules.CaseInsensitive(), rules.GitignoreIgnoreFiles())
	}
	if stack != nil {
		scope := p.pruner.EnterDirIgnoreScope(stack, job.diskDir, job.relDir, names)
		defer stack.RestoreScope(scope)
	}

	childJobs := scratch.childJobs[:0]
	defer func() {
		clear(childJobs)
		scratch.childJobs = childJobs[:0]
	}()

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
			dec := p.pruner.EvalTopDownDir(vol.VolID, e.key, e.name, relPath, job.depth, job.parentSystem, stack)
			if !dec.Keep {
				continue
			}
			flags := dec.Flags | extraFlags
			descend := dec.Descend
			if descend && job.foldBoundary && !rules.IsKeepTarget(relPath) {
				// A fold-boundary subtree is still folded: only the ancestor chain
				// of a whitelisted path may continue, everything else is a shell.
				descend = false
				flags |= storage.FlagFolded
			}
			// Never descend into junctions / symlinks (reparse points) to prevent cycles.
			if descend && !e.isReparse {
				// Defer the record to the child's own expansion: it then uses the
				// authoritative handle timestamp, which keeps repeated scans of an
				// unchanged tree byte-identical.
				var childStack *filter.IgnoreStack
				if stack != nil {
					childStack = stack.Clone()
				}
				childJobs = append(childJobs, scanDirJob{
					diskDir:      filepath.Join(job.diskDir, e.name),
					relDir:       relPath,
					parentKey:    e.key,
					depth:        job.depth + 1,
					parentSystem: (dec.Flags & storage.FlagSystem) != 0,
					ignoreStack:  childStack,
					foldBoundary: job.foldBoundary || dec.FoldBoundary,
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
			// Folded shell or reparse point: no expansion, write it now.
			emitRec(provider.ScanRecord{
				VolID:     vol.VolID,
				NodeKey:   e.key,
				ParentKey: job.parentKey,
				Name:      e.name,
				Flags:     flags,
				ModTime:   e.modTime,
			})
			continue
		}

		dec := p.pruner.EvalTopDownFile(e.name, relPath, job.parentSystem, stack)
		if !dec.Keep {
			continue
		}
		emitRec(provider.ScanRecord{
			VolID:     vol.VolID,
			NodeKey:   e.key,
			ParentKey: job.parentKey,
			Name:      e.name,
			Flags:     dec.Flags | extraFlags,
			Size:      e.size,
			ModTime:   e.modTime,
		})
	}

	// Flush this directory's own record and file records before enqueuing child
	// directories so every parent record strictly precedes its descendants.
	if err := flushRecs(); err != nil {
		return err
	}
	if len(childJobs) > 0 {
		enqueueBatch(childJobs)
	}
	return nil
}

func deferredDirRecord(vol provider.VolumeInfo, job scanDirJob, mtime int64) provider.ScanRecord {
	if mtime == 0 {
		mtime = job.self.modTime
	}
	return provider.ScanRecord{
		VolID:     vol.VolID,
		NodeKey:   job.self.key,
		ParentKey: job.self.parentKey,
		Name:      job.self.name,
		Flags:     job.self.flags,
		ModTime:   mtime,
	}
}

// writeDeferredDir emits a directory record that was deferred from its parent's
// expansion. mtime 0 keeps the listing value (used when the directory cannot be
// opened, or for tiers whose listing value is already authoritative).
func writeDeferredDir(writer provider.SegmentWriter, vol provider.VolumeInfo, job scanDirJob, mtime int64) error {
	if job.self == nil {
		return nil
	}
	return writer.WriteRecord(deferredDirRecord(vol, job, mtime))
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
