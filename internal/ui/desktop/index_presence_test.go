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

// TestIndexPresenceSnapshotCarriesVolumeFields verifies the snapshot exposes the
// optional index.status fields the UI needs for volume-level progress.
func TestIndexPresenceSnapshotCarriesVolumeFields(t *testing.T) {
	client := &fakeIndexClient{fakeSearchClient: &fakeSearchClient{}}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:       true,
			IndexedNodes:   331240,
			CommittedNodes: 200000,
			CurrentVolume:  `D:\`,
			ElapsedMS:      12345,
			Workers:        8,
			Volumes: []ipc.VolumeScanStatus{
				{Root: `C:\`, Mode: "batch"},
				{Root: `D:\`, Mode: "batch", Reason: "no_privilege"},
				{Root: `E:\`, Mode: "fallback"},
			},
		})
	}
	ctrl := NewSearchController(SearchConfig{
		Dial:              func(context.Context) (SearchClient, error) { return client, nil },
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.RefreshIndexStatus()
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.Indexing && snap.IndexedNodes == 331240
	})

	snap := ctrl.Snapshot()
	if snap.CommittedNodes != 200000 {
		t.Fatalf("CommittedNodes = %d, want 200000", snap.CommittedNodes)
	}
	if snap.CurrentVolume != `D:\` {
		t.Fatalf("CurrentVolume = %q, want D:\\", snap.CurrentVolume)
	}
	if snap.ElapsedMS != 12345 {
		t.Fatalf("ElapsedMS = %d, want 12345", snap.ElapsedMS)
	}
	if snap.Workers != 8 {
		t.Fatalf("Workers = %d, want 8", snap.Workers)
	}
	if len(snap.Volumes) != 3 || snap.Volumes[1].Root != `D:\` || snap.Volumes[1].Reason != "no_privilege" {
		t.Fatalf("Volumes = %+v, want three volumes with D:\\ reason no_privilege", snap.Volumes)
	}
}

// TestIndexPresenceSnapshotDegradesWithoutOptionalFields verifies an older
// daemon that omits the optional fields still yields a valid snapshot.
func TestIndexPresenceSnapshotDegradesWithoutOptionalFields(t *testing.T) {
	client := &fakeIndexClient{fakeSearchClient: &fakeSearchClient{}}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 42})
	}
	ctrl := NewSearchController(SearchConfig{
		Dial:              func(context.Context) (SearchClient, error) { return client, nil },
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.RefreshIndexStatus()
	waitForCondition(t, 2*time.Second, func() bool { return ctrl.Snapshot().IndexedNodes == 42 })

	snap := ctrl.Snapshot()
	if snap.CommittedNodes != 0 || snap.CurrentVolume != "" || snap.ElapsedMS != 0 || snap.Workers != 0 || len(snap.Volumes) != 0 {
		t.Fatalf("snapshot = %+v, want zero-valued optional fields", snap)
	}
	if snap.Error != "" {
		t.Fatalf("Error = %q, want empty for missing optional fields", snap.Error)
	}
}

// TestIndexPresenceCompletionMarkerWrittenOnce verifies IndexCompletedAt is
// stamped exactly once on the scanning -> done transition and never rewritten
// by later status reads.
func TestIndexPresenceCompletionMarkerWrittenOnce(t *testing.T) {
	fixed := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var nowCalls atomic.Int32
	var adminCalls atomic.Int32

	client := &fakeIndexClient{fakeSearchClient: &fakeSearchClient{}}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		n := adminCalls.Add(1)
		scanning := n < 3
		return json.Marshal(ipc.IndexStatus{Scanning: scanning, Done: !scanning, IndexedNodes: 500})
	}
	ctrl := NewSearchController(SearchConfig{
		Dial:              func(context.Context) (SearchClient, error) { return client, nil },
		IndexPollInterval: 10 * time.Millisecond,
		Now: func() time.Time {
			nowCalls.Add(1)
			return fixed
		},
	})
	defer ctrl.Close()

	ctrl.RefreshIndexStatus()
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return !snap.Indexing && snap.IndexDone
	})

	snap := ctrl.Snapshot()
	if !snap.IndexCompletedAt.Equal(fixed) {
		t.Fatalf("IndexCompletedAt = %v, want %v", snap.IndexCompletedAt, fixed)
	}
	if got := nowCalls.Load(); got != 1 {
		t.Fatalf("clock reads = %d, want exactly 1 at the completion transition", got)
	}

	ctrl.RefreshIndexStatus()
	time.Sleep(60 * time.Millisecond)
	if got := nowCalls.Load(); got != 1 {
		t.Fatalf("clock reads after re-read = %d, want the marker never rewritten", got)
	}
	if snap2 := ctrl.Snapshot(); !snap2.IndexCompletedAt.Equal(fixed) {
		t.Fatalf("IndexCompletedAt after re-read = %v, want unchanged %v", snap2.IndexCompletedAt, fixed)
	}
}

// TestIndexPresenceNoMarkerWithoutScanning verifies a daemon that already holds
// a completed index (fresh window, no observed scan) never fabricates a
// completion event.
func TestIndexPresenceNoMarkerWithoutScanning(t *testing.T) {
	var nowCalls atomic.Int32
	client := &fakeIndexClient{fakeSearchClient: &fakeSearchClient{}}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 505869})
	}
	ctrl := NewSearchController(SearchConfig{
		Dial:              func(context.Context) (SearchClient, error) { return client, nil },
		IndexPollInterval: 10 * time.Millisecond,
		Now: func() time.Time {
			nowCalls.Add(1)
			return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		},
	})
	defer ctrl.Close()

	ctrl.RefreshIndexStatus()
	waitForCondition(t, 2*time.Second, func() bool { return ctrl.Snapshot().IndexDone })

	time.Sleep(40 * time.Millisecond)
	if snap := ctrl.Snapshot(); !snap.IndexCompletedAt.IsZero() {
		t.Fatalf("IndexCompletedAt = %v, want zero without an observed scan", snap.IndexCompletedAt)
	}
	if got := nowCalls.Load(); got != 0 {
		t.Fatalf("clock reads = %d, want none when no completion transition happened", got)
	}
}

func renderPresenceTexts(t *testing.T, app *App) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(app.renderView, 900, 560)
	tester.Frame()
	return tester
}

// TestIndexPresenceAnchorBuildingState verifies the anchor row shows volume
// position, count and elapsed time while the scan runs.
func TestIndexPresenceAnchorBuildingState(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:      true,
			IndexedNodes:  331240,
			CurrentVolume: `D:\`,
			ElapsedMS:     12345,
			Volumes: []ipc.VolumeScanStatus{
				{Root: `C:\`, Mode: "batch"},
				{Root: `D:\`, Mode: "batch"},
				{Root: `E:\`, Mode: "fallback"},
			},
		})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.Indexing && len(snap.Volumes) == 3
	})

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("正在建立索引 · 卷 2/3 · 331,240 项 · 已用 12 秒") {
		t.Fatalf("texts = %v, want the building anchor with volume position", tester.Texts())
	}
}

// TestIndexPresenceAnchorReadyState verifies the completed index is visible
// at all times even without a query.
func TestIndexPresenceAnchorReadyState(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 505869})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("索引已就绪 · 505,869 项") {
		t.Fatalf("texts = %v, want the ready anchor", tester.Texts())
	}
	if tester.HasText("正在为你的电脑建立搜索索引") {
		t.Fatalf("texts = %v, must not show the cold-start panel once ready", tester.Texts())
	}
}

// TestIndexPresenceAnchorPartialState verifies a scan that ended without
// covering every volume reports partial completion instead of ready.
func TestIndexPresenceAnchorPartialState(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:     false,
			Done:         false,
			IndexedNodes: 100,
			LastError:    `E:\: access denied`,
		})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexedNodes == 100 })

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("部分磁盘未完成 · 已索引 100 项") {
		t.Fatalf("texts = %v, want the partial-completion anchor", tester.Texts())
	}
	if tester.HasText("索引已就绪") {
		t.Fatalf("texts = %v, must not claim ready when volumes failed", tester.Texts())
	}
}

// TestIndexPresenceAnchorDisconnectedState verifies an unreachable daemon
// surfaces through the anchor without waiting for a query to fail.
func TestIndexPresenceAnchorDisconnectedState(t *testing.T) {
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial: func(context.Context) (SearchClient, error) {
			return nil, errors.New("dial: The system cannot find the file specified.")
		},
	})
	t.Cleanup(func() { app.Quit() })
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().Disconnected })

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("未连接本地 Daemon") {
		t.Fatalf("texts = %v, want the disconnected anchor", tester.Texts())
	}
	if tester.HasText("正在建立索引") || tester.HasText("索引已就绪") {
		t.Fatalf("texts = %v, must not claim index state while disconnected", tester.Texts())
	}
}

// TestIndexPresenceAnchorClickOpensIndexSettings verifies the anchor row is a
// shortcut into the settings index section.
func TestIndexPresenceAnchorClickOpensIndexSettings(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 505869})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	tester := renderPresenceTexts(t, app)
	if err := tester.Click("索引已就绪 · 505,869 项"); err != nil {
		t.Fatalf("clicking the anchor failed: %v", err)
	}
	tester.Frame()
	if !app.SettingsOpen() {
		t.Fatal("anchor click did not open settings")
	}
	if got := app.SettingsSection(); got != SettingsSectionIndex {
		t.Fatalf("settings section = %q, want %q", got, SettingsSectionIndex)
	}
}

// TestIndexPresenceColdStartPanel verifies the empty area becomes a first-scan
// panel with volume chips, counters and the read-only privacy note.
func TestIndexPresenceColdStartPanel(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:      true,
			IndexedNodes:  331240,
			CurrentVolume: `D:\`,
			ElapsedMS:     12345,
			Volumes: []ipc.VolumeScanStatus{
				{Root: `C:\`, Mode: "batch"},
				{Root: `D:\`, Mode: "batch"},
				{Root: `E:\`, Mode: "fallback"},
			},
		})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.Indexing && len(snap.Volumes) == 3
	})

	tester := renderPresenceTexts(t, app)
	for _, want := range []string{
		"正在为你的电脑建立搜索索引",
		"C: 完成",
		"D: 扫描中",
		"E: 待扫描",
		`当前: D:\`,
		"已收录 331,240 项 · 已用 12 秒",
		"只读取文件名与元数据",
	} {
		if !tester.HasText(want) {
			t.Fatalf("texts = %v, want %q in the cold-start panel", tester.Texts(), want)
		}
	}
	if tester.HasText("输入关键词或 DSL 条件以检索文件") {
		t.Fatalf("texts = %v, must not prompt for a query while building the index", tester.Texts())
	}
}

// TestIndexPresenceColdStartPanelYieldsToQuery verifies typing replaces the
// panel with the query view.
func TestIndexPresenceColdStartPanelYieldsToQuery(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 500})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().Indexing })

	app.SetQueryInput("report")
	waitForCondition(t, 2*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.QueryText == "report" && !snap.Loading
	})

	tester := renderPresenceTexts(t, app)
	if tester.HasText("正在为你的电脑建立搜索索引") {
		t.Fatalf("texts = %v, panel must yield once the user searches", tester.Texts())
	}
	if !tester.HasText("正在建立索引") {
		t.Fatalf("texts = %v, the anchor must stay visible while building", tester.Texts())
	}
}

// TestIndexPresenceEmptyResultsWhileBuilding verifies an empty hit set during
// the first scan reads as "index still building", not as "no match".
func TestIndexPresenceEmptyResultsWhileBuilding(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 500})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().Indexing })

	app.SetQueryInput("nope")
	waitForCondition(t, 2*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.QueryText == "nope" && !snap.Loading
	})

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("索引仍在建立，结果可能不完整") {
		t.Fatalf("texts = %v, want the incomplete-index notice", tester.Texts())
	}
	if tester.HasText("未找到匹配文件") {
		t.Fatalf("texts = %v, must not claim a final no-match while indexing", tester.Texts())
	}
}

// TestIndexPresenceIncompleteNoticeWithHits verifies hits shown during the
// first scan carry the incomplete-index notice.
func TestIndexPresenceIncompleteNoticeWithHits(t *testing.T) {
	rows := []ipc.ViewportRow{{NodeID: 1, Name: "hit.txt", Path: `C:\hit.txt`}}
	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			return &ipc.QueryResultMeta{SessionID: 1, Total: 1, Retained: 1}, nil
		},
		fetchFn: func(_ context.Context, sessionID uint64, offset uint32, _ uint16) (*ipc.ViewportRows, error) {
			return &ipc.ViewportRows{SessionID: sessionID, Offset: offset, Rows: rows}, nil
		},
	}
	client := &fakeIndexClient{fakeSearchClient: base}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: true, IndexedNodes: 500})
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
		return snap.Retained == 1 && snap.Indexing
	})

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("hit.txt") {
		t.Fatalf("texts = %v, want the hit row", tester.Texts())
	}
	if !tester.HasText("索引仍在建立，结果可能不完整") {
		t.Fatalf("texts = %v, want the incomplete-index notice above the hits", tester.Texts())
	}
}

// TestIndexPresenceReadyEmptyState verifies the idle ready state guides the
// user instead of leaving a bare prompt.
func TestIndexPresenceReadyEmptyState(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 505869})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("搜索你的电脑") {
		t.Fatalf("texts = %v, want the ready-state guidance", tester.Texts())
	}
	if tester.HasText("输入关键词或 DSL 条件以检索文件") {
		t.Fatalf("texts = %v, must not show the generic prompt once ready", tester.Texts())
	}
}

// TestIndexPresenceNotFoundWhenReady verifies a real no-match message only
// appears once the index is complete.
func TestIndexPresenceNotFoundWhenReady(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 505869})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	app.SetQueryInput("nope")
	waitForCondition(t, 2*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.QueryText == "nope" && !snap.Loading
	})

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("未找到匹配文件") {
		t.Fatalf("texts = %v, want the final no-match message", tester.Texts())
	}
}

func newAnnouncementApp(t *testing.T, nowFn func() time.Time, rows []ipc.ViewportRow) *App {
	t.Helper()
	var queryCalls atomic.Int32
	base := &fakeSearchClient{
		queryStartFn: func(context.Context, string, uint8, bool, byte) (*ipc.QueryResultMeta, error) {
			if queryCalls.Add(1) == 1 {
				return &ipc.QueryResultMeta{SessionID: 1}, nil
			}
			return &ipc.QueryResultMeta{SessionID: 2, Total: uint64(len(rows)), Retained: uint32(len(rows))}, nil
		},
		fetchFn: func(_ context.Context, sessionID uint64, offset uint32, _ uint16) (*ipc.ViewportRows, error) {
			return &ipc.ViewportRows{SessionID: sessionID, Offset: offset, Rows: rows}, nil
		},
	}
	var adminCalls atomic.Int32
	client := &fakeIndexClient{fakeSearchClient: base}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		scanning := adminCalls.Add(1) < 3
		return json.Marshal(ipc.IndexStatus{Scanning: scanning, Done: !scanning, IndexedNodes: 20})
	}
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial:  func(context.Context) (SearchClient, error) { return client, nil },
		Now:   nowFn,
	})
	t.Cleanup(func() { app.Quit() })
	return app
}

// TestIndexPresenceAnnouncementShownThenExpires verifies the one-shot
// completion announcement appears with a query and hides after the window.
func TestIndexPresenceAnnouncementShownThenExpires(t *testing.T) {
	var mu sync.Mutex
	current := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return current
	}
	advance := func(d time.Duration) {
		mu.Lock()
		current = current.Add(d)
		mu.Unlock()
	}

	rows := []ipc.ViewportRow{{NodeID: 1, Name: "hit.txt", Path: `C:\hit.txt`}}
	app := newAnnouncementApp(t, nowFn, rows)
	app.ShowMain()
	app.SetQueryInput("hit")
	waitForCondition(t, 3*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.IndexDone && snap.Retained == 1 && !snap.IndexCompletedAt.IsZero()
	})

	tester := renderPresenceTexts(t, app)
	if !tester.HasText("索引已就绪，已为你刷新结果") {
		t.Fatalf("texts = %v, want the completion announcement", tester.Texts())
	}

	advance(5 * time.Second)
	tester = renderPresenceTexts(t, app)
	if tester.HasText("索引已就绪，已为你刷新结果") {
		t.Fatalf("texts = %v, announcement must hide after the window", tester.Texts())
	}
	if !tester.HasText("索引已就绪 · 20 项") {
		t.Fatalf("texts = %v, anchor must keep reporting the ready state", tester.Texts())
	}
}

// TestIndexPresenceAnnouncementSkippedWithoutQuery verifies completion with no
// query only switches to the ready empty state.
func TestIndexPresenceAnnouncementSkippedWithoutQuery(t *testing.T) {
	fixed := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	app := newAnnouncementApp(t, func() time.Time { return fixed }, nil)
	app.ShowMain()
	waitForCondition(t, 3*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.IndexDone && !snap.IndexCompletedAt.IsZero()
	})

	tester := renderPresenceTexts(t, app)
	if tester.HasText("索引已就绪，已为你刷新结果") {
		t.Fatalf("texts = %v, must not announce without a query", tester.Texts())
	}
	if !tester.HasText("搜索你的电脑") {
		t.Fatalf("texts = %v, want the ready empty state", tester.Texts())
	}
}

// TestIndexPresenceAnnouncementNotRepeatedAfterReshow verifies re-showing the
// window in the same process never repeats the one-shot announcement.
func TestIndexPresenceAnnouncementNotRepeatedAfterReshow(t *testing.T) {
	var mu sync.Mutex
	current := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return current
	}
	advance := func(d time.Duration) {
		mu.Lock()
		current = current.Add(d)
		mu.Unlock()
	}

	rows := []ipc.ViewportRow{{NodeID: 1, Name: "hit.txt", Path: `C:\hit.txt`}}
	app := newAnnouncementApp(t, nowFn, rows)
	app.ShowMain()
	app.SetQueryInput("hit")
	waitForCondition(t, 3*time.Second, func() bool {
		snap := app.SearchSnapshot()
		return snap.IndexDone && snap.Retained == 1 && !snap.IndexCompletedAt.IsZero()
	})

	if tester := renderPresenceTexts(t, app); !tester.HasText("索引已就绪，已为你刷新结果") {
		t.Fatalf("texts = %v, want the first announcement", tester.Texts())
	}

	advance(5 * time.Second)
	app.Hide()
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	if tester := renderPresenceTexts(t, app); tester.HasText("索引已就绪，已为你刷新结果") {
		t.Fatalf("texts = %v, must not announce again after the one-shot window", tester.Texts())
	}
}
