//go:build windows

package windows

import (
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// TestProbeRawMFTRejectsNonNTFS keeps the probe honest: it must not report a
// usable raw $MFT for something the parser will reject.
func TestProbeRawMFTRejectsNonNTFS(t *testing.T) {
	good := buildTestBootSector(4)
	if _, err := parseNTFSBoot(good); err != nil {
		t.Fatalf("synthetic boot sector rejected: %v", err)
	}
	bad := buildTestBootSector(4)
	copy(bad[3:], []byte("exFAT   "))
	if _, err := parseNTFSBoot(bad); err == nil {
		t.Fatal("probe would accept a non-NTFS boot sector")
	}
}

// TestMFTTierSelection covers the tier-level consequences of probing a volume as
// `mft`: FullScan routes through the MFT path and the volume is never treated as
// journal-resumable.
func TestMFTTierSelection(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 1, RootPath: `D:\`, FSType: "NTFS", ScanMode: provider.ScanModeMFT}
	if got := vol.EffectiveScanMode(); got != provider.ScanModeMFT {
		t.Fatalf("EffectiveScanMode = %q", got)
	}
	p := New(nil, provider.Options{})
	if p.CursorCatchUp(vol) {
		t.Fatal("mft tier claimed journal cursor catch-up")
	}
}
