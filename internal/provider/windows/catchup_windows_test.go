//go:build windows

package windows

import (
	"testing"

	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/provider"
)

// Neither a non-drive root nor a volume that was probed down to batch mode has
// a journal to replay from.
func TestCursorCatchUpRejectsNonJournalVolumes(t *testing.T) {
	p := New(nil, provider.Options{})
	cases := []provider.VolumeInfo{
		{VolID: 1, RootPath: `C:/Users/x`, FSType: "NTFS", SupportsJournal: true, ScanMode: provider.ScanModeJournal},
		{VolID: 2, RootPath: `D:/`, FSType: "exFAT", SupportsJournal: true, ScanMode: provider.ScanModeBatch},
	}
	for _, vol := range cases {
		if p.CursorCatchUp(vol) {
			t.Fatalf("CursorCatchUp(%q, mode=%s) = true, want false", vol.RootPath, vol.EffectiveScanMode())
		}
	}
}

// On an NTFS drive root the answer must match whether the journal can actually
// be queried right now: elevation can change between runs, and an unprivileged
// process falls back to ReadDirectoryChangesW, which keeps no history.
func TestCursorCatchUpMatchesJournalAvailability(t *testing.T) {
	vol := provider.VolumeInfo{
		VolID:           1,
		RootPath:        `C:/`,
		FSType:          "NTFS",
		SupportsJournal: true,
		ScanMode:        provider.ScanModeJournal,
	}
	p := New(nil, provider.Options{})
	got := p.CursorCatchUp(vol)

	h, err := openVolumeReadOnly("C", false)
	if err != nil {
		if got {
			t.Fatalf("CursorCatchUp = true but the volume handle is unavailable: %v", err)
		}
		return
	}
	defer windows.CloseHandle(h)
	_, jerr := queryUSNJournal(h, false)
	if want := jerr == nil; got != want {
		t.Fatalf("CursorCatchUp = %v, journal available = %v (err %v)", got, want, jerr)
	}
}
