//go:build darwin

package darwin

import (
	"testing"

	"github.com/mr-dadong/Xift/internal/provider"
)

// FSEvents keeps a persistent event log, so a persisted event id is a real
// position (a wrapped id surfaces as ErrCursorExpired instead).
func TestCursorCatchUpOnDarwin(t *testing.T) {
	p := New(nil, provider.Options{})
	if !p.CursorCatchUp(provider.VolumeInfo{VolID: 1, RootPath: "/", FSType: "APFS", SupportsJournal: true}) {
		t.Fatal("CursorCatchUp = false on a journal-capable platform")
	}
}
