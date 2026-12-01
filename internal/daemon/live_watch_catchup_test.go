package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
)

// startCatchUpWatch opens a store with one seeded root and starts a watch whose
// start-up plan says the volume is stale.
func startCatchUpWatch(t *testing.T, prov *fakeWatchProvider, plan map[uint16]catchUpPlan, retry time.Duration, seed func(*storage.Engine)) (*storage.Engine, *liveWatch) {
	t.Helper()
	store, err := storage.Open(t.TempDir(), storage.Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	seedLiveRoot(t, store)
	if seed != nil {
		seed(store)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w, err := startLiveWatch(ctx, store, WatchConfig{
		Provider:   prov,
		Volumes:    []provider.VolumeInfo{{VolID: 1, RootPath: t.TempDir(), RootKey: 1}},
		Enabled:    true,
		Window:     10 * time.Millisecond,
		RetryDelay: retry,
		CatchUp:    plan,
	}, nil)
	if err != nil {
		cancel()
		store.Close()
		t.Fatalf("startLiveWatch: %v", err)
	}
	t.Cleanup(func() {
		w.Close()
		cancel()
		store.Close()
	})
	return store, w
}

// volumeState returns the reported state of volume 1.
func volumeState(w *liveWatch) (string, ipcVolumeView) {
	snap := w.volumeSnapshots()
	if len(snap) == 0 {
		return "", ipcVolumeView{}
	}
	return snap[0].State, ipcVolumeView{stale: snap[0].StaleReason, compensated: snap[0].Compensated, lastErr: snap[0].LastErr}
}

type ipcVolumeView struct {
	stale       string
	compensated uint64
	lastErr     string
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A volume that cannot be resumed must never be reported as current before the
// compensating scan finishes.
func TestLiveWatchReportsStaleUntilCompensated(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanGate = make(chan struct{})
	prov.scanRecs = []provider.ScanRecord{{VolID: 1, NodeKey: 1, ParentKey: 1, Name: "root", Flags: storage.FlagDir}}
	_, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, 10*time.Millisecond, nil)

	waitFor(t, "stale reported", func() bool {
		_, v := volumeState(w)
		return v.stale == staleReasonNoJournal
	})
	if state, _ := volumeState(w); state == string(watchStateWatching) {
		t.Fatalf("state = %q while stale, must not be watching", state)
	}

	close(prov.scanGate)
	waitFor(t, "compensation finished", func() bool {
		state, v := volumeState(w)
		return state == string(watchStateWatching) && v.stale == "" && v.compensated == 1
	})
	if prov.fullScanCount() != 1 {
		t.Fatalf("full scans = %d, want 1", prov.fullScanCount())
	}
}

// A failing compensation keeps the reason, reports the error, and retries.
func TestLiveWatchCompensationFailureRetries(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanErr = errors.New("volume read denied")
	prov.scanRecs = []provider.ScanRecord{{VolID: 1, NodeKey: 1, ParentKey: 1, Name: "root", Flags: storage.FlagDir}}
	_, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, time.Millisecond, nil)

	waitFor(t, "retry loop entered", func() bool {
		return prov.fullScanCount() >= 2
	})
	state, v := volumeState(w)
	if state == string(watchStateWatching) {
		t.Fatalf("state = %q after a failed compensation, want it to stay behind", state)
	}
	if v.stale != staleReasonNoJournal {
		t.Fatalf("stale reason = %q, want it retained", v.stale)
	}
	if v.lastErr == "" {
		t.Fatal("last_error is empty; the failure would be invisible")
	}

	// Recovery on a later attempt must still work.
	prov.mu.Lock()
	prov.scanErr = nil
	prov.mu.Unlock()
	waitFor(t, "recovered", func() bool {
		state, v := volumeState(w)
		return state == string(watchStateWatching) && v.stale == ""
	})
	w.Close()
}

// The persisted cursor of a volume that cannot resume is not a position: the
// subscription must start at zero instead of inheriting it.
func TestLiveWatchDoesNotInheritEphemeralCursor(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanRecs = []provider.ScanRecord{{VolID: 1, NodeKey: 1, ParentKey: 1, Name: "root", Flags: storage.FlagDir}}
	_, _ = startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, 10*time.Millisecond, func(store *storage.Engine) {
		// A cursor persisted by an earlier process must not be handed back as a
		// starting position on a volume without a journal.
		b, err := store.BeginDenseSegment()
		if err != nil {
			t.Fatalf("begin segment: %v", err)
		}
		meta, err := b.Finish()
		if err != nil {
			t.Fatalf("finish segment: %v", err)
		}
		if err := store.CommitSegment(meta, &storage.VolumeCursor{VolID: 1, Cursor: 5000}); err != nil {
			t.Fatalf("persist cursor: %v", err)
		}
	})
	waitFor(t, "watch started", func() bool {
		prov.mu.Lock()
		defer prov.mu.Unlock()
		_, ok := prov.since[1]
		return ok
	})
	prov.mu.Lock()
	got := prov.since[1]
	prov.mu.Unlock()
	if got != 0 {
		t.Fatalf("since cursor = %d, want 0", got)
	}
}

// A resumable volume does inherit its persisted cursor and needs no scan.
func TestLiveWatchResumesJournalCursorWithoutScan(t *testing.T) {
	prov := newFakeWatchProvider()
	_, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {ResumeFrom: 4242},
	}, 10*time.Millisecond, nil)
	waitFor(t, "watch started", func() bool {
		prov.mu.Lock()
		defer prov.mu.Unlock()
		_, ok := prov.since[1]
		return ok
	})
	prov.mu.Lock()
	got := prov.since[1]
	prov.mu.Unlock()
	if got != 4242 {
		t.Fatalf("since cursor = %d, want 4242", got)
	}
	if n := prov.fullScanCount(); n != 0 {
		t.Fatalf("full scans = %d, want 0", n)
	}
	state, v := volumeState(w)
	if state != string(watchStateWatching) || v.stale != "" {
		t.Fatalf("state = %q reason = %q, want a fresh watch", state, v.stale)
	}
}

// Queries must keep working while the compensating scan runs.
func TestLiveWatchCompensationDoesNotBlockQueries(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanGate = make(chan struct{})
	prov.scanRecs = []provider.ScanRecord{{VolID: 1, NodeKey: 1, ParentKey: 1, Name: "root", Flags: storage.FlagDir}}
	store, _ := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, 10*time.Millisecond, nil)
	waitFor(t, "compensation started", func() bool {
		return prov.fullScanCount() == 1
	})

	done := make(chan error, 1)
	go func() {
		qe := query.NewEngine(store)
		_, err := qe.Search(context.Background(), "root", query.SearchOptions{Limit: 5})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("search during compensation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("search blocked behind the compensating scan")
	}
	close(prov.scanGate)
}
