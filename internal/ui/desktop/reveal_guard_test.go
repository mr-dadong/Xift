package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/ipc"
)

// TestRevealSelectedRefusesMissingDirectory pins the guard: revealing a result
// whose parent directory no longer exists must fail loudly and leave the OS file
// manager alone, instead of opening a window parked somewhere unrelated (the
// reported symptom was a new window sitting on the Desktop).
func TestRevealSelectedRefusesMissingDirectory(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "deleted-dir", "报告.pdf")
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "报告.pdf", Path: gone},
	}
	app, _, opener, _ := newTestAppWithRows(t, rows)
	app.ShowMain()
	app.SetQueryInput("报告")
	// Retained comes from the query meta and arrives before the viewport rows are
	// fetched; selectedRow needs an actual row, so wait for the row itself.
	waitForCondition(t, 2*time.Second, func() bool {
		return len(app.SearchSnapshot().Rows) == 1
	})
	app.SelectRow(0)

	err := app.RevealSelected()
	if err == nil {
		t.Fatal("RevealSelected on a missing directory must return an error")
	}
	if len(opener.revealed()) != 0 {
		t.Fatalf("file manager was invoked with %v, want no call", opener.revealed())
	}
	if status := app.statusMessage(); !strings.Contains(status, "定位失败") {
		t.Fatalf("status = %q, want a reveal failure message", status)
	}
}

// TestRevealSelectedSkipsRecordOpenOnFailure verifies a failed reveal neither
// feeds a dead path into Frecency nor touches the file manager.
//
// RecordOpen only runs on the success branch of RevealSelected, so the opener
// staying untouched is the observable proof that no RecordOpen was sent.
func TestRevealSelectedSkipsRecordOpenOnFailure(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone", "x.txt")
	rows := []ipc.ViewportRow{{NodeID: 1, Name: "x.txt", Path: gone}}
	app, _, opener, _ := newTestAppWithRows(t, rows)
	app.ShowMain()
	app.SetQueryInput("x")
	// Retained comes from the query meta and arrives before the viewport rows are
	// fetched; selectedRow needs an actual row, so wait for the row itself.
	waitForCondition(t, 2*time.Second, func() bool {
		return len(app.SearchSnapshot().Rows) == 1
	})
	app.SelectRow(0)

	if err := app.RevealSelected(); err == nil {
		t.Fatal("expected a reveal error")
	}
	if got := opener.revealed(); len(got) != 0 {
		t.Fatalf("opener invoked with %v on a failed reveal", got)
	}
}

// TestRevealSelectedSucceedsForRealDirectory verifies the guard does not block
// the normal path.
func TestRevealSelectedSucceedsForRealDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := []ipc.ViewportRow{{NodeID: 1, Name: "real.txt", Path: file}}
	app, _, opener, _ := newTestAppWithRows(t, rows)
	app.ShowMain()
	app.SetQueryInput("real")
	// Retained comes from the query meta and arrives before the viewport rows are
	// fetched; selectedRow needs an actual row, so wait for the row itself.
	waitForCondition(t, 2*time.Second, func() bool {
		return len(app.SearchSnapshot().Rows) == 1
	})
	app.SelectRow(0)

	if err := app.RevealSelected(); err != nil {
		t.Fatalf("RevealSelected: %v", err)
	}
	if got := opener.revealed(); len(got) != 1 || got[0] != file {
		t.Fatalf("revealed = %v, want [%q]", got, file)
	}
}
