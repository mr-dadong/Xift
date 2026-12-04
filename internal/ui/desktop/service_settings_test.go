package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/service"
)

type fakeServiceBridge struct {
	status         service.StatusInfo
	sid            string
	installDataDir string
	installUserSID string
	installCalls   int
	uninstallCalls int
	installErr     error
	uninstallErr   error
}

func (f *fakeServiceBridge) Status() service.StatusInfo { return f.status }
func (f *fakeServiceBridge) CurrentUserSID() (string, error) {
	return f.sid, nil
}
func (f *fakeServiceBridge) InstallElevated(dataDir, userSID string) error {
	f.installCalls++
	f.installDataDir = dataDir
	f.installUserSID = userSID
	return f.installErr
}
func (f *fakeServiceBridge) UninstallElevated() error {
	f.uninstallCalls++
	return f.uninstallErr
}

func TestSettingsFastRebuildAndLegacyServiceUninstall(t *testing.T) {
	bridge := &fakeServiceBridge{
		status: service.StatusInfo{State: service.StateNotInstalled},
		sid:    "S-1-5-21-1-2-3-1001",
	}
	app := NewApp(AppConfig{
		Host:          &fakeWindowHost{},
		Clock:         newFakeClock(),
		ServiceBridge: bridge,
	})
	t.Cleanup(func() { app.Quit() })
	rebuildCalls := 0
	app.SetFastRebuildHandler(func() { rebuildCalls++ })
	app.ShowMain()
	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)

	tester := ui.NewTester(app.renderView, 900, 620)
	tester.Frame()
	if tester.HasText("启用极速 MFT 服务") {
		t.Fatalf("texts = %v, must not promote persistent MFT service installation", tester.Texts())
	}
	if !tester.HasText("极速重建索引") {
		t.Fatalf("texts = %v, want one-shot fast rebuild button", tester.Texts())
	}
	if err := tester.Click("极速重建索引"); err != nil {
		t.Fatalf("click fast rebuild button: %v", err)
	}
	tester.Frame()
	if rebuildCalls != 1 {
		t.Fatalf("rebuildCalls = %d, want 1", rebuildCalls)
	}

	// If a legacy service is already installed, an uninstall button is still available.
	app.SetFastIndexState(false, "")
	bridge.status = service.StatusInfo{State: service.StateRunning, Installed: true, Running: true}
	tester.Frame()
	if !tester.HasText("卸载旧 MFT 服务") {
		t.Fatalf("texts = %v, want legacy service uninstall button when installed", tester.Texts())
	}
	if err := tester.Click("卸载旧 MFT 服务"); err != nil {
		t.Fatalf("click uninstall button: %v", err)
	}
	tester.Frame()
	if bridge.uninstallCalls != 1 {
		t.Fatalf("uninstallCalls = %d, want 1", bridge.uninstallCalls)
	}
}

func TestServiceSettingsHiddenWhenUnsupported(t *testing.T) {
	bridge := &fakeServiceBridge{status: service.StatusInfo{State: service.StateUnsupported}}
	app := NewApp(AppConfig{
		Host:          &fakeWindowHost{},
		Clock:         newFakeClock(),
		ServiceBridge: bridge,
	})
	t.Cleanup(func() { app.Quit() })
	app.ShowMain()
	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)

	tester := ui.NewTester(app.renderView, 900, 620)
	tester.Frame()
	if tester.HasText("极速重建索引") || tester.HasText("极速 MFT 服务") {
		t.Fatalf("texts = %v, must hide Windows elevated index controls on unsupported platforms", tester.Texts())
	}
}

func TestFirstScanPromptModalChoices(t *testing.T) {
	for _, tc := range []struct {
		name   string
		button string
		want   string
	}{
		{"fast", "极速建立索引（推荐）", "fast"},
		{"normal", "普通模式建立索引", "normal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp(AppConfig{
				Host:  &fakeWindowHost{},
				Clock: newFakeClock(),
			})
			t.Cleanup(func() { app.Quit() })
			var got string
			app.SetFirstScanChoiceHandler(func(mode string) { got = mode })
			app.ShowMain()
			app.SetFirstScanPrompt(true)

			tester := ui.NewTester(app.renderView, 900, 620)
			tester.Frame()
			if !tester.HasText("首次建立本地索引") {
				t.Fatalf("texts = %v, want first-scan prompt dialog", tester.Texts())
			}
			if err := tester.Click(tc.button); err != nil {
				t.Fatalf("click %q: %v", tc.button, err)
			}
			tester.Frame()
			if got != tc.want {
				t.Fatalf("choice = %q, want %q", got, tc.want)
			}
			if tester.HasText("首次建立本地索引") {
				t.Fatal("first-scan prompt dialog remained open after selection")
			}
		})
	}
}
