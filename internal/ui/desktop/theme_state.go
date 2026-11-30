package desktop

import (
	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// The saved appearance choice lives in App.themeMode: the render pass reads
// it on the UI thread and the settings page changes it.

// ThemeMode reports the saved appearance choice.
func (a *App) ThemeMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return settings.NormalizeTheme(a.themeMode)
}

// ThemeModeForRender reads the appearance choice on the UI thread, where the
// render pass already holds the state it needs.
func (a *App) ThemeModeForRender() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return settings.NormalizeTheme(a.themeMode)
}

// SetThemeMode records the appearance choice and repaints.
func (a *App) SetThemeMode(mode string) {
	a.mu.Lock()
	a.themeMode = settings.NormalizeTheme(mode)
	a.mu.Unlock()
	if a.host != nil {
		a.host.Invalidate()
	}
}

// themePaletteForRender exposes the palette the frame draws with.
func (a *App) themePaletteForRender(c *ui.Context) palette {
	return paletteFor(a.ThemeModeForRender(), c.Theme().Dark)
}
