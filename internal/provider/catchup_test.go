package provider_test

import (
	"context"
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// plainProvider implements only FSProvider, so the capability has to fall back
// to the volume's journal hint.
type plainProvider struct{ provider.FSProvider }

// reportingProvider answers the capability question itself, disagreeing with the
// volume's hint on purpose.
type reportingProvider struct {
	provider.FSProvider
	answer bool
}

func (r reportingProvider) CursorCatchUp(provider.VolumeInfo) bool { return r.answer }

func TestCursorCatchUpFallsBackToVolumeHint(t *testing.T) {
	cases := []struct {
		name string
		vol  provider.VolumeInfo
		want bool
	}{
		{"journal volume without reporter", provider.VolumeInfo{VolID: 1, SupportsJournal: true}, true},
		{"non-journal volume without reporter", provider.VolumeInfo{VolID: 2, SupportsJournal: false}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := provider.CursorCatchUp(plainProvider{}, tc.vol); got != tc.want {
				t.Fatalf("CursorCatchUp = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCursorCatchUpReporterOverridesVolumeHint(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 1, SupportsJournal: true}
	if provider.CursorCatchUp(reportingProvider{answer: false}, vol) {
		t.Fatal("reporter said no, volume hint must not override it")
	}
	vol.SupportsJournal = false
	if !provider.CursorCatchUp(reportingProvider{answer: true}, vol) {
		t.Fatal("reporter said yes, volume hint must not override it")
	}
}

// The capability must never depend on how the provider was opened.
func TestCursorCatchUpIsPureQuery(t *testing.T) {
	vol := provider.VolumeInfo{VolID: 3, SupportsJournal: false}
	first := provider.CursorCatchUp(plainProvider{}, vol)
	second := provider.CursorCatchUp(plainProvider{}, vol)
	if first != second {
		t.Fatalf("repeated calls disagree: %v vs %v", first, second)
	}
	_ = context.Background()
}
