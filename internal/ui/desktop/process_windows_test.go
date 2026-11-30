//go:build windows

package desktop

import (
	"os/exec"
	"reflect"
	"testing"
)

// TestChildSpawnersUseNoWindow verifies both the window worker and the daemon
// child are created with CREATE_NO_WINDOW and HideWindow so no console flashes.
func TestChildSpawnersUseNoWindow(t *testing.T) {
	old := execCommand
	t.Cleanup(func() { execCommand = old })

	t.Run("window worker", func(t *testing.T) {
		var got *exec.Cmd
		var gotArgs []string
		execCommand = func(_ string, args ...string) *exec.Cmd {
			gotArgs = append([]string(nil), args...)
			got = exec.Command("xift-test-no-such-binary")
			return got
		}
		spawner := NewSelfExecWorkerSpawner("")
		if _, err := spawner(ModeLauncher); err == nil {
			t.Fatal("expected spawn to fail for the stub binary")
		}
		want := []string{"ui", "-window-worker", "-mode", "launcher"}
		if !reflect.DeepEqual(gotArgs, want) {
			t.Fatalf("worker args = %v, want %v", gotArgs, want)
		}
		assertNoWindow(t, got)
	})

	t.Run("daemon", func(t *testing.T) {
		var got *exec.Cmd
		var gotArgs []string
		execCommand = func(_ string, args ...string) *exec.Cmd {
			gotArgs = append([]string(nil), args...)
			got = exec.Command("xift-test-no-such-binary")
			return got
		}
		if _, err := NewSelfExecDaemonSpawner("")(); err == nil {
			t.Fatal("expected spawn to fail for the stub binary")
		}
		want := []string{"daemon"}
		if !reflect.DeepEqual(gotArgs, want) {
			t.Fatalf("daemon args = %v, want %v", gotArgs, want)
		}
		assertNoWindow(t, got)
	})

	t.Run("daemon endpoint override", func(t *testing.T) {
		var gotArgs []string
		execCommand = func(_ string, args ...string) *exec.Cmd {
			gotArgs = append([]string(nil), args...)
			return exec.Command("xift-test-no-such-binary")
		}
		if _, err := NewSelfExecDaemonSpawner("pipe://test")(); err == nil {
			t.Fatal("expected spawn to fail for the stub binary")
		}
		want := []string{"daemon", "-endpoint", "pipe://test"}
		if !reflect.DeepEqual(gotArgs, want) {
			t.Fatalf("daemon args = %v, want %v", gotArgs, want)
		}
	})
}

func assertNoWindow(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if cmd == nil || cmd.SysProcAttr == nil {
		t.Fatal("child process has no SysProcAttr")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("CreationFlags = %#x, want CREATE_NO_WINDOW bit %#x", cmd.SysProcAttr.CreationFlags, createNoWindow)
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("HideWindow = false, want true")
	}
}
