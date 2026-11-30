// Package settings stores user preferences for the desktop UI.
//
// Preferences live in a small JSON file next to the index data. A missing or
// damaged file must never block startup: the loader falls back to the built-in
// defaults and reports why, so the settings page can explain the fallback.
package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/mr-dadong/Xift/internal/fsatomic"
)

// FileName is the settings file name inside the data directory.
const FileName = "settings.json"

// schemaVersion guards future migrations; the loader only accepts this version.
const schemaVersion = 1

// DefaultHotkey is the global shortcut that shows the main window.
//
// It deliberately avoids Alt+Space: that combination is the Windows system
// window menu and is also claimed by popular launchers (uTools, PowerToys Run,
// Listary), so registering it fails on most machines.
const DefaultHotkey = "Ctrl+Alt+Space"

// Source reports where the loaded settings came from.
type Source int

const (
	// SourceDefault means no settings file existed.
	SourceDefault Source = iota
	// SourceFile means the settings file was read successfully.
	SourceFile
	// SourceCorrupt means the file existed but could not be used; defaults apply.
	SourceCorrupt
)

// String makes the source readable in logs and UI text.
func (s Source) String() string {
	switch s {
	case SourceFile:
		return "file"
	case SourceCorrupt:
		return "corrupt"
	default:
		return "default"
	}
}

// Appearance theme values persisted in Settings.Theme.
const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"
)

// NormalizeTheme maps any value to a supported theme, defaulting to system.
func NormalizeTheme(theme string) string {
	switch theme {
	case ThemeLight, ThemeDark:
		return theme
	default:
		return ThemeSystem
	}
}

// Settings holds the persisted user preferences.
type Settings struct {
	Hotkey string `json:"hotkey"`
	Theme  string `json:"theme"`
}

// withDefaults fills empty fields so callers always get a usable value.
func (s Settings) withDefaults() Settings {
	if strings.TrimSpace(s.Hotkey) == "" {
		s.Hotkey = DefaultHotkey
	}
	s.Theme = NormalizeTheme(s.Theme)
	return s
}

// file is the on-disk representation.
type file struct {
	Version int    `json:"version"`
	Hotkey  string `json:"hotkey"`
	Theme   string `json:"theme,omitempty"`
}

// Path returns the settings file path inside dir.
func Path(dir string) string {
	return filepath.Join(dir, FileName)
}

// Load reads the settings file from dir.
//
// A missing file yields the defaults with SourceDefault. A file that cannot be
// parsed, or that carries an unsupported schema version, yields the defaults
// with SourceCorrupt plus the parse error so the UI can explain it. Other IO
// errors also fall back, because starting with defaults beats refusing to run.
//
// The read goes through ReadFileStable: the other process replaces the file
// atomically, and the brief absence of the target name during a replacement
// must not be mistaken for "no settings file".
func Load(dir string) (Settings, Source, error) {
	path := Path(dir)
	data, err := fsatomic.ReadFileStable(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Settings{}.withDefaults(), SourceDefault, nil
		}
		return Settings{}.withDefaults(), SourceCorrupt, err
	}

	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return Settings{}.withDefaults(), SourceCorrupt, err
	}
	if f.Version != 0 && f.Version != schemaVersion {
		return Settings{}.withDefaults(), SourceCorrupt,
			errors.New("settings: unsupported schema version")
	}
	return Settings{Hotkey: f.Hotkey, Theme: f.Theme}.withDefaults(), SourceFile, nil
}

// Save writes s to dir atomically. The caller keeps using the in-memory value
// when this fails: a read-only data directory must not disable the hotkey for
// the current session.
func Save(dir string, s Settings) error {
	s = s.withDefaults()
	data, err := json.MarshalIndent(file{Version: schemaVersion, Hotkey: s.Hotkey, Theme: s.Theme}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsatomic.WriteFileSync(Path(dir), data, 0o644)
}

// Update applies mutate to the settings on disk and saves the result, so a
// writer that owns one field cannot reset the others.
//
// A corrupt file is replaced with the mutated defaults; a file that merely
// could not be read is an error, never a reason to overwrite it.
func Update(dir string, mutate func(*Settings) error) error {
	s, source, err := Load(dir)
	if err != nil {
		if source != SourceCorrupt {
			return err
		}
		// A corrupt file falls back to defaults; the save below replaces it.
		s = Settings{}.withDefaults()
	}
	if err := mutate(&s); err != nil {
		return err
	}
	return Save(dir, s)
}
