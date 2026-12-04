package desktop

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mr-dadong/Xift/internal/indexmeta"
	"github.com/mr-dadong/Xift/internal/ipc"
)

func newAppWithIndexStatus(t *testing.T, status ipc.IndexStatus) *App {
	t.Helper()
	client := &fakeIndexClient{fakeSearchClient: &fakeSearchClient{}}
	client.adminFn = func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(status)
	}
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial:  func(context.Context) (SearchClient, error) { return client, nil },
	})
	t.Cleanup(func() { app.Quit() })
	return app
}

// TestSettingsReportsPersistedBuildDuration verifies the build duration and
// finish time survive a daemon restart: they come from the persisted summary,
// not from in-process counters that reset with the process.
func TestSettingsReportsPersistedBuildDuration(t *testing.T) {
	finished := time.Date(2026, 12, 4, 21, 36, 0, 0, time.Local)
	app := newAppWithIndexStatus(t, ipc.IndexStatus{
		Scanning:     false,
		Done:         true,
		IndexedNodes: 4_963_655,
		Workers:      8,
		LastBuild: &indexmeta.BuildSummary{
			FinishedAtMS: finished.UnixMilli(),
			DurationMS:   103_000,
			Nodes:        4_963_655,
			Volumes:      3,
			Workers:      8,
		},
	})
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().HasLastBuild })

	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)
	tester := ui.NewTester(app.renderView, 900, 620)
	tester.Frame()

	for _, want := range []string{
		"建库用时",
		"1 分 43 秒 · 4,963,655 项",
		"完成于",
		"2026-12-04 21:36",
	} {
		if !tester.HasText(want) {
			t.Fatalf("texts = %v, want %q in the index section", tester.Texts(), want)
		}
	}
}

// TestSettingsOmitsBuildRowsWithoutSummary verifies an old daemon (or a build
// that never recorded a summary) does not fabricate a duration.
func TestSettingsOmitsBuildRowsWithoutSummary(t *testing.T) {
	app := newAppWithIndexStatus(t, ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 1000})
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)
	tester := ui.NewTester(app.renderView, 900, 620)
	tester.Frame()
	if tester.HasText("建库用时") {
		t.Fatalf("texts = %v, index section invented a build duration", tester.Texts())
	}
}

// TestDeleteIndexNeedsTwoClicks verifies the destructive action never fires on
// a single click.
func TestDeleteIndexNeedsTwoClicks(t *testing.T) {
	app := newAppWithIndexStatus(t, ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 4_963_655})
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	var calls atomic.Int32
	app.SetDeleteIndexHandler(func() { calls.Add(1) })

	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)
	tester := ui.NewTester(app.renderView, 900, 620)
	tester.Frame()

	if err := tester.Click("删除本地索引"); err != nil {
		t.Fatalf("clicking 删除索引: %v", err)
	}
	tester.Frame()
	if got := calls.Load(); got != 0 {
		t.Fatalf("handler ran %d time(s) on the first click, want 0", got)
	}
	if !tester.HasText("确认删除本地索引") {
		t.Fatalf("texts = %v, want the armed confirmation button", tester.Texts())
	}

	if err := tester.Click("确认删除本地索引"); err != nil {
		t.Fatalf("clicking 确认删除索引: %v", err)
	}
	tester.Frame()
	if got := calls.Load(); got != 1 {
		t.Fatalf("handler ran %d time(s) after confirming, want 1", got)
	}
	if tester.HasText("确认删除本地索引") {
		t.Fatalf("texts = %v, button stayed armed after confirming", tester.Texts())
	}
}

// TestDeleteIndexHiddenWithoutIndex verifies the action is not offered when
// there is nothing to delete.
func TestDeleteIndexHiddenWithoutIndex(t *testing.T) {
	app := newAppWithIndexStatus(t, ipc.IndexStatus{Scanning: false, Done: false})
	app.ShowMain()
	app.SetDeleteIndexHandler(func() {})
	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)

	tester := ui.NewTester(app.renderView, 900, 620)
	tester.Frame()
	if tester.HasText("删除本地索引") {
		t.Fatalf("texts = %v, delete action offered with no index", tester.Texts())
	}
}

// TestFirstScanPromptClearsStaleIndexState verifies deleting the index drops the
// counters of the deleted index instead of showing numbers for missing files.
func TestFirstScanPromptClearsStaleIndexState(t *testing.T) {
	app := newAppWithIndexStatus(t, ipc.IndexStatus{
		Scanning:     false,
		Done:         true,
		IndexedNodes: 4_963_655,
		LastBuild:    &indexmeta.BuildSummary{FinishedAtMS: 1, DurationMS: 1000, Nodes: 42},
	})
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	app.SetFirstScanPrompt(true)
	snap := app.SearchSnapshot()
	if snap.IndexedNodes != 0 || snap.IndexDone || snap.HasLastBuild {
		t.Fatalf("snapshot = %+v, want the deleted index's counters cleared", snap)
	}
	if !snap.DaemonPending {
		t.Fatal("snapshot is not pending while the first-run prompt is open")
	}
}
