package desktop

import (
	"errors"
	"testing"

	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// fakeSettingsStore is an in-memory SettingsStore for tests.
type fakeSettingsStore struct {
	loaded      settings.Settings
	source      settings.Source
	loadErr     error
	saveErr     error
	saved       []settings.Settings
	saveDirSeen string
}

func (f *fakeSettingsStore) Load(string) (settings.Settings, settings.Source, error) {
	return f.loaded, f.source, f.loadErr
}

func (f *fakeSettingsStore) Save(dir string, s settings.Settings) error {
	f.saveDirSeen = dir
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = append(f.saved, s)
	return nil
}

// fakeHotkeyBinder records bind attempts and can reject them.
type fakeHotkeyBinder struct {
	current string
	reject  map[string]error
	bound   []string
}

func (f *fakeHotkeyBinder) Bind(acc string) error {
	if err, ok := f.reject[acc]; ok {
		return err
	}
	f.current = acc
	f.bound = append(f.bound, acc)
	return nil
}

func (f *fakeHotkeyBinder) Current() string { return f.current }

func newTestAppForSettings(t *testing.T) *App {
	t.Helper()
	host := &fakeWindowHost{}
	app := NewApp(AppConfig{
		Host:      host,
		IdleDelay: 24 * 3600 * 1e9,
	})
	t.Cleanup(app.Quit)
	return app
}

func TestLoadSettingsAppliesPersistedHotkey(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{
		loaded: settings.Settings{Hotkey: "Alt+/"},
		source: settings.SourceFile,
	}
	binder := &fakeHotkeyBinder{}

	app.LoadSettings("C:/data", store, binder)

	if got := app.CurrentHotkey(); got != "Alt+/" {
		t.Errorf("current hotkey = %q, want Alt+/", got)
	}
	if len(binder.bound) != 1 || binder.bound[0] != "Alt+/" {
		t.Errorf("binder bound %v, want [Alt+/]", binder.bound)
	}
}

func TestLoadSettingsFallsBackOnCorruptFile(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{
		loaded:  settings.Settings{Hotkey: settings.DefaultHotkey},
		source:  settings.SourceCorrupt,
		loadErr: errors.New("bad json"),
	}
	binder := &fakeHotkeyBinder{}

	app.LoadSettings("C:/data", store, binder)

	if got := app.CurrentHotkey(); got != settings.DefaultHotkey {
		t.Errorf("current hotkey = %q, want default", got)
	}
	view := app.SettingsView()
	if view.Source != "corrupt" {
		t.Errorf("source = %q, want corrupt", view.Source)
	}
}

func TestSaveHotkeyRejectsInvalidAndKeepsOldBinding(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{loaded: settings.Settings{Hotkey: "Alt+/"}, source: settings.SourceFile}
	binder := &fakeHotkeyBinder{}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("Ctrl+Alt") // no main key

	if got := app.CurrentHotkey(); got != "Alt+/" {
		t.Errorf("invalid input changed the binding to %q", got)
	}
	if len(store.saved) != 0 {
		t.Errorf("invalid input was persisted: %v", store.saved)
	}
	view := app.SettingsView()
	if view.StatusOK {
		t.Error("invalid input reported success")
	}
	if view.Status == "" {
		t.Error("invalid input produced no status message")
	}
}

func TestSaveHotkeyKeepsBindingWhenOsRejects(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{loaded: settings.Settings{Hotkey: "Alt+/"}, source: settings.SourceFile}
	binder := &fakeHotkeyBinder{reject: map[string]error{"Ctrl+F1": errors.New("already registered")}}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("Ctrl+F1")

	if got := app.CurrentHotkey(); got != "Alt+/" {
		t.Errorf("rejected binding replaced the working one: %q", got)
	}
	if len(store.saved) != 0 {
		t.Errorf("rejected binding was persisted: %v", store.saved)
	}
	if view := app.SettingsView(); view.StatusOK || view.Status == "" {
		t.Errorf("rejection not reported: %+v", view)
	}
}

func TestSaveHotkeyAppliesAndPersists(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}, source: settings.SourceFile}
	binder := &fakeHotkeyBinder{}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("ctrl+shift+f")

	if got := app.CurrentHotkey(); got != "Ctrl+Shift+F" {
		t.Errorf("current hotkey = %q, want canonical Ctrl+Shift+F", got)
	}
	if len(store.saved) != 1 || store.saved[0].Hotkey != "Ctrl+Shift+F" {
		t.Errorf("persisted %v, want Ctrl+Shift+F", store.saved)
	}
}

func TestSaveHotkeyReportsPersistenceFailureButKeepsBinding(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{
		loaded:  settings.Settings{Hotkey: settings.DefaultHotkey},
		source:  settings.SourceFile,
		saveErr: errors.New("read-only directory"),
	}
	binder := &fakeHotkeyBinder{}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("Alt+K")

	if got := app.CurrentHotkey(); got != "Alt+K" {
		t.Errorf("binding not applied despite save failure: %q", got)
	}
	if view := app.SettingsView(); view.StatusOK {
		t.Error("save failure reported success")
	}
}

func TestToggleSettingsTogglesAndResetsStatus(t *testing.T) {
	app := newTestAppForSettings(t)
	if app.SettingsOpen() {
		t.Fatal("settings open before toggling")
	}
	app.SetSettingsStatus("boom", false)
	app.ToggleSettings()
	if !app.SettingsOpen() {
		t.Fatal("settings did not open")
	}
	if app.SettingsView().Status != "" {
		t.Error("opening settings kept a stale status message")
	}
	app.ToggleSettings()
	if app.SettingsOpen() {
		t.Fatal("settings did not close")
	}
}
