package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/mr-dadong/Xift/internal/provider"
)

// startFirstScanForStatus builds a first scan over one gated volume and returns
// it with the release channel. The volume is held at its gate so the scan is
// still in flight while the test polls.
func startFirstScanForStatus(t *testing.T, workers, records int) (*firstScan, *firstScanProvider, chan struct{}) {
	t.Helper()
	dataDir := t.TempDir()
	vol := provider.VolumeInfo{VolID: 2, RootPath: `C:\vol2`}
	prov := newFirstScanProvider()
	prov.setRecords(vol.VolID, alphaRecords(vol.VolID, "a", records))
	gate := make(chan struct{})
	prov.gates[vol.VolID] = gate

	store := openFirstScanStore(t, dataDir)
	scan := newFirstScan(FirstScanConfig{
		Enabled:     true,
		Provider:    prov,
		Volumes:     []provider.VolumeInfo{vol},
		ScanWorkers: workers,
	}, store, dataDir)
	if !scan.start(context.Background()) {
		t.Fatal("first scan did not start")
	}
	return scan, prov, gate
}

// TestIndexStatusIsReadOnly proves polling firstscan status while a scan is in
// flight never perturbs it: indexed_nodes only moves forward and the scan still
// completes once the volume is released. The status path must stay a pure read
// of atomics and mutex-held strings.
func TestIndexStatusIsReadOnly(t *testing.T) {
	scan, _, gate := startFirstScanForStatus(t, 0, 400)

	var last uint64
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		st := scan.IndexStatus()
		if st.IndexedNodes < last {
			t.Fatalf("indexed_nodes moved backwards: %d -> %d", last, st.IndexedNodes)
		}
		last = st.IndexedNodes
		time.Sleep(time.Millisecond)
	}

	close(gate)
	final := waitFirstScan(t, scan)
	if !final.Done {
		t.Fatalf("scan did not finish after polling: %+v", final)
	}
}

// TestIndexStatusReportsWorkersAndElapsed checks the new observability fields:
// the configured worker count is visible while scanning, and a finished scan
// reports a positive elapsed time.
func TestIndexStatusReportsWorkersAndElapsed(t *testing.T) {
	scan, _, gate := startFirstScanForStatus(t, 6, 50)

	st := scan.IndexStatus()
	if st.Workers != 6 {
		t.Fatalf("in-flight workers = %d, want 6", st.Workers)
	}

	close(gate)
	final := waitFirstScan(t, scan)
	if final.Workers != 6 {
		t.Fatalf("completed workers = %d, want 6", final.Workers)
	}
	if final.ElapsedMS <= 0 {
		t.Fatalf("elapsed_ms = %d, want > 0 after a completed scan", final.ElapsedMS)
	}
}
