package l2search

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestManifestConcurrentAccess runs one MANIFEST writer against several
// concurrent OpenStore readers on the same index directory for one second.
// Every read must succeed, the parsed MANIFEST must be complete, and the
// last successful switch must survive. This mirrors the daemon writing the
// L2 MANIFEST while `xift l2 status` opens the store.
func TestManifestConcurrentAccess(t *testing.T) {
	dir := t.TempDir()

	store, err := OpenStore(dir, nil)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var writeErrs, readErrs atomic.Int64
	var lastWrite atomic.Int64

	wg.Add(1)
	go func() { // daemon replacing the MANIFEST
		defer wg.Done()
		for i := int64(1); ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			store.mu.Lock()
			store.mf.NextSegmentID = uint32(i)
			err := store.saveManifestLocked()
			store.mu.Unlock()
			if err != nil {
				writeErrs.Add(1)
				t.Errorf("concurrent manifest write failed: %v", err)
				continue
			}
			lastWrite.Store(i)
		}
	}()

	for g := 0; g < 3; g++ { // `xift l2 status` readers
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				opened, err := OpenStore(dir, nil)
				if err != nil {
					readErrs.Add(1)
					t.Errorf("concurrent OpenStore failed: %v", err)
					continue
				}
				_ = opened.mf.NextSegmentID
				_ = opened.Close()
			}
		}()
	}

	time.Sleep(1 * time.Second)
	close(stop)
	wg.Wait()

	if w, r := writeErrs.Load(), readErrs.Load(); w != 0 || r != 0 {
		t.Fatalf("writeErrors = %d, readErrors = %d; both must be zero", w, r)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "MANIFEST"))
	if err != nil {
		t.Fatalf("read final MANIFEST: %v", err)
	}
	var mf manifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatalf("final MANIFEST is not complete JSON: %q: %v", raw, err)
	}
	if want := uint32(lastWrite.Load()); mf.NextSegmentID != want {
		t.Fatalf("final NextSegmentID = %d, want last successful write %d", mf.NextSegmentID, want)
	}
}
