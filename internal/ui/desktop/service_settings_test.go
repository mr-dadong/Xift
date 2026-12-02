package desktop

import (
	"errors"
	"testing"
	"time"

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

func TestServiceSettingsInstallAndUninstallFlow(t *testing.T) {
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
	app.mu.Lock()
	app.settingsDir = `C:\Users\alice\AppData\Local\xift`
	app.mu.Unlock()
	app.ShowMain()
	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)

	tester := ui.NewTester(app.renderView, 900, 620)
	tester.Frame()
	if !tester.HasText("启用极速 MFT 服务") {
		t.Fatalf("texts = %v, want install button when not installed", tester.Texts())
	}
	if err := tester.Click("启用极速 MFT 服务"); err != nil {
		t.Fatalf("click install button: %v", err)
	}
	waitForCondition(t, time.Second, func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.serviceFeedback == "已切换索引模式"
	})
	if bridge.installCalls != 1 {
		t.Fatalf("installCalls = %d, want 1", bridge.installCalls)
	}
	if bridge.installDataDir != `C:\Users\alice\AppData\Local\xift` || bridge.installUserSID != "S-1-5-21-1-2-3-1001" {
		t.Fatalf("install args = (%q, %q), want dataDir + userSID", bridge.installDataDir, bridge.installUserSID)
	}

	// Switch bridge to Running -> Uninstall button appears and invokes UninstallElevated.
	bridge.status = service.StatusInfo{State: service.StateRunning, Installed: true, Running: true}
	bridge.uninstallErr = errors.New("已取消管理员授权")
	tester.Frame()
	if !tester.HasText("卸载 MFT 服务") {
		t.Fatalf("texts = %v, want uninstall button when installed", tester.Texts())
	}
	if err := tester.Click("卸载 MFT 服务"); err != nil {
		t.Fatalf("click uninstall button: %v", err)
	}
	waitForCondition(t, time.Second, func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.serviceFeedbackE && app.serviceFeedback == "已取消管理员授权"
	})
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
	if tester.HasText("启用极速 MFT 服务") || tester.HasText("卸载 MFT 服务") {
		t.Fatalf("texts = %v, must hide Windows service section on unsupported platforms", tester.Texts())
	}
}

func TestServiceSettingsDoesNotReportDisconnectedServiceReady(t *testing.T) {
	app := NewApp(AppConfig{
		Host:  &fakeWindowHost{},
		Clock: newFakeClock(),
		ServiceBridge: &fakeServiceBridge{
			status: service.StatusInfo{State: service.StateRunning, Installed: true, Running: true},
		},
	})
	t.Cleanup(func() { app.Quit() })
	app.ShowMain()
	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)
	tester := ui.NewTester(app.renderView, 1000, 680)
	tester.Frame()
	if !tester.HasText("未连接 · MFT 模式") {
		t.Fatalf("Windows 服务已启动时仍应显示实际连接状态，当前文本 %v", tester.Texts())
	}
}
