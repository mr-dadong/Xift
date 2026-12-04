package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mr-dadong/Xift/internal/indexprogress"
)

func newFastBuildApp(t *testing.T) *App {
	t.Helper()
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		Dial:  dialUnavailable,
	})
	t.Cleanup(func() { app.Quit() })
	return app
}

// TestFastIndexCardShowsPublishedProgress verifies the elevated build's
// republished counters reach the card: per-volume chips, node count and elapsed
// time, exactly like the daemon-driven first scan.
func TestFastIndexCardShowsPublishedProgress(t *testing.T) {
	app := newFastBuildApp(t)
	app.ShowMain()
	app.SetFastIndexState(true, "")
	app.SetFastIndexProgress(&indexprogress.Progress{
		Phase:         indexprogress.PhaseScanning,
		CurrentVolume: `D:\`,
		IndexedNodes:  331240,
		ElapsedMS:     12345,
		Volumes: []indexprogress.Volume{
			{Root: `C:\`, State: indexprogress.VolumeDone},
			{Root: `D:\`, State: indexprogress.VolumeScanning},
			{Root: `E:\`, State: indexprogress.VolumePending},
		},
	})

	tester := ui.NewTester(app.renderView, 900, 560)
	tester.Frame()
	for _, want := range []string{
		"极速 MFT 索引建立中",
		`当前: D:\`,
		"C: 完成",
		"D: 扫描中",
		"E: 待扫描",
		"已收录 331,240 项 · 已用 12 秒",
		"正在建立索引 · 卷 2/3 · 331,240 项 · 已用 12 秒",
	} {
		if !tester.HasText(want) {
			t.Fatalf("texts = %v, want %q on the fast-build card", tester.Texts(), want)
		}
	}
}

// TestFastIndexCardFallsBackWithoutProgress verifies an older binary (no
// --progress-file support) still gets the indeterminate card, not empty space.
func TestFastIndexCardFallsBackWithoutProgress(t *testing.T) {
	app := newFastBuildApp(t)
	app.ShowMain()
	app.SetFastIndexState(true, "")
	app.SetFastIndexProgress(nil)

	tester := ui.NewTester(app.renderView, 900, 560)
	tester.Frame()
	if !tester.HasText("极速 MFT 索引建立中") {
		t.Fatalf("texts = %v, want the indeterminate fast-build card", tester.Texts())
	}
	if tester.HasText("已收录") {
		t.Fatalf("texts = %v, must not invent counters without a progress snapshot", tester.Texts())
	}
}

// TestFastIndexCardIgnoresFinishedSnapshot verifies a done/failed snapshot does
// not keep drawing a scan in flight (the daemon takes over next frame).
func TestFastIndexCardIgnoresFinishedSnapshot(t *testing.T) {
	app := newFastBuildApp(t)
	app.ShowMain()
	app.SetFastIndexState(true, "")
	app.SetFastIndexProgress(&indexprogress.Progress{
		Phase:        indexprogress.PhaseDone,
		IndexedNodes: 500,
		Volumes:      []indexprogress.Volume{{Root: `C:\`, State: indexprogress.VolumeDone}},
	})

	tester := ui.NewTester(app.renderView, 900, 560)
	tester.Frame()
	if tester.HasText("已收录") {
		t.Fatalf("texts = %v, want no live counters once the build reported done", tester.Texts())
	}
}

// TestFastProgressViewZerosOutAfterCompletion covers the adapter directly.
func TestFastProgressViewZerosOutAfterCompletion(t *testing.T) {
	if _, ok := fastProgressView(nil); ok {
		t.Fatal("nil progress produced a view")
	}
	if _, ok := fastProgressView(&indexprogress.Progress{}); ok {
		t.Fatal("empty progress produced a view")
	}
	view, ok := fastProgressView(&indexprogress.Progress{
		Phase:         indexprogress.PhaseScanning,
		CurrentVolume: `D:\`,
		IndexedNodes:  42,
		ElapsedMS:     2000,
		Volumes:       []indexprogress.Volume{{Root: `C:\`}, {Root: `D:\`}},
	})
	if !ok {
		t.Fatal("scanning progress produced no view")
	}
	if view.CurrentVolume != `D:\` || view.IndexedNodes != 42 || view.ElapsedMS != 2000 || len(view.Volumes) != 2 {
		t.Fatalf("view = %+v, want the published fields carried through", view)
	}
}
