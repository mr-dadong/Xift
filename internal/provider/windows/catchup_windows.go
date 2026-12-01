//go:build windows

package windows

import (
	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/provider"
)

// CursorCatchUp reports whether a persisted cursor can be resumed on vol.
//
// Only an NTFS drive root whose USN journal can be read right now qualifies: the
// journal is the sole source that still holds the events written while no
// watcher was running. Everything else - a nested root, a volume probed down to
// batch mode, or an unprivileged process that has to fall back to
// ReadDirectoryChangesW - has no history to replay.
//
// The probe is one IOCTL on a read-only handle, so it belongs to start-up
// assembly rather than to a hot path.
func (p *Provider) CursorCatchUp(vol provider.VolumeInfo) bool {
	letter, isDrive := extractDriveLetterRoot(vol.RootPath)
	if !isDrive || vol.EffectiveScanMode() != provider.ScanModeJournal {
		return false
	}
	h, err := openVolumeReadOnly(letter, false)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	_, err = queryUSNJournal(h, false)
	return err == nil
}
