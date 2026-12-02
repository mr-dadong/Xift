package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
)

var errTestScan = errors.New("scan failed")

// searchTotal runs a name query against the live index.
func searchTotal(t *testing.T, store *storage.Engine, term string) int {
	t.Helper()
	res, err := query.NewEngine(store).Search(context.Background(), term, query.SearchOptions{Limit: 10})
	if err != nil {
		t.Fatalf("Search(%q): %v", term, err)
	}
	return res.Total
}

func seedFile(t *testing.T, store *storage.Engine, key uint64, parent uint64, name string) {
	t.Helper()
	if err := store.ApplyBatch([]storage.Mutation{{
		Op: storage.OpCreate, VolID: 1, NodeKey: key, ParentKey: parent,
		Name: name, Size: 12, ModTime: 1_700_000_100,
	}}); err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
}

// The whole point of this change: while the compensating scan runs, the volume's
// existing rows must stay queryable. The previous implementation tombstoned them
// first and left the volume invisible for the entire scan.
func TestCompensationKeepsExistingRowsQueryable(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanGate = make(chan struct{})
	var gateOnce sync.Once
	release := func() { gateOnce.Do(func() { close(prov.scanGate) }) }
	defer release() // a failing assertion must not leave the scan goroutine parked
	prov.scanRecs = []provider.ScanRecord{
		{VolID: 1, NodeKey: 40, ParentKey: 1, Name: "keep.txt", Size: 12, ModTime: 1_700_000_100},
		{VolID: 1, NodeKey: 41, ParentKey: 1, Name: "fresh.txt", Size: 9, ModTime: 1_700_000_200},
	}
	store, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, 10*time.Millisecond, func(s *storage.Engine) {
		seedFile(t, s, 40, 1, "keep.txt")
	})

	waitFor(t, "scan started", func() bool { return prov.fullScanCount() == 1 })
	if got := searchTotal(t, store, "keep"); got != 1 {
		t.Fatalf("mid-compensation hits for keep = %d, want 1 (volume must not go empty)", got)
	}

	release()
	waitFor(t, "compensation finished", func() bool {
		state, v := volumeState(w)
		return state == string(watchStateWatching) && v.stale == "" && v.compensated >= 1
	})
	if got := searchTotal(t, store, "keep"); got != 1 {
		t.Fatalf("kept hits after compensation = %d, want 1", got)
	}
	if got := searchTotal(t, store, "fresh"); got != 1 {
		t.Fatalf("new file hits after compensation = %d, want 1", got)
	}
}

// A file deleted while the daemon was off must be gone once the scan finished.
func TestCompensationRemovesVanishedRows(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanRecs = []provider.ScanRecord{
		{VolID: 1, NodeKey: 40, ParentKey: 1, Name: "keep.txt", Size: 12, ModTime: 1_700_000_100},
	}
	store, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, 10*time.Millisecond, func(s *storage.Engine) {
		seedFile(t, s, 40, 1, "keep.txt")
		seedFile(t, s, 50, 1, "ghost.txt")
		// Assert the precondition where it is deterministic: once the watcher
		// starts, a fast compensation may already have removed the ghost, which
		// made this check a race against the very thing it was setting up.
		if got := searchTotal(t, s, "ghost"); got != 1 {
			t.Fatalf("precondition: ghost hits = %d, want 1", got)
		}
	})
	waitFor(t, "compensation finished", func() bool {
		state, v := volumeState(w)
		return state == string(watchStateWatching) && v.stale == "" && v.compensated >= 1
	})
	if got := searchTotal(t, store, "ghost"); got != 0 {
		t.Fatalf("ghost hits after compensation = %d, want 0", got)
	}
	if got := searchTotal(t, store, "keep"); got != 1 {
		t.Fatalf("kept file hits after compensation = %d, want 1", got)
	}
}

// Nodes created while the scan runs are written by the live watch; they are not in
// the pre-scan key set, so the tombstone pass must never touch them.
func TestCompensationKeepsConcurrentCreates(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanGate = make(chan struct{})
	var gateOnce sync.Once
	release := func() { gateOnce.Do(func() { close(prov.scanGate) }) }
	defer release()
	// The scan sees only the volume root: without the pre-scan key set, any node
	// live at tombstone time would look like a ghost.
	prov.scanRecs = []provider.ScanRecord{
		{VolID: 1, NodeKey: 1, ParentKey: 1, Name: "root", Flags: storage.FlagDir},
	}
	store, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, 10*time.Millisecond, nil)

	waitFor(t, "scan started", func() bool { return prov.fullScanCount() == 1 })
	seedFile(t, store, 77, 1, "concurrent.txt")
	time.Sleep(20 * time.Millisecond)

	release()
	waitFor(t, "compensation finished", func() bool {
		state, v := volumeState(w)
		return state == string(watchStateWatching) && v.stale == "" && v.compensated >= 1
	})
	if got := searchTotal(t, store, "concurrent"); got != 1 {
		t.Fatalf("concurrent create hits = %d, want 1 (a create during the scan is not a ghost)", got)
	}
}

// A scan larger than one write batch must lose nothing.
func TestCompensationStreamsAcrossBatches(t *testing.T) {
	prov := newFakeWatchProvider()
	const total = 9000
	recs := make([]provider.ScanRecord, 0, total+1)
	recs = append(recs, provider.ScanRecord{VolID: 1, NodeKey: 1, ParentKey: 1, Name: "root", Flags: storage.FlagDir})
	for i := 0; i < total; i++ {
		recs = append(recs, provider.ScanRecord{
			VolID: 1, NodeKey: uint64(1000 + i), ParentKey: 1,
			Name: fmt.Sprintf("bulk-%d.txt", i), Size: 4, ModTime: 1_700_000_300,
		})
	}
	prov.scanRecs = recs
	store, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, 10*time.Millisecond, nil)

	waitFor(t, "compensation finished", func() bool {
		state, v := volumeState(w)
		return state == string(watchStateWatching) && v.stale == "" && v.compensated >= 1
	})
	snap := store.AcquireSnapshot()
	defer snap.Release()
	for _, key := range []uint64{1000, 4095, 4096, 4097, 8999, 9999} {
		if _, ok := snap.LookupLiveNodeID(1, key); !ok {
			t.Fatalf("node key %d missing after a multi-batch scan", key)
		}
	}
}

// A failed scan must not cost the volume its rows; it retries with them intact.
func TestCompensationFailureKeepsRows(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.scanErr = errTestScan
	store, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {Stale: staleReasonNoJournal},
	}, time.Millisecond, func(s *storage.Engine) {
		seedFile(t, s, 40, 1, "keep.txt")
	})
	waitFor(t, "retries", func() bool { return prov.fullScanCount() >= 2 })
	if got := searchTotal(t, store, "keep"); got != 1 {
		t.Fatalf("hits after a failed scan = %d, want 1", got)
	}
	state, v := volumeState(w)
	if state == string(watchStateWatching) {
		t.Fatalf("state = %q after a failed scan, want it to stay behind", state)
	}
	if v.stale == "" {
		t.Fatal("stale reason cleared although the compensation failed")
	}
}

// A rebuild must advance the resume point; otherwise the next subscription starts
// from the cursor the journal already rejected and rebuilds forever.
func TestRebuildAdvancesResumeCursor(t *testing.T) {
	prov := newFakeWatchProvider()
	prov.watchErrs = []error{provider.ErrCursorExpired}
	prov.scanCursor = 7777
	prov.scanRecs = []provider.ScanRecord{
		{VolID: 1, NodeKey: 40, ParentKey: 1, Name: "keep.txt", Size: 12, ModTime: 1_700_000_100},
	}
	_, w := startCatchUpWatch(t, prov, map[uint16]catchUpPlan{
		1: {ResumeFrom: 5000},
	}, 10*time.Millisecond, nil)

	waitFor(t, "watch resubscribed", func() bool {
		prov.mu.Lock()
		defer prov.mu.Unlock()
		return prov.attempts[1] >= 2
	})
	prov.mu.Lock()
	since := prov.since[1]
	attempts := prov.attempts[1]
	prov.mu.Unlock()
	if since != 7777 {
		t.Fatalf("second subscription started at %d, want the rebuilt cursor 7777", since)
	}
	if n := prov.fullScanCount(); n != 1 {
		t.Fatalf("full scans = %d after one expired cursor, want 1", n)
	}
	if attempts < 2 {
		t.Fatalf("attempts = %d, want a resubscribe", attempts)
	}
	_ = w
}
