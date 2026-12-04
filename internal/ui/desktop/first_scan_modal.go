package desktop

import (
	"github.com/egoist/mygo/ui"

	"github.com/mr-dadong/Xift/internal/indexprogress"
)

// SetFirstScanPrompt opens or closes the first-run indexing mode choice dialog.
func (a *App) SetFirstScanPrompt(open bool) {
	a.mu.Lock()
	a.firstScanPromptOpen = open
	if open {
		a.firstScanPromptSent = false
	}
	a.mu.Unlock()
	if open {
		// "Choose how to build" implies there is no index to report on: drop the
		// counters of a deleted index instead of showing numbers for files that
		// no longer exist.
		a.search.ClearIndexState()
	}
	a.syncDaemonPending()
	if a.host != nil {
		a.host.Invalidate()
	}
}

// SetFirstScanChoiceHandler registers the callback invoked when the user picks
// "fast" or "normal" in the first-run indexing choice dialog.
func (a *App) SetFirstScanChoiceHandler(fn func(mode string)) {
	a.mu.Lock()
	a.onFirstScanChoice = fn
	a.mu.Unlock()
}

// SetFastRebuildHandler registers the callback invoked when the user clicks
// one-shot elevated MFT index rebuild in Settings -> Index.
func (a *App) SetFastRebuildHandler(fn func()) {
	a.mu.Lock()
	a.onFastRebuild = fn
	a.mu.Unlock()
}

// SetFastIndexState updates whether a one-shot elevated MFT index build is
// currently running, plus an optional error/fallback notice.
func (a *App) SetFastIndexState(running bool, errMsg string) {
	a.mu.Lock()
	a.fastIndexRunning = running
	a.fastIndexError = errMsg
	if running {
		a.firstScanPromptOpen = false
	}
	a.mu.Unlock()
	a.syncDaemonPending()
	if a.host != nil {
		a.host.Invalidate()
	}
}

// syncDaemonPending tells the search controller whether the daemon is absent by
// design right now: the first-run dialog is waiting for a choice, or a one-shot
// elevated rebuild has paused the daemon. In both states a dial failure is
// expected, so it must not be reported as a connection error.
func (a *App) syncDaemonPending() {
	a.mu.Lock()
	pending := a.firstScanPromptOpen || a.fastIndexRunning
	a.mu.Unlock()
	a.search.SetDaemonPending(pending)
}

// SetDeleteIndexHandler registers the callback invoked when the user confirms
// deleting the local index in Settings -> Index.
func (a *App) SetDeleteIndexHandler(fn func()) {
	a.mu.Lock()
	a.onDeleteIndex = fn
	a.mu.Unlock()
}

// SetFastIndexProgress republishes the elevated build's live progress. The
// elevated child cannot hand us stdio across the UAC boundary, so its published
// progress file is the only source; nil means "no numbers yet" and the card
// falls back to the indeterminate state.
func (a *App) SetFastIndexProgress(p *indexprogress.Progress) {
	a.mu.Lock()
	a.fastIndexProgress = p
	a.mu.Unlock()
	if a.host != nil {
		a.host.Invalidate()
	}
}

// renderFirstScanPromptModal asks the user on a fresh (cache-less) Windows
// launch whether to run a one-shot UAC-elevated MFT index build (exits
// immediately after indexing, no background service installed) or use standard
// unprivileged directory scanning.
func (a *App) renderFirstScanPromptModal(c *ui.Context, pal palette) {
	a.mu.Lock()
	open := a.firstScanPromptOpen
	a.mu.Unlock()
	if !open {
		return
	}

	dialogOpen := true
	chosen := ""

	ui.DialogBase(c, &dialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(pal.backdrop).Transition(ui.ElementTransition{Colors: true})
		panel.
			Width(480).
			MaxWidthPercent(92).
			Padding(22, 24).
			Background(pal.panel).
			Border(1, pal.panelEdge).
			Radius(12).
			Shadow(0, 18, 48, 0, pal.shadow).
			Transition(modalPanelMotion)

		ui.Column(c).FillWidth().Gap(14).Children(func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(32, 32).Radius(8).Center().Background(pal.accentSoft).Children(func() {
					ui.Icon(c, svgDrive).Size(16, 16).TextColor(pal.accent)
				})
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, "首次建立本地索引").FontSize(16).FontWeight(600).TextColor(pal.textStrong).SingleLine()
					ui.Text(c, "当前尚无本地索引缓存，请选择建库方式").FontSize(12).TextColor(pal.textMuted).SingleLine()
				})
			})

			ui.Column(c).
				FillWidth().
				Padding(12, 14).
				Radius(9).
				Background(pal.button).
				Border(1, pal.panelEdge).
				Gap(6).
				Children(func() {
					ui.Text(c, "极速模式：临时申请一次管理员权限直读 NTFS 主文件表，通常几十秒内完成（视磁盘与文件量而定）；建完自动退出，不安装常驻后台服务。").
						FontSize(12).TextColor(pal.text)
					ui.Text(c, "普通模式：无需管理员权限，在后台目录扫描建库，扫描期间即可边扫边搜。").
						FontSize(12).TextColor(pal.textMuted)
				})

			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				if styledButton(c, "普通模式建立索引", pal).Padding(8, 14).Clicked() {
					chosen = "normal"
					dialogOpen = false
				}
				primaryBtn := ui.Button(c, "极速建立索引（推荐）").
					Background(pal.accent).
					TextColor(ui.RGB(255, 255, 255)).
					Radius(7).
					Padding(8, 16)
				if primaryBtn.Clicked() {
					chosen = "fast"
					dialogOpen = false
				}
			})
		})
	})

	if !dialogOpen {
		if chosen == "" {
			// Dismissing the dialog via Esc or backdrop falls back to normal mode
			// so the app never stays stuck without an index.
			chosen = "normal"
		}
		a.dispatchFirstScanChoice(chosen)
	}
}

func (a *App) dispatchFirstScanChoice(mode string) {
	a.mu.Lock()
	a.firstScanPromptOpen = false
	if a.firstScanPromptSent {
		a.mu.Unlock()
		return
	}
	a.firstScanPromptSent = true
	if mode == "fast" {
		a.fastIndexRunning = true
		a.fastIndexError = ""
	}
	cb := a.onFirstScanChoice
	a.mu.Unlock()

	// The daemon is still down until the chosen build path starts it, so keep
	// the pending state (fast mode pauses the daemon for the elevated run).
	a.syncDaemonPending()

	if a.host != nil {
		a.host.Invalidate()
	}
	if cb != nil {
		cb(mode)
	}
}
