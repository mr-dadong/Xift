package indexmeta

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWriteReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := Path(dir)
	want := BuildSummary{
		FinishedAtMS: time.Date(2026, 12, 4, 21, 36, 0, 0, time.Local).UnixMilli(),
		DurationMS:   103_000,
		Nodes:        4_963_655,
		Volumes:      3,
		Workers:      8,
		Scans: []VolumeScan{
			{Root: `C:`, Mode: "journal"},
			{Root: `D:`, Mode: "batch", Reason: "no_privilege"},
		},
	}
	if err := Write(path, want); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
	if !got.Started() {
		t.Fatal("Started() = false for a complete summary")
	}
	if got.FinishedAt().IsZero() {
		t.Fatal("FinishedAt() is zero for a summary with a timestamp")
	}
}

func TestReadDirTreatsMissingAndZeroAsAbsent(t *testing.T) {
	dir := t.TempDir()
	if _, ok := ReadDir(dir); ok {
		t.Fatal("ReadDir reported a summary in an empty directory")
	}
	if err := Write(Path(dir), BuildSummary{Volumes: 3}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, ok := ReadDir(dir); ok {
		t.Fatal("ReadDir reported a summary that never recorded a duration")
	}
}

func TestRemoveIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := Path(dir)
	if err := Write(path, BuildSummary{FinishedAtMS: 1, DurationMS: 1}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	Remove(path)
	Remove(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("summary still present after Remove: %v", err)
	}
}

func TestPathEmptyDataDir(t *testing.T) {
	if Path("") != "" {
		t.Fatal("Path(\"\") must stay empty so callers can no-op")
	}
	if err := Write("", BuildSummary{}); err != nil {
		t.Fatalf("Write with an empty path: %v", err)
	}
	if _, err := Read(""); err == nil {
		t.Fatal("Read with an empty path returned no error")
	}
	Remove("")
}

func TestPathLivesBesideIndexTree(t *testing.T) {
	dir := filepath.Join("C:", "data")
	if got, want := Path(dir), filepath.Join(dir, FileName); got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
}
