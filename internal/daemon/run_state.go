package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mr-dadong/Xift/internal/fsatomic"
	"github.com/mr-dadong/Xift/internal/storage"
)

// runStateVersion is the only marker layout this build understands. A marker
// written by a future build is treated as unreadable rather than guessed at.
const runStateVersion = 1

// runPhase records how a daemon run ended. A process killed outright leaves the
// file at phaseRunning, which is exactly the evidence the next start needs.
type runPhase string

const (
	runPhaseRunning runPhase = "running"
	runPhaseClean   runPhase = "clean"
)

// cursorKind says what a persisted volume cursor is. Only a journal position can
// be resumed by a later process; an ephemeral value is this process's own
// sequence number and means nothing once the process is gone.
type cursorKind string

const (
	cursorKindJournal   cursorKind = "journal"
	cursorKindEphemeral cursorKind = "ephemeral"
)

// runVolumeState is one volume's entry in the marker.
type runVolumeState struct {
	VolID      uint16     `json:"vol_id"`
	Root       string     `json:"root"`
	Cursor     uint64     `json:"cursor"`
	CursorKind cursorKind `json:"cursor_kind"`
}

// runState is the persisted record of the previous daemon run.
type runState struct {
	Version   int              `json:"version"`
	Phase     runPhase         `json:"phase"`
	RunID     string           `json:"run_id"`
	StartedAt time.Time        `json:"started_at"`
	StoppedAt *time.Time       `json:"stopped_at,omitempty"`
	Volumes   []runVolumeState `json:"volumes"`
}

var (
	// errNoRunState means the index has no marker at all: either the first run
	// after an upgrade, or a deliberately deleted file.
	errNoRunState = errors.New("daemon: no run state")
	// errRunStateUnusable means a marker exists but cannot be trusted.
	errRunStateUnusable = errors.New("daemon: run state unusable")
)

// runStatePath is the marker location inside the index directory.
func runStatePath(dataDir string) string {
	return filepath.Join(dataDir, "index", "run_state.json")
}

// loadRunState reads the marker. A missing file returns errNoRunState; anything
// present but unparseable returns errRunStateUnusable. Callers must treat both as
// "cannot prove the previous run was clean" rather than as a green light.
func loadRunState(path string) (*runState, error) {
	data, err := fsatomic.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errNoRunState
		}
		return nil, fmt.Errorf("%w: %v", errRunStateUnusable, err)
	}
	var st runState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("%w: %v", errRunStateUnusable, err)
	}
	if st.Version != runStateVersion {
		return nil, fmt.Errorf("%w: version %d", errRunStateUnusable, st.Version)
	}
	return &st, nil
}

// saveRunState replaces the marker atomically, so a crash mid-write leaves the
// previous marker intact instead of a truncated one.
func saveRunState(path string, st *runState) error {
	st.Version = runStateVersion
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsatomic.WriteFileSync(path, data, 0o644)
}

// newRunState builds a marker for a run that is about to start watching. The
// cursor kind per volume is what this run will write, so a later start can tell
// whether resuming is meaningful.
func newRunState(runID string, now time.Time, vols []volRunInfo) *runState {
	st := &runState{
		Version:   runStateVersion,
		Phase:     runPhaseRunning,
		RunID:     runID,
		StartedAt: now,
		Volumes:   make([]runVolumeState, 0, len(vols)),
	}
	for _, v := range vols {
		st.Volumes = append(st.Volumes, runVolumeState{
			VolID:      v.VolID,
			Root:       v.Root,
			Cursor:     v.Cursor,
			CursorKind: v.Kind,
		})
	}
	return st
}

// volRunInfo is one volume's cursor facts at marker-writing time.
type volRunInfo struct {
	VolID  uint16
	Root   string
	Cursor uint64
	Kind   cursorKind
}

// markRunStateClean rewrites the marker for a graceful stop: phase clean, the
// final persisted cursor per volume, and the stop time.
func markRunStateClean(path string, st *runState, cursorOf func(uint16) (storage.VolumeCursor, bool), now time.Time) error {
	if st == nil {
		return errNoRunState
	}
	stop := now
	st.Phase = runPhaseClean
	st.StoppedAt = &stop
	for i := range st.Volumes {
		if vc, ok := cursorOf(st.Volumes[i].VolID); ok {
			st.Volumes[i].Cursor = vc.Cursor
		}
	}
	return saveRunState(path, st)
}

// previousVolume looks a volume up in the previous marker.
func (st *runState) previousVolume(volID uint16) (runVolumeState, bool) {
	if st == nil {
		return runVolumeState{}, false
	}
	for _, v := range st.Volumes {
		if v.VolID == volID {
			return v, true
		}
	}
	return runVolumeState{}, false
}
