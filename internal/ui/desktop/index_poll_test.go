package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
		return snap.Indexing && snap.IndexedNodes >= 10 && snap.Error == ""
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

// newIndexingApp builds a Launcher app over a client whose empty queries are
// backed by adminFn, so the rendered banner can be asserted.
func newIndexingApp(t *testing.T, adminFn func(context.Context, string, []byte) ([]byte, error), rows []ipc.ViewportRow) *App {
	t.Helper()
	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			return &ipc.QueryResultMeta{SessionID: 1, Total: uint64(len(rows)), Retained: uint32(len(rows))}, nil
		},
		fetchFn: func(_ context.Context, sessionID uint64, offset uint32, _ uint16) (*ipc.ViewportRows, error) {
			return &ipc.ViewportRows{SessionID: sessionID, Offset: offset, Rows: rows}, nil
		},
	}
	client := &fakeIndexClient{fakeSearchClient: base, adminFn: adminFn}
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial:  func(context.Context) (SearchClient, error) { return client, nil },
	})
	t.Cleanup(func() { app.Quit() })
	return app
}

// TestLauncherRendersIndexProgressInsteadOfRetry verifies the progress banner
// replaces the dial-error banner while the first scan runs.
func TestLauncherRendersIndexProgressInsteadOfRetry(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 1234, CurrentVolume: `C:\`})
	}, nil)
	app.ShowMain()
	app.SetQueryInput("report")
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().Indexing })

	tester := ui.NewTester(app.renderView, 760, 480)
	tester.Frame()
	if !tester.HasText("正在建立索引 · 已索引 1234 项") {
		t.Fatalf("launcher texts = %v, want the indexing progress banner", tester.Texts())
	}
	if tester.HasText("重试连接") {
		t.Fatalf("launcher texts = %v, must not show retry while indexing", tester.Texts())
	}
}

// TestLauncherShowsIndexProgressOnShowWithoutQuery verifies showing the window
// is enough to surface first-scan progress; no search is required.
func TestLauncherShowsIndexProgressOnShowWithoutQuery(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 77, CurrentVolume: `D:\`})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().Indexing })

	tester := ui.NewTester(app.renderView, 760, 480)
	tester.Frame()
	if !tester.HasText("正在建立索引 · 已索引 77 项") {
		t.Fatalf("launcher texts = %v, want the indexing banner without a query", tester.Texts())
	}
}

// TestLauncherRendersIndexCompletionAndResults verifies the progress banner
// disappears and the replayed query's rows render once the scan finishes.
func TestLauncherRendersIndexCompletionAndResults(t *testing.T) {
	var adminCalls, queryCalls atomic.Int32
	rows := []ipc.ViewportRow{{NodeID: 1, Name: "hit.txt", Path: `C:\hit.txt`}}
	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			if queryCalls.Add(1) == 1 {
				return &ipc.QueryResultMeta{SessionID: 1}, nil // still empty while indexing
			}
			return &ipc.QueryResultMeta{SessionID: 2, Total: 1, Retained: 1}, nil
		},
		fetchFn: func(_ context.Context, sessionID uint64, offset uint32, _ uint16) (*ipc.ViewportRows, error) {
			return &ipc.ViewportRows{SessionID: sessionID, Offset: offset, Rows: rows}, nil
		},
	}
	client := &fakeIndexClient{fakeSearchClient: base}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		scanning := adminCalls.Add(1) < 3
		return json.Marshal(ipc.IndexStatus{Scanning: scanning, Done: !scanning, IndexedNodes: 20})
	}
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial:  func(context.Context) (SearchClient, error) { return client, nil },
	})
	t.Cleanup(func() { app.Quit() })
	app.ShowMain()
	app.SetQueryInput("hit")
	waitForCondition(t, 3*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return !snap.Indexing && snap.IndexDone && snap.Retained == 1
	})

	tester := ui.NewTester(app.renderView, 760, 480)
	tester.Frame()
	if tester.HasText("正在建立索引") {
		t.Fatalf("launcher texts = %v, progress banner must clear after the scan", tester.Texts())
	}
	if !tester.HasText("hit.txt") {
		t.Fatalf("launcher texts = %v, want the replayed query's result", tester.Texts())
	}
}

// TestLauncherRendersRetryWhenDaemonUnavailable verifies an unreachable daemon
// still shows the retry action and never claims index progress.
func TestLauncherRendersRetryWhenDaemonUnavailable(t *testing.T) {
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial: func(context.Context) (SearchClient, error) {
			return nil, errors.New("dial: The system cannot find the file specified.")
		},
	})
	t.Cleanup(func() { app.Quit() })
	app.ShowMain()
	app.SetQueryInput("report")
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().Disconnected })

	tester := ui.NewTester(app.renderView, 760, 480)
	tester.Frame()
	if !tester.HasText("重试连接") {
		t.Fatalf("launcher texts = %v, want the retry button", tester.Texts())
	}
	if tester.HasText("正在建立索引") {
		t.Fatalf("launcher texts = %v, must not show progress for an unreachable daemon", tester.Texts())
	}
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

// TestRefreshIndexStatusWithoutQueryShowsProgress verifies the UI can expose
// first-scan progress before any query is submitted.
func TestRefreshIndexStatusWithoutQueryShowsProgress(t *testing.T) {
	var queries atomic.Int32
	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			queries.Add(1)
			return &ipc.QueryResultMeta{SessionID: 1}, nil
		},
	}
	client := &fakeIndexClient{fakeSearchClient: base}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 123, CurrentVolume: `C:\`})
	}

	ctrl := NewSearchController(SearchConfig{
		Dial:              func(context.Context) (SearchClient, error) { return client, nil },
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.RefreshIndexStatus()
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Indexing && snap.IndexedNodes == 123 && !snap.Disconnected
	})
	if got := queries.Load(); got != 0 {
		t.Fatalf("query runs = %d, want no query required to show progress", got)
	}
}

// TestRefreshIndexStatusKeepsSinglePoller verifies repeated refreshes (for
// example every window show) never stack additional index pollers.
func TestRefreshIndexStatusKeepsSinglePoller(t *testing.T) {
	var calls atomic.Int32
	client := &fakeIndexClient{fakeSearchClient: &fakeSearchClient{}}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		calls.Add(1)
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 1})
	}

	ctrl := NewSearchController(SearchConfig{
		Dial:              func(context.Context) (SearchClient, error) { return client, nil },
		IndexPollInterval: 50 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.RefreshIndexStatus()
	waitForCondition(t, time.Second, func() bool { return calls.Load() >= 2 })

	for i := 0; i < 5; i++ {
		ctrl.RefreshIndexStatus()
	}
	time.Sleep(120 * time.Millisecond)
	before := calls.Load()
	time.Sleep(160 * time.Millisecond)
	delta := calls.Load() - before
	if delta > 6 {
		t.Fatalf("index.status calls after repeated refresh = %d, want a single poller", delta)
	}
}

// TestRefreshIndexStatusUnreachableDoesNotReportProgress verifies a refresh
// against an unreachable daemon never fabricates indexing progress.
func TestRefreshIndexStatusUnreachableDoesNotReportProgress(t *testing.T) {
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

	ctrl.RefreshIndexStatus()
	time.Sleep(60 * time.Millisecond)

	snap := ctrl.Snapshot()
	if snap.Indexing || snap.IndexedNodes != 0 || snap.IndexDone {
		t.Fatalf("snapshot = %+v, want no index progress for an unreachable daemon", snap)
	}
	if !snap.Disconnected || snap.Error == "" {
		t.Fatalf("snapshot = %+v, want the existing retry state preserved", snap)
	}
}
