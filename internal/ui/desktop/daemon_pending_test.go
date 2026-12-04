package desktop

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func dialUnavailable(context.Context) (SearchClient, error) {
	return nil, errors.New("dial: The system cannot find the file specified.")
}

// TestDaemonPendingSuppressesBackgroundDisconnect pins the contract that a
// deliberately-absent daemon (first-run index choice, one-shot elevated rebuild)
// is not reported as a connection failure, while a genuinely unreachable daemon
// still is.
func TestDaemonPendingSuppressesBackgroundDisconnect(t *testing.T) {
	ctrl := NewSearchController(SearchConfig{
		Dial:              dialUnavailable,
		IndexPollInterval: 10 * time.Millisecond,
	})
	defer ctrl.Close()

	ctrl.SetDaemonPending(true)
	ctrl.RefreshIndexStatus()

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if snap := ctrl.Snapshot(); snap.Disconnected || snap.Error != "" {
			t.Fatalf("snapshot = %+v, want no disconnect while the daemon is intentionally not started", snap)
		}
		time.Sleep(10 * time.Millisecond)
	}

	ctrl.SetDaemonPending(false)
	ctrl.RefreshIndexStatus()
	waitForCondition(t, 2*time.Second, func() bool { return ctrl.Snapshot().Disconnected })
}

// TestFirstScanPromptOmitsDaemonError reproduces the fresh-launch screenshot:
// the first-run indexing dialog is open while the desktop host has not started
// the daemon yet, so the window must not pair it with a red connection error.
func TestFirstScanPromptOmitsDaemonError(t *testing.T) {
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial:  dialUnavailable,
	})
	t.Cleanup(func() { app.Quit() })

	// Mirrors the worker path: the host's show command carries the prompt flag
	// before the window is shown.
	app.SetFirstScanPrompt(true)
	app.ShowMain()

	tester := ui.NewTester(app.renderView, 900, 560)
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		tester.Frame()
		if tester.HasText("未连接到本地 Daemon") || tester.HasText("未连接本地 Daemon") {
			t.Fatalf("texts = %v, the first-run prompt must not be paired with a daemon error", tester.Texts())
		}
		time.Sleep(20 * time.Millisecond)
	}

	tester.Frame()
	if !tester.HasText("首次建立本地索引") {
		t.Fatalf("texts = %v, want the first-run indexing prompt", tester.Texts())
	}
	if !tester.HasText("尚未建立索引") {
		t.Fatalf("texts = %v, want the neutral pending anchor instead of a red dot", tester.Texts())
	}
}

// TestAnchorPendingStateIsNeutral covers the footer anchor for a daemon that is
// not connected yet and has not indexed anything: neither "ready" nor "error".
func TestAnchorPendingStateIsNeutral(t *testing.T) {
	pal := lightPalette()
	dot, label, _, _ := indexAnchorState(SearchSnapshot{DaemonPending: true}, pal)
	if label != "尚未建立索引" {
		t.Fatalf("label = %q, want the neutral pending anchor", label)
	}
	if dot == pal.dotError {
		t.Fatalf("dot uses the error color, want a neutral one")
	}
}
