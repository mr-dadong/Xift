package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/indexmeta"
	"github.com/mr-dadong/Xift/internal/indexprogress"
)

// TestIndexCommandPublishesProgressFile verifies the desktop host's contract:
// `xift index --progress-file` leaves a final snapshot naming the scanned
// targets, so the UI can follow an elevated build it cannot observe directly.
func TestIndexCommandPublishesProgressFile(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "indexdata")
	target := filepath.Join(root, "tree")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep.md"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("write keep.md: %v", err)
	}
	progressPath := filepath.Join(root, "progress.json")

	var stdout, stderr bytes.Buffer
	code := runIndex(context.Background(), []string{
		"--data-dir", dataDir,
		"--progress-file", progressPath,
		"--json", target,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runIndex exit = %d, stderr %q", code, stderr.String())
	}

	got, err := indexprogress.Read(progressPath)
	if err != nil {
		t.Fatalf("read progress: %v", err)
	}
	if got.Phase != indexprogress.PhaseDone {
		t.Fatalf("phase = %q, want done", got.Phase)
	}
	if got.IndexedNodes == 0 {
		t.Fatalf("indexed_nodes = 0, want the committed node count")
	}
	if len(got.Volumes) != 1 || got.Volumes[0].Root != target || got.Volumes[0].State != indexprogress.VolumeDone {
		t.Fatalf("volumes = %+v, want one finished volume rooted at %q", got.Volumes, target)
	}

	// The build summary outlives the process: it is what lets the UI report the
	// duration after a restart.
	summary, ok := indexmeta.ReadDir(dataDir)
	if !ok {
		t.Fatal("no persisted build summary after the scan")
	}
	if summary.DurationMS <= 0 || summary.Nodes == 0 || summary.Volumes != 1 || summary.Partial {
		t.Fatalf("summary = %+v, want a complete build with a duration and node count", summary)
	}
	if summary.Workers <= 0 {
		t.Fatalf("summary workers = %d, want the resolved concurrency", summary.Workers)
	}
}

// TestIndexCommandWithoutProgressFileWritesNothing verifies the flag is opt-in:
// a plain CLI rebuild must not leave progress artifacts behind.
func TestIndexCommandWithoutProgressFileWritesNothing(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "indexdata")
	target := filepath.Join(root, "tree")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := runIndex(context.Background(), []string{
		"--data-dir", dataDir, target,
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("runIndex exit = %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, indexprogress.FileName)); !os.IsNotExist(err) {
		t.Fatalf("progress file exists without --progress-file: %v", err)
	}
}
