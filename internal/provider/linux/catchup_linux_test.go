//go:build linux

package linux

import (
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// inotify and fanotify keep no history, so no Linux volume can resume from a
// cursor that was persisted by an earlier process.
func TestCursorCatchUpNeverOnLinux(t *testing.T) {
	p := New(nil, provider.Options{})
	cases := []provider.VolumeInfo{
		{VolID: 1, RootPath: "/", FSType: "ext4", SupportsJournal: false},
		{VolID: 2, RootPath: "/home", FSType: "btrfs", SupportsJournal: true},
	}
	for _, vol := range cases {
		if p.CursorCatchUp(vol) {
			t.Fatalf("CursorCatchUp(%q) = true, want false", vol.RootPath)
		}
	}
}
