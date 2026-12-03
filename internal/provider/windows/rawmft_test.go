package windows

import (
	"encoding/binary"
	"testing"
)

// =============================================================================
// Synthetic $MFT image builder
//
// Emits real NTFS on-disk structures: a boot sector describing geometry, FILE
// records with a valid update sequence array, STANDARD_INFORMATION / FILE_NAME /
// DATA attributes (resident and non-resident), extension records and unused
// (freed) records. Platform-independent so the parser is exercised on any GOOS.
// =============================================================================

const (
	testSectorSize  = 512
	testClusterSize = 4096
	testRecordSize  = 1024
)

// testExtent is one data run used by the builders.
type testExtent struct{ LCN, Clusters int64 }

// testAttr describes one attribute for buildFileRecord.
type testAttr struct {
	typ      uint32
	nonRes   bool
	resBody  []byte // resident payload
	realSize int64  // non-resident $DATA real size
	runs     []byte // non-resident runlist bytes
	nameLen  int    // attribute name length (0 = unnamed)
	corrupt  bool   // emit an attribute length that overruns the record
}

// testRecord describes one FILE record to synthesise.
type testRecord struct {
	index        uint64
	sequence     uint16
	inUse        bool
	baseFRN      uint64
	corruptFixup bool
	attrs        []testAttr
}

// buildTestBootSector emits a 512-byte NTFS boot sector.
func buildTestBootSector(mftLCN int64) []byte {
	b := make([]byte, testSectorSize)
	copy(b[3:], []byte("NTFS    "))
	binary.LittleEndian.PutUint16(b[0x0B:], testSectorSize)
	b[0x0D] = byte(testClusterSize / testSectorSize)
	binary.LittleEndian.PutUint64(b[0x30:], uint64(mftLCN))
	b[0x40] = 0xF6 // 2^-10 -> 1024-byte FILE records
	return b
}

// encodeTestRunlist encodes signed data runs; LCN=-1 marks a sparse run.
// A zero terminator is appended. Negative LCN deltas are supported.
func encodeTestRunlist(extents []testExtent) []byte {
	out := make([]byte, 0, len(extents)*6+1)
	var prev int64
	for _, e := range extents {
		length := uint64(e.Clusters)
		lb := unsignedWidth(length)
		var ob int
		var delta uint64
		if e.LCN < 0 {
			ob = 0 // sparse: no LCN field
		} else {
			d := e.LCN - prev
			prev = e.LCN
			delta = uint64(d)
			ob = signedWidth(d)
		}
		out = append(out, byte(lb)|byte(ob<<4))
		for i := 0; i < lb; i++ {
			out = append(out, byte(length>>(8*uint(i))))
		}
		for i := 0; i < ob; i++ {
			out = append(out, byte(delta>>(8*uint(i))))
		}
	}
	return append(out, 0)
}

func unsignedWidth(v uint64) int {
	for w := 1; w < 8; w++ {
		if v < uint64(1)<<(8*uint(w)) {
			return w
		}
	}
	return 8
}

func signedWidth(v int64) int {
	for w := 1; w < 8; w++ {
		lo := -(int64(1) << (8*uint(w) - 1))
		hi := (int64(1) << (8*uint(w) - 1)) - 1
		if v >= lo && v <= hi {
			return w
		}
	}
	return 8
}

func testUTF16LE(name string) []byte {
	out := make([]byte, 0, len(name)*2)
	for _, r := range name {
		out = binary.LittleEndian.AppendUint16(out, uint16(r))
	}
	return out
}

func testAlign8(n int) int { return (n + 7) &^ 7 }

// encodeTestAttr emits one attribute record whose length field is honest unless
// corrupt is set.
func encodeTestAttr(a testAttr) []byte {
	headerLen, bodyLen := 24, len(a.resBody)
	if a.nonRes {
		headerLen, bodyLen = 64, len(a.runs)
	}
	total := testAlign8(headerLen + bodyLen)
	buf := make([]byte, total)
	binary.LittleEndian.PutUint32(buf[0:], a.typ)
	ln := uint32(total)
	if a.corrupt {
		ln = uint32(testRecordSize) // overruns the record
	}
	binary.LittleEndian.PutUint32(buf[4:], ln)
	if a.nonRes {
		buf[0x08] = 1 // non-resident flag
		buf[0x09] = byte(a.nameLen)
		binary.LittleEndian.PutUint64(buf[0x28:], uint64(a.realSize))
		binary.LittleEndian.PutUint64(buf[0x30:], uint64(a.realSize))
		binary.LittleEndian.PutUint16(buf[0x20:], uint16(headerLen))
		copy(buf[headerLen:], a.runs)
	} else {
		buf[0x09] = byte(a.nameLen)
		binary.LittleEndian.PutUint32(buf[0x10:], uint32(bodyLen))
		binary.LittleEndian.PutUint16(buf[0x14:], uint16(headerLen))
		copy(buf[headerLen:], a.resBody)
	}
	return buf
}

// stdInfoBody encodes a resident $STANDARD_INFORMATION payload.
func stdInfoBody(mtime int64, fileAttrs uint32) []byte {
	b := make([]byte, 0x48)
	binary.LittleEndian.PutUint64(b[0x00:], uint64(mtime))
	binary.LittleEndian.PutUint64(b[0x08:], uint64(mtime))
	binary.LittleEndian.PutUint64(b[0x10:], uint64(mtime))
	binary.LittleEndian.PutUint64(b[0x18:], uint64(mtime))
	binary.LittleEndian.PutUint32(b[0x20:], fileAttrs)
	return b
}

// fileNameBody encodes a resident $FILE_NAME payload.
func fileNameBody(parentFRN uint64, name string, nameSpace byte, mtime int64, fileAttrs uint32) []byte {
	nameBytes := testUTF16LE(name)
	b := make([]byte, 0x42+len(nameBytes))
	binary.LittleEndian.PutUint64(b[0x00:], parentFRN)
	binary.LittleEndian.PutUint64(b[0x08:], uint64(mtime))
	binary.LittleEndian.PutUint64(b[0x10:], uint64(mtime))
	binary.LittleEndian.PutUint64(b[0x18:], uint64(mtime))
	binary.LittleEndian.PutUint64(b[0x20:], uint64(mtime))
	binary.LittleEndian.PutUint32(b[0x38:], fileAttrs)
	b[0x40] = byte(len(name))
	b[0x41] = nameSpace
	copy(b[0x42:], nameBytes)
	return b
}

// buildTestRecord emits one FILE record, applying the update sequence array.
func buildTestRecord(spec testRecord) []byte {
	rec := make([]byte, testRecordSize)
	copy(rec[0:], []byte("FILE"))
	usaCount := testRecordSize/testSectorSize + 1
	binary.LittleEndian.PutUint16(rec[0x04:], 0x30)
	binary.LittleEndian.PutUint16(rec[0x06:], uint16(usaCount))
	binary.LittleEndian.PutUint16(rec[0x10:], spec.sequence)
	binary.LittleEndian.PutUint16(rec[0x12:], 1)
	if spec.inUse {
		binary.LittleEndian.PutUint16(rec[0x16:], 1)
	}
	binary.LittleEndian.PutUint64(rec[0x20:], spec.baseFRN)
	binary.LittleEndian.PutUint32(rec[0x2C:], uint32(spec.index))

	attrOff := 0x38 // USA occupies 0x30..0x36
	off := attrOff
	for _, a := range spec.attrs {
		enc := encodeTestAttr(a)
		copy(rec[off:], enc)
		off += len(enc)
	}
	binary.LittleEndian.PutUint32(rec[off:], 0xFFFFFFFF)
	off += 4
	binary.LittleEndian.PutUint16(rec[0x14:], uint16(attrOff))
	binary.LittleEndian.PutUint32(rec[0x18:], uint32(off))
	binary.LittleEndian.PutUint32(rec[0x1C:], testRecordSize)

	check := uint16(0xA55A)
	binary.LittleEndian.PutUint16(rec[0x30:], check)
	for i := 1; i < usaCount; i++ {
		end := i*testSectorSize - 2
		orig := binary.LittleEndian.Uint16(rec[end:])
		binary.LittleEndian.PutUint16(rec[0x30+i*2:], orig)
		if spec.corruptFixup && i == 1 {
			binary.LittleEndian.PutUint16(rec[end:], check^0xFFFF)
		} else {
			binary.LittleEndian.PutUint16(rec[end:], check)
		}
	}
	return rec
}

// buildTestMFT lays records out consecutively.
func buildTestMFT(records [][]byte) []byte {
	img := make([]byte, len(records)*testRecordSize)
	for i, r := range records {
		copy(img[i*testRecordSize:], r)
	}
	return img
}

// mftTestImage assembles the $MFT stream itself: record 0 is a real $MFT
// record describing the stream, and the caller's records follow at their slice
// index. The reader sees the stream, not the volume, so no boot sector or LCN
// prefix is involved here.
func mftTestImage(t *testing.T, records [][]byte) ([]byte, ntfsGeometry) {
	t.Helper()
	mftBytes := int64(len(records)) * testRecordSize

	r0 := buildTestRecord(testRecord{
		index:    0,
		sequence: 1,
		inUse:    true,
		attrs: []testAttr{
			{typ: attrStandardInformation, resBody: stdInfoBody(0, 0)},
			{typ: attrFileName, resBody: fileNameBody((1<<48)|5, "$MFT", nameNamespaceWin32, 0, 0)},
			{typ: attrData, nonRes: true, realSize: mftBytes, runs: encodeTestRunlist([]testExtent{{LCN: 4, Clusters: (mftBytes + testClusterSize - 1) / testClusterSize}})},
		},
	})
	all := make([][]byte, len(records)+1)
	all[0] = r0
	copy(all[1:], records[1:])

	geom := ntfsGeometry{
		SectorSize:  testSectorSize,
		ClusterSize: testClusterSize,
		RecordSize:  testRecordSize,
		MFTStartLCN: 4,
	}
	return buildTestMFT(all), geom
}

// -- 1.1 : boot sector ---------------------------------------------------------

func TestRawMFTBootSector(t *testing.T) {
	geom, err := parseNTFSBoot(buildTestBootSector(4))
	if err != nil {
		t.Fatalf("parseNTFSBoot: %v", err)
	}
	want := ntfsGeometry{SectorSize: 512, ClusterSize: 4096, RecordSize: 1024, MFTStartLCN: 4}
	if geom != want {
		t.Fatalf("geometry = %+v, want %+v", geom, want)
	}

	bad := buildTestBootSector(4)
	copy(bad[3:], []byte("FAT32   "))
	if _, err := parseNTFSBoot(bad); err == nil {
		t.Fatal("parseNTFSBoot accepted a non-NTFS boot sector")
	}

	zeroRec := buildTestBootSector(4)
	zeroRec[0x40] = 0
	if _, err := parseNTFSBoot(zeroRec); err == nil {
		t.Fatal("parseNTFSBoot accepted a zero record-size exponent")
	}
}

// -- 1.1 : update sequence -----------------------------------------------------

func TestRawMFTFixup(t *testing.T) {
	rec := buildTestRecord(testRecord{index: 3, sequence: 1, inUse: true})
	// Before repair every sector tail holds the update sequence value.
	if got := binary.LittleEndian.Uint16(rec[testSectorSize-2:]); got != 0xA55A {
		t.Fatalf("pre-fixup tail = %#x, want 0xA55A", got)
	}
	if !applyFixup(rec, testSectorSize) {
		t.Fatal("applyFixup rejected a valid record")
	}
	// After repair the tail holds a real value (zero here, since record is sparse).
	if got := binary.LittleEndian.Uint16(rec[testSectorSize-2:]); got == 0xA55A {
		t.Fatal("applyFixup left the update sequence value in the sector tail")
	}

	bad := buildTestRecord(testRecord{index: 3, sequence: 1, inUse: true, corruptFixup: true})
	if applyFixup(bad, testSectorSize) {
		t.Fatal("applyFixup accepted a mismatched update sequence")
	}
	if applyFixup(rec[:8], testSectorSize) {
		t.Fatal("applyFixup accepted a truncated record")
	}
}

// -- 1.1 : runlists ------------------------------------------------------------

func TestRawMFTRuns(t *testing.T) {
	runs := encodeTestRunlist([]testExtent{
		{LCN: 100, Clusters: 4},
		{LCN: 50, Clusters: 2}, // negative LCN delta
		{LCN: -1, Clusters: 3}, // sparse
		{LCN: 4000, Clusters: 1},
	})
	got, err := parseRunlist(runs)
	if err != nil {
		t.Fatalf("parseRunlist: %v", err)
	}
	want := []dataExtent{
		{LCN: 100, Clusters: 4},
		{LCN: 50, Clusters: 2},
		{LCN: -1, Clusters: 3},
		{LCN: 4000, Clusters: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("runs = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("run[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// A terminator byte with no extents decodes to an empty runlist.
	if runs, err := parseRunlist([]byte{0}); err != nil || len(runs) != 0 {
		t.Fatalf("empty runlist = %+v, %v", runs, err)
	}
	// Truncated run header is an error.
	if _, err := parseRunlist([]byte{0x11, 0x01}); err == nil {
		t.Fatal("parseRunlist accepted a truncated run")
	}
}

// -- 1.3 : record parsing ------------------------------------------------------

func parseTestRecord(t *testing.T, rec []byte) (parsedRecord, bool) {
	t.Helper()
	return newMFTRunParser(ntfsGeometry{SectorSize: testSectorSize}).parse(rec)
}

func (p parsedRecord) name(rec []byte) string {
	if !p.HasName {
		return ""
	}
	var d nameDecoder
	return d.decode(rec[p.nameOff : p.nameOff+p.nameUnits*2])
}

func TestRawMFTRecord(t *testing.T) {
	const fileTime = 20000000000000000 // arbitrary FILETIME

	t.Run("directory node", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 100, sequence: 3, inUse: true,
			attrs: []testAttr{
				{typ: attrStandardInformation, resBody: stdInfoBody(fileTime, fileAttrDirectory)},
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "src", nameNamespaceWin32, fileTime, fileAttrDirectory)},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || !fr.InUse {
			t.Fatalf("parse = ok:%v inUse:%v", ok, fr.InUse)
		}
		if !fr.IsDir || !fr.HasName || fr.nameUnits != 3 {
			t.Fatalf("record = %+v", fr)
		}
		if got := fr.name(rec); got != "src" {
			t.Fatalf("name = %q, want src", got)
		}
		if fr.ParentFRN != (5<<48)|5 {
			t.Fatalf("parent = %#x", fr.ParentFRN)
		}
		if fr.StdModTime != fileTime {
			t.Fatalf("modtime = %d, want %d", fr.StdModTime, fileTime)
		}
		if fr.Sequence != 3 {
			t.Fatalf("sequence = %d, want 3", fr.Sequence)
		}
	})

	t.Run("win32 long name wins over DOS short name", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 101, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "PROGRA~1", nameNamespaceDOS, 0, 0)},
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "Program Files", nameNamespaceWin32, 0, 0)},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || !fr.HasName {
			t.Fatal("no name selected")
		}
		if got := fr.name(rec); got != "Program Files" {
			t.Fatalf("name = %q, want Program Files", got)
		}
	})

	t.Run("win32DOS namespace is eligible", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 102, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "Long Name.txt", nameNamespaceWin32DOS, 0, 0)},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || !fr.HasName || fr.name(rec) != "Long Name.txt" {
			t.Fatalf("record = %+v ok=%v", fr, ok)
		}
	})

	t.Run("POSIX namespace is a fallback", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 103, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "posix name", nameNamespacePOSIX, 0, 0)},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || !fr.HasName || fr.name(rec) != "posix name" {
			t.Fatalf("record = %+v ok=%v", fr, ok)
		}
	})

	t.Run("DOS-only name is not a node name", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 104, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "SHORT~1", nameNamespaceDOS, 0, 0)},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || fr.HasName {
			t.Fatalf("DOS-only record exposed a name: %+v", fr)
		}
	})

	t.Run("non-resident data size and attributes", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 105, sequence: 2, inUse: true,
			attrs: []testAttr{
				{typ: attrStandardInformation, resBody: stdInfoBody(fileTime, fileAttrHidden|fileAttrReparsePoint)},
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "link.txt", nameNamespaceWin32, fileTime, 0)},
				{typ: attrData, nonRes: true, realSize: 123456, runs: encodeTestRunlist([]testExtent{{LCN: 900, Clusters: 31}})},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok {
			t.Fatal("parse failed")
		}
		if !fr.HasSize || fr.Size != 123456 {
			t.Fatalf("size = %d (has=%v), want 123456", fr.Size, fr.HasSize)
		}
		if len(fr.DataExtents) != 1 || fr.DataExtents[0].LCN != 900 {
			t.Fatalf("extents = %+v", fr.DataExtents)
		}
		if fr.FileAttrs&fileAttrHidden == 0 || fr.FileAttrs&fileAttrReparsePoint == 0 {
			t.Fatalf("file attrs = %#x", fr.FileAttrs)
		}
	})

	t.Run("resident data size", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 106, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "tiny.txt", nameNamespaceWin32, 0, 0)},
				{typ: attrData, resBody: []byte("hello world!")},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || !fr.HasSize || fr.Size != 12 {
			t.Fatalf("size = %d (has=%v), want 12", fr.Size, fr.HasSize)
		}
	})

	t.Run("missing data leaves size unknown", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 107, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "empty", nameNamespaceWin32, 0, 0)},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || fr.HasSize {
			t.Fatalf("record = %+v", fr)
		}
	})

	t.Run("named data stream is not the file size", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 108, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "ads.txt", nameNamespaceWin32, 0, 0)},
				{typ: attrData, nonRes: true, realSize: 999, nameLen: 4, runs: encodeTestRunlist([]testExtent{{LCN: 50, Clusters: 1}})},
			},
		})
		fr, ok := parseTestRecord(t, rec)
		if !ok || fr.HasSize {
			t.Fatalf("named stream leaked into size: %+v", fr)
		}
	})

	t.Run("unused record", func(t *testing.T) {
		rec := buildTestRecord(testRecord{index: 109, sequence: 1, inUse: false})
		fr, ok := parseTestRecord(t, rec)
		if !ok || fr.InUse {
			t.Fatalf("inUse = %v ok=%v, want false/true", fr.InUse, ok)
		}
	})

	t.Run("attribute length out of bounds is rejected", func(t *testing.T) {
		rec := buildTestRecord(testRecord{
			index: 110, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrFileName, resBody: fileNameBody((5<<48)|5, "bad", nameNamespaceWin32, 0, 0), corrupt: true},
			},
		})
		if _, ok := parseTestRecord(t, rec); ok {
			t.Fatal("parse accepted an attribute that overruns the record")
		}
	})

	t.Run("bad magic is rejected", func(t *testing.T) {
		rec := buildTestRecord(testRecord{index: 111, sequence: 1, inUse: true})
		copy(rec[0:], []byte("BAAD"))
		if _, ok := parseTestRecord(t, rec); ok {
			t.Fatal("parse accepted a bad magic")
		}
	})

	t.Run("metadata record predicate", func(t *testing.T) {
		for i := uint64(0); i < 16; i++ {
			want := i != mftRootRecordIndex
			if got := isMetadataRecord(i); got != want {
				t.Fatalf("isMetadataRecord(%d) = %v, want %v", i, got, want)
			}
		}
		if isMetadataRecord(1000) {
			t.Fatal("user record classified as metadata")
		}
	})

	t.Run("node key packs sequence", func(t *testing.T) {
		if got := nodeKey(42, 7); got != (7<<48)|42 {
			t.Fatalf("nodeKey = %#x", got)
		}
	})
}
