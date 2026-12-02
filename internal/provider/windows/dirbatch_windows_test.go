//go:build windows

package windows

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReadDirBatchMatchesPerEntryMetadata is the golden-parity guard for the
// batch enumerator: for every entry it must return exactly what the historical
// per-entry handle query returns (file reference number, size, mtime, attrs).
func TestReadDirBatchMatchesPerEntryMetadata(t *testing.T) {
	root := t.TempDir()

	mustWrite := func(rel string, size int) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("plain.txt", 17)
	mustWrite("empty.bin", 0)
	mustWrite("设计文档.md", 42)
	mustWrite(filepath.Join("nested", "deep", "file.go"), 128)
	mustWrite(strings.Repeat("longname", 18)+".dat", 7)
	if err := os.MkdirAll(filepath.Join(root, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Let the directory index settle the parent timestamps before comparing.
	time.Sleep(20 * time.Millisecond)

	buf := make([]byte, batchDirBufSize)
	entries, err := readDirBatch(root, buf)
	if err != nil {
		t.Fatalf("readDirBatch: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("readDirBatch returned no entries")
	}

	byName := make(map[string]batchDirEntry, len(entries))
	for _, e := range entries {
		byName[e.name] = e
	}

	for _, name := range []string{"plain.txt", "empty.bin", "设计文档.md", "nested", "emptydir", strings.Repeat("longname", 18) + ".dat"} {
		batchEnt, ok := byName[name]
		if !ok {
			t.Fatalf("batch enumeration missing entry %q (got %d entries)", name, len(entries))
		}

		key, size, modTime, attrs, okMeta := getFileKeyAndMetaReadOnly(filepath.Join(root, name))
		if !okMeta {
			t.Fatalf("per-entry metadata failed for %q", name)
		}
		if batchEnt.frn != key {
			t.Errorf("%q: frn = %d, want %d", name, batchEnt.frn, key)
		}
		if batchEnt.size != size {
			t.Errorf("%q: size = %d, want %d", name, batchEnt.size, size)
		}
		// Directory timestamps are served from the directory index and may lag
		// the authoritative MFT record by a sub-millisecond update window right
		// after the directory's contents change. File timestamps must match
		// exactly, because the listing entry is updated when the handle closes.
		if attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
			// The directory index can lag the MFT record for a moment after the
			// directory's contents change. Keep the tolerance (5ms, widened only for
			// the race detector) but let the enumeration settle: on a loaded runner
			// that lag alone exceeded the tolerance right after setup.
			drift := int64(5_000_000)
			if raceEnabled {
				drift = int64(50_000_000)
			}
			if got, ok := waitForDirMTime(root, name, modTime, drift, 2*time.Second); !ok {
				t.Errorf("%q: directory mtime = %d, want %d (drift %dns > %dns, race=%t)",
					name, got, modTime, got-modTime, drift, raceEnabled)
			}
		} else if batchEnt.mtime != modTime {
			t.Errorf("%q: mtime = %d, want %d", name, batchEnt.mtime, modTime)
		}
		if batchEnt.attrs != attrs {
			t.Errorf("%q: attrs = %#x, want %#x", name, batchEnt.attrs, attrs)
		}
	}
}

// TestReadDirBatchLargeDirectory spans several kernel buffers so the续读 path
// (FileIdBothDirectoryInfo after the restart call) is exercised.
func TestReadDirBatchLargeDirectory(t *testing.T) {
	root := t.TempDir()
	const want = 1200
	for i := 0; i < want; i++ {
		name := fmt.Sprintf("file-%04d.txt", i)
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	buf := make([]byte, batchDirBufSize)
	entries, err := readDirBatch(root, buf)
	if err != nil {
		t.Fatalf("readDirBatch: %v", err)
	}
	if len(entries) != want {
		t.Fatalf("readDirBatch returned %d entries, want %d (buffer续读 truncated?)", len(entries), want)
	}
	seen := make(map[string]struct{}, want)
	for _, e := range entries {
		if _, dup := seen[e.name]; dup {
			t.Fatalf("duplicate entry %q across buffers", e.name)
		}
		seen[e.name] = struct{}{}
	}
	if len(seen) != want {
		t.Fatalf("distinct entries = %d, want %d", len(seen), want)
	}
}

// TestBatchEnumAvailableOnTempDir asserts the capability probe accepts an
// ordinary directory, so unprivileged scans pick the batch tier.
func TestBatchEnumAvailableOnTempDir(t *testing.T) {
	if !batchEnumAvailable(t.TempDir()) {
		t.Fatal("batchEnumAvailable returned false for a readable temp directory")
	}
}

// waitForDirMTime re-enumerates root until name reports a modification time within
// tol of want, or timeout expires. It returns the last value seen.
func waitForDirMTime(root, name string, want, tol int64, timeout time.Duration) (int64, bool) {
	buf := make([]byte, batchDirBufSize)
	deadline := time.Now().Add(timeout)
	var last int64
	for {
		entries, err := readDirBatch(root, buf)
		if err == nil {
			for _, e := range entries {
				if e.name != name {
					continue
				}
				last = e.mtime
				if diff := e.mtime - want; diff <= tol && diff >= -tol {
					return e.mtime, true
				}
			}
		}
		if time.Now().After(deadline) {
			return last, false
		}
		time.Sleep(10 * time.Millisecond)
	}
}
