package desktop

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/query"
)

// TestRedesignWidgetsSVGAndButtonBase verifies every embedded SVG parses cleanly
// with zero unsupported features and ButtonBase widgets register clicks in Tester.
func TestRedesignWidgetsSVGAndButtonBase(t *testing.T) {
	for i, s := range allEmbeddedSVGs() {
		if s == nil {
			t.Fatalf("embedded SVG #%d is nil", i)
		}
		if unsup := s.Unsupported(); len(unsup) > 0 {
			t.Fatalf("embedded SVG #%d has unsupported features: %v", i, unsup)
		}
	}

	var iconClicked, pillClicked, chipClicked, headerClicked bool
	pal := lightPalette()
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(12).Gap(8).Background(pal.window).Children(func() {
			if iconButton(c, svgSettings, "设置", false, pal).Clicked() {
				iconClicked = true
			}
			if statusPill(c, pal.dotReady, false, "索引已就绪 · 100 项", pal.chipBG, pal.textMuted, pal).Clicked() {
				pillClicked = true
			}
			if filterChip(c, svgClock, "最近 7 天", pal).Clicked() {
				chipClicked = true
			}
			if sortColumnHeader(c, "名称", false, false, 120, pal).Clicked() {
				headerClicked = true
			}
		})
	}, 480, 260)
	tester.Frame()

	for _, name := range []string{"设置", "索引已就绪 · 100 项", "最近 7 天", "名称"} {
		if err := tester.Click(name); err != nil {
			t.Fatalf("clicking %q failed: %v", name, err)
		}
		tester.Frame()
	}
	if !iconClicked || !pillClicked || !chipClicked || !headerClicked {
		t.Fatalf("clicked flags = icon:%v pill:%v chip:%v header:%v, want all true",
			iconClicked, pillClicked, chipClicked, headerClicked)
	}
}

// TestRedesignHeaderSortAndFooter verifies the standalone sort row and
// engineering footer jargon are gone, table headers toggle sorting, and row
// actions appear contextually only when a row is selected.
func TestRedesignHeaderSortAndFooter(t *testing.T) {
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "report.pdf", Path: `D:\docs\report.pdf`, Size: 1024},
	}
	app, _, _, _ := newTestAppWithRows(t, rows)
	app.ShowMain()

	tester := ui.NewTester(app.renderView, 1040, 640)
	tester.Frame()

	if tester.HasText("排序:") {
		t.Fatalf("texts = %v, standalone sort row must be removed", tester.Texts())
	}
	if tester.HasText("可浏览: 0 条") {
		t.Fatalf("texts = %v, engineering jargon '可浏览: 0 条' must be removed", tester.Texts())
	}
	hasExactText := func(want string) bool {
		for _, txt := range tester.Texts() {
			if txt == want {
				return true
			}
		}
		return false
	}
	if hasExactText("定位目录") {
		t.Fatalf("texts = %v, row action buttons must not appear when no row is selected", tester.Texts())
	}
	if hasExactText("路径") {
		t.Fatalf("texts = %v, empty table header must be hidden in Home Bento mode", tester.Texts())
	}

	// Enter Search Mode so the 4-column table header appears.
	app.SetQueryInput("report")
	waitForCondition(t, 2*time.Second, func() bool {
		return app.SearchSnapshot().Retained == 1
	})
	tester.Frame()

	readSort := func() (uint8, bool) {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.sortOrder, app.sortDesc
	}

	// Clicking table header "名称" sorts ascending, then descending.
	if err := tester.Click("名称"); err != nil {
		t.Fatalf("click '名称' header failed: %v", err)
	}
	tester.Frame()
	if order, desc := readSort(); order != uint8(query.SortByName) || desc {
		t.Fatalf("after 1st click sort = (%d, %v), want (%d, false)", order, desc, query.SortByName)
	}
	if err := tester.Click("名称"); err != nil {
		t.Fatalf("2nd click '名称' header failed: %v", err)
	}
	tester.Frame()
	if order, desc := readSort(); order != uint8(query.SortByName) || !desc {
		t.Fatalf("after 2nd click sort = (%d, %v), want (%d, true)", order, desc, query.SortByName)
	}

	// Non-relevance sort exposes "恢复相关度".
	if err := tester.Click("恢复相关度"); err != nil {
		t.Fatalf("click '恢复相关度' failed: %v", err)
	}
	tester.Frame()
	if order, desc := readSort(); order != uint8(query.SortByRelevance) || desc {
		t.Fatalf("after reset sort = (%d, %v), want (%d, false)", order, desc, query.SortByRelevance)
	}

	// Selecting a row reveals contextual footer actions.
	app.SelectRow(0)
	tester.Frame()
	if !tester.HasText("打开") || !tester.HasText("定位目录") {
		t.Fatalf("texts = %v, contextual row actions should appear when a row is selected", tester.Texts())
	}
}

// TestRedesignColdStartCardAndCommittedNodes verifies the cold-start card
// renders individual volume badges and surfaces CommittedNodes when > 0.
func TestRedesignColdStartCardAndCommittedNodes(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:       true,
			IndexedNodes:   256364,
			CommittedNodes: 200000,
			CurrentVolume:  `D:\`,
			ElapsedMS:      8200,
			Volumes: []ipc.VolumeScanStatus{
				{Root: `C:\`, Mode: "batch"},
				{Root: `D:\`, Mode: "batch"},
				{Root: `E:\`, Mode: "batch"},
			},
		})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool {
		return app.SearchSnapshot().CommittedNodes == 200000
	})

	tester := renderPresenceTexts(t, app)
	for _, want := range []string{
		"正在为你的电脑建立搜索索引",
		"C: 完成",
		"D: 扫描中",
		"E: 待扫描",
		"已有 200,000 项可立即搜索",
	} {
		if !tester.HasText(want) {
			t.Fatalf("texts = %v, want %q in cold-start card", tester.Texts(), want)
		}
	}

	// When CommittedNodes is 0 (legacy daemon or before first segment), do not fabricate.
	appZero := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:     true,
			IndexedNodes: 15000,
		})
	}, nil)
	appZero.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool {
		return appZero.SearchSnapshot().IndexedNodes == 15000
	})
	testerZero := renderPresenceTexts(t, appZero)
	if testerZero.HasText("可立即搜索") {
		t.Fatalf("texts = %v, must not show searchable committed hint when CommittedNodes == 0", testerZero.Texts())
	}
}

func TestScanProgressFractionAdvancesMonotonically(t *testing.T) {
	vols := []ipc.VolumeScanStatus{
		{Root: `C:\`, Mode: "batch"},
		{Root: `D:\`, Mode: "batch"},
		{Root: `E:\`, Mode: "batch"},
	}
	s0 := scanProgressFraction(SearchSnapshot{Volumes: vols, CurrentVolume: `C:\`, IndexedNodes: 0})
	s1 := scanProgressFraction(SearchSnapshot{Volumes: vols, CurrentVolume: `C:\`, IndexedNodes: 150000})
	s2 := scanProgressFraction(SearchSnapshot{Volumes: vols, CurrentVolume: `C:\`, IndexedNodes: 900000})
	s3 := scanProgressFraction(SearchSnapshot{Volumes: vols, CurrentVolume: `D:\`, IndexedNodes: 950000})
	s4 := scanProgressFraction(SearchSnapshot{Volumes: vols, CurrentVolume: `E:\`, IndexedNodes: 1200000})

	if s0 < 0.08 || s4 > 0.95 {
		t.Fatalf("bounds violated: s0=%.3f s4=%.3f, want in [0.08, 0.95]", s0, s4)
	}
	if !(s0 < s1 && s1 < s2 && s2 < s3 && s3 < s4) {
		t.Fatalf("progress not strictly advancing: %.3f -> %.3f -> %.3f -> %.3f -> %.3f", s0, s1, s2, s3, s4)
	}
}

// TestRedesignReadyChipsTriggerQuery verifies the ready empty state offers
// clickable quick-filter chips that populate the search box and trigger search.
func TestRedesignReadyChipsTriggerQuery(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 505869})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	tester := renderPresenceTexts(t, app)
	for _, chip := range []string{"PDF 文档", "最近 7 天", "大于 10MB"} {
		if !tester.HasText(chip) {
			t.Fatalf("texts = %v, want quick-filter chip %q", tester.Texts(), chip)
		}
	}
	if err := tester.Click("最近 7 天"); err != nil {
		t.Fatalf("click quick-filter chip failed: %v", err)
	}
	tester.Frame()
	waitForCondition(t, 2*time.Second, func() bool {
		return app.SearchSnapshot().QueryText == "dm:7d"
	})
}

// TestRedesignVisualDump writes rendered light/dark frames to XIFT_UI_DUMP_DIR
// when the env var is set, enabling visual inspection without affecting CI.
func TestRedesignVisualDump(t *testing.T) {
	dir := os.Getenv("XIFT_UI_DUMP_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	save := func(name string, tt *ui.Tester) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
	}

	// 1. Cold-start card (Light)
	appCold := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:       true,
			IndexedNodes:   256364,
			CommittedNodes: 200000,
			CurrentVolume:  `C:\`,
			ElapsedMS:      8200,
			Volumes: []ipc.VolumeScanStatus{
				{Root: `C:\`, Mode: "batch"},
				{Root: `D:\`, Mode: "batch"},
				{Root: `E:\`, Mode: "batch"},
			},
		})
	}, nil)
	appCold.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return appCold.SearchSnapshot().CommittedNodes == 200000 })
	ttCold := ui.NewTesterWith(appCold.renderView, 1080, 680, ui.TesterOptions{Dark: false})
	ttCold.Frame()
	save("cold_start_light.png", ttCold)

	// 2. Ready Bento Home (Light & Dark)
	appReady := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:     false,
			Done:         true,
			IndexedNodes: 841904,
			Volumes: []ipc.VolumeScanStatus{
				{Root: `C:\`, Mode: "batch"},
				{Root: `D:\`, Mode: "batch"},
				{Root: `E:\`, Mode: "batch"},
			},
		})
	}, nil)
	appReady.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return appReady.SearchSnapshot().IndexDone })
	ttReadyLight := ui.NewTesterWith(appReady.renderView, 1080, 680, ui.TesterOptions{Dark: false})
	ttReadyLight.Frame()
	save("ready_light.png", ttReadyLight)

	ttReady := ui.NewTesterWith(appReady.renderView, 1080, 680, ui.TesterOptions{Dark: true})
	ttReady.Frame()
	save("ready_dark.png", ttReady)

	// 3. Search results with selection + preview (Light)
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "Q4_架构评审报告.pdf", Path: `D:\work\reports\Q4_架构评审报告.pdf`, Size: 2457600, ModTime: time.Now().Add(-2 * time.Hour).Unix()},
		{NodeID: 2, Name: "xift_ui_redesign_spec.md", Path: `D:\code\github\XiftSpec\openspec\changes\xift_ui_redesign_spec.md`, Size: 18432, ModTime: time.Now().Add(-24 * time.Hour).Unix()},
		{NodeID: 3, Name: "assets_icons_pack.zip", Path: `E:\design\assets_icons_pack.zip`, Size: 15728640, ModTime: time.Now().Add(-72 * time.Hour).Unix()},
	}
	appRes, _, _, _ := newTestAppWithRows(t, rows)
	appRes.ShowMain()
	appRes.SetQueryInput("报告")
	waitForCondition(t, 2*time.Second, func() bool { return appRes.SearchSnapshot().Retained == 3 })
	appRes.SelectRow(0)
	appRes.TogglePreview()
	ttRes := ui.NewTesterWith(appRes.renderView, 1080, 680, ui.TesterOptions{Dark: false})
	ttRes.Frame()
	save("results_light.png", ttRes)
}
