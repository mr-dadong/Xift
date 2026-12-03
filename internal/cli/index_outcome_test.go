package cli

import (
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

type fakeOutcomeProvider struct {
	provider.FSProvider
	mode   provider.ScanMode
	reason string
}

func (p fakeOutcomeProvider) ScanOutcome(provider.VolumeInfo) (provider.ScanMode, string) {
	return p.mode, p.reason
}

type fakePlainProvider struct{ provider.FSProvider }

func TestVolumeScanLineAfter(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 1, RootPath: `D:\`, FSType: "NTFS", ScanMode: provider.ScanModeMFT, ScanReason: "journal_inactive"}

	t.Run("provider reports actual path", func(t *testing.T) {
		prov := fakeOutcomeProvider{mode: provider.ScanModeJournal, reason: "mft_raw_invalid"}
		line := volumeScanLineAfter(prov, vol)
		if line.Mode != "journal" || line.Reason != "mft_raw_invalid" || line.Root != `D:\` {
			t.Fatalf("line = %+v", line)
		}
	})

	t.Run("provider without outcome keeps probed tier", func(t *testing.T) {
		line := volumeScanLineAfter(fakePlainProvider{}, vol)
		if line.Mode != "mft" || line.Reason != "journal_inactive" {
			t.Fatalf("line = %+v", line)
		}
	})

	t.Run("empty outcome keeps probed tier", func(t *testing.T) {
		line := volumeScanLineAfter(fakeOutcomeProvider{}, vol)
		if line.Mode != "mft" || line.Reason != "journal_inactive" {
			t.Fatalf("line = %+v", line)
		}
	})
}
