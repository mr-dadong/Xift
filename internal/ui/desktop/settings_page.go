package desktop

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/version"
)

// Settings panel colors, kept beside the main window's hardcoded dark palette
// because the app does not use MyGo's theme system.
var (
	settingsBackdrop   = ui.RGBA(0, 0, 0, 0.55)
	settingsPanelBG    = ui.Hex("#1b1e25")
	settingsPanelEdge  = ui.Hex("#2c313b")
	settingsNavActive  = ui.Hex("#264f78")
	settingsNavHover   = ui.Hex("#21252d")
	settingsTextStrong = ui.Hex("#f3f4f6")
	settingsTextMuted  = ui.Hex("#9ca3af")
	settingsTextBody   = ui.Hex("#d1d5db")
	settingsTextAccent = ui.Hex("#93c5fd")
	settingsBannerBG   = ui.Hex("#1e293b")
	settingsWarnBG     = ui.Hex("#3b2a14")
	settingsWarnText   = ui.Hex("#fcd34d")
	settingsErrorText  = ui.Hex("#fca5a5")
	settingsOKText     = ui.Hex("#86efac")
	settingsTextFaint  = ui.Hex("#6b7280")
	settingsInputBG    = ui.Hex("#12151b")
)

// styledButton draws a button in the panel's dark palette instead of the
// toolkit theme's, which is light and stands out against the dark window.
func styledButton(c *ui.Context, label string) ui.Element {
	return ui.Button(c, label).
		Background(ui.Hex("#262b34")).
		Border(1, settingsPanelEdge).
		TextColor(settingsTextStrong)
}

// settingsNavItems lists the sections in the order the navigation shows them.
var settingsNavItems = []struct{ id, label string }{
	{SettingsSectionGeneral, "通用"},
	{SettingsSectionIndex, "索引"},
	{SettingsSectionAbout, "关于"},
}

// renderSettingsModal draws the settings dialog over the main window.
//
// It used to replace the result list in place, which threw away the search
// context and made Escape hide the whole window. A dialog keeps the results
// underneath, closes on Escape or a click on the backdrop, and makes the
// window's shortcuts wait while it shows.
func (a *App) renderSettingsModal(c *ui.Context) {
	if !a.SettingsOpen() {
		return
	}

	ui.DialogBase(c, &a.settingsOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(settingsBackdrop)
		panel.
			Width(660).
			MinHeight(420).
			MaxWidthPercent(92).
			MaxHeightPercent(88).
			Padding(0).
			Background(settingsPanelBG).
			Border(1, settingsPanelEdge).
			Radius(10).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.45))

		ui.Column(c).Fill().Children(func() {
			renderSettingsHeader(c)
			ui.Row(c).Fill().Grow(1).Children(func() {
				a.renderSettingsNav(c)
				a.renderSettingsDetail(c)
			})
		})
	})
}

// renderSettingsHeader draws the dialog title row.
func renderSettingsHeader(c *ui.Context) {
	ui.Row(c).FillWidth().Padding(16, 18).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "设置").FontSize(16).FontWeight(600).TextColor(settingsTextStrong).SingleLine()
		ui.Spacer(c)
		ui.Text(c, "Esc 关闭").FontSize(11).TextColor(settingsTextFaint).SingleLine()
	})
	ui.Divider(c)
}

// renderSettingsNav draws the section list on the left.
func (a *App) renderSettingsNav(c *ui.Context) {
	current := a.SettingsSectionForRender()
	ui.Column(c).Width(168).FillHeight().Padding(10, 8).Gap(2).Children(func() {
		for _, item := range settingsNavItems {
			item := item
			row := ui.Row(c).
				FillWidth().
				Padding(8, 10).
				Radius(6).
				Focusable().
				Role(ui.RoleButton)
			switch {
			case item.id == current:
				row.Background(settingsNavActive).TextColor(settingsTextStrong)
			default:
				if row.Hovered() {
					row.Background(settingsNavHover)
				}
				row.TextColor(settingsTextMuted)
			}
			row.Children(func() {
				ui.Text(c, item.label).FontSize(13).SingleLine()
			})
			if row.Clicked() {
				a.SetSettingsSection(item.id)
			}
		}
	})
}

// renderSettingsDetail draws the right-hand detail of the current section.
func (a *App) renderSettingsDetail(c *ui.Context) {
	section := a.SettingsSectionForRender()
	ui.Scroll(c).Fill().Grow(1).Children(func() {
		ui.Column(c).FillWidth().Padding(18).Gap(14).Children(func() {
			switch section {
			case SettingsSectionIndex:
				a.renderSettingsIndexSection(c)
			case SettingsSectionAbout:
				renderSettingsAboutSection(c)
			default:
				a.renderSettingsGeneralSection(c)
			}
		})
	})
}

// renderSettingsGeneralSection draws the hotkey form.
func (a *App) renderSettingsGeneralSection(c *ui.Context) {
	a.mu.Lock()
	hotkey := a.currentHotkey
	status := a.settingsStatus
	statusOK := a.settingsStatusOK
	source := a.settingsSource
	warnings := append([]string(nil), a.shortcutWarnings...)
	a.mu.Unlock()

	ui.Text(c, "全局唤起快捷键").FontSize(14).TextColor(settingsTextBody).SingleLine()
	ui.Text(c, "用一个修饰键组合唤起主窗口，例如 Ctrl+Alt+Space 或 Alt+/。").
		FontSize(11).TextColor(settingsTextMuted).SingleLine()
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		ui.TextInput(c, &a.settingsBuf).
			Placeholder("Ctrl+Alt+Space").
			Grow(1).
			Background(settingsInputBG).
			Border(1, settingsPanelEdge).
			TextColor(settingsTextStrong).
			PlaceholderColor(settingsTextFaint).
			CaretColor(settingsTextAccent)
		if styledButton(c, "保存").Clicked() {
			a.saveHotkeyFromSettings()
		}
		if styledButton(c, "恢复默认").Clicked() {
			a.applyHotkeySetting(defaultHotkey())
		}
	})
	ui.Text(c, "当前生效："+orDash(hotkey)).FontSize(12).TextColor(settingsTextAccent).SingleLine()

	if status != "" {
		color := settingsErrorText
		if statusOK {
			color = settingsOKText
		}
		ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(settingsBannerBG).Children(func() {
			ui.Text(c, status).FontSize(12).TextColor(color).SingleLine()
		})
	}
	if source == "corrupt" {
		ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(settingsWarnBG).Children(func() {
			ui.Text(c, "设置文件已损坏，已回退为默认值；保存后即可覆盖。").
				FontSize(12).TextColor(settingsWarnText).SingleLine()
		})
	}
	for _, w := range warnings {
		ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(settingsWarnBG).Children(func() {
			ui.Text(c, w).FontSize(12).TextColor(settingsWarnText).SingleLine()
		})
	}
	ui.Text(c, "关闭窗口后 30 秒释放图形资源，托盘与快捷键继续可用。").
		FontSize(11).TextColor(settingsTextFaint).SingleLine()
}

// renderSettingsIndexSection draws read-only index diagnostics.
func (a *App) renderSettingsIndexSection(c *ui.Context) {
	snap := a.search.Snapshot()

	ui.Text(c, "索引").FontSize(14).TextColor(settingsTextBody).SingleLine()

	dataDir := storage.DefaultDataDir()
	a.mu.Lock()
	if a.settingsDir != "" {
		dataDir = a.settingsDir
	}
	a.mu.Unlock()
	renderSettingsField(c, "数据目录", orDash(dataDir))

	state := "未连接"
	switch {
	case snap.IndexError != "":
		state = "出错：" + snap.IndexError
	case snap.Indexing:
		state = "索引中"
	case snap.IndexDone || snap.SessionID != 0:
		state = "已完成"
	}
	renderSettingsField(c, "索引状态", state)
	if snap.Indexing {
		renderSettingsField(c, "已索引", formatCount(snap.IndexedNodes))
	} else {
		renderSettingsField(c, "已索引", "暂无")
	}
	if snap.Disconnected || snap.Total == 0 {
		renderSettingsField(c, "命中统计", "暂无")
	} else {
		renderSettingsField(c, "命中统计", formatCount(snap.Total)+" 条（可浏览 "+formatCount(uint64(snap.Retained))+" 条）")
	}
	ui.Text(c, "本分区只展示只读状态，不能在这里修改索引。").
		FontSize(11).TextColor(settingsTextFaint).SingleLine()
}

// renderSettingsAboutSection draws the build identity.
func renderSettingsAboutSection(c *ui.Context) {
	info := version.Current("Xift")
	ui.Text(c, "关于").FontSize(14).TextColor(settingsTextBody).SingleLine()
	renderSettingsField(c, "应用", info.Name)
	renderSettingsField(c, "版本", info.Version)
	renderSettingsField(c, "提交", info.Commit)
	renderSettingsField(c, "构建时间", info.BuildDate)
}

// renderSettingsField draws one label/value line of a read-only section.
func renderSettingsField(c *ui.Context, label, value string) {
	ui.Row(c).FillWidth().Gap(12).Children(func() {
		ui.Text(c, label).Width(90).FontSize(12).TextColor(settingsTextMuted).SingleLine()
		ui.Text(c, value).Grow(1).FontSize(12).TextColor(settingsTextBody)
	})
}

// formatCount renders a count with thousands separators so large index
// sizes stay readable.
func formatCount(n uint64) string {
	s := strconv.FormatUint(n, 10)
	if len(s) <= 3 {
		return s
	}
	out := make([]byte, 0, len(s)+len(s)/3)
	lead := len(s) % 3
	if lead == 0 {
		lead = 3
	}
	out = append(out, s[:lead]...)
	for i := lead; i < len(s); i += 3 {
		out = append(out, ',')
		out = append(out, s[i:i+3]...)
	}
	return string(out)
}

// orDash renders an empty value readably.
func orDash(s string) string {
	if s == "" {
		return "（无）"
	}
	return s
}
