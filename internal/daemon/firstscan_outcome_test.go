package daemon

import (
	"context"
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// outcomeProvider wraps the shared fake and reports a scan outcome per volume.
type outcomeProvider struct {
	*firstScanProvider
	outcomes map[uint16][2]string
}

func (p *outcomeProvider) ScanOutcome(vol provider.VolumeInfo) (provider.ScanMode, string) {
	if o, ok := p.outcomes[vol.VolID]; ok {
		return provider.ScanMode(o[0]), o[1]
	}
	return "", ""
}

// TestFirstScanPublishesActualScanOutcome verifies that a provider able to report
// the path it really took overwrites the probed mode/reason in the published
// per-volume status.
func TestFirstScanPublishesActualScanOutcome(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 1, RootPath: `C:\vol1`, FSType: "NTFS", ScanMode: provider.ScanModeJournal}
	base := newFirstScanProvider()
	base.setRecords(1, alphaRecords(1, "alpha", 2))
	prov := &outcomeProvider{
		firstScanProvider: base,
		outcomes:          map[uint16][2]string{1: {"journal", "mft_raw_invalid"}},
	}

	store := openFirstScanStore(t, t.TempDir())
	fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: prov, Volumes: []provider.VolumeInfo{vol}}, store, t.TempDir())

	// Before the scan, status reflects the probe.
	if got := fs.volumes[0]; got.Mode != "journal" || got.Reason != "" {
		t.Fatalf("pre-scan status = %+v", got)
	}

	fs.recordScanOutcome(vol)
	if got := fs.volumes[0]; got.Mode != "journal" || got.Reason != "mft_raw_invalid" {
		t.Fatalf("post-scan status = %+v, want journal/mft_raw_invalid", got)
	}
	_ = store
	_ = context.Background()
	_ = storage.RootParentIdx
}

// TestFirstScanIgnoresProvidersWithoutOutcome keeps the behaviour of every other
// provider unchanged.
func TestFirstScanIgnoresProvidersWithoutOutcome(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 1, RootPath: `C:\vol1`, FSType: "NTFS", ScanMode: provider.ScanModeBatch}
	prov := newFirstScanProvider()
	store := openFirstScanStore(t, t.TempDir())
	fs := newFirstScan(FirstScanConfig{Enabled: true, Provider: prov, Volumes: []provider.VolumeInfo{vol}}, store, t.TempDir())

	before := fs.volumes[0]
	fs.recordScanOutcome(vol)
	if got := fs.volumes[0]; got != before {
		t.Fatalf("status changed for a provider without ScanOutcome: %+v -> %+v", before, got)
	}
}
