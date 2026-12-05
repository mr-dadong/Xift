package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mr-dadong/Xift/internal/ipc"
)

func dialUnavailable(context.Context) (SearchClient, error) {
	return nil, errors.New("dial: The system cannot find the file specified.")
}

// TestDaemonPendingSuppressesBackgroundDisconnect pins the contract that a
// deliberately-absent daemon (first-run index choice, one-shot elevated rebuild)
// is not reported as a connection failure, while a genuinely unreachable daemon
// still is reported once the bounded start grace expires.
func TestDaemonPendingSuppressesBackgroundDisconnect(t *testing.T) {
	ctrl := NewSearchController(SearchConfig{
		Dial:              dialUnavailable,
		IndexPollInterval: 10 * time.Millisecond,
		DaemonStartGrace:  40 * time.Millisecond,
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

	// Lifting the flag starts a bounded grace window (the host restarts the
	// daemon right then): failures stay quiet, and the snapshot reads as
	// "starting", not as an error.
	ctrl.SetDaemonPending(false)
	ctrl.RefreshIndexStatus()
	snap := ctrl.Snapshot()
	if snap.Disconnected || snap.Error != "" {
		t.Fatalf("snapshot = %+v, want no error immediately after the pending flag is lifted", snap)
	}
	if !snap.DaemonStarting {
		t.Fatalf("snapshot = %+v, want the daemon-starting state during the handoff", snap)
	}

	// Past the deadline the same failure is genuine and must surface.
	waitForCondition(t, 2*time.Second, func() bool { return ctrl.Snapshot().Disconnected })
	if snap := ctrl.Snapshot(); snap.DaemonStarting {
		t.Fatalf("snapshot = %+v, a reported failure must also end the starting state", snap)
	}
}

// TestDaemonStartGraceClearsWhenStatusAnswers verifies the other half of the
// handoff: the restarted daemon answering its first status clears the loading
// state long before the grace deadline, with the index reported ready.
func TestDaemonStartGraceClearsWhenStatusAnswers(t *testing.T) {
	var ready atomic.Bool
	client := &fakeIndexClient{
		fakeSearchClient: &fakeSearchClient{},
		adminFn: func(context.Context, string, []byte) ([]byte, error) {
			return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 42})
		},
	}
	ctrl := NewSearchController(SearchConfig{
		Dial: func(context.Context) (SearchClient, error) {
			if !ready.Load() {
				return nil, errors.New("dial: The system cannot find the file specified.")
			}
			return client, nil
		},
		IndexPollInterval: 10 * time.Millisecond,
		DaemonStartGrace:  time.Second,
	})
	defer ctrl.Close()

	ctrl.SetDaemonPending(true)
	ctrl.RefreshIndexStatus()
	time.Sleep(40 * time.Millisecond)

	ctrl.SetDaemonPending(false)
	ctrl.RefreshIndexStatus()
	waitForCondition(t, time.Second, func() bool { return ctrl.Snapshot().DaemonStarting })

	ready.Store(true)
	waitForCondition(t, 2*time.Second, func() bool {
		snap := ctrl.Snapshot()
		return snap.IndexDone && snap.IndexedNodes == 42 && !snap.DaemonStarting && !snap.Disconnected && snap.Error == ""
	})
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

// TestAnchorStartingStateIsQuiet pins the footer anchor for the daemon handoff
// window that follows a finished build: loading, never the red error state.
func TestAnchorStartingStateIsQuiet(t *testing.T) {
	pal := lightPalette()
	dot, label, _, _ := indexAnchorState(SearchSnapshot{DaemonStarting: true}, pal)
	if label != "正在载入本地索引" {
		t.Fatalf("label = %q, want the loading anchor", label)
	}
	if dot == pal.dotError {
		t.Fatalf("dot uses the error color, want the building color")
	}
}
