package desktop

import (
	"path/filepath"
	"testing"

	"github.com/mr-dadong/Xift/internal/ui/settings"
)

func TestFileStoreUpdateThemeKeepsTheSavedHotkey(t *testing.T) {
	dir := t.TempDir()
	store := NewFileSettingsStore()
	if err := store.Save(dir, settings.Settings{Hotkey: "Alt+/", Theme: settings.ThemeSystem}); err != nil {
		t.Fatalf("seed save: %v", err)
	}

	if err := store.Update(dir, func(s *settings.Settings) error {
		s.Theme = settings.ThemeDark
		return nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	got, _, err := settings.Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Theme != settings.ThemeDark {
		t.Errorf("theme = %q, want dark", got.Theme)
	}
	if got.Hotkey != "Alt+/" {
		t.Errorf("hotkey = %q, want Alt+/ preserved by the theme write", got.Hotkey)
	}
	if path := settings.Path(dir); filepath.Dir(path) != dir {
		t.Errorf("settings path %q left the data dir", path)
	}
}
