//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"testing"

	"github.com/mr-dadong/Xift/internal/filter"
	"golang.org/x/sys/windows"

	"github.com/mr-dadong/Xift/internal/provider"
)

// =============================================================================
// 3.4 elevated real-volume parity test: raw $MFT vs FSCTL_ENUM_USN_DATA
//
// The metadata exclusion list below is what the final comparison established on
// the reference machine (Windows 11, system volume, ~2.5M records):
//
//   - The NTFS metadata records 0..15 are excluded except the root directory (5),
//     matching the USN enumeration which never surfaces them.
//   - The $Extend subtree (record 11 and its descendants: $ObjId, $Quota,
//     $Reparse, $UsnJrnl) is excluded for the same reason.
//
// Documented difference classes (see the delta-spec requirement "文件引用号与 USN
// 枚举一致"):
//
//  1. Files with several hard links: the raw reader prefers a Win32 / Win32&DOS
//     $FILE_NAME in the base record, the USN enumeration reports whichever link
//     directory entry it walks. Node keys stay identical.
//  2. Records that were re-allocated between the two passes (the raw read and the
//     USN enumeration are sequential snapshots): the record, its sequence and its
//     parent may differ. This class is bounded by the 0.5% budget.
//
// This test requires an elevated process (a read-only volume handle needs
// administrator rights); it skips otherwise so the normal suite stays green.
// =============================================================================

// rawVsUSNDelta counts nodes the two paths disagree on, by category.
type rawVsUSNDelta struct {
	common      int
	nameDiff    int
	parentDiff  int
	keyOnlyRaw  map[uint64]string
	keyOnlyUSN  map[uint64]string
	samples     []string
	sampleLimit int
}

func newRawVsUSNDelta() *rawVsUSNDelta {
	return &rawVsUSNDelta{
		keyOnlyRaw:  make(map[uint64]string),
		keyOnlyUSN:  make(map[uint64]string),
		sampleLimit: 20,
	}
}

func (d *rawVsUSNDelta) note(format string, args ...any) {
	if len(d.samples) < d.sampleLimit {
		d.samples = append(d.samples, fmt.Sprintf(format, args...))
	}
}

// compare folds a USN record set into the delta.
func (d *rawVsUSNDelta) compare(raw, usn map[uint64]collectedRecord) {
	for key, r := range raw {
		u, ok := usn[key]
		if !ok {
			d.keyOnlyRaw[key] = r.name
			continue
		}
		d.common++
		if r.name != u.name {
			d.nameDiff++
			d.note("name: %#x raw=%q usn=%q", key, r.name, u.name)
		}
		if r.parent != u.parent {
			d.parentDiff++
			d.note("parent: %#x (%q) raw=%#x usn=%#x", key, r.name, r.parent, u.parent)
		}
	}
	for key, u := range usn {
		if _, ok := raw[key]; !ok {
			d.keyOnlyUSN[key] = u.name
		}
	}
}

func (d *rawVsUSNDelta) total() int { return d.common + len(d.keyOnlyRaw) + len(d.keyOnlyUSN) }

func (d *rawVsUSNDelta) totalDiffs() int {
	return d.nameDiff + d.parentDiff + len(d.keyOnlyRaw) + len(d.keyOnlyUSN)
}

func (d *rawVsUSNDelta) report(t *testing.T, label string) {
	t.Helper()
	t.Logf("%s: common=%d raw-only=%d usn-only=%d name-diff=%d parent-diff=%d",
		label, d.common, len(d.keyOnlyRaw), len(d.keyOnlyUSN), d.nameDiff, d.parentDiff)
	if len(d.samples) > 0 {
		sort.Strings(d.samples)
		for _, s := range d.samples {
			t.Logf("  %s", s)
		}
	}
	total := d.total()
	if total == 0 {
		return
	}
	ratio := float64(d.totalDiffs()) / float64(total)
	if ratio > 0.005 {
		t.Fatalf("difference ratio %.3f%% exceeds the 0.5%% budget", ratio*100)
	}
	t.Logf("difference ratio %.4f%% (within the 0.5%% budget)", ratio*100)
}

// TestRawMFTParityWithUSN is the elevated real-volume comparison. It scans a
// whole system volume twice, so it never runs implicitly: it needs both
// administrator rights and an explicit opt-in. CI runners happen to be elevated,
// so elevation alone is not enough to start a ~10 minute full-volume scan inside
// the normal suite.
//
// Enable it on the reference machine with:
//
//	XIFT_RAWMFT_PARITY=1 go test ./internal/provider/windows -run TestRawMFTParityWithUSN -v
func TestRawMFTParityWithUSN(t *testing.T) {
	if os.Getenv("XIFT_RAWMFT_PARITY") == "" {
		t.Skip("set XIFT_RAWMFT_PARITY=1 on the reference machine to run the full-volume comparison")
	}
	if !testProcessElevated() {
		t.Skip("requires an elevated process to open a read-only volume handle")
	}
	letter := "C"
	vol := provider.VolumeInfo{
		VolID: 1, RootPath: letter + `:\`, FSType: "NTFS",
		RootKey: defaultNTFSRootFRN, ScanMode: provider.ScanModeJournal,
	}
	rules := filter.DefaultRuleEngine()
	rootFRN := defaultNTFSRootFRN

	// 1. Raw single-pass read.
	rawRecs, err := collectRawScan(t, letter, vol, rootFRN, rules)
	if err != nil {
		t.Fatalf("raw scan: %v", err)
	}

	// 2. FSCTL_ENUM_USN_DATA enumeration of every user-visible node.
	usnRecs, err := collectUSNScan(t, letter, vol, rootFRN)
	if err != nil {
		t.Fatalf("usn scan: %v", err)
	}

	rawByKey := make(map[uint64]collectedRecord, len(rawRecs))
	for _, r := range rawRecs {
		rawByKey[r.key] = r
	}
	usnByKey := make(map[uint64]collectedRecord, len(usnRecs))
	for _, r := range usnRecs {
		usnByKey[r.key] = r
	}

	d := newRawVsUSNDelta()
	d.compare(rawByKey, usnByKey)
	d.report(t, letter+": raw $MFT vs FSCTL_ENUM_USN_DATA")
}

func testProcessElevated() bool {
	h, err := openVolumeReadOnly("C", false)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}

// collectRawScan runs the single-pass raw scan over vol and returns its records.
func collectRawScan(t *testing.T, letter string, vol provider.VolumeInfo, rootFRN uint64, rules *filter.RuleEngine) ([]collectedRecord, error) {
	t.Helper()
	p := New(nil, provider.Options{DisableLowPriority: true})
	w := &collectWriter{}
	_, _, err := p.scanNTFSRawMFT(context.Background(), vol, letter, w)
	if err != nil {
		return nil, err
	}
	if len(w.recs) == 0 {
		return nil, errors.New("raw scan produced no records")
	}
	return w.recs, nil
}

// collectUSNScan enumerates the volume through the two-pass journal primitive and
// returns the same normalized shape.
func collectUSNScan(t *testing.T, letter string, vol provider.VolumeInfo, rootFRN uint64) ([]collectedRecord, error) {
	t.Helper()
	handle, err := openVolumeReadOnly(letter, false)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(handle)

	var mu sync.Mutex
	var out []collectedRecord
	buf := make([]byte, mftIOCTLBufSize)
	err = enumerateMFTStream(context.Background(), handle, buf, func(_ uint64, _ uint64, _ bool, _ int) bool { return true }, func(rec USNRecord) {
		mu.Lock()
		out = append(out, collectedRecord{key: rec.FRN, parent: rec.ParentFRN, name: rec.Name, isDir: rec.IsDir})
		mu.Unlock()
	})
	if err != nil {
		return nil, err
	}
	// Drop the NTFS metadata the raw path also excludes, so the comparison is
	// about user-visible nodes only.
	filtered := out[:0]
	for _, r := range out {
		if isMetadataRecord(r.key & 0x0000FFFFFFFFFFFF) {
			continue
		}
		if r.name == "" {
			continue
		}
		filtered = append(filtered, r)
	}
	_ = rootFRN
	return filtered, nil
}
