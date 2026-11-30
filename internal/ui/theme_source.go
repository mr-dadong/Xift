package ui

import (
	"github.com/egoist/mygo"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// themeSourceForMode maps a saved appearance choice onto the MyGo appearance
// source, so the window title bar and native menus match the UI.
func themeSourceForMode(mode string) mygo.ThemeSource {
	switch settings.NormalizeTheme(mode) {
	case settings.ThemeLight:
		return mygo.ThemeLight
	case settings.ThemeDark:
		return mygo.ThemeDark
	default:
		return mygo.ThemeSystem
	}
}
