package daemon

import (
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// Why a volume is reported as stale. These strings are part of the status wire
// format, so they are stable identifiers rather than prose.
const (
	// staleReasonNoJournal: the kernel event source keeps no history, so the
	// changes made while the daemon was not running are simply not available.
	staleReasonNoJournal = "no_journal"
	// staleReasonUncleanShutdown: the previous process did not reach its clean
	// stop, so even the last flush window is unproven.
	staleReasonUncleanShutdown = "unclean_shutdown"
	// staleReasonUnknownPreviousRun: cursors exist but no marker describes them
	// (index written by a build that had no marker, or the marker was removed).
	staleReasonUnknownPreviousRun = "unknown_previous_run"
)

// catchUpPlan is one volume's start-up decision.
type catchUpPlan struct {
	// ResumeFrom is the cursor handed to provider.Watch. Zero whenever the
	// persisted cursor cannot be trusted as a position.
	ResumeFrom uint64
	// Stale is empty when the index may be assumed current. Otherwise it is the
	// reason shown in watch.status and the trigger for a compensating scan.
	Stale string
}

// planCatchUp decides, per volume, whether the persisted cursor may be resumed
// and whether the index has to be treated as stale.
//
// The decision is deliberately conservative: resuming requires both that the
// previous run recorded a journal position and that this run can actually read
// the journal now. Anything else - a different platform, dropped privileges, a
// crash, a missing marker - falls back to "stale, compensate", because the only
// alternative is claiming a freshness nobody can prove.
func planCatchUp(
	vols []provider.VolumeInfo,
	prev *runState,
	prevUnusable bool,
	cursorOf func(uint16) (storage.VolumeCursor, bool),
	canCatchUp func(provider.VolumeInfo) bool,
	watchEnabled bool,
) map[uint16]catchUpPlan {
	if !watchEnabled {
		return nil
	}
	plan := make(map[uint16]catchUpPlan, len(vols))
	for _, vol := range vols {
		vc, hasCursor := cursorOf(vol.VolID)
		if !hasCursor {
			// Nothing was indexed for this volume yet: the first scan covers it,
			// so it is not stale and has no cursor to resume.
			plan[vol.VolID] = catchUpPlan{}
			continue
		}
		if prevUnusable {
			// A marker that exists but cannot be read is not evidence of a
			// clean stop; treat it exactly like a crash.
			plan[vol.VolID] = catchUpPlan{Stale: staleReasonUncleanShutdown}
			continue
		}
		if prev == nil {
			plan[vol.VolID] = catchUpPlan{Stale: staleReasonUnknownPreviousRun}
			continue
		}
		prevVol, hasPrev := prev.previousVolume(vol.VolID)
		if hasPrev && prevVol.CursorKind == cursorKindJournal && canCatchUp(vol) {
			plan[vol.VolID] = catchUpPlan{ResumeFrom: vc.Cursor}
			continue
		}
		plan[vol.VolID] = catchUpPlan{Stale: staleReasonFor(prev, hasPrev)}
	}
	return plan
}

// staleReasonFor picks the most informative reason a volume cannot be resumed.
func staleReasonFor(prev *runState, hasPrev bool) string {
	switch {
	case prev.Phase != runPhaseClean:
		return staleReasonUncleanShutdown
	case !hasPrev:
		return staleReasonUnknownPreviousRun
	default:
		return staleReasonNoJournal
	}
}

// cursorKindFor records what kind of cursor this run will persist for vol.
func cursorKindFor(canCatchUp func(provider.VolumeInfo) bool, vol provider.VolumeInfo) cursorKind {
	if canCatchUp(vol) {
		return cursorKindJournal
	}
	return cursorKindEphemeral
}

// prepareCatchUp turns the previous marker into this run's plan, records what
// kind of cursor each volume will leave behind, and persists the running marker.
//
// A marker that cannot be written is reported but never fatal: the next start
// then sees no clean stop and compensates, which is the same conclusion a real
// crash produces.
func prepareCatchUp(cfg *WatchConfig, prev *runState, prevUnusable bool, store *storage.Engine, dataDir string, now time.Time, onErr func(error)) (map[uint16]catchUpPlan, *runState) {
	canCatchUp := func(v provider.VolumeInfo) bool {
		return provider.CursorCatchUp(cfg.Provider, v)
	}
	plan := planCatchUp(cfg.Volumes, prev, prevUnusable, store.VolumeCursor, canCatchUp, cfg.Enabled)

	infos := make([]volRunInfo, 0, len(cfg.Volumes))
	for _, vol := range cfg.Volumes {
		info := volRunInfo{VolID: vol.VolID, Root: vol.RootPath, Kind: cursorKindEphemeral}
		if cfg.Enabled {
			info.Kind = cursorKindFor(canCatchUp, vol)
			if vc, ok := store.VolumeCursor(vol.VolID); ok {
				info.Cursor = vc.Cursor
			}
		}
		infos = append(infos, info)
	}
	mark := newRunState(now.UTC().Format("20060102T150405.000000000"), now, infos)
	if err := saveRunState(runStatePath(dataDir), mark); err != nil && onErr != nil {
		onErr(err)
	}
	return plan, mark
}
