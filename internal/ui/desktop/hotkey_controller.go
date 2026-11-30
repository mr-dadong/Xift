package desktop

import (
	"strings"

	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// HotkeyBinder abstracts the OS hotkey registration so the app can be tested
// without touching real shortcuts.
type HotkeyBinder interface {
	// Bind replaces the active binding with acc.
	Bind(acc string) error
	// Current reports the accelerator currently bound, if any.
	Current() string
}

// defaultHotkey returns the built-in binding.
func defaultHotkey() string { return settings.DefaultHotkey }

// SettingsStore abstracts where preferences live.
type SettingsStore interface {
	Load(dir string) (settings.Settings, settings.Source, error)
	Save(dir string, s settings.Settings) error
	// Update loads, mutates and saves, so a writer that owns one field cannot
	// reset the fields another process owns.
	Update(dir string, mutate func(*settings.Settings) error) error
}

// saveHotkeyFromSettings validates the typed combination and applies it.
//
// Order matters: the new binding must be registered before anything is
// persisted, and an invalid or rejected combination must leave the working
// binding untouched.
func (a *App) saveHotkeyFromSettings() {
	a.mu.Lock()
	raw := a.settingsBuf
	a.mu.Unlock()
	a.applyHotkeySetting(raw)
}

// SetHotkeyRequester is set by the window worker so the settings page can ask
// the tray host (which owns the OS binding) to rebind. Returns the binding that
// took effect and an error when it was rejected.
type SetHotkeyRequester func(acc string) (string, error)

// applyHotkeySetting runs the validate → bind → persist pipeline.
func (a *App) applyHotkeySetting(raw string) {
	acc, err := settings.ParseHotkey(raw)
	if err != nil {
		a.SetSettingsStatus(err.Error(), false)
		return
	}

	// Set when the tray host took the request: it owns the OS binding and the
	// write, so this process must not read-modify-write the same file after it.
	persistedElsewhere := false
	switch {
	case a.hotkeyRequester != nil:
		// The tray host owns the OS registration; ask it over the worker pipe.
		bound, err := a.hotkeyRequester(acc)
		if err != nil {
			a.SetSettingsStatus("注册失败（可能已被其他程序占用）："+err.Error(), false)
			return
		}
		if bound != "" {
			acc = bound
		}
		persistedElsewhere = true
	case a.hotkeyBinder != nil:
		if err := a.hotkeyBinder.Bind(acc); err != nil {
			a.SetSettingsStatus("注册失败（可能已被其他程序占用）："+err.Error(), false)
			return
		}
	}

	a.mu.Lock()
	a.currentHotkey = acc
	a.settingsBuf = acc
	source := a.settingsSource
	dir := a.settingsDir
	store := a.settingsStore
	a.mu.Unlock()

	if store != nil && dir != "" && !persistedElsewhere {
		if err := store.Update(dir, func(cur *settings.Settings) error {
			cur.Hotkey = acc
			return nil
		}); err != nil {
			// The binding works for this session even though it could not persist.
			a.SetSettingsStatus("已生效，但保存到磁盘失败："+err.Error(), false)
			return
		}
	}
	if source == "corrupt" {
		a.mu.Lock()
		a.settingsSource = "file"
		a.mu.Unlock()
	}
	a.SetSettingsStatus("已保存并立即生效："+acc, true)
	if strings.TrimSpace(acc) == "" {
		a.SetSettingsStatus("快捷键不能为空", false)
	}
}

// SetHotkeyRequester installs the cross-process rebind hook (worker process).
func (a *App) SetHotkeyRequester(fn SetHotkeyRequester) {
	a.mu.Lock()
	a.hotkeyRequester = fn
	a.mu.Unlock()
}

// SetCurrentHotkey records the binding the tray host reports as active.
func (a *App) SetCurrentHotkey(acc string) {
	a.mu.Lock()
	a.currentHotkey = acc
	if !a.settingsOpen || a.settingsBuf == "" {
		a.settingsBuf = acc
	}
	a.mu.Unlock()
}

// LoadSettings reads the persisted preferences and applies the hotkey.
func (a *App) LoadSettings(dir string, store SettingsStore, binder HotkeyBinder) {
	a.mu.Lock()
	a.settingsDir = dir
	a.settingsStore = store
	a.hotkeyBinder = binder
	a.mu.Unlock()

	loaded := settings.Settings{Hotkey: defaultHotkey()}
	source := settings.SourceDefault
	if store != nil && dir != "" {
		s, src, err := store.Load(dir)
		loaded = s
		source = src
		if err != nil && src == settings.SourceCorrupt {
			// Reported through the settings page; startup continues with defaults.
			a.mu.Lock()
			a.settingsStatus = "设置文件已损坏，已回退默认值：" + err.Error()
			a.settingsStatusOK = false
			a.mu.Unlock()
		}
	}

	acc, err := settings.ParseHotkey(loaded.Hotkey)
	if err != nil {
		acc = defaultHotkey()
	}

	a.mu.Lock()
	a.currentHotkey = acc
	a.settingsBuf = acc
	a.settingsSource = source.String()
	a.themeMode = settings.NormalizeTheme(loaded.Theme)
	a.mu.Unlock()

	// Binding happens in the tray host process, which owns the OS shortcut.
	// The worker only needs the persisted value; a hotkeyRequester request
	// reports back whatever binding actually took effect.
	if binder != nil {
		if err := binder.Bind(acc); err != nil {
			a.mu.Lock()
			a.settingsStatus = "全局快捷键 " + acc + " 注册失败（可能已被其他程序占用）"
			a.settingsStatusOK = false
			a.mu.Unlock()
		}
	}
}

// CurrentHotkey reports the binding in effect.
func (a *App) CurrentHotkey() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.currentHotkey
}
