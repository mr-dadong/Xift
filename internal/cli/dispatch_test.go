package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

// stubRoles replaces the daemon and UI role entries so dispatch can be asserted
// without starting a daemon server, a tray host or a GPU window.
func stubRoles(t *testing.T) (daemonCalls *[][]string, uiCalls *[][]string) {
	t.Helper()
	oldDaemon, oldUI := daemonEntry, uiEntry
	t.Cleanup(func() { daemonEntry, uiEntry = oldDaemon, oldUI })

	daemonArgs, uiArgs := [][]string{}, [][]string{}
	daemonEntry = func(_ context.Context, args []string, _, _ io.Writer) int {
		daemonArgs = append(daemonArgs, append([]string(nil), args...))
		return 31
	}
	uiEntry = func(args []string, _, _ io.Writer) int {
		uiArgs = append(uiArgs, append([]string(nil), args...))
		return 41
	}
	return &daemonArgs, &uiArgs
}

// TestDispatchZeroArgsLaunchesUI verifies zero-argument `xift` routes to the UI
// tray host instead of the legacy empty-query search.
func TestDispatchZeroArgsLaunchesUI(t *testing.T) {
	daemonCalls, uiCalls := stubRoles(t)

	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), nil, &out, &errBuf); code != 41 {
		t.Fatalf("exit code = %d, want UI entry code 41 (stderr=%s)", code, errBuf.String())
	}
	if len(*uiCalls) != 1 {
		t.Fatalf("UI entry calls = %d, want 1", len(*uiCalls))
	}
	if len((*uiCalls)[0]) != 0 {
		t.Fatalf("UI entry args = %v, want none", (*uiCalls)[0])
	}
	if len(*daemonCalls) != 0 {
		t.Fatalf("daemon entry calls = %d, want 0", len(*daemonCalls))
	}
}

// TestDispatchSubcommandDaemonUI verifies `xift daemon` and `xift ui` forward
// their remaining arguments and exit codes unchanged.
func TestDispatchSubcommandDaemonUI(t *testing.T) {
	daemonCalls, uiCalls := stubRoles(t)

	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"daemon", "--l2", "--data-dir", "/tmp/x"}, &out, &errBuf); code != 31 {
		t.Fatalf("daemon exit code = %d, want 31", code)
	}
	if len(*daemonCalls) != 1 {
		t.Fatalf("daemon entry calls = %d, want 1", len(*daemonCalls))
	}
	if got := strings.Join((*daemonCalls)[0], " "); got != "--l2 --data-dir /tmp/x" {
		t.Fatalf("daemon args = %q, want the flags after the subcommand", got)
	}

	if code := Run(context.Background(), []string{"ui", "-mode", "explorer"}, &out, &errBuf); code != 41 {
		t.Fatalf("ui exit code = %d, want 41", code)
	}
	if len(*uiCalls) != 1 {
		t.Fatalf("UI entry calls = %d, want 1", len(*uiCalls))
	}
	if got := strings.Join((*uiCalls)[0], " "); got != "-mode explorer" {
		t.Fatalf("ui args = %q, want the flags after the subcommand", got)
	}
	if len(*daemonCalls) != 1 {
		t.Fatalf("daemon entry calls = %d, want still 1", len(*daemonCalls))
	}
}

// TestDispatchSearchDefaultPreserved guards the extensions/cli scenarios: a
// leading flag (including --data-dir <dir>) still falls through to search and
// never reaches a role entry. The probe uses an invalid --sort value so the
// assertion needs no on-disk index, while still proving runSearch owns the call.
func TestDispatchSearchDefaultPreserved(t *testing.T) {
	daemonCalls, uiCalls := stubRoles(t)

	for _, args := range [][]string{
		{"--data-dir", "/tmp/data", "--sort", "bogus", "needle"},
		{"search", "--data-dir", "/tmp/data", "--sort", "bogus", "needle"},
	} {
		var out, errBuf bytes.Buffer
		if code := Run(context.Background(), args, &out, &errBuf); code != 2 {
			t.Fatalf("%v exit code = %d, want 2 (stderr=%s)", args, code, errBuf.String())
		}
		if !strings.Contains(strings.ToLower(errBuf.String()), "sort") {
			t.Fatalf("%v stderr = %q, want the search sort-order error", args, errBuf.String())
		}
	}
	if len(*daemonCalls) != 0 || len(*uiCalls) != 0 {
		t.Fatalf("role entries called: daemon=%d ui=%d, want 0", len(*daemonCalls), len(*uiCalls))
	}
}

// TestDispatchExistingSubcommandsUnaffected verifies the pre-existing
// subcommands keep their own handlers and never reach a role entry.
func TestDispatchExistingSubcommandsUnaffected(t *testing.T) {
	daemonCalls, uiCalls := stubRoles(t)

	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"version"}, &out, &errBuf); code != 0 {
		t.Fatalf("version exit code = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "xift version ") {
		t.Fatalf("stdout = %q, want the CLI version line", out.String())
	}
	if len(*daemonCalls) != 0 || len(*uiCalls) != 0 {
		t.Fatalf("role entries called: daemon=%d ui=%d, want 0", len(*daemonCalls), len(*uiCalls))
	}
}

// TestUsageListsRoleSubcommands verifies help advertises both roles.
func TestUsageListsRoleSubcommands(t *testing.T) {
	var out bytes.Buffer
	printUsage(&out)
	for _, want := range []string{"xift daemon", "xift ui"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("usage missing %q:\n%s", want, out.String())
		}
	}
}
