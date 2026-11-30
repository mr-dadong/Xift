package desktop

import "github.com/mr-dadong/Xift/internal/ui/settings"

// settingsPayload builds the value persisted for a hotkey change.
func settingsPayload(acc string) settings.Settings {
	return settings.Settings{Hotkey: acc}
}

// fileSettingsStoreImpl is exported for callers that need the concrete
// production store without depending on the unexported type.
type fileSettingsStoreImpl struct{}

// NewFileSettingsStore returns the production settings store (data directory JSON).
func NewFileSettingsStore() SettingsStore {
	return fileSettingsStoreImpl{}
}

func (fileSettingsStoreImpl) Load(dir string) (settings.Settings, settings.Source, error) {
	return settings.Load(dir)
}

func (fileSettingsStoreImpl) Save(dir string, s settings.Settings) error {
	return settings.Save(dir, s)
}
