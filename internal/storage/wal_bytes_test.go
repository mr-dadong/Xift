package storage

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWALBytesTracksFileLength pins that Bytes reports the on-disk length after
// each append, including the file header of a freshly opened log.
func TestWALBytesTracksFileLength(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "wal.log")

	w, _, _, err := OpenWAL(walPath, 1, false)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	defer w.Close()

	if got := w.Bytes(); got != walFileHdrSize {
		t.Fatalf("fresh WAL Bytes() = %d, want header only %d", got, walFileHdrSize)
	}

	batch := []Mutation{
		{Op: OpCreate, VolID: 1, NodeKey: 100, ParentKey: 1, Name: "a.md", Size: 1, ModTime: 1},
		{Op: OpModifyMeta, VolID: 1, NodeKey: 100, Size: 2, ModTime: 2},
	}
	if err := w.AppendBatch(batch); err != nil {
		t.Fatalf("AppendBatch: %v", err)
	}

	info, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got, want := w.Bytes(), info.Size(); got != want {
		t.Fatalf("Bytes() = %d, file size = %d", got, want)
	}

	// A reopen that replays the same records reports the same length.
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	w2, replayed, _, err := OpenWAL(walPath, 1, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer w2.Close()
	if len(replayed) != len(batch) {
		t.Fatalf("replayed = %d, want %d", len(replayed), len(batch))
	}
	info2, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat after reopen: %v", err)
	}
	if got := w2.Bytes(); got != info2.Size() {
		t.Fatalf("reopened Bytes() = %d, file size = %d", got, info2.Size())
	}
}

// TestWALBytesResetsWithGeneration confirms Bytes follows the reset file, not a
// cached size from before the rotation.
func TestWALBytesResetsWithGeneration(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "wal.log")

	w, _, _, err := OpenWAL(walPath, 1, false)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	defer w.Close()

	if err := w.AppendBatch([]Mutation{{Op: OpCreate, VolID: 1, NodeKey: 1, Name: "x"}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if w.Bytes() <= walFileHdrSize {
		t.Fatalf("Bytes() = %d, want > header after append", w.Bytes())
	}

	if err := w.Reset(2); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if got := w.Bytes(); got != walFileHdrSize {
		t.Fatalf("Bytes() after reset = %d, want %d", got, walFileHdrSize)
	}
}
