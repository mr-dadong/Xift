package desktop

import (
	"github.com/egoist/mygo"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// The saved appearance choice lives in App.themeMode: the render pass reads
// it on the UI thread and the settings page changes it.

// setThemeSource hands the appearance to MyGo's app-level source, which draws
// the title bar and native menus of this process's window. Tests replace it so
// they never touch the OS.
var setThemeSource = mygo.Theme.SetSource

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

// themeModeLabel is the user-facing name of an appearance choice.
func themeModeLabel(mode string) string {
	switch settings.NormalizeTheme(mode) {
	case settings.ThemeLight:
		return "明亮"
	case settings.ThemeDark:
		return "暗黑"
	default:
		return "跟随系统"
	}
}

// SetThemeRequester installs the cross-process hook that tells the tray host
// which appearance the window switched to; the tray host owns the OS source.
func (a *App) SetThemeRequester(fn func(mode string)) {
	a.mu.Lock()
	a.themeRequester = fn
	a.mu.Unlock()
}

// SetThemeModePersisted applies the choice at once and saves it. A failed save
// is reported in the settings section; the choice still applies for this
// session, as a hotkey that could not be persisted does.
func (a *App) SetThemeModePersisted(mode string) error {
	mode = settings.NormalizeTheme(mode)
	a.SetThemeMode(mode)
	// The window's own title bar follows this process's appearance source;
	// the requester only tells the tray host, whose window is a different one.
	setThemeSource(ThemeSourceForMode(mode))

	a.mu.Lock()
	dir := a.settingsDir
	store := a.settingsStore
	requester := a.themeRequester
	a.mu.Unlock()

	if requester != nil {
		requester(mode)
	}

	if store == nil || dir == "" {
		a.SetSettingsStatus("外观已切换："+themeModeLabel(mode), true)
		return nil
	}

	if err := store.Update(dir, func(current *settings.Settings) error {
		current.Theme = mode
		return nil
	}); err != nil {
		a.SetSettingsStatus("已生效，但保存到磁盘失败："+err.Error(), false)
		return err
	}
	// The save replaced a damaged file with valid settings, so the corrupt
	// warning no longer describes the file on disk.
	a.mu.Lock()
	if a.settingsSource == "corrupt" {
		a.settingsSource = "file"
	}
	a.mu.Unlock()
	a.SetSettingsStatus("外观已切换："+themeModeLabel(mode), true)
	return nil
}
