package desktop

import (
	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// palette holds every color the desktop UI draws with, so the main window,
// preview pane and settings modal share one appearance instead of scattering
// hex literals through the views. Two palettes exist: dark, which keeps the
// colors the app has always used, and light.
type palette struct {
	dark bool

	window       ui.Color // main window background
	rowAlt       ui.Color // alternating result row
	rowSelected  ui.Color // selected result row
	header       ui.Color // results header strip
	panel        ui.Color // settings panel face
	panelEdge    ui.Color // borders of the settings panel and its controls
	navHover     ui.Color // settings nav row under the pointer
	preview      ui.Color // preview pane face
	input        ui.Color // text input face
	button       ui.Color // button face
	buttonHover  ui.Color
	banner       ui.Color // informational banner face
	warnBG       ui.Color // warning banner face
	errorBG      ui.Color // error banner face
	text         ui.Color // primary text
	textStrong   ui.Color // settings headings
	textBody     ui.Color // body text in lists and fields
	textMuted    ui.Color // secondary text
	textFaint    ui.Color // hints and placeholders
	selectedText ui.Color // text on a selected row or nav item
	previewText  ui.Color // preview body text
	accent       ui.Color // links, current value, loading text
	warnText     ui.Color
	errorText    ui.Color
	okText       ui.Color
	hitText      ui.Color
	hitBG        ui.Color
	backdrop     ui.Color // settings modal backdrop
	shadow       ui.Color // settings modal drop shadow
}

// darkPalette keeps every color the desktop UI used before themes existed, so
// forcing the dark appearance changes nothing visually.
func darkPalette() palette {
	return palette{
		dark:         true,
		window:       ui.Hex("#16181d"),
		rowAlt:       ui.Hex("#1a1d24"),
		rowSelected:  ui.Hex("#264f78"),
		header:       ui.Hex("#1f232c"),
		panel:        ui.Hex("#1b1e25"),
		panelEdge:    ui.Hex("#2c313b"),
		navHover:     ui.Hex("#21252d"),
		preview:      ui.Hex("#11141b"),
		input:        ui.Hex("#12151b"),
		button:       ui.Hex("#262b34"),
		buttonHover:  ui.Hex("#2f3542"),
		banner:       ui.Hex("#1e293b"),
		warnBG:       ui.Hex("#3b2a14"),
		errorBG:      ui.Hex("#3a1c20"),
		text:         ui.Hex("#f3f4f6"),
		textStrong:   ui.Hex("#f3f4f6"),
		textBody:     ui.Hex("#d1d5db"),
		textMuted:    ui.Hex("#9ca3af"),
		textFaint:    ui.Hex("#6b7280"),
		selectedText: ui.Hex("#f3f4f6"),
		previewText:  ui.Hex("#e5e7eb"),
		accent:       ui.Hex("#93c5fd"),
		warnText:     ui.Hex("#fcd34d"),
		errorText:    ui.Hex("#fca5a5"),
		okText:       ui.Hex("#86efac"),
		hitText:      ui.Hex("#fde047"),
		hitBG:        ui.Hex("#422006"),
		backdrop:     ui.RGBA(0, 0, 0, 0.55),
		shadow:       ui.RGBA(0, 0, 0, 0.45),
	}
}

// lightPalette is the light appearance: the same semantic colors, chosen so
// text stays readable on every face the app draws.
func lightPalette() palette {
	return palette{
		window:       ui.Hex("#f6f7f9"),
		rowAlt:       ui.Hex("#eef0f4"),
		rowSelected:  ui.Hex("#cfe0fb"),
		header:       ui.Hex("#e6e9ef"),
		panel:        ui.Hex("#ffffff"),
		panelEdge:    ui.Hex("#d4d8e0"),
		navHover:     ui.Hex("#eef1f6"),
		preview:      ui.Hex("#fbfbfd"),
		input:        ui.Hex("#ffffff"),
		button:       ui.Hex("#e8ebf1"),
		buttonHover:  ui.Hex("#dde2ea"),
		banner:       ui.Hex("#e8f0fe"),
		warnBG:       ui.Hex("#fdf3d7"),
		errorBG:      ui.Hex("#fdeaea"),
		text:         ui.Hex("#18181b"),
		textStrong:   ui.Hex("#111114"),
		textBody:     ui.Hex("#2b2f36"),
		textMuted:    ui.Hex("#5b6270"),
		textFaint:    ui.Hex("#646b78"),
		selectedText: ui.Hex("#10233f"),
		previewText:  ui.Hex("#24272d"),
		accent:       ui.Hex("#1d4ed8"),
		warnText:     ui.Hex("#7a4a03"),
		errorText:    ui.Hex("#b42318"),
		okText:       ui.Hex("#116634"),
		hitText:      ui.Hex("#713f12"),
		hitBG:        ui.Hex("#fde68a"),
		backdrop:     ui.RGBA(0, 0, 0, 0.35),
		shadow:       ui.RGBA(0, 0, 0, 0.30),
	}
}

// paletteFor picks the palette for the saved theme mode. In system mode it
// follows the appearance MyGo resolved for the frame; light and dark ignore it.
func paletteFor(mode string, systemDark bool) palette {
	switch mode {
	case settings.ThemeLight:
		return lightPalette()
	case settings.ThemeDark:
		return darkPalette()
	default:
		if systemDark {
			return darkPalette()
		}
		return lightPalette()
	}
}

// applyTheme makes the frame render with the palette of mode. It must run
// before any widget is built: SetTheme only covers the root and what follows.
func applyTheme(c *ui.Context, mode string) palette {
	p := paletteFor(mode, c.Theme().Dark)
	c.SetTheme(p.toMyGoTheme(c.Preferences()))
	return p
}

// toMyGoTheme maps the palette onto MyGo's theme so built-in widgets (buttons,
// inputs, scrollbars, focus rings) take the app's colors instead of the
// toolkit defaults.
func (p palette) toMyGoTheme(prefs ui.Preferences) *ui.Theme {
	t := ui.LightTheme()
	if p.dark {
		t = ui.DarkTheme()
	}
	t.Dark = p.dark
	t.Background = p.window
	t.Surface = p.button
	t.SurfaceHover = p.buttonHover
	t.SurfacePressed = p.panelEdge
	t.Border = p.panelEdge
	t.Text = p.text
	t.TextMuted = p.textMuted
	t.Accent = p.accent
	t.AccentHover = p.accent
	t.AccentPressed = p.accent
	t.Danger = p.errorText
	t.Warning = p.warnText
	t.Success = p.okText
	t.Selection = p.rowSelected
	t.Focus = p.accent
	t.Scrollbar = p.textFaint
	return t.WithPreferences(prefs)
}
