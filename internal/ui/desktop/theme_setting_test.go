package desktop

import (
	"errors"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ui/settings"
)

// themeTestStore records saved settings and can fail.
type themeTestStore struct {
	loaded  settings.Settings
	source  settings.Source
	loadErr error
	saved   []settings.Settings
	saveErr error
}

func (s *themeTestStore) Load(string) (settings.Settings, settings.Source, error) {
	source := s.source
	if source == settings.SourceDefault && s.loaded != (settings.Settings{}) {
		source = settings.SourceFile
	}
	return s.loaded, source, s.loadErr
}

func (s *themeTestStore) Save(_ string, v settings.Settings) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, v)
	return nil
}

func (s *themeTestStore) Update(_ string, mutate func(*settings.Settings) error) error {
	v := s.loaded
	if err := mutate(&v); err != nil {
		return err
	}
	return s.Save("", v)
}

func newThemeTestApp(t *testing.T, store *themeTestStore) *App {
	t.Helper()
	app := newTestAppForSettings(t)
	app.LoadSettings("C:/data", store, &fakeHotkeyBinder{})
	return app
}

func TestSettingsGeneralShowsAppearanceChoices(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}}
	app := newThemeTestApp(t, store)
	app.ToggleSettings()

	tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{})
	tt.Frame()
	for _, label := range []string{"外观", "跟随系统", "明亮", "暗黑"} {
		if !tt.HasText(label) {
			t.Errorf("settings general section missing %q; texts=%v", label, tt.Texts())
		}
	}
}

func TestClickingAppearanceAppliesAndPersistsImmediately(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: "Alt+/", Theme: settings.ThemeSystem}}
	app := newThemeTestApp(t, store)
	app.ToggleSettings()

	tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{})
	tt.Frame()
	if err := tt.Click("暗黑"); err != nil {
		t.Fatalf("click 暗黑: %v", err)
	}
	tt.Frame()

	if got := app.ThemeMode(); got != settings.ThemeDark {
		t.Errorf("theme mode = %q, want dark", got)
	}
	if len(store.saved) != 1 || store.saved[0].Theme != settings.ThemeDark {
		t.Fatalf("saved = %+v, want one save with dark", store.saved)
	}
	if store.saved[0].Hotkey != "Alt+/" {
		t.Errorf("saved hotkey = %q, want the existing Alt+/ kept", store.saved[0].Hotkey)
	}
	if !app.SettingsOpen() {
		t.Error("clicking a theme closed the settings modal")
	}
}

func TestThemeSaveFailureIsReportedInsideTheSection(t *testing.T) {
	store := &themeTestStore{
		loaded:  settings.Settings{Hotkey: settings.DefaultHotkey},
		saveErr: errors.New("disk full"),
	}
	app := newThemeTestApp(t, store)
	app.ToggleSettings()

	if err := app.SetThemeModePersisted(settings.ThemeLight); err != nil {
		// Reported inline; the error still comes back for callers that care.
	}
	if got := app.ThemeMode(); got != settings.ThemeLight {
		t.Errorf("theme mode = %q, want light applied despite the save failure", got)
	}
	view := app.SettingsView()
	if view.Status == "" || view.StatusOK {
		t.Errorf("settings status = %q (ok=%v), want an inline failure", view.Status, view.StatusOK)
	}
}

func TestSwitchingThemeKeepsDraftsAndSection(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}}
	app := newThemeTestApp(t, store)
	app.ToggleSettings()
	app.mu.Lock()
	app.settingsBuf = "Alt+K"
	app.mu.Unlock()

	tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{})
	tt.Frame()
	if err := tt.Click("明亮"); err != nil {
		t.Fatalf("click 明亮: %v", err)
	}
	tt.Frame()

	if !app.SettingsOpen() {
		t.Fatal("switching theme closed the modal")
	}
	if got := app.SettingsSectionForRender(); got != SettingsSectionGeneral {
		t.Errorf("section = %q, want general", got)
	}
	app.mu.Lock()
	draft := app.settingsBuf
	app.mu.Unlock()
	if draft != "Alt+K" {
		t.Errorf("hotkey draft = %q, want Alt+K preserved", draft)
	}
}

func TestSavingHotkeyKeepsTheSavedTheme(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: "Alt+/", Theme: settings.ThemeDark}}
	app := newThemeTestApp(t, store)
	app.ToggleSettings()

	app.applyHotkeySetting("Ctrl+Alt+K")

	if got := app.CurrentHotkey(); got != "Ctrl+Alt+K" {
		t.Fatalf("hotkey = %q, want Ctrl+Alt+K", got)
	}
	if len(store.saved) != 1 {
		t.Fatalf("saved = %+v, want exactly one save", store.saved)
	}
	if store.saved[0].Theme != settings.ThemeDark {
		t.Errorf("saved theme = %q, want dark preserved by the hotkey write", store.saved[0].Theme)
	}
	if store.saved[0].Hotkey != "Ctrl+Alt+K" {
		t.Errorf("saved hotkey = %q, want Ctrl+Alt+K", store.saved[0].Hotkey)
	}
}

func TestLoadSettingsReadsPersistedTheme(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey, Theme: settings.ThemeLight}}
	app := newTestAppForSettings(t)
	app.LoadSettings("C:/data", store, &fakeHotkeyBinder{})

	if got := app.ThemeMode(); got != settings.ThemeLight {
		t.Errorf("loaded theme = %q, want light", got)
	}
}

func TestThemeChangeNotifiesTheTrayHost(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}}
	app := newThemeTestApp(t, store)
	var notified []string
	app.SetThemeRequester(func(mode string) { notified = append(notified, mode) })

	if err := app.SetThemeModePersisted(settings.ThemeDark); err != nil {
		t.Fatalf("SetThemeModePersisted: %v", err)
	}
	if len(notified) != 1 || notified[0] != settings.ThemeDark {
		t.Errorf("theme requester saw %v, want [dark]", notified)
	}
}

func TestThemeChangeAppliesToTheWindowsOwnAppearanceSource(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}}
	app := newThemeTestApp(t, store)

	old := setThemeSource
	var applied []string
	setThemeSource = func(mode mygo.ThemeSource) { applied = append(applied, string(mode)) }
	t.Cleanup(func() { setThemeSource = old })

	if err := app.SetThemeModePersisted(settings.ThemeLight); err != nil {
		t.Fatalf("SetThemeModePersisted: %v", err)
	}
	if len(applied) != 1 || applied[0] != string(ThemeSourceForMode(settings.ThemeLight)) {
		t.Errorf("local appearance source saw %v, want [light]", applied)
	}
}

func TestThemeSaveClearsTheCorruptWarning(t *testing.T) {
	store := &themeTestStore{
		loaded:  settings.Settings{},
		source:  settings.SourceCorrupt,
		loadErr: errors.New("bad json"),
	}
	app := newTestAppForSettings(t)
	app.LoadSettings("C:/data", store, &fakeHotkeyBinder{})
	if view := app.SettingsView(); view.Source != "corrupt" {
		t.Fatalf("setup: source = %q, want corrupt", view.Source)
	}

	if err := app.SetThemeModePersisted(settings.ThemeDark); err != nil {
		t.Fatalf("SetThemeModePersisted: %v", err)
	}

	if view := app.SettingsView(); view.Source != "file" {
		t.Errorf("source = %q, want file after the theme save rewrote the file", view.Source)
	}
}

func TestAppearanceChoiceShowsWhichOneIsActive(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}}
	app := newThemeTestApp(t, store)
	app.ToggleSettings()

	// Default: 跟随系统 is active, so clicking it must not save anything.
	tt := ui.NewTesterWith(app.renderView, 900, 560, ui.TesterOptions{})
	tt.Frame()
	if err := tt.Click("跟随系统"); err != nil {
		t.Fatalf("click 跟随系统: %v", err)
	}
	tt.Frame()
	if len(store.saved) != 0 {
		t.Errorf("clicking the active choice saved %+v, want no write", store.saved)
	}

	// Selecting 明亮 makes it the active one; clicking it again is a no-op.
	if err := tt.Click("明亮"); err != nil {
		t.Fatalf("click 明亮: %v", err)
	}
	tt.Frame()
	if len(store.saved) != 1 {
		t.Fatalf("saved %d times, want 1", len(store.saved))
	}
	if err := tt.Click("明亮"); err != nil {
		t.Fatalf("click 明亮 again: %v", err)
	}
	tt.Frame()
	if len(store.saved) != 1 {
		t.Errorf("re-clicking the active choice saved again: %+v", store.saved)
	}
}

func TestHotkeyRequesterPathPersistsOnce(t *testing.T) {
	store := &themeTestStore{loaded: settings.Settings{Hotkey: "Alt+/", Theme: settings.ThemeDark}}
	app := newThemeTestApp(t, store)
	var asked []string
	app.SetHotkeyRequester(func(acc string) (string, error) {
		asked = append(asked, acc)
		return acc, nil
	})

	app.applyHotkeySetting("Ctrl+Alt+K")

	if len(asked) != 1 || asked[0] != "Ctrl+Alt+K" {
		t.Fatalf("requester saw %v, want one Ctrl+Alt+K", asked)
	}
	if len(store.saved) != 0 {
		t.Errorf("worker wrote the file too: %+v; the tray host owns that write", store.saved)
	}
	if got := app.CurrentHotkey(); got != "Ctrl+Alt+K" {
		t.Errorf("hotkey = %q, want Ctrl+Alt+K applied in this session", got)
	}
}
