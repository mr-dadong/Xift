package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// cornerColor reads one pixel as an opaque color.
func cornerColor(tt *ui.Tester, fx, fy float64) ui.Color {
	img := tt.Image()
	b := img.Bounds()
	x := b.Min.X + int(float64(b.Dx()-1)*fx)
	y := b.Min.Y + int(float64(b.Dy()-1)*fy)
	c := img.RGBAAt(x, y)
	return ui.RGBA(c.R, c.G, c.B, 1)
}

// TestMainWindowFollowsPalette proves the result list paints the palette the
// current appearance selected instead of a hard-coded dark face.
func TestMainWindowFollowsPalette(t *testing.T) {
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "报告.pdf", Path: `C:\docs\报告.pdf`},
	}
	render := func(dark bool) ui.Color {
		app, _, _, _ := newTestAppWithRows(t, rows)
		app.ShowMain()
		tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{Dark: dark})
		tt.Frame()
		return cornerColor(tt, 0.5, 0.99)
	}
	darkBG := render(true)
	lightBG := render(false)
	if darkBG != darkPalette().window {
		t.Errorf("dark window pixel = %v, want %v", darkBG, darkPalette().window)
	}
	if lightBG != lightPalette().window {
		t.Errorf("light window pixel = %v, want %v", lightBG, lightPalette().window)
	}
}

// TestDesktopViewsHaveNoColorLiterals keeps the palette the only place colors
// are defined, so a new literal cannot drift from it unnoticed.
func TestDesktopViewsHaveNoColorLiterals(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var offenders []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name == "theme.go" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "ui.Hex(") || strings.Contains(line, "ui.RGBA(") {
				offenders = append(offenders, fmt.Sprintf("%s:%d", name, i+1))
			}
		}
	}
	if len(offenders) > 0 {
		t.Errorf("color literals outside theme.go: %v", offenders)
	}
}

// TestSettingsModalSharesThePalette proves the dialog panel, not just the
// window behind it, repaints with the appearance.
func TestSettingsModalSharesThePalette(t *testing.T) {
	app, _, _, _ := newTestAppWithRows(t, nil)
	app.ShowMain()
	app.ToggleSettings()

	tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{Dark: true})
	tt.Frame()
	// Center of the dialog, clear of its nav column and content rows.
	if got := cornerColor(tt, 0.5, 0.5); got != darkPalette().panel {
		t.Errorf("dark dialog center = %v, want panel %v", got, darkPalette().panel)
	}

	tt.SetDark(false)
	app.SetThemeMode(settings.ThemeLight)
	tt.Frame()
	if got := cornerColor(tt, 0.5, 0.5); got != lightPalette().panel {
		t.Errorf("light dialog center = %v, want panel %v", got, lightPalette().panel)
	}
}
