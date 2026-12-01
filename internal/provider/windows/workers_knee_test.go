//go:build windows && !race

package windows

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
)

// buildWideTree creates a directory tree with enough independent directories to
// keep several scan workers busy. The existing fixture is too shallow to expose
// the difference between 8 and 16 workers.
func buildWideTree(t *testing.T, dirs, filesPerDir int) string {
	t.Helper()
	root := t.TempDir()
	for d := 0; d < dirs; d++ {
		dir := filepath.Join(root, fmt.Sprintf("d%03d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < filesPerDir; f++ {
			name := filepath.Join(dir, fmt.Sprintf("f%02d.dat", f))
			if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func scanOnce(t *testing.T, root string, workers int) time.Duration {
	t.Helper()
	p := newScanProvider(t, workers)
	sink := &recordSink{}
	vol := provider.VolumeInfo{VolID: 1, RootPath: root, FSType: "DIR", CaseInsensitive: true, ScanMode: provider.ScanModeBatch}
	start := time.Now()
	if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink, nil); err != nil {
		t.Fatalf("workers=%d scan: %v", workers, err)
	}
	return time.Since(start)
}

// TestDefaultWorkersAtKnee guards the concurrency policy against regression: on
// a tree wide enough to saturate several workers, the default worker count must
// not be materially slower than an explicit 16. The 1.30x bound mirrors the
// measured ratio (default 8 vs 16 workers on a real volume was ~1.01x); the
// slack absorbs shared-runner scheduling noise. Skipped under -race, where
// instrumentation dominates wall time.
func TestDefaultWorkersAtKnee(t *testing.T) {
	root := buildWideTree(t, 400, 8)

	// Warm the filesystem cache so the first measured run is not penalised.
	scanOnce(t, root, 8)

	const reps = 3
	bestDefault, best16 := time.Duration(1<<63-1), time.Duration(1<<63-1)
	for i := 0; i < reps; i++ {
		if d := scanOnce(t, root, 0); d < bestDefault {
			bestDefault = d
		}
		if d := scanOnce(t, root, 16); d < best16 {
			best16 = d
		}
	}

	if bestDefault > best16*11/10 {
		t.Fatalf("default workers too slow: default=%s, workers=16=%s (ratio %.2fx, want <= 1.10x)",
			bestDefault, best16, float64(bestDefault)/float64(best16))
	}
}
