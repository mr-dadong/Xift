//go:build windows

package windows

import (
	"context"
	"errors"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

// TestRawMFTFallbackClassification pins which errors may retry on the journal
// path and which must surface to the caller unchanged.
func TestRawMFTFallbackClassification(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{errRawMFTInvalid{reason: "bad boot sector"}, true},
		{errRawMFTIO{err: errors.New("device gone")}, true},
		{provider.ErrPermissionDenied, false},
		{context.Canceled, false},
		{context.DeadlineExceeded, false},
		{errors.New("storage: closed"), false},
		{errRawMFTMidWrite{cause: errRawMFTIO{err: errors.New("device gone")}, wroteN: 3}, false},
	}
	for _, tc := range cases {
		if got := rawMFTFallbackEligible(tc.err); got != tc.want {
			t.Fatalf("rawMFTFallbackEligible(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// TestRawMFTFallbackBeforeFirstWrite drives the real provider entry point over an
// injected reader and checks that a structural/IO failure leaves the writer
// untouched, which is what makes a fallback retry safe.
func TestRawMFTFallbackBeforeFirstWrite(t *testing.T) {
	records := sampleRecords(160)

	t.Run("io failure writes nothing", func(t *testing.T) {
		vol, mftOff := buildVolumeImage(t, records)
		vol.failAt = mftOff + int64(len(records))*testRecordSize/2
		p := New(nil, provider.Options{DisableLowPriority: true})
		w := &collectWriter{}
		_, err := p.scanVolumeRawMFT(context.Background(), vol, rawMFTScanOptions{
			VolID: 1, RootFRN: uint64(5<<48) | 5, RootName: "C:",
			Rules: filter.DefaultRuleEngine(), Writer: w,
		})
		if err == nil {
			t.Fatal("scan succeeded despite the injected failure")
		}
		if len(w.recs) != 0 {
			t.Fatalf("%d records written before failure", len(w.recs))
		}
		if !rawMFTFallbackEligible(err) {
			t.Fatalf("io failure not eligible for fallback: %v", err)
		}
	})

	t.Run("cancelled context is not eligible", func(t *testing.T) {
		vol, _ := buildVolumeImage(t, records)
		p := New(nil, provider.Options{DisableLowPriority: true})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := p.scanVolumeRawMFT(ctx, vol, rawMFTScanOptions{
			VolID: 1, RootFRN: uint64(5<<48) | 5, RootName: "C:",
			Rules: filter.DefaultRuleEngine(), Writer: &collectWriter{},
		})
		if err == nil {
			t.Fatal("cancelled scan returned nil")
		}
		if rawMFTFallbackEligible(err) {
			t.Fatalf("cancellation treated as a fallback trigger: %v", err)
		}
	})
}

// TestScanOutcomeRecordsFallback verifies the provider reports the reason code
// the status layer publishes.
func TestScanOutcomeRecordsFallback(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 7, RootPath: `Z:\`}
	p := New(nil, provider.Options{})
	if mode, reason := p.ScanOutcome(vol); mode != "" || reason != "" {
		t.Fatalf("fresh provider reported %q/%q", mode, reason)
	}
	p.recordOutcome(vol.VolID, provider.ScanModeJournal, "mft_raw_invalid")
	mode, reason := p.ScanOutcome(vol)
	if mode != provider.ScanModeJournal || reason != "mft_raw_invalid" {
		t.Fatalf("outcome = %q/%q", mode, reason)
	}
}
