package ui

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

// stubRunners replaces the tray and worker entry points so entry dispatch can be
// asserted without GPU, tray or single-instance side effects.
func stubRunners(t *testing.T) (tray *bool, worker *bool) {
	t.Helper()
	oldTray, oldWorker := trayRunner, workerRunner
	t.Cleanup(func() { trayRunner, workerRunner = oldTray, oldWorker })

	trayCalled, workerCalled := false, false
	trayRunner = func(string, string, time.Duration, io.Writer, io.Writer) int {
		t.Error("tray supervisor must not run")
		trayCalled = true
		return 0
	}
	workerRunner = func(string, io.Writer, io.Writer) int {
		t.Error("window worker must not run")
		workerCalled = true
		return 0
	}
	return &trayCalled, &workerCalled
}

// TestUIEntryVersionShortCircuit verifies `xift ui --version` reports the
// unified identity and exits with code 0 before any lock, window or GPU
// initialization, even on a host without a graphical environment.
func TestUIEntryVersionShortCircuit(t *testing.T) {
	trayCalled, workerCalled := stubRunners(t)

	oldLock := requestSingleInstanceLock
	t.Cleanup(func() { requestSingleInstanceLock = oldLock })
	requestSingleInstanceLock = func() bool {
		t.Error("--version must not request the single-instance lock")
		return false
	}

	var stdout, stderr bytes.Buffer
	if code := RunMain([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "xift version ") {
		t.Fatalf("stdout = %q, want unified xift version line", out)
	}
	if strings.Contains(out, "xift-ui") || strings.Contains(out, "xift-daemon") {
		t.Fatalf("stdout = %q, want single xift program identity", out)
	}
	if *trayCalled || *workerCalled {
		t.Fatalf("tray=%t worker=%t, want neither role to start", *trayCalled, *workerCalled)
	}
}

// TestUIEntryWorkerModeBypassesLock verifies the internal -window-worker path
// never requests the single-instance lock and receives the endpoint override.
func TestUIEntryWorkerModeBypassesLock(t *testing.T) {
	oldTray, oldWorker := trayRunner, workerRunner
	t.Cleanup(func() { trayRunner, workerRunner = oldTray, oldWorker })
	oldLock := requestSingleInstanceLock
	t.Cleanup(func() { requestSingleInstanceLock = oldLock })

	locked := false
	requestSingleInstanceLock = func() bool {
		locked = true
		return false
	}
	trayRunner = func(string, string, time.Duration, io.Writer, io.Writer) int {
		t.Error("worker mode must not start the tray supervisor")
		return 0
	}
	var gotEndpoint string
	workerRunner = func(endpoint string, _, _ io.Writer) int {
		gotEndpoint = endpoint
		return 0
	}

	var stdout, stderr bytes.Buffer
	code := RunMain([]string{
		"-window-worker", "-mode", "explorer", "-endpoint", "pipe://test",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if locked {
		t.Fatal("worker mode must bypass the single-instance lock")
	}
	if gotEndpoint != "pipe://test" {
		t.Fatalf("endpoint = %q, want pipe://test", gotEndpoint)
	}
}

// TestUIEntryTrayPath verifies the default path forwards the initial mode and
// idle-reclaim budget to the tray supervisor.
func TestUIEntryTrayPath(t *testing.T) {
	oldTray, oldWorker := trayRunner, workerRunner
	t.Cleanup(func() { trayRunner, workerRunner = oldTray, oldWorker })

	workerRunner = func(string, io.Writer, io.Writer) int {
		t.Error("tray path must not start a window worker directly")
		return 0
	}
	var gotMode string
	var gotIdle time.Duration
	trayRunner = func(endpoint, startMode string, idleReclaim time.Duration, _, _ io.Writer) int {
		gotMode, gotIdle = startMode, idleReclaim
		return 0
	}

	var stdout, stderr bytes.Buffer
	if code := RunMain([]string{"-mode", "explorer", "-idle-reclaim", "5s"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if gotMode != "explorer" {
		t.Fatalf("mode = %q, want explorer", gotMode)
	}
	if gotIdle != 5*time.Second {
		t.Fatalf("idle reclaim = %s, want 5s", gotIdle)
	}
}

// TestUIEntrySecondInstanceRejected exercises the real tray supervisor path with
// a rejected single-instance lock: the second instance exits 0 with a notice and
// never reaches tray, window or GPU startup.
func TestUIEntrySecondInstanceRejected(t *testing.T) {
	oldLock := requestSingleInstanceLock
	t.Cleanup(func() { requestSingleInstanceLock = oldLock })

	lockCalls := 0
	requestSingleInstanceLock = func() bool {
		lockCalls++
		return false
	}

	var stdout, stderr bytes.Buffer
	if code := RunMain([]string{"-mode", "tray"}, &stdout, &stderr); code != 0 {
		t.Fatalf("second instance exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if lockCalls != 1 {
		t.Fatalf("lock calls = %d, want 1", lockCalls)
	}
	if !strings.Contains(stderr.String(), "another instance") {
		t.Fatalf("stderr = %q, want single-instance notice", stderr.String())
	}
}

// TestUIEntryIllegalFlag verifies unknown flags fail with the conventional
// usage exit code instead of starting any role.
func TestUIEntryIllegalFlag(t *testing.T) {
	trayCalled, workerCalled := stubRunners(t)
	var stdout, stderr bytes.Buffer
	if code := RunMain([]string{"--nope"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if *trayCalled || *workerCalled {
		t.Fatal("illegal flag must not start any role")
	}
}
