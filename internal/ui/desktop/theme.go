package desktop

import (
	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// palette holds every semantic color the desktop UI draws with so the main
// window, Bento home cards, preview pane and settings modal share one warm
// editorial paper-and-ink appearance across light and dark modes.
type palette struct {
	dark bool

	window       ui.Color // main warm paper / obsidian canvas
	chrome       ui.Color // subtle titlebar / header strip surface
	rowAlt       ui.Color // secondary surface
	rowHover     ui.Color // hovered result row or tile
	rowSelected  ui.Color // selected result row
	header       ui.Color // table header surface
	panel        ui.Color // raised Bento card / settings modal face
	panelEdge    ui.Color // warm hairline borders and dividers
	navHover     ui.Color // settings nav row under the pointer
	preview      ui.Color // preview pane face
	input        ui.Color // search / text input face
	button       ui.Color // subtle secondary button face
	buttonHover  ui.Color // button hover face
	chipBG       ui.Color // chip / pill background
	chipHover    ui.Color // chip hover background
	chipBorder   ui.Color // chip hairline border
	banner       ui.Color // informational banner face
	warnBG       ui.Color // warning banner face
	errorBG      ui.Color // error banner face
	text         ui.Color // primary ink
	textStrong   ui.Color // editorial headings and big numbers
	textBody     ui.Color // body text in lists and fields
	textMuted    ui.Color // secondary ink (paths, dates, captions)
	textFaint    ui.Color // hints and placeholders
	selectedText ui.Color // text on a selected row or nav item
	previewText  ui.Color // preview body text
	accent       ui.Color // editorial cobalt-indigo primary accent
	onAccent     ui.Color // foreground icon/text on accent fill
	accentSoft   ui.Color // soft accent tint for active icon buttons
	accentGlow   ui.Color // soft outer halo for focused search bar & live pulse
	ambientTop   ui.Color // subtle warm luminous wash on home stage
	kbdBG        ui.Color // keyboard shortcut keycap fill
	kbdBorder    ui.Color // keyboard shortcut keycap hairline border
	shimmerHi    ui.Color // luminous peak of sweeping scan progress bar
	catDoc       ui.Color // Bento tile tint: documents
	catDocBG     ui.Color
	catTime      ui.Color // Bento tile tint: recent
	catTimeBG    ui.Color
	catSize      ui.Color // Bento tile tint: large files
	catSizeBG    ui.Color
	catImage     ui.Color // Bento tile tint: images
	catImageBG   ui.Color
	catCode      ui.Color // Bento tile tint: code
	catCodeBG    ui.Color
	catArchive   ui.Color // Bento tile tint: archives
	catArchiveBG ui.Color
	warnText     ui.Color
	errorText    ui.Color
	okText       ui.Color
	dotReady     ui.Color // status dot: ready
	dotBuilding  ui.Color // status dot: building
	dotWarn      ui.Color // status dot: partial / warning
	dotError     ui.Color // status dot: disconnected / error
	hitText      ui.Color
	hitBG        ui.Color
	backdrop     ui.Color // settings modal backdrop
	shadow       ui.Color // raised card and modal drop shadow
	cardShadow   ui.Color // softer ambient shadow for Bento cards
}

// darkPalette is the warm obsidian-and-ivory dark appearance.
func darkPalette() palette {
	return palette{
		dark:         true,
		window:       ui.Hex("#131312"),
		chrome:       ui.Hex("#181816"),
		rowAlt:       ui.Hex("#171615"),
		rowHover:     ui.Hex("#22211e"),
		rowSelected:  ui.Hex("#1f2b42"),
		header:       ui.Hex("#181816"),
		panel:        ui.Hex("#1c1b19"),
		panelEdge:    ui.Hex("#2c2a27"),
		navHover:     ui.Hex("#242320"),
		preview:      ui.Hex("#181715"),
		input:        ui.Hex("#1c1b19"),
		button:       ui.Hex("#242320"),
		buttonHover:  ui.Hex("#2e2c28"),
		chipBG:       ui.Hex("#23221f"),
		chipHover:    ui.Hex("#2c2a26"),
		chipBorder:   ui.Hex("#34312d"),
		banner:       ui.Hex("#18243a"),
		warnBG:       ui.Hex("#362611"),
		errorBG:      ui.Hex("#381a1f"),
		text:         ui.Hex("#f2efe9"),
		textStrong:   ui.Hex("#faf8f4"),
		textBody:     ui.Hex("#d4cfc7"),
		textMuted:    ui.Hex("#9c968d"),
		textFaint:    ui.Hex("#857f76"),
		selectedText: ui.Hex("#f2efe9"),
		previewText:  ui.Hex("#e5e0d8"),
		accent:       ui.Hex("#6e9bff"),
		onAccent:     ui.Hex("#ffffff"),
		accentSoft:   ui.Hex("#1c2740"),
		accentGlow:   ui.RGBA(110, 155, 255, 0.24),
		ambientTop:   ui.Hex("#1b1a17"),
		kbdBG:        ui.Hex("#21201d"),
		kbdBorder:    ui.Hex("#34312d"),
		shimmerHi:    ui.Hex("#a5c0ff"),
		catDoc:       ui.Hex("#fb923c"),
		catDocBG:     ui.Hex("#2d1f15"),
		catTime:      ui.Hex("#6e9bff"),
		catTimeBG:    ui.Hex("#1a2438"),
		catSize:      ui.Hex("#a78bfa"),
		catSizeBG:    ui.Hex("#241d35"),
		catImage:     ui.Hex("#2dd4bf"),
		catImageBG:   ui.Hex("#142a28"),
		catCode:      ui.Hex("#4ade80"),
		catCodeBG:    ui.Hex("#16291e"),
		catArchive:   ui.Hex("#fbbf24"),
		catArchiveBG: ui.Hex("#2c2414"),
		warnText:     ui.Hex("#fcd34d"),
		errorText:    ui.Hex("#fca5a5"),
		okText:       ui.Hex("#86efac"),
		dotReady:     ui.Hex("#34d399"),
		dotBuilding:  ui.Hex("#6e9bff"),
		dotWarn:      ui.Hex("#fbbf24"),
		dotError:     ui.Hex("#f87171"),
		hitText:      ui.Hex("#fde047"),
		hitBG:        ui.Hex("#422006"),
		backdrop:     ui.RGBA(0, 0, 0, 0.58),
		shadow:       ui.RGBA(0, 0, 0, 0.45),
		cardShadow:   ui.RGBA(0, 0, 0, 0.28),
	}
}

// lightPalette is the warm alabaster paper-and-charcoal light appearance.
func lightPalette() palette {
	return palette{
		dark:         false,
		window:       ui.Hex("#f4f2ee"),
		chrome:       ui.Hex("#ece9e3"),
		rowAlt:       ui.Hex("#f8f7f4"),
		rowHover:     ui.Hex("#f5f3ee"),
		rowSelected:  ui.Hex("#eaeff9"),
		header:       ui.Hex("#f6f4f0"),
		panel:        ui.Hex("#ffffff"),
		panelEdge:    ui.Hex("#dfdcd5"),
		navHover:     ui.Hex("#f0ede7"),
		preview:      ui.Hex("#faf9f6"),
		input:        ui.Hex("#ffffff"),
		button:       ui.Hex("#f0ede7"),
		buttonHover:  ui.Hex("#e6e2da"),
		chipBG:       ui.Hex("#f2efe9"),
		chipHover:    ui.Hex("#eaeff9"),
		chipBorder:   ui.Hex("#ddd9d0"),
		banner:       ui.Hex("#ebf0fc"),
		warnBG:       ui.Hex("#fef7e0"),
		errorBG:      ui.Hex("#fdecec"),
		text:         ui.Hex("#1a1918"),
		textStrong:   ui.Hex("#11100f"),
		textBody:     ui.Hex("#3b3936"),
		textMuted:    ui.Hex("#5c5852"),
		textFaint:    ui.Hex("#64605a"),
		selectedText: ui.Hex("#1a3566"),
		previewText:  ui.Hex("#262422"),
		accent:       ui.Hex("#2b5bd7"),
		onAccent:     ui.Hex("#ffffff"),
		accentSoft:   ui.Hex("#ebf0fc"),
		accentGlow:   ui.RGBA(43, 91, 215, 0.16),
		ambientTop:   ui.Hex("#ebe7df"),
		kbdBG:        ui.Hex("#ffffff"),
		kbdBorder:    ui.Hex("#d5d1c8"),
		shimmerHi:    ui.Hex("#6b93f5"),
		catDoc:       ui.Hex("#c2410c"),
		catDocBG:     ui.Hex("#fff1ea"),
		catTime:      ui.Hex("#2b5bd7"),
		catTimeBG:    ui.Hex("#edf2fd"),
		catSize:      ui.Hex("#7c3aed"),
		catSizeBG:    ui.Hex("#f3eeff"),
		catImage:     ui.Hex("#0f766e"),
		catImageBG:   ui.Hex("#eaf8f6"),
		catCode:      ui.Hex("#15803d"),
		catCodeBG:    ui.Hex("#eaf7ef"),
		catArchive:   ui.Hex("#b45309"),
		catArchiveBG: ui.Hex("#fef4e4"),
		warnText:     ui.Hex("#854d0e"),
		errorText:    ui.Hex("#b91c1c"),
		okText:       ui.Hex("#126e35"),
		dotReady:     ui.Hex("#10b981"),
		dotBuilding:  ui.Hex("#2b5bd7"),
		dotWarn:      ui.Hex("#d97706"),
		dotError:     ui.Hex("#dc2626"),
		hitText:      ui.Hex("#78350f"),
		hitBG:        ui.Hex("#fef3c7"),
		backdrop:     ui.RGBA(26, 25, 24, 0.30),
		shadow:       ui.RGBA(26, 25, 24, 0.14),
		cardShadow:   ui.RGBA(26, 25, 24, 0.06),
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
