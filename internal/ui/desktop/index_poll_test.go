package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/ipc"
)

type fakeIndexClient struct {
	*fakeSearchClient
	adminFn func(ctx context.Context, op string, payload []byte) ([]byte, error)
}

func (f *fakeIndexClient) Admin(ctx context.Context, op string, payload []byte) ([]byte, error) {
	if f.adminFn != nil {
		return f.adminFn(ctx, op, payload)
	}
	return json.Marshal(ipc.IndexStatus{})
}

// TestSearchShowsIndexProgressAndReplaysWhenDone verifies an empty result while
// the daemon is scanning exposes progress, then re-runs the query once when the
// scan completes.
func TestSearchShowsIndexProgressAndReplaysWhenDone(t *testing.T) {
	var queries atomic.Int32
	var mu sync.Mutex
	adminCalls := 0

	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			if queries.Add(1) == 1 {
				return &ipc.QueryResultMeta{SessionID: 1}, nil
			}
			return &ipc.QueryResultMeta{SessionID: 2, Total: 3, Retained: 3}, nil
		},
		fetchFn: func(_ context.Context, sessionID uint64, offset uint32, _ uint16) (*ipc.ViewportRows, error) {
			rows := make([]ipc.ViewportRow, 3)
			for i := range rows {
				rows[i] = ipc.ViewportRow{NodeID: uint32(i + 1), Name: "hit", Path: "/hit"}
			}
			return &ipc.ViewportRows{SessionID: sessionID, Offset: offset, Rows: rows}, nil
		},
	}
	client := &fakeIndexClient{fakeSearchClient: base}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		mu.Lock()
		adminCalls++
		n := adminCalls
		mu.Unlock()
		st := ipc.IndexStatus{Scanning: n < 3, Done: n >= 3, IndexedNodes: uint64(n * 10), CurrentVolume: `C:\`}
		return json.Marshal(st)
	}

	ctrl := NewSearchController(SearchConfig{
		Dial:              func(context.Context) (SearchClient, error) { return client, nil },
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.SetQuery("report", 0, false)
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Indexing && snap.IndexedNodes == 10 && snap.Error == ""
	})

	waitForCondition(t, 3*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return !snap.Indexing && snap.IndexDone && snap.Retained == 3
	})
	if got := queries.Load(); got < 2 {
		t.Fatalf("query runs = %d, want the completed scan to replay the query", got)
	}
}

// TestSearchPollsIndexWhileDisconnected verifies a failed initial dial starts
// index polling; once the daemon answers with scanning=true the progress state
// replaces the dial error.
func TestSearchPollsIndexWhileDisconnected(t *testing.T) {
	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			return nil, errors.New("dial: The system cannot find the file specified.")
		},
	}
	client := &fakeIndexClient{fakeSearchClient: base}
	var adminCalls atomic.Int32
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		adminCalls.Add(1)
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 42, CurrentVolume: `D:\`})
	}

	var dials atomic.Int32
	ctrl := NewSearchController(SearchConfig{
		Dial: func(context.Context) (SearchClient, error) {
			if dials.Add(1) == 1 {
				return nil, errors.New("dial: The system cannot find the file specified.")
			}
			return client, nil
		},
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.SetQuery("report", 0, false)
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Disconnected && snap.Error != ""
	})
	waitForCondition(t, 3*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Indexing && snap.IndexedNodes == 42 && !snap.Disconnected && snap.Error == ""
	})
	if adminCalls.Load() == 0 {
		t.Fatal("index.status was never polled while disconnected")
	}
}

// TestSearchIndexPollRecoversAfterDaemonRestart verifies a transport error from
// index.status does not stop polling: the restarted daemon's scan progress must
// replace the stale snapshot.
func TestSearchIndexPollRecoversAfterDaemonRestart(t *testing.T) {
	var mu sync.Mutex
	adminCalls := 0
	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			return &ipc.QueryResultMeta{SessionID: 1}, nil
		},
	}
	clientA := &fakeIndexClient{fakeSearchClient: base}
	clientA.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		mu.Lock()
		adminCalls++
		n := adminCalls
		mu.Unlock()
		if n >= 2 {
			return nil, errors.New("broken pipe")
		}
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 10})
	}
	clientB := &fakeIndexClient{fakeSearchClient: base}
	clientB.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 40})
	}

	var dials atomic.Int32
	ctrl := NewSearchController(SearchConfig{
		Dial: func(context.Context) (SearchClient, error) {
			if dials.Add(1) == 1 {
				return clientA, nil
			}
			return clientB, nil
		},
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.SetQuery("report", 0, false)
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Indexing && snap.IndexedNodes == 10
	})
	waitForCondition(t, 3*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Indexing && snap.IndexedNodes == 40
	})
}

// TestSearchKeepsRetryWhenDaemonUnavailable verifies a permanently unavailable
// daemon keeps the disconnected/error snapshot and never claims progress.
func TestSearchKeepsRetryWhenDaemonUnavailable(t *testing.T) {
	ctrl := NewSearchController(SearchConfig{
		Dial: func(context.Context) (SearchClient, error) {
			return nil, errors.New("daemon unreachable")
		},
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.SetQuery("report", 0, false)
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Disconnected && snap.Error != ""
	})
	time.Sleep(60 * time.Millisecond)

	snap := ctrl.Snapshot()
	if snap.Indexing || snap.IndexedNodes != 0 || snap.IndexDone {
		t.Fatalf("snapshot = %+v, want no index progress for an unreachable daemon", snap)
	}
	if !snap.Disconnected || snap.Error == "" {
		t.Fatalf("snapshot = %+v, want the retryable disconnected state", snap)
	}
}
