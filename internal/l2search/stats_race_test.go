package l2search

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestStatsRootsConcurrentAccess reproduces the daemon persistStats vs
// `xift l2 status` race from CI: concurrent SaveStats/LoadStats and
// SaveRoots/LoadRoots on the same index directory must never surface a
// transient sharing conflict to the reader, and the last successful stats
// write must survive (no lost update).
func TestStatsRootsConcurrentAccess(t *testing.T) {
	dir := t.TempDir()

	stop := make(chan struct{})
	var wg sync.WaitGroup

	var statsWrites atomic.Int64
	var statsReadErrs, rootsReadErrs atomic.Int64

	wg.Add(1)
	go func() { // daemon persistStats side
		defer wg.Done()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			st := PersistedStats{Indexed: i, Batches: i, Roots: []string{"D:\\a"}}
			if err := SaveStats(dir, st); err != nil {
				t.Errorf("concurrent SaveStats failed: %v", err)
			} else {
				statsWrites.Store(int64(i))
			}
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
				if _, err := LoadStats(dir); err != nil {
					statsReadErrs.Add(1)
					t.Errorf("concurrent LoadStats failed: %v", err)
				}
			}
		}()
	}

	wg.Add(1)
	go func() { // daemon AddRoot/RemoveRoot side
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := SaveRoots(dir, []string{"D:\\a"}); err != nil {
				t.Errorf("concurrent SaveRoots failed: %v", err)
			}
		}
	}()

	wg.Add(1)
	go func() { // `xift l2 add` reader
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := LoadRoots(dir); err != nil {
				rootsReadErrs.Add(1)
				t.Errorf("concurrent LoadRoots failed: %v", err)
			}
		}
	}()

	time.Sleep(1 * time.Second)
	close(stop)
	wg.Wait()

	if s := statsReadErrs.Load(); s != 0 {
		t.Fatalf("LoadStats errors = %d, want 0", s)
	}
	if r := rootsReadErrs.Load(); r != 0 {
		t.Fatalf("LoadRoots errors = %d, want 0", r)
	}

	// The last successful stats write must be on disk (no lost update).
	st, err := LoadStats(dir)
	if err != nil {
		t.Fatalf("final LoadStats: %v", err)
	}
	if last := statsWrites.Load(); last > 0 && st.Indexed != int(last) {
		t.Fatalf("final indexed = %d, want last successful write %d", st.Indexed, last)
	}
}
