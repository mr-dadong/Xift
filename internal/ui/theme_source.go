package ui

import (
	"github.com/egoist/mygo"
	"github.com/mr-dadong/Xift/internal/ui/desktop"
)

// themeSourceForMode maps a saved appearance choice onto the MyGo appearance
// source, so the window title bar and native menus match the UI.
func themeSourceForMode(mode string) mygo.ThemeSource {
	return desktop.ThemeSourceForMode(mode)
}
