package daemon

import (
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

func catchUpTestVolumes() []provider.VolumeInfo {
	return []provider.VolumeInfo{
		{VolID: 1, RootPath: `C:\`, FSType: "NTFS", SupportsJournal: true},
		{VolID: 2, RootPath: "/home", FSType: "ext4", SupportsJournal: false},
	}
}

func catchUpTestPrev(phase runPhase, kind cursorKind, volID uint16) *runState {
	st := newRunState("prev", time.Now(), nil)
	st.Phase = phase
	if volID != 0 {
		st.Volumes = []runVolumeState{{VolID: volID, Root: "x", Cursor: 100, CursorKind: kind}}
	}
	return st
}

func TestPlanCatchUp(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 1, RootPath: `C:\`, FSType: "NTFS"}
	cursorOf := func(id uint16) (storage.VolumeCursor, bool) {
		if id != 1 {
			return storage.VolumeCursor{}, false
		}
		return storage.VolumeCursor{VolID: 1, Cursor: 4242}, true
	}
	journal := func(provider.VolumeInfo) bool { return true }
	noJournal := func(provider.VolumeInfo) bool { return false }

	cases := []struct {
		name       string
		prev       *runState
		unusable   bool
		cursor     bool
		catchUp    func(provider.VolumeInfo) bool
		wantResume uint64
		wantStale  string
	}{
		{
			name:      "no persisted cursor is a cold start",
			prev:      catchUpTestPrev(runPhaseClean, cursorKindJournal, 1),
			cursor:    false,
			catchUp:   journal,
			wantStale: "",
		},
		{
			name:      "cursor without marker is unproven even when resumable",
			prev:      nil,
			cursor:    true,
			catchUp:   journal,
			wantStale: staleReasonUnknownPreviousRun,
		},
		{
			name:      "cursor without marker and without journal is unproven",
			prev:      nil,
			cursor:    true,
			catchUp:   noJournal,
			wantStale: staleReasonUnknownPreviousRun,
		},
		{
			name:       "crash after a journal cursor still resumes",
			prev:       catchUpTestPrev(runPhaseRunning, cursorKindJournal, 1),
			cursor:     true,
			catchUp:    journal,
			wantResume: 4242,
		},
		{
			name:      "crash on a non-journal volume is stale",
			prev:      catchUpTestPrev(runPhaseRunning, cursorKindEphemeral, 1),
			cursor:    true,
			catchUp:   noJournal,
			wantStale: staleReasonUncleanShutdown,
		},
		{
			name:       "clean stop with a journal cursor resumes",
			prev:       catchUpTestPrev(runPhaseClean, cursorKindJournal, 1),
			cursor:     true,
			catchUp:    journal,
			wantResume: 4242,
		},
		{
			name:      "journal cursor but no journal access now is stale",
			prev:      catchUpTestPrev(runPhaseClean, cursorKindJournal, 1),
			cursor:    true,
			catchUp:   noJournal,
			wantStale: staleReasonNoJournal,
		},
		{
			name:      "clean stop with an ephemeral cursor is stale",
			prev:      catchUpTestPrev(runPhaseClean, cursorKindEphemeral, 1),
			cursor:    true,
			catchUp:   journal,
			wantStale: staleReasonNoJournal,
		},
		{
			name:      "unreadable marker counts as an unclean stop",
			prev:      nil,
			unusable:  true,
			cursor:    true,
			catchUp:   noJournal,
			wantStale: staleReasonUncleanShutdown,
		},
		{
			name:      "marker without this volume is unproven",
			prev:      catchUpTestPrev(runPhaseClean, cursorKindJournal, 9),
			cursor:    true,
			catchUp:   journal,
			wantStale: staleReasonUnknownPreviousRun,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			co := cursorOf
			if !tc.cursor {
				co = func(uint16) (storage.VolumeCursor, bool) { return storage.VolumeCursor{}, false }
			}
			plan := planCatchUp([]provider.VolumeInfo{vol}, tc.prev, tc.unusable, co, tc.catchUp, true)
			got, ok := plan[1]
			if !ok {
				t.Fatalf("no plan for volume 1: %+v", plan)
			}
			if got.Stale != tc.wantStale {
				t.Fatalf("stale = %q, want %q", got.Stale, tc.wantStale)
			}
			if got.ResumeFrom != tc.wantResume {
				t.Fatalf("resume = %d, want %d", got.ResumeFrom, tc.wantResume)
			}
		})
	}
}

// A static index (--watch=false) neither catches up nor claims to be behind.
func TestPlanCatchUpWatchDisabled(t *testing.T) {
	prev := catchUpTestPrev(runPhaseClean, cursorKindEphemeral, 1)
	plan := planCatchUp(catchUpTestVolumes(), prev, false,
		func(uint16) (storage.VolumeCursor, bool) { return storage.VolumeCursor{Cursor: 7}, true },
		func(provider.VolumeInfo) bool { return false }, false)
	if plan != nil {
		t.Fatalf("plan = %+v, want nil", plan)
	}
}

// Every enumerated volume gets an entry, so a missing key never means "assume
// fresh" by accident.
func TestPlanCatchUpCoversEveryVolume(t *testing.T) {
	plan := planCatchUp(catchUpTestVolumes(), nil, false,
		func(uint16) (storage.VolumeCursor, bool) { return storage.VolumeCursor{}, false },
		func(provider.VolumeInfo) bool { return true }, true)
	for _, vol := range catchUpTestVolumes() {
		if _, ok := plan[vol.VolID]; !ok {
			t.Fatalf("volume %d missing from plan", vol.VolID)
		}
	}
}

func TestCursorKindFor(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 1}
	if got := cursorKindFor(func(provider.VolumeInfo) bool { return true }, vol); got != cursorKindJournal {
		t.Fatalf("kind = %q, want journal", got)
	}
	if got := cursorKindFor(func(provider.VolumeInfo) bool { return false }, vol); got != cursorKindEphemeral {
		t.Fatalf("kind = %q, want ephemeral", got)
	}
}
