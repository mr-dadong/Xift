package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	dir := t.TempDir()
	got, source, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if source != SourceDefault {
		t.Errorf("source = %v, want SourceDefault", source)
	}
	if got.Hotkey != DefaultHotkey {
		t.Errorf("hotkey = %q, want %q", got.Hotkey, DefaultHotkey)
	}
}

func TestLoadCorruptFileFallsBack(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	got, source, err := Load(dir)
	if err == nil {
		t.Fatal("Load accepted corrupt file without reporting it")
	}
	if source != SourceCorrupt {
		t.Errorf("source = %v, want SourceCorrupt", source)
	}
	if got.Hotkey != DefaultHotkey {
		t.Errorf("hotkey = %q, want default", got.Hotkey)
	}
}

func TestLoadUnsupportedVersionFallsBack(t *testing.T) {
	dir := t.TempDir()
	body := []byte(`{"version": 99, "hotkey": "Alt+/"}`)
	if err := os.WriteFile(Path(dir), body, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	got, source, err := Load(dir)
	if err == nil {
		t.Fatal("Load accepted an unsupported schema version")
	}
	if source != SourceCorrupt {
		t.Errorf("source = %v, want SourceCorrupt", source)
	}
	if got.Hotkey != DefaultHotkey {
		t.Errorf("hotkey = %q, want default", got.Hotkey)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Settings{Hotkey: "Alt+/"}
	if err := Save(dir, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, source, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if source != SourceFile {
		t.Errorf("source = %v, want SourceFile", source)
	}
	if got.Hotkey != want.Hotkey {
		t.Errorf("hotkey = %q, want %q", got.Hotkey, want.Hotkey)
	}
}

func TestSaveEmptyHotkeyPersistsDefault(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Settings{}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, _, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Hotkey != DefaultHotkey {
		t.Errorf("hotkey = %q, want default", got.Hotkey)
	}
}

func TestSaveReportsErrorOnReadOnlyDir(t *testing.T) {
	dir := t.TempDir()
	// Make the target path a directory so the atomic write cannot replace it.
	if err := os.Mkdir(Path(dir), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := Save(dir, Settings{Hotkey: "Alt+/"}); err == nil {
		t.Fatal("Save reported success while the target path was a directory")
	}
}

func TestPathIsInsideDir(t *testing.T) {
	dir := t.TempDir()
	if filepath.Dir(Path(dir)) != dir {
		t.Errorf("Path(%q) = %q, want it inside %q", dir, Path(dir), dir)
	}
}

func TestLoadMissingThemeDefaultsToSystem(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte(`{"version": 1, "hotkey": "Alt+/"}`), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	got, source, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if source != SourceFile {
		t.Fatalf("source = %v, want SourceFile", source)
	}
	if got.Theme != ThemeSystem {
		t.Errorf("theme = %q, want %q", got.Theme, ThemeSystem)
	}
	if got.Hotkey != "Alt+/" {
		t.Errorf("hotkey = %q, want Alt+/ unaffected", got.Hotkey)
	}
}

func TestLoadUnknownThemeFallsBackToSystem(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte(`{"version": 1, "hotkey": "Alt+/", "theme": "neon"}`), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	got, source, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if source != SourceFile {
		t.Fatalf("source = %v, want SourceFile (unknown theme is not corruption)", source)
	}
	if got.Theme != ThemeSystem {
		t.Errorf("theme = %q, want %q", got.Theme, ThemeSystem)
	}
	if got.Hotkey != "Alt+/" {
		t.Errorf("hotkey = %q, want Alt+/ unaffected", got.Hotkey)
	}
}

func TestLoadValidThemes(t *testing.T) {
	for _, want := range []string{ThemeSystem, ThemeLight, ThemeDark} {
		dir := t.TempDir()
		body := []byte(`{"version": 1, "hotkey": "Alt+/", "theme": "` + want + `"}`)
		if err := os.WriteFile(Path(dir), body, 0o644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		got, _, err := Load(dir)
		if err != nil {
			t.Fatalf("Load(%q): %v", want, err)
		}
		if got.Theme != want {
			t.Errorf("theme = %q, want %q", got.Theme, want)
		}
	}
}

func TestSaveLoadRoundTripTheme(t *testing.T) {
	dir := t.TempDir()
	want := Settings{Hotkey: "Alt+/", Theme: ThemeDark}
	if err := Save(dir, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, _, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Theme != want.Theme {
		t.Errorf("theme = %q, want %q", got.Theme, want.Theme)
	}
	if got.Hotkey != want.Hotkey {
		t.Errorf("hotkey = %q, want %q", got.Hotkey, want.Hotkey)
	}
}

func TestUpdatePreservesOtherFields(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Settings{Hotkey: "Alt+/", Theme: ThemeDark}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if err := Update(dir, func(s *Settings) error { s.Theme = ThemeLight; return nil }); err != nil {
		t.Fatalf("Update theme: %v", err)
	}
	got, _, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Theme != ThemeLight {
		t.Errorf("theme = %q, want light", got.Theme)
	}
	if got.Hotkey != "Alt+/" {
		t.Errorf("hotkey = %q, want Alt+/ preserved", got.Hotkey)
	}

	if err := Update(dir, func(s *Settings) error { s.Hotkey = "Ctrl+Alt+K"; return nil }); err != nil {
		t.Fatalf("Update hotkey: %v", err)
	}
	got, _, err = Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Hotkey != "Ctrl+Alt+K" {
		t.Errorf("hotkey = %q, want Ctrl+Alt+K", got.Hotkey)
	}
	if got.Theme != ThemeLight {
		t.Errorf("theme = %q, want light preserved after hotkey write", got.Theme)
	}
}

func TestUpdateMutateErrorLeavesFileUntouched(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Settings{Hotkey: "Alt+/", Theme: ThemeDark}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sentinel := errors.New("mutate refused")
	err := Update(dir, func(s *Settings) error {
		s.Theme = ThemeLight
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Update error = %v, want sentinel", err)
	}
	got, _, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Theme != ThemeDark {
		t.Errorf("theme = %q, want dark unchanged", got.Theme)
	}
}

func TestUpdateOnCorruptFileUsesDefaultsAndRewrites(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := Update(dir, func(s *Settings) error { s.Theme = ThemeDark; return nil }); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, source, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if source != SourceFile {
		t.Fatalf("source = %v, want SourceFile after rewrite", source)
	}
	if got.Theme != ThemeDark || got.Hotkey != DefaultHotkey {
		t.Errorf("got %+v, want dark theme and default hotkey", got)
	}
}

func TestUpdateDoesNotClobberWhenAnotherWriterIsReplacing(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Settings{Hotkey: "Alt+/", Theme: ThemeSystem}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Simulate the window in which an atomic replacement has already renamed
	// the old file away and its replacement temp is about to take the name.
	path := Path(dir)
	tmp := filepath.Join(dir, "."+FileName+"-999.tmp")
	if err := os.Rename(path, tmp); err != nil {
		t.Fatalf("rename: %v", err)
	}
	go func() {
		time.Sleep(3 * time.Millisecond)
		_ = os.Rename(tmp, path)
	}()

	if err := Update(dir, func(s *Settings) error { s.Theme = ThemeDark; return nil }); err != nil {
		t.Fatalf("Update during replacement: %v", err)
	}

	got, source, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if source != SourceFile {
		t.Fatalf("source = %v, want SourceFile", source)
	}
	if got.Hotkey != "Alt+/" {
		t.Errorf("hotkey = %q, want Alt+/ preserved across the replacement window", got.Hotkey)
	}
	if got.Theme != ThemeDark {
		t.Errorf("theme = %q, want dark", got.Theme)
	}
}
