package sdk

import (
	"testing"
)

func TestRecentFilesTruncatedOnLimit(t *testing.T) {
	page := recentPage{retained: 400, total: 400}
	for i := 0; i < 10; i++ {
		page.rows = append(page.rows, FileRow{Path: "C:/repo/src/f.go", Name: "f.go"})
	}
	rows, total, truncated, err := backfillRecent(10, maxRecentScan, "src", func(int, int) (recentPage, error) {
		return page, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 10 || total != 10 {
		t.Fatalf("rows/total = %d/%d, want 10/10", len(rows), total)
	}
	if !truncated {
		t.Fatal("Truncated = false although 400 retained rows were left unscanned")
	}
}

func TestRecentFilesContinuesAfterTruncatedPage(t *testing.T) {
	calls := 0
	pages := []recentPage{
		{retained: 400, total: 400, truncated: true},
		{retained: 205, total: 400},
	}
	for i := 0; i < 200; i++ {
		pages[0].rows = append(pages[0].rows, FileRow{Path: "C:/repo/othersrc/x.go", Name: "x.go"})
	}
	for i := 0; i < 5; i++ {
		pages[1].rows = append(pages[1].rows, FileRow{Path: "C:/repo/src/good.go", Name: "good.go"})
	}
	rows, total, truncated, err := backfillRecent(10, maxRecentScan, "src", func(int, int) (recentPage, error) {
		page := pages[calls]
		calls++
		return page, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("page fetches = %d, want 2", calls)
	}
	if len(rows) != 5 || total != 5 {
		t.Fatalf("rows/total = %d/%d, want 5/5", len(rows), total)
	}
	if !truncated {
		t.Fatal("Truncated = false although the daemon reported a truncated page")
	}
}
