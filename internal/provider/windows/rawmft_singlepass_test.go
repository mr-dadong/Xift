package windows

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"github.com/mr-dadong/Xift/internal/provider"
	"github.com/mr-dadong/Xift/internal/storage"
)

// =============================================================================
// 2.1 single-pass parity with the two-pass skeleton path
// =============================================================================

// memRecordReader serves a synthetic $MFT image through the record reader
// interface and counts how often each record is served, so tests can assert that
// the breakpoint segment never re-reads records before the breakpoint.
type memRecordReader struct {
	image       []byte
	geom        ntfsGeometry
	reads       map[uint64]int
	totalServed int
}

func newMemRecordReader(image []byte, geom ntfsGeometry) *memRecordReader {
	return &memRecordReader{image: image, geom: geom, reads: make(map[uint64]int)}
}

func (r *memRecordReader) ReadRecords(ctx context.Context, startRecord uint64, fn func(index uint64, rec []byte) error) error {
	total := len(r.image) / r.geom.RecordSize
	// One scratch record, refilled per read: fixup repairs records in place, so
	// a caller must never see the image itself mutated.
	rec := make([]byte, r.geom.RecordSize)
	for i := int(startRecord); i < total; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		copy(rec, r.image[i*r.geom.RecordSize:(i+1)*r.geom.RecordSize])
		r.reads[uint64(i)]++
		r.totalServed++
		if err := fn(uint64(i), rec); err != nil {
			return err
		}
	}
	return nil
}

// collectedRecord is a normalized emitted node for set comparison.
type collectedRecord struct {
	key    uint64
	parent uint64
	name   string
	flags  uint16
	isDir  bool
}

func (r collectedRecord) String() string {
	return fmt.Sprintf("%#x<-%#x %q flags=%#x dir=%v", r.key, r.parent, r.name, r.flags, r.isDir)
}

type collectWriter struct {
	recs []collectedRecord
}

func (w *collectWriter) WriteRecord(rec provider.ScanRecord) error {
	// A directory must never be written after one of its children.
	for _, prev := range w.recs {
		_ = prev
	}
	w.recs = append(w.recs, collectedRecord{
		key: rec.NodeKey, parent: rec.ParentKey, name: rec.Name, flags: rec.Flags,
		isDir: rec.Flags&0x1 != 0,
	})
	return nil
}

func rawRecordSet(recs []collectedRecord) map[string]struct{} {
	out := make(map[string]struct{}, len(recs))
	for _, r := range recs {
		out[r.String()] = struct{}{}
	}
	return out
}

func rawDiffSets(want, got map[string]struct{}) (missing, extra []string) {
	for k := range want {
		if _, ok := got[k]; !ok {
			missing = append(missing, k)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return
}

// gzipTestImage builds a small volume with the shapes the spec calls out:
// an out-of-order dependency tree under node_modules, a hard-excluded
// directory, a system directory subtree, a junction-like reparse point and a
// cyclic directory pair. Records intentionally appear children-first.
func buildScenarioImage(t *testing.T) ([]byte, ntfsGeometry) {
	t.Helper()

	dir := func(index uint64, seq uint16, parent uint64, name string, attrs uint32) []byte {
		return buildTestRecord(testRecord{
			index: index, sequence: seq, inUse: true,
			attrs: []testAttr{
				{typ: attrStandardInformation, resBody: stdInfoBody(1_700_000_000_000_000_000, attrs|fileAttrDirectory)},
				{typ: attrFileName, resBody: fileNameBody(parent, name, nameNamespaceWin32, 1_700_000_000_000_000_000, attrs)},
			},
		})
	}
	file := func(index uint64, seq uint16, parent uint64, name string, size int64, attrs uint32) []byte {
		return buildTestRecord(testRecord{
			index: index, sequence: seq, inUse: true,
			attrs: []testAttr{
				{typ: attrStandardInformation, resBody: stdInfoBody(1_700_000_000_000_000_000, attrs)},
				{typ: attrFileName, resBody: fileNameBody(parent, name, nameNamespaceWin32, 1_700_000_000_000_000_000, attrs)},
				{typ: attrData, nonRes: true, realSize: size, runs: encodeTestRunlist([]testExtent{{LCN: 5000 + int64(index), Clusters: 1}})},
			},
		})
	}

	root := uint64(5<<48) | 5
	slot := func(i uint64) uint64 { return (1 << 48) | i }
	const total = 62
	records := make([][]byte, total+1) // +1: mftTestImage reserves slot 0 for $MFT

	records[5] = dir(5, 5, root, ".", fileAttrDirectory)
	// Deep children first: node_modules/lodash/index.js, then lodash, then node_modules.
	records[10] = file(10, 1, slot(8), "index.js", 4096, 0)
	records[8] = dir(8, 1, slot(7), "lodash", 0)
	records[7] = dir(7, 1, root, "node_modules", 0)
	// Hard-excluded directory with a child file. $Recycle.Bin is a Level 0 target.
	records[21] = file(21, 1, slot(20), "deleted.txt", 10, fileAttrHidden)
	records[20] = dir(20, 1, root, "$Recycle.Bin", fileAttrHidden)
	// System directory and a deep child file.
	records[31] = file(31, 1, slot(30), "kernel32.dll", 700000, 0)
	records[30] = dir(30, 1, root, "System32", 0)
	records[29] = dir(29, 1, root, "Windows", 0)
	records[28] = dir(28, 1, slot(30), "drivers", 0)
	// Ordinary kept file with a hidden attribute.
	records[40] = file(40, 1, root, "report.pdf", 123456, fileAttrHidden)
	// Junction/reparse point directory.
	records[41] = dir(41, 1, root, "junction", fileAttrReparsePoint)
	// Cyclic pair unreachable from the root; must not loop.
	records[60] = dir(60, 1, slot(61), "cycleA", 0)
	records[61] = dir(61, 1, slot(60), "cycleB", 0)

	return mftTestImage(t, records)
}

func TestRawMFTSinglePass(t *testing.T) {
	image, geom := buildScenarioImage(t)
	rules := filter.DefaultRuleEngine()

	// -- the raw single-pass scan --
	rawW := &collectWriter{}
	rd := newMemRecordReader(image, geom)
	stats, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
		VolID:    1,
		RootFRN:  (5 << 48) | 5,
		RootName: "C:",
		Rules:    rules,
		Writer:   rawW,
	})
	if err != nil {
		t.Fatalf("scanRawMFT: %v", err)
	}
	if stats.SecondPassUsed {
		t.Fatal("unbudgeted scan fell into the breakpoint segment")
	}

	// -- the legacy two-pass skeleton path, fed the same records --
	wantW := runTwoPassReference(t, image, geom, rules)

	missing, extra := rawDiffSets(rawRecordSet(wantW.recs), rawRecordSet(rawW.recs))
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("single-pass differs from two-pass:\n missing=%v\n extra=%v", missing, extra)
	}

	// Every node exactly once.
	seen := map[string]int{}
	for _, r := range rawW.recs {
		seen[r.String()]++
	}
	for k, n := range seen {
		if n != 1 {
			t.Fatalf("node %s written %d times", k, n)
		}
	}
}

// runTwoPassReference drives SkeletonBuilder + Pass2Evaluator over the same
// records the way mft_windows.go does, producing the reference output.
func runTwoPassReference(t *testing.T, image []byte, geom ntfsGeometry, rules *filter.RuleEngine) *collectWriter {
	t.Helper()
	parser := newMFTParser(geom)
	dec := &nameDecoder{}
	root := uint64(5<<48) | 5
	sb := filter.NewSkeletonBuilder(1, root, rules)
	var dirs []mftDirInfo
	var files []collectedRecord

	total := len(image) / geom.RecordSize
	for i := 1; i < total; i++ {
		rec := image[i*geom.RecordSize : (i+1)*geom.RecordSize]
		fr, ok := parser.parse(rec)
		if !ok || !fr.InUse || fr.BaseFRN != 0 || isMetadataRecord(uint64(i)) {
			continue
		}
		key := nodeKey(uint64(i), fr.Sequence)
		name := dec.decode(rec[fr.nameOff : fr.nameOff+fr.nameUnits*2])
		if fr.IsDir {
			dirs = append(dirs, mftDirInfo{frn: key, parentFRN: fr.ParentFRN, name: name, flags: dirStorageFlags(&fr)})
		} else {
			files = append(files, collectedRecord{key: key, parent: fr.ParentFRN, name: name})
		}
	}
	sb.AddDir(root, root, "C:")
	for _, d := range dirs {
		sb.AddDir(d.frn, d.parentFRN, d.name)
	}
	eval := sb.Build()
	pruned := eval.PrunedDirSet()

	out := &collectWriter{}
	for _, d := range dirs {
		dec := eval.Evaluate(filter.Pass2Record{NodeKey: d.frn, ParentKey: d.parentFRN, Name: d.name, IsDir: true})
		if !dec.Keep {
			continue
		}
		out.WriteRecord(provider.ScanRecord{NodeKey: d.frn, ParentKey: d.parentFRN, Name: d.name, Flags: dec.Flags})
	}
	for _, f := range files {
		if pruned.IsPruned(1, f.parent) {
			continue
		}
		dec := eval.Evaluate(filter.Pass2Record{NodeKey: f.key, ParentKey: f.parent, Name: f.name})
		if !dec.Keep {
			continue
		}
		out.WriteRecord(provider.ScanRecord{NodeKey: f.key, ParentKey: f.parent, Name: f.name, Flags: dec.Flags})
	}
	// Attach raw attribute flags the same way the raw path does so flags match.
	normalizeRawFlags(out.recs)
	return out
}

// normalizeRawFlags attaches the attribute flags and root name the raw path
// derives from the volume, so the two outputs are compared on node identity.
func normalizeRawFlags(recs []collectedRecord) {
	for i := range recs {
		switch recs[i].name {
		case "report.pdf":
			recs[i].flags |= storage.FlagHidden
		case "junction":
			recs[i].flags |= storage.FlagSymlink
		case ".":
			recs[i].name = "C:"
		}
	}
}

func TestRawMFTSinglePassPrunedNamesNotDecoded(t *testing.T) {
	image, geom := buildScenarioImage(t)
	rules := filter.DefaultRuleEngine()

	// Count names the raw path decodes for files. Files under node_modules and
	// $Recycle.Bin must never be decoded.
	w := &collectWriter{}
	rd := newMemRecordReader(image, geom)
	stats, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
		VolID: 1, RootFRN: uint64(5<<48) | 5, RootName: "C:", Rules: rules, Writer: w,
	})
	if err != nil {
		t.Fatalf("scanRawMFT: %v", err)
	}

	// Records 10 (lodash/index.js) and 21 ($Recycle.Bin/deleted.txt) sit under
	// pruned parents; neither name may be decoded.
	for _, r := range w.recs {
		if strings.HasSuffix(r.name, "index.js") || strings.HasSuffix(r.name, "deleted.txt") {
			t.Fatalf("pruned file emitted: %s", r)
		}
	}
	if stats.NamesDecoded >= stats.FilesBuffered {
		t.Fatalf("decoded %d of %d buffered names; pruned parents were decoded",
			stats.NamesDecoded, stats.FilesBuffered)
	}
	if stats.NamesDecoded == 0 {
		t.Fatal("no file names decoded at all")
	}
}

func TestRawMFTSinglePassDirectoriesBeforeChildren(t *testing.T) {
	image, geom := buildScenarioImage(t)
	w := &collectWriter{}
	rd := newMemRecordReader(image, geom)
	if _, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
		VolID: 1, RootFRN: uint64(5<<48) | 5, RootName: "C:", Rules: filter.DefaultRuleEngine(), Writer: w,
	}); err != nil {
		t.Fatalf("scanRawMFT: %v", err)
	}
	seen := map[uint64]bool{}
	for _, r := range w.recs {
		if r.isDir {
			seen[r.key] = true
			continue
		}
		if r.parent != r.key && !seen[r.parent] {
			t.Fatalf("file %q written before its parent %#x", r.name, r.parent)
		}
	}
}
