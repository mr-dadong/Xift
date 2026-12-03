package windows

import (
	"context"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
)

// budgetScenario builds a volume with dirs and files spread across the record
// space so the budget breakpoint lands in the middle, and a few files after it.
func budgetScenario(t *testing.T) ([]byte, ntfsGeometry, uint64) {
	t.Helper()
	const total = 600
	root := uint64(5<<48) | 5
	records := make([][]byte, total+1)
	records[5] = buildTestRecord(testRecord{
		index: 5, sequence: 5, inUse: true,
		attrs: []testAttr{
			{typ: attrStandardInformation, resBody: stdInfoBody(0, fileAttrDirectory)},
			{typ: attrFileName, resBody: fileNameBody(root, ".", nameNamespaceWin32, 0, fileAttrDirectory)},
		},
	})
	// One directory every 50 records so the second segment still sees dirs.
	for i := uint64(7); i <= total; i++ {
		parent := root
		if i%50 == 0 {
			records[i] = buildTestRecord(testRecord{
				index: i, sequence: 1, inUse: true,
				attrs: []testAttr{
					{typ: attrStandardInformation, resBody: stdInfoBody(int64(i), fileAttrDirectory)},
					{typ: attrFileName, resBody: fileNameBody(root, "d"+itoa(i), nameNamespaceWin32, int64(i), fileAttrDirectory)},
				},
			})
			continue
		}
		if i%50 == 10 {
			parent = (1 << 48) | (i - 10)
		}
		records[i] = buildTestRecord(testRecord{
			index: i, sequence: 1, inUse: true,
			attrs: []testAttr{
				{typ: attrStandardInformation, resBody: stdInfoBody(int64(i), 0)},
				{typ: attrFileName, resBody: fileNameBody(parent, "f"+itoa(i)+".dat", nameNamespaceWin32, int64(i), 0)},
				{typ: attrData, nonRes: true, realSize: int64(i), runs: encodeTestRunlist([]testExtent{{LCN: int64(i) * 2, Clusters: 1}})},
			},
		})
	}
	return buildTestMFT(records), ntfsGeometry{SectorSize: testSectorSize, ClusterSize: testClusterSize, RecordSize: testRecordSize, MFTStartLCN: 4}, root
}

func TestRawMFTBudget(t *testing.T) {
	image, geom, root := budgetScenario(t)
	rules := filter.DefaultRuleEngine()

	t.Run("bounded budget re-reads only from the breakpoint", func(t *testing.T) {
		// Unlimited reference run.
		ref := newMemRecordReader(image, geom)
		refW := &collectWriter{}
		refStats, err := scanRawMFT(context.Background(), ref, geom, rawMFTConfig{
			VolID: 1, RootFRN: root, RootName: "C:", Rules: rules, Writer: refW,
		})
		if err != nil {
			t.Fatalf("reference scan: %v", err)
		}
		if refStats.SecondPassUsed {
			t.Fatal("default budget triggered the breakpoint segment")
		}

		// Small budget: the breakpoint segment must kick in.
		limited := newMemRecordReader(image, geom)
		limW := &collectWriter{}
		stats, err := scanRawMFT(context.Background(), limited, geom, rawMFTConfig{
			VolID: 1, RootFRN: root, RootName: "C:", Rules: rules, Writer: limW,
			Budget: 8 << 10,
		})
		if err != nil {
			t.Fatalf("budgeted scan: %v", err)
		}
		if !stats.SecondPassUsed {
			t.Fatal("budget did not trigger the breakpoint segment")
		}
		if stats.BufferBytes > 8<<10 {
			t.Fatalf("buffer used %d bytes over the %d budget", stats.BufferBytes, 8<<10)
		}

		// Records before the breakpoint are read exactly once.
		for i := uint64(0); i < stats.SecondPassStart; i++ {
			if n := limited.reads[i]; n != 1 {
				t.Fatalf("record %d read %d times before breakpoint %d", i, n, stats.SecondPassStart)
			}
		}
		// Records at/after the breakpoint are read twice (once per segment).
		if n := limited.reads[stats.SecondPassStart]; n != 2 {
			t.Fatalf("breakpoint record read %d times, want 2", n)
		}

		// Same output, each node once.
		missing, extra := rawDiffSets(rawRecordSet(refW.recs), rawRecordSet(limW.recs))
		if len(missing) > 0 || len(extra) > 0 {
			t.Fatalf("budgeted scan differs:\n missing=%v\n extra=%v", missing, extra)
		}
		seen := map[string]int{}
		for _, r := range limW.recs {
			seen[r.String()]++
		}
		for k, n := range seen {
			if n != 1 {
				t.Fatalf("node %s written %d times", k, n)
			}
		}
		if stats.FilesStreamed == 0 {
			t.Fatal("second segment streamed no files")
		}
	})

	t.Run("breakpoint on a dir or final record still converges", func(t *testing.T) {
		for _, budget := range []int64{0, 1, 40, 41, 200, 400, 8 << 20} {
			ref := newMemRecordReader(image, geom)
			refW := &collectWriter{}
			if _, err := scanRawMFT(context.Background(), ref, geom, rawMFTConfig{
				VolID: 1, RootFRN: root, RootName: "C:", Rules: rules, Writer: refW, Budget: 1 << 30,
			}); err != nil {
				t.Fatalf("budget %d reference: %v", budget, err)
			}
			rd := newMemRecordReader(image, geom)
			w := &collectWriter{}
			stats, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
				VolID: 1, RootFRN: root, RootName: "C:", Rules: rules, Writer: w, Budget: budget,
			})
			if err != nil {
				t.Fatalf("budget %d: %v", budget, err)
			}
			if stats.BufferBytes > budget && budget > 0 {
				t.Fatalf("budget %d: buffered %d bytes", budget, stats.BufferBytes)
			}
			missing, extra := rawDiffSets(rawRecordSet(refW.recs), rawRecordSet(w.recs))
			if len(missing) > 0 || len(extra) > 0 {
				t.Fatalf("budget %d differs:\n missing=%v\n extra=%v", budget, missing, extra)
			}
		}
	})
}

// TestRawMFTBudgetSingleRecordVolume covers the degenerate case: the breakpoint
// is the last record, so the second segment is empty.
func TestRawMFTBudgetSingleRecordVolume(t *testing.T) {
	root := uint64(5<<48) | 5
	records := make([][]byte, 21)
	records[5] = buildTestRecord(testRecord{
		index: 5, sequence: 5, inUse: true,
		attrs: []testAttr{
			{typ: attrStandardInformation, resBody: stdInfoBody(0, fileAttrDirectory)},
			{typ: attrFileName, resBody: fileNameBody(root, ".", nameNamespaceWin32, 0, fileAttrDirectory)},
		},
	})
	// Record 20: past the 0..15 NTFS metadata reservation.
	records[20] = buildTestRecord(testRecord{
		index: 20, sequence: 1, inUse: true,
		attrs: []testAttr{
			{typ: attrStandardInformation, resBody: stdInfoBody(1, 0)},
			{typ: attrFileName, resBody: fileNameBody(root, "only.txt", nameNamespaceWin32, 1, 0)},
		},
	})
	image := buildTestMFT(records)
	geom := ntfsGeometry{SectorSize: testSectorSize, ClusterSize: testClusterSize, RecordSize: testRecordSize, MFTStartLCN: 4}
	rd := newMemRecordReader(image, geom)
	w := &collectWriter{}
	stats, err := scanRawMFT(context.Background(), rd, geom, rawMFTConfig{
		VolID: 1, RootFRN: root, RootName: "C:", Rules: filter.DefaultRuleEngine(), Writer: w, Budget: 1,
	})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !stats.SecondPassUsed || stats.SecondPassStart != 20 {
		t.Fatalf("breakpoint = %d used=%v, want record 20", stats.SecondPassStart, stats.SecondPassUsed)
	}
	found := false
	for _, r := range w.recs {
		if r.name == "only.txt" {
			found = true
		}
	}
	if !found {
		t.Fatal("the single file was lost across the breakpoint")
	}
}
