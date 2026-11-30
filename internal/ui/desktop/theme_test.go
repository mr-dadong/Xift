package desktop

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// relativeLuminance follows WCAG 2.x for an opaque sRGB color.
func relativeLuminance(c ui.Color) float64 {
	lin := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func contrastRatio(a, b ui.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func TestDarkPaletteKeepsExistingColors(t *testing.T) {
	p := darkPalette()
	checks := []struct {
		name string
		got  ui.Color
		want string
	}{
		{"window", p.window, "#16181d"},
		{"rowAlt", p.rowAlt, "#1a1d24"},
		{"rowSelected", p.rowSelected, "#264f78"},
		{"header", p.header, "#1f232c"},
		{"text", p.text, "#f3f4f6"},
		{"textMuted", p.textMuted, "#9ca3af"},
		{"textBody", p.textBody, "#d1d5db"},
		{"textFaint", p.textFaint, "#6b7280"},
		{"accent", p.accent, "#93c5fd"},
		{"banner", p.banner, "#1e293b"},
		{"warnBG", p.warnBG, "#3b2a14"},
		{"warnText", p.warnText, "#fcd34d"},
		{"errorText", p.errorText, "#fca5a5"},
		{"errorBG", p.errorBG, "#3a1c20"},
		{"okText", p.okText, "#86efac"},
		{"panel", p.panel, "#1b1e25"},
		{"panelEdge", p.panelEdge, "#2c313b"},
		{"navHover", p.navHover, "#21252d"},
		{"input", p.input, "#12151b"},
		{"button", p.button, "#262b34"},
		{"preview", p.preview, "#11141b"},
		{"previewText", p.previewText, "#e5e7eb"},
		{"hitText", p.hitText, "#fde047"},
		{"hitBG", p.hitBG, "#422006"},
	}
	for _, c := range checks {
		if want := ui.Hex(c.want); c.got != want {
			t.Errorf("%s = %v, want %s", c.name, c.got, c.want)
		}
	}
}

func TestPalettesKeepTextReadable(t *testing.T) {
	for name, p := range map[string]palette{"dark": darkPalette(), "light": lightPalette()} {
		for _, pair := range []struct {
			label string
			fg    ui.Color
			bg    ui.Color
		}{
			{"text on window", p.text, p.window},
			{"muted on window", p.textMuted, p.window},
			{"body on rowAlt", p.textBody, p.rowAlt},
			{"selected text on selected", p.selectedText, p.rowSelected},
			{"hit text on hit bg", p.hitText, p.hitBG},
		} {
			if got := contrastRatio(pair.fg, pair.bg); got < 4.5 {
				t.Errorf("%s: %s contrast %.2f, want >= 4.5", name, pair.label, got)
			}
		}
	}
}

func TestPaletteForFollowsMode(t *testing.T) {
	cases := []struct {
		mode       string
		systemDark bool
		wantDark   bool
	}{
		{"system", true, true},
		{"system", false, false},
		{"light", true, false},
		{"light", false, false},
		{"dark", true, true},
		{"dark", false, true},
	}
	for _, c := range cases {
		if got := paletteFor(c.mode, c.systemDark).dark; got != c.wantDark {
			t.Errorf("paletteFor(%q, systemDark=%v).dark = %v, want %v", c.mode, c.systemDark, got, c.wantDark)
		}
	}
}

func TestPaletteToMyGoTheme(t *testing.T) {
	for _, p := range []palette{darkPalette(), lightPalette()} {
		th := p.toMyGoTheme(ui.Preferences{})
		if th.Background != p.window {
			t.Errorf("Background = %v, want %v", th.Background, p.window)
		}
		if th.Text != p.text {
			t.Errorf("Text = %v, want %v", th.Text, p.text)
		}
		if th.Surface != p.button {
			t.Errorf("Surface = %v, want button %v", th.Surface, p.button)
		}
		if th.Border != p.panelEdge {
			t.Errorf("Border = %v, want %v", th.Border, p.panelEdge)
		}
		if th.Dark != p.dark {
			t.Errorf("Dark = %v, want %v", th.Dark, p.dark)
		}
	}
}

func TestLightPaletteUsesLightFaces(t *testing.T) {
	p := lightPalette()
	if p.dark {
		t.Fatal("lightPalette reports dark")
	}
	if relativeLuminance(p.window) <= relativeLuminance(p.text) {
		t.Errorf("light window %v is darker than its text %v", p.window, p.text)
	}
	if relativeLuminance(p.panel) <= relativeLuminance(p.textBody) {
		t.Errorf("light panel %v is darker than body text %v", p.panel, p.textBody)
	}
	if contrastRatio(p.textMuted, p.window) < 4.5 {
		t.Errorf("muted text on light window contrast %.2f, want >= 4.5", contrastRatio(p.textMuted, p.window))
	}
}

func TestApplyThemeSelectsPalettePerFrame(t *testing.T) {
	cases := []struct {
		mode       string
		systemDark bool
		wantDark   bool
	}{
		{settings.ThemeSystem, true, true},
		{settings.ThemeSystem, false, false},
		{settings.ThemeLight, true, false},
		{settings.ThemeDark, false, true},
	}
	for _, c := range cases {
		var got *ui.Theme
		view := func(ctx *ui.Context) {
			applyTheme(ctx, c.mode)
			got = ctx.Theme()
		}
		ui.NewTesterWith(view, 320, 200, ui.TesterOptions{Dark: c.systemDark})
		if got == nil {
			t.Fatalf("mode %q: view did not run", c.mode)
		}
		if got.Dark != c.wantDark {
			t.Errorf("mode %q with systemDark=%v: theme.Dark = %v, want %v", c.mode, c.systemDark, got.Dark, c.wantDark)
		}
		if want := paletteFor(c.mode, c.systemDark); got.Background != want.window {
			t.Errorf("mode %q: Background = %v, want %v", c.mode, got.Background, want.window)
		}
	}
}

func TestSystemModeFollowsALiveSystemAppearanceChange(t *testing.T) {
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "报告.pdf", Path: `C:\docs\报告.pdf`},
	}
	app, _, _, _ := newTestAppWithRows(t, rows)
	app.ShowMain()
	tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{Dark: false})
	tt.Frame()
	if got := cornerColor(tt, 0.5, 0.99); got != lightPalette().window {
		t.Fatalf("light window pixel = %v, want %v", got, lightPalette().window)
	}

	tt.SetDark(true)
	tt.Frame()
	if got := cornerColor(tt, 0.5, 0.99); got != darkPalette().window {
		t.Errorf("after the system turned dark, window pixel = %v, want %v", got, darkPalette().window)
	}
}

func TestDarkPaletteShadowMatchesTheOldDialogShadow(t *testing.T) {
	if got, want := darkPalette().shadow, ui.RGBA(0, 0, 0, 0.45); got != want {
		t.Errorf("dark shadow = %v, want the pre-theme %v", got, want)
	}
	if darkPalette().shadow == darkPalette().backdrop {
		t.Error("the shadow and the backdrop share a color again; the dark dialog shadow must stay at 0.45")
	}
}

func TestLightPaletteStatusTextReadable(t *testing.T) {
	p := lightPalette()
	pairs := []struct {
		label string
		fg    ui.Color
		bg    ui.Color
	}{
		{"hint text on the panel", p.textFaint, p.panel},
		{"hint text on the window", p.textFaint, p.window},
		{"success text on the banner", p.okText, p.banner},
	}
	for _, pair := range pairs {
		if got := contrastRatio(pair.fg, pair.bg); got < 4.5 {
			t.Errorf("%s contrast %.2f, want >= 4.5", pair.label, got)
		}
	}
}
