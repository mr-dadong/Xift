//go:build windows

package windows

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

type countingWriter struct {
	n atomic.Uint64
}

func (w *countingWriter) WriteRecord(_ provider.ScanRecord) error {
	w.n.Add(1)
	return nil
}

func BenchmarkWindowsBatchScan(b *testing.B) {
	root := b.TempDir()
	// Build a realistic 3-level tree: 16 top dirs x 12 subdirs x 16 files (~3,264 entries).
	for i := 0; i < 16; i++ {
		d1 := filepath.Join(root, fmt.Sprintf("dept_%02d", i))
		if err := os.MkdirAll(d1, 0o755); err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 12; j++ {
			d2 := filepath.Join(d1, fmt.Sprintf("proj_%02d", j))
			if err := os.MkdirAll(d2, 0o755); err != nil {
				b.Fatal(err)
			}
			for k := 0; k < 16; k++ {
				f := filepath.Join(d2, fmt.Sprintf("doc_%02d_%02d_%02d.txt", i, j, k))
				if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
					b.Fatal(err)
				}
			}
		}
	}

	prov := New(filter.NewPruner(filter.DefaultRuleEngine(), nil), provider.Options{DisableLowPriority: true})
	vol := provider.VolumeInfo{
		VolID:    1,
		RootPath: root,
		ScanMode: provider.ScanModeBatch,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := &countingWriter{}
		if err := prov.scanDirectoryTopDown(context.Background(), vol, root, 0, true, w); err != nil {
			b.Fatalf("scanDirectoryTopDown: %v", err)
		}
		if w.n.Load() < 3000 {
			b.Fatalf("records = %d, want >= 3000", w.n.Load())
		}
	}
}
