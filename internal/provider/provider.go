package provider

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
)

// EventType identifies the normalized kind of real-time filesystem mutation.
type EventType uint8

const (
	// EventCreate represents a newly created file or directory.
	EventCreate EventType = iota + 1
	// EventDelete represents a deleted file or directory.
	EventDelete
	// EventModifyMeta represents a metadata update (size, mtime, or attributes).
	EventModifyMeta
	// EventRename represents a rename and/or cross-directory move.
	EventRename
	// EventRescanDir requests a bounded read-only subtree rescan after queue overflow
	// or when a directory moves out of a pruned subtree.
	EventRescanDir
)

// String returns a human-readable name for EventType.
func (t EventType) String() string {
	switch t {
	case EventCreate:
		return "create"
	case EventDelete:
		return "delete"
	case EventModifyMeta:
		return "modify_meta"
	case EventRename:
		return "rename"
	case EventRescanDir:
		return "rescan_dir"
	default:
		return fmt.Sprintf("unknown_event(%d)", uint8(t))
	}
}

var (
	// ErrCursorExpired indicates the kernel event journal wrapped or invalidated its cursor
	// (e.g., Windows ERROR_JOURNAL_ENTRY_DELETED or macOS kFSEventStreamEventFlagEventIdsWrapped),
	// signaling callers to perform a clean single-volume rebuild.
	ErrCursorExpired = errors.New("provider: journal cursor expired, volume rebuild required")

	// ErrPermissionDenied indicates the OS denied read-only access to the volume or protected directory
	// (e.g., missing Administrator privileges for NTFS MFT or missing macOS Full Disk Access).
	ErrPermissionDenied = errors.New("provider: read-only access permission denied")

	// ErrUnsupportedOS indicates no native FSProvider implementation exists for the current GOOS.
	ErrUnsupportedOS = errors.New("provider: unsupported operating system")

	// ErrInvalidVolume indicates a malformed or empty VolumeInfo was passed to a provider operation.
	ErrInvalidVolume = errors.New("provider: invalid volume specification")
)

// ScanMode identifies which read-only collection primitive a volume supports.
// The mode is decided by probing the volume, never by matching a filesystem
// type name, so filesystems that share a capability (e.g. ReFS with USN) are
// not locked out of the fast path.
type ScanMode string

const (
	// ScanModeJournal uses the kernel change journal to enumerate a volume
	// (Windows USN/MFT, macOS FSEvents). Fastest, requires privilege.
	ScanModeJournal ScanMode = "journal"
	// ScanModeBatch uses batched directory enumeration that returns names and
	// metadata in one buffered call (Windows FileIdBothDirectoryInfo, macOS
	// getattrlistbulk, Linux getdents64). Requires no privilege.
	ScanModeBatch ScanMode = "batch"
	// ScanModeBasic falls back to per-entry metadata queries.
	ScanModeBasic ScanMode = "basic"
	// ScanModeMFT reads the raw $MFT once with a read-only volume handle. It is
	// chosen when the volume is an NTFS drive root that can be opened read-only
	// and whose raw $MFT validates, but whose USN journal is not active. Real-time
	// watching for such a volume uses directory change notifications, and a
	// restart cannot resume from a journal cursor.
	ScanModeMFT ScanMode = "mft"
)

// VolumeInfo describes a locally indexable filesystem volume or root directory.
type VolumeInfo struct {
	VolID           uint16
	RootPath        string
	FSType          string // e.g., "NTFS", "exFAT", "APFS", "ext4", "btrfs", "xfs"
	DeviceID        uint64 // OS volume serial / st_dev
	RootKey         uint64 // Root FRN (e.g., 5 on NTFS) or root inode
	ReadOnly        bool   // True when the underlying mount is mounted read-only
	CaseInsensitive bool   // Default case-folding behavior of the volume
	SupportsJournal bool   // True when kernel journal cursor catch-up is supported (USN / FSEvents)
	// ScanMode is the collection tier chosen for a full scan. Empty means
	// "unspecified"; callers treat it as ScanModeBatch.
	ScanMode ScanMode
	// ScanReason explains a downgrade (no_privilege, journal_inactive,
	// enum_unsupported, not_a_drive_root). Empty when no downgrade happened.
	ScanReason string
}

// EffectiveScanMode returns the collection tier, defaulting an unspecified
// value to ScanModeBatch (the tier every supported platform can reach).
//
// A VolumeInfo built by hand (tests, ad-hoc tooling) may omit ScanMode; for
// those the historical "journal-capable FS" hint is honoured so behaviour is
// unchanged. Volumes produced by EnumerateVolumes always carry a probed mode,
// so the name-based hint never decides a real scan.
func (v VolumeInfo) EffectiveScanMode() ScanMode {
	switch v.ScanMode {
	case ScanModeJournal, ScanModeMFT, ScanModeBatch, ScanModeBasic:
		return v.ScanMode
	}
	if v.SupportsJournal && strings.EqualFold(v.FSType, "NTFS") {
		return ScanModeJournal
	}
	return ScanModeBatch
}

// ScanRecord represents a single pruned node emitted during FullScan or ScanSubtree.
type ScanRecord struct {
	VolID     uint16
	NodeKey   uint64 // Windows: FRN | macOS/Linux: Inode
	ParentKey uint64 // RootKey or 0/self for volume root
	Name      string
	Flags     uint16 // storage.HotNode.Flags / filter.Flag* bitmask
	Size      int64
	ModTime   int64 // Unix nanoseconds
}

// SegmentWriter receives streaming ScanRecords during FullScan or ScanSubtree.
type SegmentWriter interface {
	WriteRecord(rec ScanRecord) error
}

// BatchSegmentWriter is an optional extension of SegmentWriter that accepts a
// slice of ScanRecords under a single lock/dispatch to reduce per-record
// contention during multi-worker scans.
type BatchSegmentWriter interface {
	SegmentWriter
	WriteBatch(recs []ScanRecord) error
}

// SegmentWriterFunc adapts a plain function to the SegmentWriter interface.
type SegmentWriterFunc func(rec ScanRecord) error

// WriteRecord implements SegmentWriter.
func (f SegmentWriterFunc) WriteRecord(rec ScanRecord) error {
	return f(rec)
}

// SizeUnknown indicates the event source (such as Windows NTFS USN Journal) does not carry file size,
// distinguishing "unknown size" from a legitimate truncation to 0 bytes.
const SizeUnknown int64 = -1

// FileEvent represents a single normalized real-time kernel filesystem event.
type FileEvent struct {
	VolID         uint16
	Type          EventType
	NodeKey       uint64 // Windows: FRN | macOS/Linux: Inode
	ParentKey     uint64
	NewParentKey  uint64 // For EventRename cross-directory move; 0 or == ParentKey means same-dir rename
	OldPath       string // Optional source path (or directory path for EventRescanDir)
	NewName       string // Basename after creation/rename
	RelPath       string // Optional volume-relative '/' path for path/glob/ignore evaluation
	Depth         int    // Optional directory depth (1 = direct child of volume root)
	Flags         uint16 // HotNode.Flags computed or enriched by Pruner
	Size          int64  // Byte size (>= 0), or SizeUnknown (-1) when not provided by the OS event
	ModTime       int64  // Unix nanoseconds
	Cursor        uint64
	IsDir         bool
	ReplaceFlags  bool // When true on EventRename, instructs storage to replace non-Dir flags cleanly
	PrunedSubtree bool // When true, any previously indexed descendants of this directory must be tombstoned
}

// ResolveWorkers decides the scan worker count from the same rule every
// platform provider applies. An explicit positive request is honoured verbatim.
// The default sits at the throughput knee instead of scaling with every core:
// measured on a 16-core box, wall time is flat from 8 to 16 workers while
// process CPU rises from 48% to 91%, so the extra threads only steal CPU from
// the UI. Exported so status reporting can name the concurrency actually used.
func ResolveWorkers(configured int) int {
	return resolveWorkers(configured, runtime.GOMAXPROCS(0))
}

// ResolveWorkersFor is ResolveWorkers with an explicit core count so callers
// can pin the policy without touching the real GOMAXPROCS.
func ResolveWorkersFor(configured, gomaxprocs int) int {
	return resolveWorkers(configured, gomaxprocs)
}

// resolveWorkers is the shared implementation; gomaxprocs is passed explicitly
// so tests can pin the policy without touching the real GOMAXPROCS.
func resolveWorkers(configured, gomaxprocs int) int {
	if configured > 0 {
		return configured
	}
	if gomaxprocs < 1 {
		gomaxprocs = 1
	}
	w := gomaxprocs / 2
	// Keep at least 4 workers so small machines still parallelise directory
	// opens, but never ask for more workers than there are cores.
	floor := 4
	if floor > gomaxprocs {
		floor = gomaxprocs
	}
	if w < floor {
		w = floor
	}
	if w > 8 {
		w = 8
	}
	return w
}

// Options configures platform FSProvider behavior.
type Options struct {
	// Workers controls concurrency for top-down directory scanning (Windows/Linux/fallback).
	// A positive value is used verbatim. Zero selects the default, which sits at
	// the scan throughput knee rather than scaling with every core (half the
	// cores clamped to [4, 8]) so a background scan leaves foreground CPU
	// headroom; pass a larger value explicitly when tuning for raw throughput.
	Workers int
	// IncludeRemovable includes removable drives during EnumerateVolumes when true.
	IncludeRemovable bool
	// IncludeRemoteMounts allows scanning remote/FUSE mounts on Linux (default false to prevent hangs).
	IncludeRemoteMounts bool
	// DisableLowPriority skips lowering OS thread/IO priority (primarily for testing).
	DisableLowPriority bool
	// MFTBufferBudget caps the bytes buffered for in-memory file evaluation by
	// the single-pass raw MFT scan. Zero selects the default (256 MiB). When the
	// budget is crossed the scan stops buffering and re-reads $MFT from the
	// breakpoint, so peak usage stays bounded regardless of volume size.
	MFTBufferBudget int64
}

// DefaultMFTBufferBudget is the file-buffer budget the single-pass raw MFT scan
// applies when Options.MFTBufferBudget is zero.
const DefaultMFTBufferBudget int64 = 256 << 20

// FSProvider is the unified cross-platform read-only filesystem collection contract (V2.1 Section 6.1).
// All implementations MUST remain strictly read-only with respect to user disks and files.
type FSProvider interface {
	// EnumerateVolumes discovers locally indexable volumes, skipping virtual/inaccessible filesystems.
	EnumerateVolumes(ctx context.Context) ([]VolumeInfo, error)

	// FullScan performs a read-only full scan of vol, applying noise pruning at the source
	// and streaming surviving records into writer. It returns the volume's latest journal cursor.
	FullScan(ctx context.Context, vol VolumeInfo, writer SegmentWriter) (cursor uint64, err error)

	// Watch streams real-time kernel filesystem changes starting from sinceCursor until ctx is cancelled
	// or an unrecoverable error (such as ErrCursorExpired) occurs.
	Watch(ctx context.Context, vol VolumeInfo, sinceCursor uint64, out chan<- FileEvent) error

	// ScanSubtree performs a bounded read-only subtree scan rooted at dirPath for EventRescanDir recovery.
	ScanSubtree(ctx context.Context, vol VolumeInfo, dirPath string, dirKey uint64, writer SegmentWriter) error

	// ScanSubtreeWithRoot scans dirPath like ScanSubtree but resolves the root's
	// key itself and emits the root directory as the first record
	// (ParentKey == NodeKey), letting callers compose paths from parent keys.
	ScanSubtreeWithRoot(ctx context.Context, vol VolumeInfo, dirPath string, writer SegmentWriter) error
}

// CursorCatchUpReporter is implemented by providers that can say whether a
// subscription started at a persisted cursor will replay the events that
// happened while no watcher was running.
//
// Only a durable kernel journal (Windows USN, macOS FSEvents) can answer yes; an
// inotify/fanotify or ReadDirectoryChangesW stream keeps no history, so a cursor
// carried across a restart is a fresh in-process sequence number, not a position.
type CursorCatchUpReporter interface {
	CursorCatchUp(vol VolumeInfo) bool
}

// ScanOutcomeReporter is implemented by providers that can say which collection
// path a volume's last FullScan actually took. The path can differ from the
// probed tier when the fast path fell back, so callers read it after the scan
// and publish mode/reason in status.
type ScanOutcomeReporter interface {
	ScanOutcome(vol VolumeInfo) (ScanMode, string)
}

// CursorCatchUp asks p whether vol can resume from a persisted cursor. Providers
// that do not implement CursorCatchUpReporter fall back to the volume's journal
// hint so hand-built volumes and third-party providers keep working.
func CursorCatchUp(p FSProvider, vol VolumeInfo) bool {
	if r, ok := p.(CursorCatchUpReporter); ok {
		return r.CursorCatchUp(vol)
	}
	return vol.SupportsJournal
}
