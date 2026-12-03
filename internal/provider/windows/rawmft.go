package windows

// rawmft.go parses NTFS on-disk metadata straight from a volume's $MFT stream
// and runs the pruned single-pass scan over it. Nothing here touches a device:
// callers hand it records, so the parser and the scan core build and unit-test
// on every GOOS. Device I/O and fallback live in rawmft_windows.go.
//
// References are NTFS on-disk structures (not a public API): boot sector, FILE
// record header, update sequence array, attribute headers, the runlist encoding
// and $FILE_NAME / $STANDARD_INFORMATION payloads.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

const (
	attrStandardInformation uint32 = 0x10
	attrFileName            uint32 = 0x30
	attrData                uint32 = 0x80
	attrEndMarker           uint32 = 0xFFFFFFFF

	// Name namespaces carried by a $FILE_NAME attribute.
	nameNamespacePOSIX    byte = 0
	nameNamespaceWin32    byte = 1
	nameNamespaceDOS      byte = 2
	nameNamespaceWin32DOS byte = 3

	// File attribute bits from $STANDARD_INFORMATION (also present in $FILE_NAME).
	fileAttrHidden       uint32 = 0x00000002
	fileAttrDirectory    uint32 = 0x00000010
	fileAttrReparsePoint uint32 = 0x00000400

	fileRecordMagic = "FILE"

	// NTFS metadata records. Records 0..15 are reserved; only the root
	// directory (5) is a user-visible node. Record 11 ($Extend) and its whole
	// subtree hold $ObjId / $Quota / $Reparse / $UsnJrnl metadata and are never
	// user files.
	mftRootRecordIndex   uint64 = 5
	mftExtendRecordIndex uint64 = 11
	mftMetadataCount     uint64 = 16

	// defaultMFTBufferBudget caps the in-memory file buffer (40-byte entries
	// plus their UTF-16 name bytes). The directory skeleton and the read
	// buffers are accounted separately.
	defaultMFTBufferBudget int64 = 256 << 20

	// fileEntrySize is the on-heap size of one buffered file entry; the buffer
	// budget is charged against it.
	fileEntrySize int64 = 40
)

// ntfsGeometry is the volume layout derived from the boot sector.
type ntfsGeometry struct {
	SectorSize  int
	ClusterSize int
	RecordSize  int
	MFTStartLCN int64 // in clusters
}

// parseNTFSBoot decodes the NTFS boot sector fields the raw reader needs.
func parseNTFSBoot(b []byte) (ntfsGeometry, error) {
	if len(b) < 512 {
		return ntfsGeometry{}, fmt.Errorf("boot sector too short: %d bytes", len(b))
	}
	if string(b[3:11]) != "NTFS    " {
		return ntfsGeometry{}, fmt.Errorf("not an NTFS boot sector: OEM %q", string(b[3:11]))
	}
	sector := int(binary.LittleEndian.Uint16(b[0x0B:]))
	if sector < 256 || sector&(sector-1) != 0 {
		return ntfsGeometry{}, fmt.Errorf("invalid bytes-per-sector %d", sector)
	}
	spc := int(b[0x0D])
	switch spc {
	case 1, 2, 4, 8, 16, 32, 64, 128:
	default:
		return ntfsGeometry{}, fmt.Errorf("invalid sectors-per-cluster %d", spc)
	}
	cluster := sector * spc

	cpr := int8(b[0x40]) // clusters per FILE record, as a signed power of two
	var recSize int
	if cpr < 0 {
		recSize = 1 << uint(-cpr)
	} else {
		if cpr == 0 {
			return ntfsGeometry{}, fmt.Errorf("invalid clusters-per-record 0")
		}
		recSize = int(cpr) * cluster
	}
	if recSize < 512 || recSize > 64*1024 || recSize&(recSize-1) != 0 {
		return ntfsGeometry{}, fmt.Errorf("invalid FILE record size %d", recSize)
	}

	mftLCN := int64(binary.LittleEndian.Uint64(b[0x30:]))
	if mftLCN < 0 {
		return ntfsGeometry{}, fmt.Errorf("invalid $MFT start cluster %d", mftLCN)
	}
	return ntfsGeometry{
		SectorSize:  sector,
		ClusterSize: cluster,
		RecordSize:  recSize,
		MFTStartLCN: mftLCN,
	}, nil
}

// applyFixup applies the update sequence array (a.k.a. fixups) in place. Every
// sector-sized chunk of a FILE record ends with a copy of the sequence value;
// the original tail bytes live in the array. Returns false when the record is
// too short or any tail does not carry the sequence value, which is how a torn
// or partially overwritten record is detected.
func applyFixup(rec []byte, sectorSize int) bool {
	if len(rec) < 0x30 || sectorSize < 2 {
		return false
	}
	usaOff := int(binary.LittleEndian.Uint16(rec[0x04:]))
	usaCount := int(binary.LittleEndian.Uint16(rec[0x06:]))
	if usaCount < 2 || usaOff < 0x30 || usaOff+usaCount*2 > len(rec) {
		return false
	}
	if (usaCount-1)*sectorSize > len(rec) {
		return false
	}
	check := binary.LittleEndian.Uint16(rec[usaOff:])
	for i := 1; i < usaCount; i++ {
		end := i*sectorSize - 2
		if end < 0 || end+2 > len(rec) {
			return false
		}
		if binary.LittleEndian.Uint16(rec[end:]) != check {
			return false
		}
		copy(rec[end:end+2], rec[usaOff+i*2:usaOff+i*2+2])
	}
	return true
}

// dataExtent is one parsed runlist entry. LCN == -1 marks a sparse run.
type dataExtent struct {
	LCN      int64
	Clusters int64
}

// parseRunlist decodes NTFS data runs. Offsets are deltas from the previous
// run's LCN, so a negative delta is legal (fragmented files). The list is
// terminated by a zero header byte.
func parseRunlist(b []byte) ([]dataExtent, error) {
	var out []dataExtent
	var lcn int64
	for p := 0; p < len(b); {
		hdr := b[p]
		if hdr == 0 {
			return out, nil
		}
		lenBytes := int(hdr & 0x0F)
		offBytes := int(hdr >> 4)
		if lenBytes == 0 || lenBytes > 8 || offBytes > 8 {
			return nil, fmt.Errorf("invalid run header %#x at %d", hdr, p)
		}
		p++
		if p+lenBytes+offBytes > len(b) {
			return nil, fmt.Errorf("truncated run at %d", p)
		}
		count := readUint(b[p : p+lenBytes])
		p += lenBytes
		if count == 0 {
			return nil, fmt.Errorf("zero-length run at %d", p)
		}
		if offBytes == 0 {
			out = append(out, dataExtent{LCN: -1, Clusters: int64(count)})
			continue
		}
		lcn += readSigned(b[p : p+offBytes])
		p += offBytes
		if lcn < 0 || count > 1<<40 {
			return nil, fmt.Errorf("invalid run LCN=%d clusters=%d", lcn, count)
		}
		out = append(out, dataExtent{LCN: lcn, Clusters: int64(count)})
	}
	return out, nil
}

func readUint(b []byte) uint64 {
	var v uint64
	for i := range b {
		v |= uint64(b[i]) << (8 * uint(i))
	}
	return v
}

func readSigned(b []byte) int64 {
	v := readUint(b)
	n := len(b)
	if n < 8 && b[n-1]&0x80 != 0 {
		v |= ^uint64(0) << (8 * uint(n))
	}
	return int64(v)
}

// parsedRecord is the decode of one FILE record. Field semantics mirror the USN
// enumeration so both paths produce comparable nodes.
type parsedRecord struct {
	InUse      bool
	IsDir      bool
	RecordNum  uint64
	Sequence   uint16
	BaseFRN    uint64 // 0 for a base record
	FileAttrs  uint32
	StdModTime int64 // $STANDARD_INFORMATION last-write FILETIME

	nameOff   int // offset of the UTF-16LE name inside the record
	nameUnits int
	HasName   bool
	ParentFRN uint64
	NameSpace byte

	DataExtents []dataExtent // unnamed $DATA runs (non-resident only)
	Size        int64
	HasSize     bool
}

// mftParser decodes FILE records for one volume geometry. wantRuns asks for the
// unnamed $DATA runlist, which only the $MFT stream reader needs; leaving it off
// keeps the scan path free of a per-record slice allocation.
type mftParser struct {
	geom     ntfsGeometry
	wantRuns bool
}

func newMFTParser(geom ntfsGeometry) *mftParser { return &mftParser{geom: geom} }

// newMFTRunParser decodes records including their $DATA runlists.
func newMFTRunParser(geom ntfsGeometry) *mftParser {
	return &mftParser{geom: geom, wantRuns: true}
}

// parse validates and decodes one FILE record. ok=false means the record is
// unusable: bad magic, truncated, failed fixup, or an attribute that overruns.
func (p *mftParser) parse(rec []byte) (parsedRecord, bool) {
	var out parsedRecord
	if len(rec) < 0x30 || string(rec[0:4]) != fileRecordMagic {
		return out, false
	}
	if !applyFixup(rec, p.geom.SectorSize) {
		return out, false
	}
	out.Sequence = binary.LittleEndian.Uint16(rec[0x10:])
	out.InUse = binary.LittleEndian.Uint16(rec[0x16:])&1 != 0
	out.BaseFRN = binary.LittleEndian.Uint64(rec[0x20:])
	out.RecordNum = uint64(binary.LittleEndian.Uint32(rec[0x2C:]))
	if !out.InUse {
		return out, true
	}

	firstAttr := int(binary.LittleEndian.Uint16(rec[0x14:]))
	used := int(binary.LittleEndian.Uint32(rec[0x18:]))
	if used > len(rec) {
		used = len(rec)
	}
	if firstAttr < 0x30 || firstAttr > used {
		return out, false
	}

	var nameAttrs uint32 // attributes duplicated inside the chosen $FILE_NAME
	bestNS := byte(0xFF)
	pickName := func(off, units int, parent uint64, ns byte, attrs uint32) {
		switch ns {
		case nameNamespaceWin32, nameNamespaceWin32DOS:
			if bestNS != nameNamespaceWin32 && bestNS != nameNamespaceWin32DOS {
				out.nameOff, out.nameUnits, out.HasName = off, units, true
				out.ParentFRN, out.NameSpace, bestNS = parent, ns, ns
				nameAttrs = attrs
			}
		case nameNamespacePOSIX:
			if !out.HasName {
				out.nameOff, out.nameUnits, out.HasName = off, units, true
				out.ParentFRN, out.NameSpace, bestNS = parent, ns, ns
				nameAttrs = attrs
			}
		}
	}

	off := firstAttr
	for off+16 <= used {
		typ := binary.LittleEndian.Uint32(rec[off:])
		if typ == attrEndMarker || typ == 0 {
			break
		}
		ln := int(binary.LittleEndian.Uint32(rec[off+4:]))
		if ln < 16 || off+ln > used {
			return out, false
		}
		nonRes := rec[off+8] != 0
		attrNameLen := int(rec[off+9])
		switch typ {
		case attrStandardInformation:
			if !nonRes {
				body := off + int(binary.LittleEndian.Uint16(rec[off+0x14:]))
				if body+0x24 <= off+ln {
					out.StdModTime = int64(binary.LittleEndian.Uint64(rec[body+0x08:]))
					out.FileAttrs = binary.LittleEndian.Uint32(rec[body+0x20:])
				}
			}
		case attrFileName:
			if attrNameLen != 0 || nonRes {
				break // a named or non-resident $FILE_NAME is not a node name
			}
			body := off + int(binary.LittleEndian.Uint16(rec[off+0x14:]))
			if body+0x42 > off+ln {
				break
			}
			units := int(rec[body+0x40])
			if body+0x42+units*2 > off+ln {
				break
			}
			pickName(body+0x42, units, binary.LittleEndian.Uint64(rec[body:]),
				rec[body+0x41], binary.LittleEndian.Uint32(rec[body+0x38:]))
		case attrData:
			if out.HasSize || attrNameLen != 0 {
				break // only the unnamed $DATA stream is the file size
			}
			if nonRes {
				runsOff := off + int(binary.LittleEndian.Uint16(rec[off+0x20:]))
				if runsOff > off+ln {
					break
				}
				if p.wantRuns {
					extents, err := parseRunlist(rec[runsOff : off+ln])
					if err != nil {
						break
					}
					out.DataExtents = extents
				}
				out.Size = int64(binary.LittleEndian.Uint64(rec[off+0x30:]))
				out.HasSize = true
			} else {
				valLen := int(binary.LittleEndian.Uint32(rec[off+0x10:]))
				valOff := off + int(binary.LittleEndian.Uint16(rec[off+0x14:]))
				if valOff+valLen > off+ln {
					break
				}
				out.Size = int64(valLen)
				out.HasSize = true
			}
		}
		off += ln
	}

	if out.FileAttrs == 0 {
		out.FileAttrs = nameAttrs
	}
	out.IsDir = out.FileAttrs&fileAttrDirectory != 0
	if !out.HasName {
		out.IsDir = false
	}
	return out, true
}

// nameDecoder materialises UTF-16LE names on demand, reusing its staging
// buffers so a decode costs exactly one allocation: the returned string. The
// names are consumed by the skeleton, the evaluator and the storage writer, all
// of which may hold on to them, so every call returns an owned copy.
type nameDecoder struct {
	u16 []uint16
	u8  []byte
}

func (d *nameDecoder) decode(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	n := len(b) / 2
	if cap(d.u16) < n {
		d.u16 = make([]uint16, n)
	}
	u := d.u16[:n]
	for i := 0; i < n; i++ {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	if cap(d.u8) < n*4+4 {
		d.u8 = make([]byte, 0, n*4+4)
	}
	out := d.u8[:0]
	for i := 0; i < len(u); i++ {
		r := rune(u[i])
		if utf16.IsSurrogate(r) {
			if i+1 < len(u) {
				if dec := utf16.DecodeRune(r, rune(u[i+1])); dec != utf8.RuneError {
					r, i = dec, i+1
				} else {
					r = utf8.RuneError
				}
			} else {
				r = utf8.RuneError
			}
		}
		out = utf8.AppendRune(out, r)
	}
	d.u8 = out
	return string(out)
}

// nodeKey packs a record number and sequence into the same 64-bit file
// reference the USN enumeration reports (sequence in the high 16 bits).
func nodeKey(recordNum uint64, sequence uint16) uint64 {
	return recordNum&0x0000FFFFFFFFFFFF | uint64(sequence)<<48
}

// isMetadataRecord reports whether a record index belongs to NTFS's own
// metadata and must never surface as a user node.
func isMetadataRecord(recNum uint64) bool {
	if recNum < mftMetadataCount {
		return recNum != mftRootRecordIndex
	}
	return false
}

// =============================================================================
// Compact file buffer
// =============================================================================

// fileEntry is a pointer-free (noscan) buffered file. Name bytes live in a
// separate UTF-16LE pool and are decoded only for entries that survive pruning.
type fileEntry struct {
	frn       uint64
	parentFRN uint64
	mtime     int64
	size      int64
	nameOff   uint32
	nameLen   uint16 // in UTF-16 code units
	attrFlags uint16 // storage.FlagHidden | storage.FlagSymlink
}

var _ [fileEntrySize]byte = [unsafe.Sizeof(fileEntry{})]byte{}

// errMFTBudget reports that the next file would cross the buffer budget.
var errMFTBudget = errors.New("mft: file buffer budget reached")

// fileBuffer accumulates file entries plus their raw UTF-16 name bytes under a
// fixed byte budget.
type fileBuffer struct {
	entries []fileEntry
	names   []byte
	budget  int64
}

func newFileBuffer(budget int64) *fileBuffer {
	if budget <= 0 {
		budget = defaultMFTBufferBudget
	}
	return &fileBuffer{budget: budget}
}

// add appends one file entry, or reports errMFTBudget without modifying the
// buffer when the entry would cross the budget.
func (b *fileBuffer) add(frn, parent uint64, mtime, size int64, attrFlags uint16, nameUTF16 []byte) error {
	need := int64(len(b.entries)+1)*fileEntrySize + int64(len(b.names)) + int64(len(nameUTF16))
	if need > b.budget {
		return errMFTBudget
	}
	b.entries = append(b.entries, fileEntry{
		frn:       frn,
		parentFRN: parent,
		mtime:     mtime,
		size:      size,
		nameOff:   uint32(len(b.names)),
		nameLen:   uint16(len(nameUTF16) / 2),
		attrFlags: attrFlags,
	})
	b.names = append(b.names, nameUTF16...)
	return nil
}

// setNameBytes fills a name that only an extension record could supply.
func (b *fileBuffer) setNameBytes(i int, nameUTF16 []byte) bool {
	need := int64(len(b.entries))*fileEntrySize + int64(len(b.names)) + int64(len(nameUTF16))
	if need > b.budget {
		return false
	}
	e := &b.entries[i]
	e.nameOff = uint32(len(b.names))
	e.nameLen = uint16(len(nameUTF16) / 2)
	b.names = append(b.names, nameUTF16...)
	return true
}

// nameBytes returns the raw UTF-16LE name for entry i (a view, not a copy).
func (b *fileBuffer) nameBytes(e *fileEntry) []byte {
	start := int(e.nameOff)
	end := start + int(e.nameLen)*2
	if end > len(b.names) {
		end = len(b.names)
	}
	return b.names[start:end]
}

// bytes reports the buffer's accounted footprint.
func (b *fileBuffer) bytes() int64 {
	return int64(len(b.entries))*fileEntrySize + int64(len(b.names))
}

// =============================================================================
// MFT reader abstraction and single-pass scan core
// =============================================================================

// mftRecordReader streams raw FILE records of a volume's $MFT starting at a
// record index. The record slice is only valid for the duration of fn.
type mftRecordReader interface {
	ReadRecords(ctx context.Context, startRecord uint64, fn func(index uint64, rec []byte) error) error
}

// rawMFTConfig configures one volume's raw scan.
type rawMFTConfig struct {
	VolID        uint16
	RootFRN      uint64 // root key hint (sequence<<48 | 5)
	RootName     string // user-visible root name, e.g. "C:"
	Rules        *filter.RuleEngine
	Writer       provider.SegmentWriter
	IgnoreLoader filter.SkeletonIgnoreLoader
	Budget       int64 // 0 = defaultMFTBufferBudget
}

// rawMFTStats reports what the raw scan actually did.
type rawMFTStats struct {
	RecordsSeen     int   // records handed to the parser
	RecordsSkipped  int   // unused, corrupt, metadata or nameless records
	Directories     int   // directories collected
	FilesBuffered   int   // files held in memory for later evaluation
	FilesStreamed   int   // files evaluated in the second (breakpoint) segment
	BufferBytes     int64 // peak file-buffer footprint
	SecondPassStart uint64
	SecondPassUsed  bool
	NamesDecoded    int // file names decoded for evaluation (pruned parents skipped)

	// Pruned is the built directory-pruning set; the platform layer installs it
	// into the live pruner after the scan.
	Pruned *filter.PrunedDirSet
}

// errRawMFTInvalid marks a volume whose $MFT does not pass structural checks.
// The caller turns it into the documented fallback (see rawmft_windows.go).
type errRawMFTInvalid struct{ reason string }

func (e errRawMFTInvalid) Error() string { return "raw mft invalid: " + e.reason }

// errRawMFTIO marks a read failure while streaming $MFT.
type errRawMFTIO struct{ err error }

func (e errRawMFTIO) Error() string { return "raw mft read: " + e.err.Error() }
func (e errRawMFTIO) Unwrap() error { return e.err }

// extensionInfo is a decoded extension record (record with a non-zero base
// reference). Extensions are rare, so their names are decoded eagerly.
type extensionInfo struct {
	name      string
	units     int
	hasName   bool
	IsDir     bool
	parentFRN uint64
	size      int64
	hasSize   bool
	mtime     int64
	fileAttrs uint32
}

// scanRawMFT performs the pruned single-pass scan: directories feed the
// skeleton, files go to the compact buffer, and after the skeleton is built the
// buffered files are evaluated in memory. When the buffer budget is crossed the
// scan records a breakpoint, keeps reading only directories, and evaluates the
// remaining files by re-reading $MFT from the breakpoint.
func scanRawMFT(ctx context.Context, rd mftRecordReader, geom ntfsGeometry, cfg rawMFTConfig) (rawMFTStats, error) {
	var stats rawMFTStats
	if cfg.Writer == nil || cfg.Rules == nil {
		return stats, provider.ErrInvalidVolume
	}
	parser := newMFTParser(geom)
	dec := &nameDecoder{}

	rootFRN := cfg.RootFRN
	rootSeen := false
	var extendFRN uint64
	dirs := make([]mftDirInfo, 0, 8192)
	markers := make([]uint64, 0, 64)
	var exts map[uint64]extensionInfo
	fileBuf := newFileBuffer(cfg.Budget)
	buffering := true
	var breakpoint uint64

	err := rd.ReadRecords(ctx, 0, func(index uint64, rec []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		stats.RecordsSeen++
		fr, ok := parser.parse(rec)
		if !ok || !fr.InUse {
			stats.RecordsSkipped++
			return nil
		}
		if fr.BaseFRN != 0 {
			if fr.HasName || fr.HasSize {
				baseIndex := fr.BaseFRN & 0x0000FFFFFFFFFFFF
				if exts == nil {
					exts = make(map[uint64]extensionInfo, 16)
				}
				e := extensionInfo{
					parentFRN: fr.ParentFRN, hasName: fr.HasName, IsDir: fr.IsDir,
					size: fr.Size, hasSize: fr.HasSize, mtime: fr.StdModTime, fileAttrs: fr.FileAttrs,
				}
				if fr.HasName {
					e.name = dec.decode(rec[fr.nameOff : fr.nameOff+fr.nameUnits*2])
					e.units = fr.nameUnits
				}
				exts[baseIndex] = e
			}
			return nil
		}
		if isMetadataRecord(index) {
			if index == mftExtendRecordIndex {
				extendFRN = nodeKey(index, fr.Sequence)
			}
			stats.RecordsSkipped++
			return nil
		}

		key := nodeKey(index, fr.Sequence)
		if index == mftRootRecordIndex {
			rootSeen = true
			rootFRN = key
			dirs = append(dirs, mftDirInfo{frn: key, parentFRN: key, name: cfg.RootName, flags: storage.FlagDir})
			return nil
		}

		// A base record can be typed by an extension record that names it.
		if !fr.HasName {
			if ext, ok := exts[index]; ok && ext.hasName {
				parent := fr.ParentFRN
				if parent == 0 {
					parent = ext.parentFRN
				}
				appendRecordNode(&dirs, fileBuf, &stats, &buffering, &breakpoint, index, key, parent, fr, ext)
			}
			return nil
		}

		if fr.IsDir {
			name := dec.decode(rec[fr.nameOff : fr.nameOff+fr.nameUnits*2])
			dirs = append(dirs, mftDirInfo{frn: key, parentFRN: fr.ParentFRN, name: name, flags: dirStorageFlags(&fr)})
			return nil
		}
		// A file name is decoded only when it could be a project marker; every
		// other file is buffered as raw UTF-16 and decoded after pruning.
		if isCandidateMarkerUTF16Len(fr.nameUnits * 2) {
			if isProjectOrIgnoreFileName(dec.decode(rec[fr.nameOff : fr.nameOff+fr.nameUnits*2])) {
				markers = append(markers, fr.ParentFRN)
			}
		}
		if !buffering {
			return nil
		}
		nameBytes := rec[fr.nameOff : fr.nameOff+fr.nameUnits*2]
		if err := fileBuf.add(key, fr.ParentFRN, fr.StdModTime, sizeOrUnknown(&fr), fileStorageFlags(&fr), nameBytes); err != nil {
			if err != errMFTBudget {
				return err
			}
			buffering, breakpoint = false, index
			return nil
		}
		stats.FilesBuffered++
		return nil
	})
	if err != nil {
		return stats, err
	}
	if !rootSeen {
		return stats, errRawMFTInvalid{reason: "root record 5 missing"}
	}

	// Fill in names that only an extension record supplied for buffered files.
	for i := range fileBuf.entries {
		e := &fileBuf.entries[i]
		if e.nameLen != 0 {
			continue
		}
		ext, ok := exts[e.frn&0x0000FFFFFFFFFFFF]
		if !ok {
			continue
		}
		if ext.hasName {
			if fileBuf.setNameBytes(i, utf16LEBytes(ext.name)) {
				e.parentFRN = ext.parentFRN
			}
		}
		if e.size == provider.SizeUnknown && ext.hasSize {
			e.size = ext.size
		}
		if e.mtime == 0 {
			e.mtime = ext.mtime
		}
	}

	// Drop nameless directories and the whole $Extend subtree.
	live := dirs[:0]
	for i := range dirs {
		if dirs[i].name != "" {
			live = append(live, dirs[i])
		}
	}
	dirs = live
	excluded := extendSubtreeKeys(dirs, extendFRN)

	sb := filter.NewSkeletonBuilder(cfg.VolID, rootFRN, cfg.Rules)
	if cfg.IgnoreLoader != nil {
		sb.SetIgnoreLoader(cfg.IgnoreLoader)
	}
	for i := range dirs {
		d := &dirs[i]
		if d.frn == rootFRN {
			d.parentFRN = rootFRN
		} else if equalFoldGitName(d.name) {
			sb.MarkProjectDir(d.parentFRN)
		}
		sb.AddDir(d.frn, d.parentFRN, d.name)
	}
	for _, parent := range markers {
		sb.MarkProjectDir(parent)
	}
	stats.Directories = len(dirs)

	eval := sb.Build()
	prunedSet := eval.PrunedDirSet()
	stats.Pruned = prunedSet

	// Emit surviving directories in cycle-safe root-to-leaf order.
	surviving := make([]mftDirInfo, 0, len(dirs))
	for i := range dirs {
		d := &dirs[i]
		if _, skip := excluded[d.frn]; skip {
			continue
		}
		if d.frn != rootFRN {
			decision := eval.Evaluate(filter.Pass2Record{
				NodeKey: d.frn, ParentKey: d.parentFRN, Name: d.name, IsDir: true,
			})
			if !decision.Keep {
				continue
			}
			d.flags = (d.flags &^ (storage.FlagDir | storage.FlagFolded | storage.FlagSystem)) | decision.Flags
		}
		surviving = append(surviving, *d)
	}
	ordered := orderDirsTopologically(rootFRN, surviving)
	for i := range ordered {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		d := &ordered[i]
		if err := cfg.Writer.WriteRecord(provider.ScanRecord{
			VolID:     cfg.VolID,
			NodeKey:   d.frn,
			ParentKey: d.parentFRN,
			Name:      d.name,
			Flags:     d.flags,
		}); err != nil {
			return stats, err
		}
	}

	// Evaluate the buffered files in memory, with no further I/O. Names of
	// files under pruned parents are never decoded.
	for i := range fileBuf.entries {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		e := &fileBuf.entries[i]
		if exclusionHit(excluded, prunedSet, cfg.VolID, e.parentFRN) {
			continue
		}
		var name string
		if e.nameLen != 0 {
			name = dec.decode(fileBuf.nameBytes(e))
			stats.NamesDecoded++
		}
		if err := writeEvaluatedFile(cfg, eval, e.frn, e.parentFRN, e.mtime, e.size, e.attrFlags, name); err != nil {
			return stats, err
		}
	}
	stats.BufferBytes = fileBuf.bytes()

	if !buffering {
		stats.SecondPassUsed = true
		stats.SecondPassStart = breakpoint
		err := rd.ReadRecords(ctx, breakpoint, func(index uint64, rec []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			fr, ok := parser.parse(rec)
			if !ok || !fr.InUse || fr.BaseFRN != 0 || fr.IsDir || isMetadataRecord(index) {
				return nil
			}
			stats.FilesStreamed++
			key := nodeKey(index, fr.Sequence)
			if exclusionHit(excluded, prunedSet, cfg.VolID, fr.ParentFRN) {
				return nil
			}
			mtime, size, attrs := fr.StdModTime, sizeOrUnknown(&fr), fileStorageFlags(&fr)
			parent := fr.ParentFRN
			var name string
			if fr.HasName {
				name = dec.decode(rec[fr.nameOff : fr.nameOff+fr.nameUnits*2])
				stats.NamesDecoded++
			}
			if ext, ok := exts[index]; ok {
				if name == "" && ext.hasName {
					name = ext.name
					stats.NamesDecoded++
				}
				if size == provider.SizeUnknown && ext.hasSize {
					size = ext.size
				}
				if mtime == 0 {
					mtime = ext.mtime
				}
				if parent == 0 {
					parent = ext.parentFRN
				}
			}
			return writeEvaluatedFile(cfg, eval, key, parent, mtime, size, attrs, name)
		})
		if err != nil {
			return stats, err
		}
	}

	return stats, nil
}

// appendRecordNode handles a base record whose $FILE_NAME arrived in an
// extension record.
func appendRecordNode(dirs *[]mftDirInfo, buf *fileBuffer, stats *rawMFTStats, buffering *bool, breakpoint *uint64,
	index, key, parent uint64, fr parsedRecord, ext extensionInfo) {
	if ext.IsDir {
		*dirs = append(*dirs, mftDirInfo{frn: key, parentFRN: parent, name: ext.name, flags: dirStorageFlags(&fr)})
		return
	}
	if !*buffering {
		return
	}
	size := sizeOrUnknown(&fr)
	if size == provider.SizeUnknown && ext.hasSize {
		size = ext.size
	}
	if err := buf.add(key, parent, fr.StdModTime, size, fileStorageFlags(&fr), utf16LEBytes(ext.name)); err != nil {
		if err == errMFTBudget {
			*buffering = false
			*breakpoint = index
		}
		return
	}
	stats.FilesBuffered++
}

// exclusionHit reports whether a file's parent is inside the $Extend metadata
// subtree or under a pruned directory.
func exclusionHit(excluded map[uint64]struct{}, pruned *filter.PrunedDirSet, volID uint16, parent uint64) bool {
	if parent == 0 {
		return false
	}
	if _, hit := excluded[parent]; hit {
		return true
	}
	if _, hit := excluded[parent&0x0000FFFFFFFFFFFF]; hit {
		return true
	}
	return pruned.IsPruned(volID, parent)
}

// writeEvaluatedFile applies the O(1) Pass 2 decision and writes the record.
func writeEvaluatedFile(cfg rawMFTConfig, eval *filter.Pass2Evaluator, frn, parent uint64, mtime, size int64, attrFlags uint16, name string) error {
	if name == "" {
		return nil
	}
	decision := eval.Evaluate(filter.Pass2Record{NodeKey: frn, ParentKey: parent, Name: name, IsDir: false})
	if !decision.Keep {
		return nil
	}
	return cfg.Writer.WriteRecord(provider.ScanRecord{
		VolID:     cfg.VolID,
		NodeKey:   frn,
		ParentKey: parent,
		Name:      name,
		Flags:     decision.Flags | attrFlags,
		Size:      size,
		ModTime:   filetimeToUnixNano(mtime),
	})
}

// -- helpers -------------------------------------------------------------------

// extendSubtreeKeys returns the set of $Extend descendant directory keys.
// $Extend itself (record 11) is already excluded as metadata.
func extendSubtreeKeys(dirs []mftDirInfo, extendFRN uint64) map[uint64]struct{} {
	if extendFRN == 0 {
		return nil
	}
	children := make(map[uint64][]uint64, len(dirs)/8+8)
	for i := range dirs {
		d := &dirs[i]
		if d.frn != d.parentFRN {
			children[d.parentFRN] = append(children[d.parentFRN], d.frn)
		}
	}
	out := make(map[uint64]struct{}, 16)
	queue := append([]uint64(nil), children[extendFRN]...)
	for head := 0; head < len(queue); head++ {
		k := queue[head]
		if _, seen := out[k]; seen {
			continue
		}
		out[k] = struct{}{}
		queue = append(queue, children[k]...)
	}
	return out
}

func sizeOrUnknown(fr *parsedRecord) int64 {
	if !fr.HasSize {
		return provider.SizeUnknown
	}
	return fr.Size
}

// fileStorageFlags maps on-disk attributes to the HotNode flag bits that apply
// to a file. Directory/folded/system bits come from the pruner.
func fileStorageFlags(fr *parsedRecord) uint16 {
	var f uint16
	if fr.FileAttrs&fileAttrHidden != 0 {
		f |= storage.FlagHidden
	}
	if fr.FileAttrs&fileAttrReparsePoint != 0 {
		f |= storage.FlagSymlink
	}
	return f
}

// dirStorageFlags maps on-disk attributes to directory flag bits. The pruner
// layers folded/system on top later.
func dirStorageFlags(fr *parsedRecord) uint16 { return storage.FlagDir | fileStorageFlags(fr) }

func utf16LEBytes(s string) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		if r > 0xFFFF {
			hi, lo := utf16.EncodeRune(r)
			out = binary.LittleEndian.AppendUint16(out, uint16(hi))
			out = binary.LittleEndian.AppendUint16(out, uint16(lo))
			continue
		}
		out = binary.LittleEndian.AppendUint16(out, uint16(r))
	}
	return out
}

func equalFoldGitName(name string) bool {
	return len(name) == 4 && name[0] == '.' &&
		(name[1] == 'g' || name[1] == 'G') &&
		(name[2] == 'i' || name[2] == 'I') &&
		(name[3] == 't' || name[3] == 'T')
}
