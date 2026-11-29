package storage

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestAtomicPersistManifestConcurrent replaces the storage MANIFEST from one
// goroutine while several readers open the same data directory. Every open
// must succeed against a complete manifest, and the last save must survive.
func TestAtomicPersistManifestConcurrent(t *testing.T) {
	dataDir := t.TempDir()

	// Create the index layout and WAL header once, so concurrent opens only
	// read them instead of racing to initialize the WAL.
	seed, err := Open(dataDir, Options{DisableWALSync: true})
	if err != nil {
		t.Fatalf("seed Open: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("seed Close: %v", err)
	}

	path := filepath.Join(dataDir, "index", "MANIFEST")
	if err := NewManifest().Save(path); err != nil {
		t.Fatalf("seed Manifest.Save: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var writeErrs, readErrs atomic.Int64
	var lastWrite atomic.Int64
	lastWrite.Store(1) // seed manifest

	wg.Add(1)
	go func() { // daemon writing the MANIFEST
		defer wg.Done()
		for i := int64(1); ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			next := NewManifest()
			next.NextSegmentID = uint32(i)
			if err := next.Save(path); err != nil {
				writeErrs.Add(1)
				t.Errorf("concurrent Manifest.Save failed: %v", err)
				continue
			}
			lastWrite.Store(i)
		}
	}()

	for g := 0; g < 3; g++ { // CLI opening the same data directory
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				eng, err := Open(dataDir, Options{DisableWALSync: true})
				if err != nil {
					readErrs.Add(1)
					t.Errorf("concurrent storage.Open failed: %v", err)
					continue
				}
				if err := eng.Close(); err != nil {
					readErrs.Add(1)
					t.Errorf("concurrent engine Close failed: %v", err)
				}
			}
		}()
	}

	time.Sleep(1 * time.Second)
	close(stop)
	wg.Wait()

	if w, r := writeErrs.Load(), readErrs.Load(); w != 0 || r != 0 {
		t.Fatalf("writeErrors = %d, readErrors = %d; both must be zero", w, r)
	}

	final, _, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("final LoadManifest: %v", err)
	}
	if want := uint32(lastWrite.Load()); final.NextSegmentID != want {
		t.Fatalf("final NextSegmentID = %d, want last successful write %d", final.NextSegmentID, want)
	}
}
