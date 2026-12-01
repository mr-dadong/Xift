//go:build windows

package provider

import (
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

// priorityCall records one SetThreadPriority call.
type priorityCall struct {
	thread   uintptr
	priority uint32
}

type fakePriorityBackend struct {
	mu    sync.Mutex
	calls []priorityCall
	// failBegin makes the enter call fail so tests can assert restore stays safe.
	failBegin bool
}

func (f *fakePriorityBackend) setThreadPriority(thread uintptr, priority uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failBegin && priority == threadModeBackgroundBegin {
		return windows.ERROR_INVALID_PARAMETER
	}
	f.calls = append(f.calls, priorityCall{thread: thread, priority: priority})
	return nil
}

func (f *fakePriorityBackend) snapshot() []priorityCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]priorityCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func withPriorityBackend(t *testing.T, b *fakePriorityBackend) {
	t.Helper()
	prev := setThreadPriorityFn
	setThreadPriorityFn = b.setThreadPriority
	t.Cleanup(func() { setThreadPriorityFn = prev })
}

// TestWindowsBackgroundModePriority verifies the scanner thread enters and
// leaves Windows thread background mode, so background scan CPU and IO yield to
// foreground interaction.
func TestWindowsBackgroundModePriority(t *testing.T) {
	fake := &fakePriorityBackend{}
	withPriorityBackend(t, fake)

	restore := SetLowPriorityThread()
	if restore == nil {
		t.Fatal("SetLowPriorityThread returned nil restore func")
	}
	restore()

	calls := fake.snapshot()
	if len(calls) != 2 {
		t.Fatalf("SetThreadPriority calls = %d, want 2 (begin+end); calls=%+v", len(calls), calls)
	}
	if calls[0].priority != threadModeBackgroundBegin {
		t.Fatalf("first call priority = %#x, want THREAD_MODE_BACKGROUND_BEGIN (%#x)", calls[0].priority, threadModeBackgroundBegin)
	}
	if calls[1].priority != threadModeBackgroundEnd {
		t.Fatalf("second call priority = %#x, want THREAD_MODE_BACKGROUND_END (%#x)", calls[1].priority, threadModeBackgroundEnd)
	}
	if calls[0].thread == 0 || calls[0].thread != calls[1].thread {
		t.Fatalf("begin/end must target the same non-zero thread; got %#x then %#x", calls[0].thread, calls[1].thread)
	}
}

// TestBackgroundModeRestoreIsIdempotent guards the contract that callers may
// invoke restore twice; the second call must not emit another end sequence.
func TestBackgroundModeRestoreIsIdempotent(t *testing.T) {
	fake := &fakePriorityBackend{}
	withPriorityBackend(t, fake)

	restore := SetLowPriorityThread()
	restore()
	restore()

	if got := len(fake.snapshot()); got != 2 {
		t.Fatalf("SetThreadPriority calls after double restore = %d, want 2", got)
	}
}

// TestBackgroundModeFailureDoesNotEmitEnd ensures a failed begin yields a safe
// restore that does not try to end a mode the thread never entered.
func TestBackgroundModeFailureDoesNotEmitEnd(t *testing.T) {
	fake := &fakePriorityBackend{failBegin: true}
	withPriorityBackend(t, fake)

	restore := SetLowPriorityThread()
	restore()

	if calls := fake.snapshot(); len(calls) != 0 {
		t.Fatalf("calls after failed begin = %d, want 0 (no stray end); calls=%+v", len(calls), calls)
	}
}
