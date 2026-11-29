package desktop

import (
	"os/exec"
	"reflect"
	"testing"
)

// TestWorkerSpawnArgsIncludeUISubcommand verifies the tray host respawns itself
// through the unified binary's `ui` role instead of the removed xift-ui entry.
// The process launch itself is stubbed at exec.Command so the real spawn path
// (argument assembly, pipe wiring, Start/cleanup) still runs.
func TestWorkerSpawnArgsIncludeUISubcommand(t *testing.T) {
	old := execCommand
	t.Cleanup(func() { execCommand = old })

	var gotArgs []string
	execCommand = func(_ string, arg ...string) *exec.Cmd {
		gotArgs = append([]string(nil), arg...)
		// A name that cannot be started keeps the spawn path exercised up to
		// Start without opening a GPU window.
		return exec.Command("xift-test-no-such-binary")
	}

	spawner := NewSelfExecWorkerSpawner("pipe://test")
	if _, err := spawner(ModeExplorer); err == nil {
		t.Fatal("expected spawn to fail for the stub binary")
	}

	want := []string{"ui", "-window-worker", "-mode", "explorer", "-endpoint", "pipe://test"}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("spawn args = %v, want %v", gotArgs, want)
	}
}

// TestWorkerSpawnArgsWithoutEndpoint verifies the endpoint flag is only added
// when an override is configured.
func TestWorkerSpawnArgsWithoutEndpoint(t *testing.T) {
	old := execCommand
	t.Cleanup(func() { execCommand = old })

	var gotArgs []string
	execCommand = func(_ string, arg ...string) *exec.Cmd {
		gotArgs = append([]string(nil), arg...)
		return exec.Command("xift-test-no-such-binary")
	}

	spawner := NewSelfExecWorkerSpawner("")
	if _, err := spawner(ModeLauncher); err == nil {
		t.Fatal("expected spawn to fail for the stub binary")
	}

	want := []string{"ui", "-window-worker", "-mode", "launcher"}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("spawn args = %v, want %v", gotArgs, want)
	}
}
