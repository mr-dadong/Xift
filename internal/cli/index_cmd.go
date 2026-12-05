package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/indexmeta"
	"github.com/mr-dadong/Xift/internal/indexprogress"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/provider/platform"
	"github.com/mr-dadong/Xift/internal/storage"
)

// IndexStats is the structured summary returned by `xift index --json`.
type IndexStats struct {
	DataDir      string                  `json:"data_dir"`
	IndexedNodes uint64                  `json:"indexed_nodes"`
	Volumes      int                     `json:"volumes"`
	Workers      int                     `json:"workers"`
	DurationMs   float64                 `json:"duration_ms"`
	VolumeScans  []VolumeScanSummaryLine `json:"volume_scans,omitempty"`
}

// VolumeScanSummaryLine reports, per volume, which collection path the scan
// actually took and why. It is an additive optional field, so older clients keep
// parsing the output.
type VolumeScanSummaryLine struct {
	Root   string `json:"root"`
	Mode   string `json:"mode"`
	Reason string `json:"reason,omitempty"`
}

func runIndex(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fsFlags := flag.NewFlagSet("xift index", flag.ContinueOnError)
	fsFlags.SetOutput(stderr)

	var (
		dataDir      string
		rebuild      bool
		noPrune      bool
		asJSON       bool
		workers      int
		progressFile string
	)
	fsFlags.StringVar(&dataDir, "data-dir", defaultDataDir(), "index data directory")
	fsFlags.BoolVar(&rebuild, "rebuild", false, "clear existing index before scanning")
	fsFlags.BoolVar(&noPrune, "no-prune", false, "disable default noise pruning presets")
	fsFlags.BoolVar(&asJSON, "json", false, "output JSON stats")
	fsFlags.IntVar(&workers, "workers", 0, "scan concurrency (0 = throughput-knee default)")
	fsFlags.StringVar(&progressFile, "progress-file", "", "publish live build progress to this file (used by the desktop UI)")

	if err := fsFlags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if rebuild {
		indexmeta.Remove(indexmeta.Path(dataDir))
		if err := os.RemoveAll(filepath.Join(dataDir, "index")); err != nil {
			fmt.Fprintf(stderr, "xift index: clear old index: %v\n", err)
			return 1
		}
	}

	reporter := indexprogress.NewReporter(progressFile)
	reporter.Start(0)
	defer reporter.Close()

	start := time.Now()
	store, err := storage.Open(dataDir, storage.Options{})
	if err != nil {
		reporter.SetError(fmt.Sprintf("open storage: %v", err))
		fmt.Fprintf(stderr, "xift index: open storage %q: %v\n", dataDir, err)
		return 1
	}
	defer store.Close()

	var pruner *filter.Pruner
	if noPrune {
		disabled := make(map[filter.ProfileID]bool)
		for _, prof := range filter.BuiltInProfiles() {
			disabled[prof.ID] = false
		}
		pruner = filter.NewPruner(filter.NewRuleEngine(filter.RuleEngineConfig{EnabledProfiles: disabled}), nil)
	} else {
		pruner = filter.NewPruner(nil, nil)
	}

	targets := fsFlags.Args()
	var totalNodes uint64
	volumes := 0
	var extraScanLines []VolumeScanSummaryLine

	if len(targets) > 0 {
		// Resolve first so the progress volume roots match the ones
		// indexDirectoryTree reports back through Begin/EndVolume.
		absTargets := make([]string, 0, len(targets))
		for _, rawTarget := range targets {
			absPath, err := filepath.Abs(rawTarget)
			if err != nil {
				fmt.Fprintf(stderr, "xift index: resolve %q: %v\n", rawTarget, err)
				return 1
			}
			absTargets = append(absTargets, absPath)
		}
		reporter.SetVolumes(absTargets)
		for idx, absPath := range absTargets {
			// Each target is scanned as its own volume rooted at absPath; the
			// index's own data dir lives inside some of those roots.
			if err := installSelfDataDirRulesForCLI(pruner.Rules(), dataDir, map[uint16]string{uint16(idx + 1): absPath}); err != nil {
				fmt.Fprintf(stderr, "xift index: %v\n", err)
				return 1
			}
			n, err := indexDirectoryTree(ctx, store, pruner, uint16(idx+1), absPath, reporter)
			if err != nil {
				fmt.Fprintf(stderr, "xift index: scan %q: %v\n", absPath, err)
				return 1
			}
			totalNodes += uint64(n)
			volumes++
		}
	} else {
		prov, err := platform.NewDefaultProvider(pruner, provider.Options{Workers: workers})
		if err != nil {
			fmt.Fprintf(stderr, "xift index: init platform provider: %v\n", err)
			return 1
		}
		vols, err := prov.EnumerateVolumes(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "xift index: enumerate volumes: %v\n", err)
			return 1
		}
		roots := make(map[uint16]string, len(vols))
		scanLines := make([]VolumeScanSummaryLine, 0, len(vols))
		rootList := make([]string, 0, len(vols))
		for _, vol := range vols {
			roots[vol.VolID] = vol.RootPath
			rootList = append(rootList, vol.RootPath)
		}
		reporter.SetVolumes(rootList)
		if err := installSelfDataDirRulesForCLI(pruner.Rules(), dataDir, roots); err != nil {
			fmt.Fprintf(stderr, "xift index: %v\n", err)
			return 1
		}
		for _, vol := range vols {
			sw, err := provider.NewStorageSegmentWriter(store, vol)
			if err != nil {
				fmt.Fprintf(stderr, "xift index: begin segment for %s: %v\n", vol.RootPath, err)
				return 1
			}
			reporter.BeginVolume(vol.RootPath, func() uint64 { return uint64(sw.Count()) })
			cursor, err := prov.FullScan(ctx, vol, sw)
			if err != nil {
				sw.Abort()
				reporter.SetError(fmt.Sprintf("scan %s: %v", vol.RootPath, err))
				fmt.Fprintf(stderr, "xift index: scan volume %s: %v\n", vol.RootPath, err)
				return 1
			}
			meta, err := sw.Commit(cursor)
			if err != nil {
				reporter.SetError(fmt.Sprintf("commit %s: %v", vol.RootPath, err))
				fmt.Fprintf(stderr, "xift index: commit segment for %s: %v\n", vol.RootPath, err)
				return 1
			}
			reporter.EndVolume(vol.RootPath, uint64(meta.NodeCount))
			totalNodes += uint64(meta.NodeCount)
			volumes++
			scanLines = append(scanLines, volumeScanLineAfter(prov, vol))
		}
		extraScanLines = scanLines
	}

	dur := time.Since(start)
	reporter.SetPhase(indexprogress.PhaseDone)
	stats := IndexStats{
		DataDir:      dataDir,
		IndexedNodes: totalNodes,
		Volumes:      volumes,
		Workers:      provider.ResolveWorkers(workers),
		DurationMs:   float64(dur.Microseconds()) / 1000.0,
		VolumeScans:  extraScanLines,
	}

	// A rebuild is the only place worth auditing keys: the segment set is fresh
	// and nothing has compacted it yet. Rows sharing a key are usually hardlinks
	// (one row per path, one filesystem object), so this is a structural count
	// rather than an error; the samples show the paths behind each shared key.
	var audit storage.KeyAudit
	if rebuild && totalNodes > 0 {
		audit = store.AuditKeys(8)
		if audit.SharedKeyRows > 0 {
			fmt.Fprintf(stderr, "xift index: %d rows share a filesystem key (%d keys, %d rows)\n",
				audit.SharedKeyRows, audit.UniqueKeys, audit.Total)
		}
	}

	// Persist the build outcome: the daemon reports duration from memory only,
	// so without this file the number vanishes when the process exits.
	if err := indexmeta.Write(indexmeta.Path(dataDir), indexmeta.BuildSummary{
		FinishedAtMS:     time.Now().UnixMilli(),
		DurationMS:       dur.Milliseconds(),
		Nodes:            totalNodes,
		Volumes:          volumes,
		Workers:          stats.Workers,
		Partial:          volumes == 0,
		Scans:            scanLinesForSummary(extraScanLines),
		UniqueKeys:       audit.UniqueKeys,
		SharedKeyRows:    audit.SharedKeyRows,
		SharedKeySamples: audit.Samples,
	}); err != nil {
		fmt.Fprintf(stderr, "xift index: write build summary: %v\n", err)
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(stats); err != nil {
			fmt.Fprintf(stderr, "xift index: encode json: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "Indexed %d nodes across %d target(s) into %s in %.2fms\n",
		stats.IndexedNodes, stats.Volumes, stats.DataDir, stats.DurationMs)
	return 0
}

// indexDirectoryTree performs a strictly read-only top-down scan of rootDir applying filter.Pruner
// (including folded dependency shells and project ignore boundaries) and commits a Dense Segment.
func indexDirectoryTree(ctx context.Context, store *storage.Engine, pruner *filter.Pruner, volID uint16, rootDir string, reporter *indexprogress.Reporter) (uint32, error) {
	info, err := os.Stat(rootDir)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("%q is not a directory", rootDir)
	}

	vol := provider.VolumeInfo{
		VolID:    volID,
		RootPath: rootDir,
	}
	sw, err := provider.NewStorageSegmentWriter(store, vol)
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			sw.Abort()
		}
	}()
	reporter.BeginVolume(rootDir, func() uint64 { return uint64(sw.Count()) })

	var nextKey uint64 = 1
	rootKey := nextKey
	nextKey++

	// Emit volume/directory root node.
	if err := sw.WriteRecord(provider.ScanRecord{
		VolID:     volID,
		NodeKey:   rootKey,
		ParentKey: 0,
		Name:      rootDir,
		Flags:     storage.FlagDir,
		ModTime:   info.ModTime().UnixNano(),
	}); err != nil {
		return 0, err
	}

	ignoreStack := filter.NewIgnoreStack(pruner.Rules().CaseInsensitive(), false)
	var walk func(diskDir, relDir string, parentKey uint64, depth int, parentSystem bool) error
	walk = func(diskDir, relDir string, parentKey uint64, depth int, parentSystem bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(diskDir)
		if err != nil {
			return nil // Skip unreadable directories gracefully without aborting indexing.
		}

		names := make([]string, 0, len(entries))
		for _, ent := range entries {
			names = append(names, ent.Name())
		}
		scope := pruner.EnterDirIgnoreScope(ignoreStack, diskDir, relDir, names)
		defer ignoreStack.RestoreScope(scope)

		for _, ent := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := ent.Name()
			entType := ent.Type()
			isSymlink := (entType & fs.ModeSymlink) != 0
			isDir := ent.IsDir() && !isSymlink

			rel := name
			if relDir != "" {
				rel = relDir + "/" + name
			}
			key := nextKey
			nextKey++

			if isDir {
				dec := pruner.EvalTopDownDir(volID, key, name, rel, depth, parentSystem, ignoreStack)
				if !dec.Keep {
					continue
				}
				var mt int64
				if fi, err := ent.Info(); err == nil {
					mt = fi.ModTime().UnixNano()
				}
				if err := sw.WriteRecord(provider.ScanRecord{
					VolID:     volID,
					NodeKey:   key,
					ParentKey: parentKey,
					Name:      name,
					Flags:     dec.Flags | storage.FlagDir,
					ModTime:   mt,
				}); err != nil {
					return err
				}
				if dec.Descend {
					childSystem := parentSystem || (dec.Flags&storage.FlagSystem) != 0
					if err := walk(filepath.Join(diskDir, name), rel, key, depth+1, childSystem); err != nil {
						return err
					}
				}
				continue
			}

			dec := pruner.EvalTopDownFile(name, rel, parentSystem, ignoreStack)
			if !dec.Keep {
				continue
			}
			var sz, mt int64
			if fi, err := ent.Info(); err == nil {
				sz = fi.Size()
				mt = fi.ModTime().UnixNano()
			}
			flags := dec.Flags
			if isSymlink {
				flags |= storage.FlagSymlink
			}
			if strings.HasPrefix(name, ".") {
				flags |= storage.FlagHidden
			}
			if err := sw.WriteRecord(provider.ScanRecord{
				VolID:     volID,
				NodeKey:   key,
				ParentKey: parentKey,
				Name:      name,
				Flags:     flags,
				Size:      sz,
				ModTime:   mt,
			}); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(rootDir, "", rootKey, 1, false); err != nil {
		return 0, err
	}

	meta, err := sw.Commit(0)
	if err != nil {
		return 0, err
	}
	committed = true
	reporter.EndVolume(rootDir, uint64(meta.NodeCount))
	return meta.NodeCount, nil
}

// installSelfDataDirRulesForCLI adds the hard-exclusion rule for the index's own
// data directory to rules, expressed as a prefix below each enumerated volume
// root. The rule stays in memory: rules.json belongs to the user.
func installSelfDataDirRulesForCLI(rules *filter.RuleEngine, dataDir string, volRoots map[uint16]string) error {
	if rules == nil {
		return nil
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	for _, rule := range filter.SelfDataDirRules(abs, volRoots) {
		if err := rules.AddUserRule(rule); err != nil {
			return fmt.Errorf("install self data dir rule: %w", err)
		}
	}
	return nil
}

// volumeScanLineAfter reports the collection path a volume's scan actually took
// when the provider can say. Providers without ScanOutcome keep the probed mode.
func volumeScanLineAfter(prov provider.FSProvider, vol provider.VolumeInfo) VolumeScanSummaryLine {
	line := VolumeScanSummaryLine{Root: vol.RootPath, Mode: string(vol.EffectiveScanMode()), Reason: vol.ScanReason}
	if reporter, ok := prov.(provider.ScanOutcomeReporter); ok {
		if mode, reason := reporter.ScanOutcome(vol); mode != "" {
			line.Mode = string(mode)
			line.Reason = reason
		}
	}
	return line
}

// scanLinesForSummary converts the per-volume outcome lines into the persisted
// form, so the settings page can report what this build used instead of
// re-probing under whatever privilege the next process happens to have.
func scanLinesForSummary(lines []VolumeScanSummaryLine) []indexmeta.VolumeScan {
	if len(lines) == 0 {
		return nil
	}
	out := make([]indexmeta.VolumeScan, 0, len(lines))
	for _, l := range lines {
		out = append(out, indexmeta.VolumeScan{Root: l.Root, Mode: l.Mode, Reason: l.Reason})
	}
	return out
}
