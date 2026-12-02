package desktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// rowBackgroundColor samples one pixel of a result row to assert which
// background it paints. It picks the empty stretch right of the path column
// at the row's vertical center, clear of text glyphs, icons and the accent
// bar, and settles the background's color transition before reading.
func rowBackgroundColor(tt *ui.Tester, rowRect ui.Rect) ui.Color {
	tt.Advance(200 * time.Millisecond)
	img := tt.Image()
	x := 700
	y := int(rowRect.Y + rowRect.H/2)
	c := img.RGBAAt(x, y)
	return ui.RGBA(c.R, c.G, c.B, 1)
}

// resultRowRect locates the rectangle of the row showing name.
func resultRowRect(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	rect, ok := tt.Find(name)
	if !ok {
		t.Fatalf("row %q not found on screen, texts=%v", name, tt.Texts())
	}
	return rect
}

// newHoverTestApp builds an app rendering two result rows in the dark
// appearance, with the rows already fetched and painted.
func newHoverTestApp(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "报告_1.pdf", Path: `C:\docs\报告_1.pdf`},
		{NodeID: 2, Name: "报告_2.pdf", Path: `C:\docs\报告_2.pdf`},
	}
	app, _, _, _ := newTestAppWithRows(t, rows)
	app.SetThemeMode(settings.ThemeDark)
	app.ShowMain()
	app.SetQueryInput("报告")
	tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{Dark: true})
	tt.Frame()
	waitForCondition(t, 2*time.Second, func() bool {
		return len(app.SearchSnapshot().Rows) == 2
	})
	tt.Frame()
	return app, tt
}

func TestResultRowShowsHoverBackground(t *testing.T) {
	app, tt := newHoverTestApp(t)

	app.ClearSelection()
	tt.Frame()

	// Row 2 paints the plain list face before the pointer arrives.
	row2 := resultRowRect(t, tt, "报告_2.pdf")
	if got := rowBackgroundColor(tt, row2); got != darkPalette().panel {
		t.Fatalf("idle row 2 background = %v, want panel %v", got, darkPalette().panel)
	}

	// Hover over row 2's name: the row paints the hover color.
	cx, cy := row2.X+row2.W/2, row2.Y+row2.H/2
	tt.Move(cx, cy)
	tt.Frame()
	if got := rowBackgroundColor(tt, row2); got != darkPalette().rowHover {
		t.Fatalf("hovered row 2 background = %v, want rowHover %v", got, darkPalette().rowHover)
	}

	// Moving the pointer away restores the plain face of row 2.
	tt.Move(10, 10)
	tt.Frame()
	if got := rowBackgroundColor(tt, row2); got != darkPalette().panel {
		t.Fatalf("row 2 background after pointer left = %v, want panel %v", got, darkPalette().panel)
	}
}

func TestResultRowHoverDoesNotOverrideSelection(t *testing.T) {
	app, tt := newHoverTestApp(t)

	app.SelectRow(0)
	tt.Frame()

	row1 := resultRowRect(t, tt, "报告_1.pdf")
	tt.Move(row1.X+row1.W/2, row1.Y+row1.H/2)
	tt.Frame()
	if got := rowBackgroundColor(tt, row1); got != darkPalette().rowSelected {
		t.Fatalf("selected hovered row 1 background = %v, want rowSelected %v", got, darkPalette().rowSelected)
	}
}
