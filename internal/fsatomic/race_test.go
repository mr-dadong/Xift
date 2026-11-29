package fsatomic

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConcurrentReadWriteNoErrors hammers one file with a single writer
// (WriteFile) and three concurrent readers (ReadFile) for one second. This
// mirrors the daemon persistStats vs `xift l2 status` pattern that failed
// on Windows: every read must observe complete content and no side may
// surface a transient sharing conflict. On non-Windows platforms the test
// passes trivially because no such conflicts arise.
func TestConcurrentReadWriteSyncNoErrors(t *testing.T) {
	hammerReadWrite(t, WriteFileSync)
}

func TestConcurrentReadWriteNoErrors(t *testing.T) {
	hammerReadWrite(t, WriteFile)
}

func hammerReadWrite(t *testing.T, write func(string, []byte, fs.FileMode) error) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stats.json")

	seed := `{"indexed":0}`
	if err := write(path, []byte(seed), 0o644); err != nil {
		t.Fatalf("seed write: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var writeErrs, readErrs atomic.Int64
	var writes atomic.Int64

	wg.Add(1)
	go func() { // daemon persistStats side
		defer wg.Done()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			payload := fmt.Sprintf(`{"indexed":%d}`, i)
			if err := write(path, []byte(payload), 0o644); err != nil {
				writeErrs.Add(1)
				t.Errorf("concurrent write failed: %v", err)
			} else {
				writes.Store(int64(i))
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
				// ReadFileStable is the documented reader for a file that may be
				// replaced concurrently (every production caller uses it): it
				// tolerates the replacement's brief absence of the target name.
				raw, err := ReadFileStable(path)
				if err != nil {
					readErrs.Add(1)
					t.Errorf("concurrent read failed: %v", err)
					continue
				}
				var doc struct {
					Indexed int64 `json:"indexed"`
				}
				if err := json.Unmarshal(raw, &doc); err != nil {
					readErrs.Add(1)
					t.Errorf("partial content observed: %q: %v", raw, err)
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

	// After the dust settles, the final content must be the last
	// successful write (single writer, no lost updates).
	raw, err := ReadFile(path)
	if err != nil {
		t.Fatalf("final read: %v", err)
	}
	var doc struct {
		Indexed int64 `json:"indexed"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("final content invalid: %q: %v", raw, err)
	}
	if last := writes.Load(); doc.Indexed != last {
		t.Fatalf("final indexed = %d, want last successful write %d", doc.Indexed, last)
	}
}
