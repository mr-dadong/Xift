package desktop

import (
	"github.com/egoist/mygo"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// ThemeSourceForMode maps a saved appearance choice onto MyGo's app-level
// appearance source, which draws title bars and native menus.
func ThemeSourceForMode(mode string) mygo.ThemeSource {
	switch settings.NormalizeTheme(mode) {
	case settings.ThemeLight:
		return mygo.ThemeLight
	case settings.ThemeDark:
		return mygo.ThemeDark
	default:
		return mygo.ThemeSystem
	}
}
