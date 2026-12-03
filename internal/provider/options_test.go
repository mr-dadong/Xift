package provider

import "testing"

func TestOptionsMFTBufferBudgetDefault(t *testing.T) {
	var opts Options
	if opts.MFTBufferBudget != 0 {
		t.Fatalf("zero value = %d, want 0 (meaning default)", opts.MFTBufferBudget)
	}
	if DefaultMFTBufferBudget != 256<<20 {
		t.Fatalf("DefaultMFTBufferBudget = %d, want 256 MiB", DefaultMFTBufferBudget)
	}
	opts.MFTBufferBudget = 1 << 20
	if opts.MFTBufferBudget != 1<<20 {
		t.Fatal("explicit budget not retained")
	}
}

func TestEffectiveScanModeMFT(t *testing.T) {
	vol := VolumeInfo{ScanMode: ScanModeMFT, FSType: "NTFS", SupportsJournal: true}
	if got := vol.EffectiveScanMode(); got != ScanModeMFT {
		t.Fatalf("EffectiveScanMode = %q, want mft", got)
	}
}
