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
	if err := p.scanDirectoryTopDown(context.Background(), vol, root, 0, true, sink); err != nil {
		t.Fatalf("workers=%d scan: %v", workers, err)
	}
	return time.Since(start)
}

// TestDefaultWorkersAtKnee guards the concurrency policy against regression: on
// a tree wide enough to saturate several workers, the default worker count must
// not be materially slower than an explicit 16. Measured best-of-three on a real
// volume the default ran ~1.0x of 16 workers; on this tiny in-memory tree the
// ratio sits near 1.1x because per-scan fixed costs dominate. Under the race
// detector the bound widens, mirroring the repo's other timing guards.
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

	limit := 15 / 10.0 // 1.5x without instrumentation
	if raceEnabled {
		limit = 40 / 10.0 // 4x under the race detector
	}
	ratio := float64(bestDefault) / float64(best16)
	if ratio > limit {
		t.Fatalf("default workers too slow: default=%s, workers=16=%s (ratio %.2fx, want <= %.1fx)",
			bestDefault, best16, ratio, limit)
	}
}
