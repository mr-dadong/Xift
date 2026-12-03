package windows

import (
	"context"
	"testing"
	"unsafe"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
)

// TestRawMFTFileEntryLayout pins the pointer-free 40-byte buffered entry. The
// scan core relies on it for the memory budget and to keep the buffer out of GC
// pointer scanning.
func TestRawMFTFileEntryLayout(t *testing.T) {
	if got := unsafe.Sizeof(fileEntry{}); got != 40 {
		t.Fatalf("fileEntry size = %d, want 40", got)
	}
	if got := unsafe.Sizeof(fileBuffer{}); got != 56 {
		t.Fatalf("fileBuffer header size = %d, want 56", got)
	}
}

func BenchmarkRawMFTBufferAdd(b *testing.B) {
	buf := newFileBuffer(1 << 40)
	name := utf16LEBytes("some-reasonably-long-file-name.go")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if err := buf.add(uint64(i), 5, 0, 1234, 0, name); err != nil {
			b.Fatal(err)
		}
	}
	if got := buf.bytes(); got <= 0 {
		b.Fatalf("buffer bytes = %d", got)
	}
}

// TestRawMFTBufferPathAllocations asserts the buffered path does not allocate a
// pointer object per record: the entry slice and name pool are amortised, so
// allocations must stay far below the record count while every buffered record
// is still evaluated.
func TestRawMFTBufferPathAllocations(t *testing.T) {
	const total = 5000
	root := uint64(5<<48) | 5
	records := make([][]byte, total+1)
	records[5] = buildTestRecord(testRecord{
		index: 5, sequence: 5, inUse: true,
		attrs: []testAttr{
			{typ: attrStandardInformation, resBody: stdInfoBody(0, fileAttrDirectory)},
			{typ: attrFileName, resBody: fileNameBody(root, ".", nameNamespaceWin32, 0, fileAttrDirectory)},
		},
	})
	for i := uint64(6); i <= total; i++ {
		records[i] = buildTestRecord(testRecord{
			index: i, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrStandardInformation, resBody: stdInfoBody(int64(i), 0)},
				{typ: attrFileName, resBody: fileNameBody(root, "f"+itoa(i)+".go", nameNamespaceWin32, int64(i), 0)},
				{typ: attrData, nonRes: true, realSize: int64(i), runs: encodeTestRunlist([]testExtent{{LCN: int64(i) * 2, Clusters: 1}})},
			},
		})
	}
	image := buildTestMFT(records)
	geom := ntfsGeometry{SectorSize: testSectorSize, ClusterSize: testClusterSize, RecordSize: testRecordSize, MFTStartLCN: 4}
	rules := filter.DefaultRuleEngine()

	var stats rawMFTStats
	allocs := testing.AllocsPerRun(20, func() {
		rd := newMemRecordReader(image, geom)
		w := &nopWriter{}
		s, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
			VolID: 1, RootFRN: root, RootName: "C:", Rules: rules, Writer: w,
		})
		if err != nil {
			t.Fatal(err)
		}
		stats = s
	})
	if stats.SecondPassUsed {
		t.Fatal("default budget triggered the breakpoint segment on this image")
	}
	if stats.FilesBuffered < total-32 {
		t.Fatalf("only %d files buffered of %d", stats.FilesBuffered, total)
	}
	// Per buffered file the design spends exactly two allocations: the 40-byte
	// name bytes appended to the pool-backed buffer (the burst grows the slab,
	// amortised) and the name string decoded only for files the evaluator keeps.
	// A pointer object per record on top (e.g. a boxed entry or a per-record
	// slice) would push this well past 2.2x.
	if stats.NamesDecoded == 0 {
		t.Fatal("no file names decoded")
	}
	limit := float64(stats.FilesBuffered)*2.2 + 512
	if allocs > limit {
		t.Fatalf("allocs/run = %.0f for %d buffered files; entry slice is allocating per record",
			allocs, stats.FilesBuffered)
	}
	t.Logf("allocs/run = %.0f, files buffered = %d, dirs = %d", allocs, stats.FilesBuffered, stats.Directories)
}
func BenchmarkRawMFTSinglePass(b *testing.B) {
	const total = 20000
	root := uint64(5<<48) | 5
	records := make([][]byte, total+1)
	records[5] = buildTestRecord(testRecord{
		index: 5, sequence: 5, inUse: true,
		attrs: []testAttr{
			{typ: attrStandardInformation, resBody: stdInfoBody(0, fileAttrDirectory)},
			{typ: attrFileName, resBody: fileNameBody(root, ".", nameNamespaceWin32, 0, fileAttrDirectory)},
		},
	})
	for i := uint64(7); i <= total; i++ {
		parent := root
		if i%3 == 0 {
			parent = (1 << 48) | 6
		}
		records[i] = buildTestRecord(testRecord{
			index: i, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrStandardInformation, resBody: stdInfoBody(int64(i), 0)},
				{typ: attrFileName, resBody: fileNameBody(parent, "file_"+itoa(i)+".go", nameNamespaceWin32, int64(i), 0)},
				{typ: attrData, nonRes: true, realSize: int64(i), runs: encodeTestRunlist([]testExtent{{LCN: int64(i) * 2, Clusters: 1}})},
			},
		})
	}
	records[6] = buildTestRecord(testRecord{
		index: 6, sequence: 1, inUse: true,
		attrs: []testAttr{
			{typ: attrStandardInformation, resBody: stdInfoBody(0, fileAttrDirectory)},
			{typ: attrFileName, resBody: fileNameBody(root, "src", nameNamespaceWin32, 0, fileAttrDirectory)},
		},
	})
	image := buildTestMFT(records)
	geom := ntfsGeometry{SectorSize: testSectorSize, ClusterSize: testClusterSize, RecordSize: testRecordSize, MFTStartLCN: 4}

	rules := filter.DefaultRuleEngine()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		rd := newMemRecordReader(image, geom)
		w := &nopWriter{}
		b.StartTimer()
		stats, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
			VolID: 1, RootFRN: root, RootName: "C:", Rules: rules, Writer: w,
			Budget: 32 << 10, // force the breakpoint segment on this image
		})
		if err != nil {
			b.Fatal(err)
		}
		if !stats.SecondPassUsed {
			b.Fatal("budget did not trigger the breakpoint segment")
		}
	}
}

type nopWriter struct{ n int }

func (w *nopWriter) WriteRecord(rec provider.ScanRecord) error { w.n++; return nil }

func itoa(v uint64) string {
	var buf [20]byte
	i := len(buf)
	if v == 0 {
		return "0"
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
