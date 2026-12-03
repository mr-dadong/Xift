//go:build windows

package windows

import (
	"context"
	"errors"
	"strings"
	"sync"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

// Provider is the Pure Go (CGO_ENABLED=0) Windows FSProvider supporting NTFS MFT+USN Journal
// with automatic strictly read-only fallback for non-NTFS volumes and unprivileged directories.
type Provider struct {
	pruner *filter.Pruner
	opts   provider.Options

	cacheMu    sync.Mutex
	pathCaches map[uint16]*pathKeyCache

	outcomeMu    sync.Mutex
	outcomes     map[uint16]scanOutcome
	onWatchArmed func() // optional internal test hook invoked once OS watch IRP is armed
}

// New creates a Windows FSProvider bound to pruner (allocating a default Pruner if nil).
func New(pruner *filter.Pruner, opts provider.Options) *Provider {
	if pruner == nil {
		pruner = filter.NewPruner(filter.DefaultRuleEngine(), nil)
	}
	return &Provider{
		pruner:     pruner,
		opts:       opts,
		pathCaches: make(map[uint16]*pathKeyCache, 4),
	}
}

func (p *Provider) getOrCreatePathCache(volID uint16) *pathKeyCache {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	c, ok := p.pathCaches[volID]
	if !ok {
		c = newPathKeyCache()
		p.pathCaches[volID] = c
	}
	return c
}

// EnumerateVolumes discovers mounted local Windows drives (fixed, and optionally removable),
// identifying NTFS vs non-NTFS volumes strictly read-only.
func (p *Provider) EnumerateVolumes(ctx context.Context) ([]provider.VolumeInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	buf := make([]uint16, 256)
	n, err := windows.GetLogicalDriveStrings(uint32(len(buf)), &buf[0])
	if err != nil {
		return nil, err
	}
	if int(n) > len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetLogicalDriveStrings(uint32(len(buf)), &buf[0])
		if err != nil {
			return nil, err
		}
	}

	var vols []provider.VolumeInfo
	var nextVolID uint16 = 1

	start := 0
	for i := 0; i < int(n); i++ {
		if buf[i] != 0 {
			continue
		}
		if i > start {
			rootStr := string(utf16.Decode(buf[start:i]))
			if vol, ok := p.inspectDrive(rootStr, nextVolID); ok {
				vols = append(vols, vol)
				nextVolID++
			}
		}
		start = i + 1
	}
	return vols, nil
}

func (p *Provider) inspectDrive(rootStr string, volID uint16) (provider.VolumeInfo, bool) {
	rootPtr, err := windows.UTF16PtrFromString(rootStr)
	if err != nil {
		return provider.VolumeInfo{}, false
	}

	dtype := windows.GetDriveType(rootPtr)
	switch dtype {
	case windows.DRIVE_FIXED:
		// Always indexable.
	case windows.DRIVE_REMOVABLE:
		if !p.opts.IncludeRemovable {
			return provider.VolumeInfo{}, false
		}
	default:
		// Skip CD-ROM, RAMDISK, REMOTE, UNKNOWN.
		return provider.VolumeInfo{}, false
	}

	var serial uint32
	var maxCompLen uint32
	var fsFlags uint32
	fsNameBuf := make([]uint16, 64)
	err = windows.GetVolumeInformation(
		rootPtr,
		nil,
		0,
		&serial,
		&maxCompLen,
		&fsFlags,
		&fsNameBuf[0],
		uint32(len(fsNameBuf)),
	)
	if err != nil {
		return provider.VolumeInfo{}, false
	}

	fsType := windows.UTF16ToString(fsNameBuf)
	isNTFS := strings.EqualFold(fsType, "NTFS")
	rootKey := uint64(0)
	if k, _, _, _, ok := getFileKeyAndMetaReadOnly(rootStr); ok && k != 0 {
		rootKey = k
	} else if isNTFS {
		rootKey = defaultNTFSRootFRN
	}

	vol := provider.VolumeInfo{
		VolID:           volID,
		RootPath:        strings.TrimSuffix(rootStr, `\`),
		FSType:          fsType,
		DeviceID:        uint64(serial),
		RootKey:         rootKey,
		ReadOnly:        (fsFlags & windows.FILE_READ_ONLY_VOLUME) != 0,
		CaseInsensitive: true,
		SupportsJournal: isNTFS,
	}
	vol.ScanMode, vol.ScanReason = probeVolumeCaps(vol.RootPath, vol.FSType)
	return vol, true
}

// probeVolumeCaps decides which read-only collection tier a volume supports by
// exercising the primitives themselves instead of matching a filesystem name.
// Both probes are strictly read-only: the volume handle requests GENERIC_READ
// (never write access) and the batch probe only lists a directory.
//
// It never fails: an unusable tier downgrades to the next one and the returned
// reason code explains the downgrade for status reporting.
func probeVolumeCaps(rootPath, fsType string) (provider.ScanMode, string) {
	reason := ""
	if letter, isDrive := extractDriveLetterRoot(rootPath); isDrive {
		if h, err := openVolumeReadOnly(letter, false); err == nil {
			_, qErr := queryUSNJournal(h, false)
			// The raw $MFT probe decides whether the MFT-backed path is usable.
			// When the journal is active it is still the faster tier; when it is
			// not, a usable raw $MFT makes the volume an `mft` tier volume.
			rawOK := probeRawMFT(h)
			windows.CloseHandle(h)
			switch {
			case qErr == nil:
				// An active journal keeps the journal tier: it is the only tier
				// whose cursors survive a restart.
				return provider.ScanModeJournal, ""
			case rawOK:
				return provider.ScanModeMFT, "journal_inactive"
			default:
				// No journal and an unreadable raw $MFT: recording the reason
				// lets the caller explain why the volume dropped to batch.
				reason = "journal_inactive"
			}
		} else if errors.Is(err, provider.ErrPermissionDenied) {
			reason = "no_privilege"
		} else {
			reason = "volume_unreadable"
		}
	} else {
		reason = "not_a_drive_root"
		_ = fsType
	}
	if batchEnumAvailable(rootPath) {
		return provider.ScanModeBatch, reason
	}
	if reason == "" {
		reason = "enum_unsupported"
	}
	return provider.ScanModeBasic, reason
}

// probeRawMFT verifies the volume's raw $MFT can be opened and its boot sector
// parsed. It stays strictly read-only: one 512-byte read through the existing
// GENERIC_READ handle. A full record-0 validation happens in the scan itself,
// where a failure is still recoverable through the fallback chain.
func probeRawMFT(h windows.Handle) bool {
	boot := make([]byte, 512)
	if _, err := windows.Seek(h, 0, 0); err != nil {
		return false
	}
	var n uint32
	if err := windows.ReadFile(h, boot, &n, nil); err != nil || n < 512 {
		return false
	}
	if _, err := parseNTFSBoot(boot); err != nil {
		return false
	}
	return true
}

// isAccessFallback reports whether err means this process may not use the
// privileged path, so the top-down directory scanner should take over.
func isAccessFallback(err error) bool {
	if errors.Is(err, provider.ErrPermissionDenied) {
		return true
	}
	var inv errRawMFTInvalid
	var ioErr errRawMFTIO
	return errors.As(err, &inv) || errors.As(err, &ioErr)
}

// FullScan performs a read-only full scan of vol.
// For NTFS drive roots it scans the raw $MFT once through the MFT path and falls
// back smoothly to read-only top-down directory scanning when running without
// Administrator privileges or when the MFT path is unusable.
func (p *Provider) FullScan(ctx context.Context, vol provider.VolumeInfo, writer provider.SegmentWriter) (uint64, error) {
	if vol.RootPath == "" || writer == nil {
		return 0, provider.ErrInvalidVolume
	}
	if !p.opts.DisableLowPriority {
		restore := provider.SetLowPriorityThread()
		defer restore()
	}

	if mode := vol.EffectiveScanMode(); mode == provider.ScanModeJournal || mode == provider.ScanModeMFT {
		if letter, isDrive := extractDriveLetterRoot(vol.RootPath); isDrive {
			cursor, err := p.scanNTFSMFT(ctx, vol, letter, writer)
			if err == nil {
				return cursor, nil
			}
			if ctx.Err() != nil || !isAccessFallback(err) {
				return 0, err
			}
			// Unprivileged or an unusable MFT path: fall back to top-down traversal.
		}
	}

	scanPath := vol.RootPath
	if len(scanPath) == 2 && scanPath[1] == ':' {
		scanPath += `\`
	}
	if err := p.scanDirectoryTopDown(ctx, vol, scanPath, vol.RootKey, true, writer); err != nil {
		return 0, err
	}
	return 0, nil
}

// Watch monitors vol for real-time filesystem changes.
// Uses NTFS USN Journal when privileged on an NTFS drive root, otherwise falls back smoothly
// to strictly read-only ReadDirectoryChangesW.
func (p *Provider) Watch(ctx context.Context, vol provider.VolumeInfo, sinceCursor uint64, out chan<- provider.FileEvent) error {
	if vol.RootPath == "" || out == nil {
		return provider.ErrInvalidVolume
	}
	if !p.opts.DisableLowPriority {
		restore := provider.SetLowPriorityThread()
		defer restore()
	}

	if letter, isDrive := extractDriveLetterRoot(vol.RootPath); isDrive && vol.EffectiveScanMode() == provider.ScanModeJournal {
		err := p.watchUSNJournal(ctx, vol, letter, sinceCursor, out)
		if err == nil || !errors.Is(err, provider.ErrPermissionDenied) {
			return err
		}
		// Unprivileged process: fall back smoothly to ReadDirectoryChangesW.
	}

	watchVol := vol
	if len(watchVol.RootPath) == 2 && watchVol.RootPath[1] == ':' {
		watchVol.RootPath += `\`
	}
	return p.watchDirectoryChanges(ctx, watchVol, sinceCursor, out)
}

// ScanSubtree performs a bounded strictly read-only subtree scan for EventRescanDir recovery.
func (p *Provider) ScanSubtree(ctx context.Context, vol provider.VolumeInfo, dirPath string, dirKey uint64, writer provider.SegmentWriter) error {
	if dirPath == "" || writer == nil {
		return provider.ErrInvalidVolume
	}
	if !p.opts.DisableLowPriority {
		restore := provider.SetLowPriorityThread()
		defer restore()
	}
	return p.scanDirectoryTopDown(ctx, vol, dirPath, dirKey, false, writer)
}

// ScanSubtreeWithRoot resolves the root FRN and emits the root record first.
func (p *Provider) ScanSubtreeWithRoot(ctx context.Context, vol provider.VolumeInfo, dirPath string, writer provider.SegmentWriter) error {
	if dirPath == "" || writer == nil {
		return provider.ErrInvalidVolume
	}
	if !p.opts.DisableLowPriority {
		restore := provider.SetLowPriorityThread()
		defer restore()
	}
	return p.scanDirectoryTopDown(ctx, vol, dirPath, 0, true, writer)
}
