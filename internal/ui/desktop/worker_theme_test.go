package desktop

import (
	"testing"

	"github.com/mr-dadong/Xift/internal/ui/settings"
)

func TestTraySupervisorHotkeySaveKeepsTheme(t *testing.T) {
	dir := t.TempDir()
	store := NewFileSettingsStore()
	if err := store.Save(dir, settings.Settings{Hotkey: settings.DefaultHotkey, Theme: settings.ThemeDark}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	sup := NewTraySupervisor(TraySupervisorConfig{
		IdleDelay:    24 * 3600 * 1e9,
		Spawner:      func(mode WindowMode) (WorkerProcess, error) { return newFakeWorkerProc(7001), nil },
		HotkeyBinder: &fakeHotkeyBinder{},
		HotkeyStore:  store,
		SettingsDir:  dir,
	})
	t.Cleanup(sup.Quit)

	// A handle without stdin exercises the bind → persist path; the reply
	// write fails harmlessly, as it would with a dead worker.
	sup.handleHotkeyRequest(&workerHandle{}, "Ctrl+Alt+K")

	got, _, err := settings.Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Hotkey != "Ctrl+Alt+K" {
		t.Errorf("hotkey = %q, want Ctrl+Alt+K", got.Hotkey)
	}
	if got.Theme != settings.ThemeDark {
		t.Errorf("theme = %q, want dark preserved by the tray hotkey save", got.Theme)
	}
}

func TestWorkerThemeEventIsForwardedToTheAppearanceSource(t *testing.T) {
	var sources []string
	sup := NewTraySupervisor(TraySupervisorConfig{
		IdleDelay: 24 * 3600 * 1e9,
		Spawner:   func(mode WindowMode) (WorkerProcess, error) { return newFakeWorkerProc(7002), nil },
		ThemeSink: func(mode string) { sources = append(sources, mode) },
	})
	t.Cleanup(sup.Quit)

	sup.ShowMain()
	waitForCondition(t, 2e9, func() bool {
		sup.mu.Lock()
		defer sup.mu.Unlock()
		return sup.worker != nil
	})
	sup.mu.Lock()
	h := sup.worker
	sup.mu.Unlock()
	h.proc.(*fakeWorkerProc).emitEvent(WorkerEvent{Evt: "theme", Theme: settings.ThemeDark})

	waitForCondition(t, 2e9, func() bool { return len(sources) == 1 })
	if sources[0] != settings.ThemeDark {
		t.Errorf("theme sink received %q, want dark", sources[0])
	}
}
