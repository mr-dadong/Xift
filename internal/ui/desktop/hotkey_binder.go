package desktop

import "github.com/mr-dadong/Xift/internal/ui/platform"

// adapterHotkeyBinder adapts the platform adapter to HotkeyBinder.
//
// The tray host process is the only place that may touch OS shortcut state, so
// the worker's settings page goes through this type via the supervisor.
type adapterHotkeyBinder struct {
	adapter *platform.Adapter
}

// NewAdapterHotkeyBinder wraps the platform adapter for rebinding.
func NewAdapterHotkeyBinder(a *platform.Adapter) HotkeyBinder {
	if a == nil {
		return nil
	}
	return adapterHotkeyBinder{adapter: a}
}

func (b adapterHotkeyBinder) Bind(acc string) error {
	return b.adapter.SetHotkey(acc)
}

func (b adapterHotkeyBinder) Current() string {
	return b.adapter.Hotkey()
}
