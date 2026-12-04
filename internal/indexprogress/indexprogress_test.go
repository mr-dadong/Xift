package indexprogress

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestWriteReadRoundTripAndNoTempLeftover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", FileName)
	want := Progress{
		Phase:         PhaseScanning,
		CurrentVolume: `D:\`,
		IndexedNodes:  331240,
		ElapsedMS:     12345,
		Volumes: []Volume{
			{Root: `C:\`, State: VolumeDone},
			{Root: `D:\`, State: VolumeScanning},
			{Root: `E:\`, State: VolumePending},
		},
	}
	if err := Write(path, want); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.Phase != want.Phase || got.CurrentVolume != want.CurrentVolume || got.IndexedNodes != want.IndexedNodes || got.ElapsedMS != want.ElapsedMS {
		t.Fatalf("progress = %+v, want %+v", got, want)
	}
	if len(got.Volumes) != 3 || got.Volumes[1].State != VolumeScanning {
		t.Fatalf("volumes = %+v, want the scanning volume preserved", got.Volumes)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
}

func TestReadMissingFileIsNotFatal(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Fatal("Read of a missing file returned no error")
	}
}

func TestStartedReflectsObservedWork(t *testing.T) {
	if (Progress{}).Started() {
		t.Fatal("empty progress reports Started")
	}
	if !(Progress{Phase: PhaseStarting}).Started() {
		t.Fatal("starting phase does not report Started")
	}
}

// TestReporterPublishesLiveCounts covers the child-side writer: live node
// counts while a volume scans, folded totals after it commits, and a final
// snapshot after Close.
func TestReporterPublishesLiveCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	r := NewReporter(path)
	if r == nil {
		t.Fatal("NewReporter returned nil for a path")
	}
	r.SetVolumes([]string{`C:\`, `D:\`})

	var live atomic.Uint64
	live.Store(500)
	r.BeginVolume(`C:\`, func() uint64 { return live.Load() })

	got := mustRead(t, path)
	if got.Phase != PhaseScanning || got.CurrentVolume != `C:\` || got.IndexedNodes != 500 {
		t.Fatalf("progress = %+v, want a live C:\\ count of 500", got)
	}

	live.Store(1200)
	r.EndVolume(`C:\`, 1200)
	got = mustRead(t, path)
	if got.IndexedNodes != 1200 || got.CurrentVolume != "" {
		t.Fatalf("progress = %+v, want the committed total and no current volume", got)
	}
	if got.Volumes[0].State != VolumeDone || got.Volumes[1].State != VolumePending {
		t.Fatalf("volumes = %+v, want C done and D pending", got.Volumes)
	}

	r.SetPhase(PhaseDone)
	r.Close()
	got = mustRead(t, path)
	if got.Phase != PhaseDone {
		t.Fatalf("phase = %q, want done", got.Phase)
	}
	// Close must be idempotent: the deferred call in runIndex fires after an
	// explicit one.
	r.Close()
}

func TestReporterErrorIsPublished(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	r := NewReporter(path)
	r.SetVolumes([]string{`C:\`})
	r.SetError("scan C:\\: access denied")
	got := mustRead(t, path)
	if got.Phase != PhaseFailed || got.Error == "" {
		t.Fatalf("progress = %+v, want a failed phase carrying the reason", got)
	}
	r.Close()
}

func TestNilReporterIsSafe(t *testing.T) {
	var r *Reporter
	r.Start(time.Millisecond)
	r.SetVolumes([]string{`C:\`})
	r.BeginVolume(`C:\`, func() uint64 { return 1 })
	r.EndVolume(`C:\`, 1)
	r.SetPhase(PhaseDone)
	r.SetError("boom")
	r.Close()
}

func mustRead(t *testing.T, path string) Progress {
	t.Helper()
	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read(%s): %v", path, err)
	}
	return got
}
