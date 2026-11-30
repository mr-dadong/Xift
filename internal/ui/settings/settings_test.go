package settings

import (
	"os"
	"path/filepath"
	"testing"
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
