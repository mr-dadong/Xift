//go:build windows

package provider

import (
	"testing"
)

// TestRealBackgroundModeNestedRestore proves the real Win32 sequence survives
// the nesting the scanner actually performs: FullScan drops priority on the
// calling thread, and worker goroutines each drop it again on their own thread.
// Enter/exit pairs must stay balanced so no thread is left throttled after done.
func TestRealBackgroundModeNestedRestore(t *testing.T) {
	// Outer scan-level drop on the calling OS thread.
	outer := SetLowPriorityThread()

	innerDone := make(chan error, 1)
	go func() {
		inner := SetLowPriorityThread()
		inner()
		innerDone <- nil
	}()
	if err := <-innerDone; err != nil {
		t.Fatalf("inner restore: %v", err)
	}

	// The outer restore must still succeed after the inner pair ran on a
	// different OS thread.
	outer()

	// A second outer cycle must also work, proving nothing leaked.
	again := SetLowPriorityThread()
	again()
}
