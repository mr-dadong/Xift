package query

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestFrecencyConcurrentSaveLoad runs one writer saving frecency.db and
// several readers opening the same file for one second. Every open must
// succeed, and the last saved entry must survive.
func TestFrecencyConcurrentSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frecency.db")
	writer, err := OpenFrecencyStore(path, FrecencyOptions{})
	if err != nil {
		t.Fatalf("seed OpenFrecencyStore: %v", err)
	}
	writer.Record("/seed")
	if err := writer.Save(); err != nil {
		t.Fatalf("seed Save: %v", err)
	}

	var lastPath atomic.Value
	lastPath.Store("/seed")

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var saveErrs, loadErrs atomic.Int64

	wg.Add(1)
	go func() { // daemon recording opens and persisting
		defer wg.Done()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			p := fmt.Sprintf("/file/%d", i)
			writer.Record(p)
			if err := writer.Save(); err != nil {
				saveErrs.Add(1)
				t.Errorf("concurrent Save failed: %v", err)
				continue
			}
			lastPath.Store(p)
		}
	}()

	for g := 0; g < 3; g++ { // processes opening the same frecency.db
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				store, err := OpenFrecencyStore(path, FrecencyOptions{})
				if err != nil {
					loadErrs.Add(1)
					t.Errorf("concurrent OpenFrecencyStore failed: %v", err)
					continue
				}
				if !store.HasEntries() {
					loadErrs.Add(1)
					t.Errorf("loaded store has no entries")
				}
				_ = store.Close()
			}
		}()
	}

	time.Sleep(1 * time.Second)
	close(stop)
	wg.Wait()

	if s, l := saveErrs.Load(), loadErrs.Load(); s != 0 || l != 0 {
		t.Fatalf("saveErrors = %d, loadErrors = %d; both must be zero", s, l)
	}

	final, err := OpenFrecencyStore(path, FrecencyOptions{})
	if err != nil {
		t.Fatalf("final OpenFrecencyStore: %v", err)
	}
	if got := lastPath.Load().(string); final.Score(0, got) <= 0 {
		t.Fatalf("last saved entry %q missing from final store", got)
	}
	_ = final.Close()
}

// TestOpenFrecencyToleratesReplacementWindow pins the case the concurrent test
// only hits under load: the file is missing for a moment while a replacement is
// published by moving the old one aside first.
func TestOpenFrecencyToleratesReplacementWindow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "frecency.db")
	seed, err := OpenFrecencyStore(path, FrecencyOptions{})
	if err != nil {
		t.Fatalf("seed open: %v", err)
	}
	seed.Record("/kept")
	if err := seed.Save(); err != nil {
		t.Fatalf("seed save: %v", err)
	}
	_ = seed.Close()

	aside := path + ".aside"
	if err := os.Rename(path, aside); err != nil {
		t.Fatalf("move aside: %v", err)
	}
	go func() {
		time.Sleep(3 * time.Millisecond)
		_ = os.Rename(aside, path)
	}()

	store, err := OpenFrecencyStore(path, FrecencyOptions{})
	if err != nil {
		t.Fatalf("open during replacement: %v", err)
	}
	defer store.Close()
	if !store.HasEntries() {
		t.Fatal("opened an empty store while a replacement was mid-publish")
	}
}
