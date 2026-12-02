package desktop

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/service"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/ui/settings"
	"github.com/mr-dadong/Xift/internal/version"
)

// styledButton draws a modern secondary settings button matching the main
// window's crisp hairline border and hover style.
func styledButton(c *ui.Context, label string, pal palette) ui.Element {
	return ui.Button(c, label).
		Background(pal.button).
		Border(1, pal.panelEdge).
		Radius(7).
		TextColor(pal.textStrong)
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
func (a *App) renderSettingsModal(c *ui.Context, pal palette) {
	if !a.SettingsOpen() {
		return
	}

	ui.DialogBase(c, &a.settingsOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(pal.backdrop).Transition(ui.ElementTransition{Colors: true})
		panel.
			Width(660).
			MinHeight(420).
			MaxWidthPercent(92).
			MaxHeightPercent(88).
			Padding(0).
			Background(pal.panel).
			Border(1, pal.panelEdge).
			Radius(12).
			Shadow(0, 18, 48, 0, pal.shadow).
			Transition(modalPanelMotion)

		ui.Column(c).Fill().Children(func() {
			a.renderSettingsHeader(c, pal)
			ui.Row(c).Fill().Grow(1).Children(func() {
				a.renderSettingsNav(c, pal)
				a.renderSettingsDetail(c, pal)
			})
		})
	})
}

// renderSettingsHeader draws the dialog title row with the close button.
//
// The header takes the App pointer because the close button shares the modal's
// closing path (ToggleSettings) instead of inventing a second one.
func (a *App) renderSettingsHeader(c *ui.Context, pal palette) {
	ui.Row(c).FillWidth().Padding(16, 18).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "设置").FontSize(16).FontWeight(600).TextColor(pal.textStrong).SingleLine()
		ui.Spacer(c)
		// A visible close control next to the title, sharing the modal's
		// closing path (ToggleSettings) instead of inventing a second one.
		// The vector icon carries the button's label for clicks and for
		// assistive technology.
		if iconButton(c, svgClose, "关闭设置", false, pal).Clicked() {
			a.ToggleSettings()
		}
	})
	ui.Divider(c)
}

// renderSettingsNav draws the section list on the left.
func (a *App) renderSettingsNav(c *ui.Context, pal palette) {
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
				row.Background(pal.rowSelected).TextColor(pal.selectedText)
			default:
				if row.Hovered() {
					row.Background(pal.navHover)
				}
				row.TextColor(pal.textMuted)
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
func (a *App) renderSettingsDetail(c *ui.Context, pal palette) {
	section := a.SettingsSectionForRender()
	ui.Scroll(c).Fill().Grow(1).Children(func() {
		ui.Column(c).FillWidth().Padding(18).Gap(14).Children(func() {
			switch section {
			case SettingsSectionIndex:
				a.renderSettingsIndexSection(c, pal)
			case SettingsSectionAbout:
				renderSettingsAboutSection(c, pal)
			default:
				a.renderSettingsGeneralSection(c, pal)
			}
		})
	})
}

// renderSettingsGeneralSection draws the hotkey form.
func (a *App) renderSettingsGeneralSection(c *ui.Context, pal palette) {
	a.mu.Lock()
	hotkey := a.currentHotkey
	status := a.settingsStatus
	statusOK := a.settingsStatusOK
	source := a.settingsSource
	warnings := append([]string(nil), a.shortcutWarnings...)
	a.mu.Unlock()

	ui.Text(c, "外观").FontSize(14).TextColor(pal.textBody).SingleLine()
	ui.Text(c, "选择界面配色；跟随系统时随系统的明暗外观切换。点击即生效并保存。").
		FontSize(11).TextColor(pal.textMuted).SingleLine()
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		current := a.ThemeModeForRender()
		for _, choice := range []string{settings.ThemeSystem, settings.ThemeLight, settings.ThemeDark} {
			choice := choice
			label := themeModeLabel(choice)
			button := ui.Button(c, label)
			if choice == current {
				button.
					Background(pal.rowSelected).
					Border(1, pal.rowSelected).
					TextColor(pal.selectedText)
			} else {
				button.
					Background(pal.button).
					Border(1, pal.panelEdge).
					TextColor(pal.textStrong)
			}
			if button.Clicked() && choice != current {
				_ = a.SetThemeModePersisted(choice)
			}
		}
	})
	ui.Divider(c)

	ui.Text(c, "全局唤起快捷键").FontSize(14).TextColor(pal.textBody).SingleLine()
	ui.Text(c, "用一个修饰键组合唤起主窗口，例如 Ctrl+Alt+Space 或 Alt+/。").
		FontSize(11).TextColor(pal.textMuted).SingleLine()
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		ui.TextInput(c, &a.settingsBuf).
			Placeholder("Ctrl+Alt+Space").
			Grow(1).
			Background(pal.input).
			Border(1, pal.panelEdge).
			TextColor(pal.textStrong).
			PlaceholderColor(pal.textFaint).
			CaretColor(pal.accent)
		if styledButton(c, "保存", pal).Clicked() {
			a.saveHotkeyFromSettings()
		}
		if styledButton(c, "恢复默认", pal).Clicked() {
			a.applyHotkeySetting(defaultHotkey())
		}
	})
	ui.Text(c, "当前生效："+orDash(hotkey)).FontSize(12).TextColor(pal.accent).SingleLine()

	if status != "" {
		color := pal.errorText
		if statusOK {
			color = pal.okText
		}
		ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(pal.banner).Children(func() {
			ui.Text(c, status).FontSize(12).TextColor(color).SingleLine()
		})
	}
	if source == "corrupt" {
		ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(pal.warnBG).Children(func() {
			ui.Text(c, "设置文件已损坏，已回退为默认值；保存后即可覆盖。").
				FontSize(12).TextColor(pal.warnText).SingleLine()
		})
	}
	for _, w := range warnings {
		ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(pal.warnBG).Children(func() {
			ui.Text(c, w).FontSize(12).TextColor(pal.warnText).SingleLine()
		})
	}
	ui.Text(c, "关闭窗口后 30 秒释放图形资源，托盘与快捷键继续可用。").
		FontSize(11).TextColor(pal.textFaint).SingleLine()
}

// renderSettingsIndexSection draws read-only index diagnostics.
func (a *App) renderSettingsIndexSection(c *ui.Context, pal palette) {
	snap := a.search.Snapshot()

	ui.Text(c, "索引").FontSize(14).TextColor(pal.textBody).SingleLine()

	dataDir := storage.DefaultDataDir()
	a.mu.Lock()
	if a.settingsDir != "" {
		dataDir = a.settingsDir
	}
	busy := a.serviceBusy
	a.mu.Unlock()
	renderSettingsField(c, "数据目录", orDash(dataDir), pal)
	info := service.StatusInfo{State: service.StateUnsupported}
	if a.serviceBridge != nil {
		info = a.serviceBridge.Status()
	}

	state := "未连接"
	switch {
	case busy:
		state = "切换中"
	case info.State == service.StateStarting:
		state = "启动中"
	case snap.Disconnected || info.State == service.StateStopped:
		state = "未连接"
	case snap.IndexError != "":
		state = "出错：" + snap.IndexError
	case snap.Indexing:
		state = "索引中"
	case snap.IndexDone || snap.SessionID != 0:
		state = "已完成"
	}
	switch {
	case info.Installed:
		state += " · MFT 模式"
	case info.State == service.StateNotInstalled:
		state += " · 普通模式"
	}
	renderSettingsField(c, "索引状态", state, pal)
	if snap.IndexedNodes > 0 || snap.IndexDone {
		renderSettingsField(c, "已索引", formatCount(snap.IndexedNodes)+" 项", pal)
	} else {
		renderSettingsField(c, "已索引", "暂无", pal)
	}
	if snap.ElapsedMS > 0 {
		renderSettingsField(c, "上次扫描", formatElapsedSeconds(snap.ElapsedMS), pal)
	}
	if snap.Workers > 0 {
		renderSettingsField(c, "后台并发", strconv.Itoa(snap.Workers), pal)
	}
	if len(snap.Volumes) > 0 {
		renderSettingsField(c, "扫描卷", formatVolumeScans(snap.Volumes), pal)
	}
	if snap.Disconnected || snap.Total == 0 {
		renderSettingsField(c, "命中统计", "暂无", pal)
	} else {
		renderSettingsField(c, "命中统计", formatCount(snap.Total)+" 条（可浏览 "+formatCount(uint64(snap.Retained))+" 条）", pal)
	}

	a.renderWindowsMFTServiceActions(c, dataDir, info, busy, pal)

	ui.Text(c, "索引数据本身只读展示，不会在这里删除或修改用户文件。").
		FontSize(11).TextColor(pal.textFaint).SingleLine()
}

// renderWindowsMFTServiceActions 管理当前索引后端的模式，连接结果由上方状态显示。
func (a *App) renderWindowsMFTServiceActions(c *ui.Context, dataDir string, info service.StatusInfo, busy bool, pal palette) {
	if info.State == service.StateUnsupported {
		return
	}
	if info.State == service.StateUnknown {
		ui.Text(c, "无法读取 Windows 索引模式").FontSize(11).TextColor(pal.warnText).SingleLine()
		return
	}

	ui.Divider(c)
	if busy {
		ui.Text(c, "正在切换索引模式…").FontSize(11).TextColor(pal.okText).SingleLine()
		return
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if info.State == service.StateNotInstalled || info.State == service.StateStopped {
			label := "启用极速 MFT 服务"
			if info.Installed {
				label = "启动 MFT 服务"
			}
			if styledButton(c, label, pal).Clicked() {
				a.changeIndexMode(func() error {
					sid, err := a.serviceBridge.CurrentUserSID()
					if err != nil {
						return err
					}
					return a.serviceBridge.InstallElevated(dataDir, sid)
				})
			}
		}
		if info.Installed && info.State != service.StateStarting && styledButton(c, "卸载 MFT 服务", pal).Clicked() {
			a.changeIndexMode(a.serviceBridge.UninstallElevated)
		}
	})
	a.mu.Lock()
	feedback, failed := a.serviceFeedback, a.serviceFeedbackE
	a.mu.Unlock()
	if feedback != "" {
		color := pal.okText
		if failed {
			color = pal.warnText
		}
		ui.Text(c, feedback).FontSize(11).TextColor(color).SingleLine()
	}
}

// changeIndexMode 在后台等待 UAC 和管理命令，避免阻塞窗口。
func (a *App) changeIndexMode(change func() error) {
	a.mu.Lock()
	if a.serviceBusy {
		a.mu.Unlock()
		return
	}
	a.serviceBusy = true
	a.mu.Unlock()

	go func() {
		err := change()
		if err == nil {
			a.search.Disconnect()
			a.search.RefreshIndexStatus()
		}
		a.mu.Lock()
		a.serviceBusy = false
		a.serviceFeedbackE = err != nil
		if err != nil {
			a.serviceFeedback = err.Error()
		} else {
			a.serviceFeedback = "已切换索引模式"
		}
		a.mu.Unlock()
		if a.host != nil {
			a.host.Invalidate()
		}
	}()
}

// renderSettingsAboutSection draws the build identity.
func renderSettingsAboutSection(c *ui.Context, pal palette) {
	info := version.Current("Xift")
	ui.Text(c, "关于").FontSize(14).TextColor(pal.textBody).SingleLine()
	renderSettingsField(c, "应用", info.Name, pal)
	renderSettingsField(c, "版本", info.Version, pal)
	renderSettingsField(c, "提交", info.Commit, pal)
	renderSettingsField(c, "构建时间", info.BuildDate, pal)
}

// renderSettingsField draws one label/value line of a read-only section.
func renderSettingsField(c *ui.Context, label, value string, pal palette) {
	ui.Row(c).FillWidth().Gap(12).Children(func() {
		ui.Text(c, label).Width(90).FontSize(12).TextColor(pal.textMuted).SingleLine()
		ui.Text(c, value).Grow(1).FontSize(12).TextColor(pal.textBody)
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

// formatElapsedSeconds renders a scan duration with one decimal for the
// settings diagnostics.
func formatElapsedSeconds(ms int64) string {
	return fmt.Sprintf("%.1f 秒", float64(ms)/1000.0)
}

// formatVolumeScans renders per-volume scan mode and reason codes.
func formatVolumeScans(vols []ipc.VolumeScanStatus) string {
	parts := make([]string, 0, len(vols))
	for _, v := range vols {
		name := strings.TrimRight(v.Root, `\/:`)
		if name == "" {
			name = v.Root
		}
		part := name + ": " + v.Mode
		if v.Reason != "" {
			part += " (" + v.Reason + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " | ")
}
