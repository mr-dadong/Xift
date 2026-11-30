package desktop

import (
	"github.com/egoist/mygo/ui"
)

// renderSettingsPage draws the in-window settings form.
//
// The page replaces the result list rather than opening a second window: the
// app has a single window, and the search shortcuts keep working while it is
// open so the user can always get back to results.
func (a *App) renderSettingsPage(c *ui.Context) {
	a.mu.Lock()
	hotkey := a.currentHotkey
	status := a.settingsStatus
	statusOK := a.settingsStatusOK
	source := a.settingsSource
	warnings := append([]string(nil), a.shortcutWarnings...)
	a.mu.Unlock()

	ui.Column(c).Fill().Grow(1).Padding(20).Gap(14).Children(func() {
		ui.Text(c, "设置").FontSize(18).TextColor(ui.Hex("#f3f4f6")).SingleLine()

		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, "全局唤起快捷键").FontSize(13).TextColor(ui.Hex("#d1d5db")).SingleLine()
			ui.Text(c, "用一个修饰键组合唤起主窗口，例如 Ctrl+Alt+Space 或 Alt+/。").
				FontSize(11).TextColor(ui.Hex("#9ca3af")).SingleLine()
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.TextInput(c, &a.settingsBuf).
					Placeholder("Ctrl+Alt+Space").
					Grow(1)
				if ui.Button(c, "保存").Clicked() {
					a.saveHotkeyFromSettings()
				}
				if ui.Button(c, "恢复默认").Clicked() {
					a.applyHotkeySetting(defaultHotkey())
				}
			})
			ui.Text(c, "当前生效："+orDash(hotkey)).FontSize(12).TextColor(ui.Hex("#93c5fd")).SingleLine()
		})

		if status != "" {
			color := ui.Hex("#fca5a5")
			if statusOK {
				color = ui.Hex("#86efac")
			}
			ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(ui.Hex("#1e293b")).Children(func() {
				ui.Text(c, status).FontSize(12).TextColor(color).SingleLine()
			})
		}

		if source == "corrupt" {
			ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(ui.Hex("#3b2a14")).Children(func() {
				ui.Text(c, "设置文件已损坏，已回退为默认值；保存后即可覆盖。").
					FontSize(12).TextColor(ui.Hex("#fcd34d")).SingleLine()
			})
		}

		for _, w := range warnings {
			ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(ui.Hex("#3b2a14")).Children(func() {
				ui.Text(c, w).FontSize(12).TextColor(ui.Hex("#fcd34d")).SingleLine()
			})
		}

		ui.Text(c, "关闭窗口后 30 秒释放图形资源，托盘与快捷键继续可用。Esc 隐藏窗口。").
			FontSize(11).TextColor(ui.Hex("#6b7280")).SingleLine()
	})
}

// orDash renders an empty value readably.
func orDash(s string) string {
	if s == "" {
		return "（无）"
	}
	return s
}
