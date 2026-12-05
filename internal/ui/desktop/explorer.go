package desktop

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/indexprogress"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/ui/platform"
)

type syntaxHint struct {
	token string
	desc  string
}

var homeSyntaxHints = []syntaxHint{
	{token: "!temp", desc: "排除词"},
	{token: "path:work", desc: "限定目录"},
	{token: "a | b", desc: "多词或"},
	{token: `content:""`, desc: "正文检索"},
}

func (a *App) renderMainWindow(c *ui.Context) {
	pal := applyTheme(c, a.ThemeModeForRender())
	a.registerCommonShortcuts(c)
	a.syncUIQueryBeforeRender()

	a.mu.Lock()
	wantFocus := a.focusSearchNextFrame
	a.focusSearchNextFrame = false
	selIdx := a.selectedIdx
	curSort := a.sortOrder
	curDesc := a.sortDesc
	previewOpen := a.previewOpen
	warnings := append([]string(nil), a.shortcutWarnings...)
	statusMsg := a.statusMsg
	a.mu.Unlock()

	// Catch edits made by MyGo's TextInput handler between frames.
	a.syncUIQueryAfterRender()

	snap := a.search.Snapshot()
	a.syncIndexAnnouncement(snap)
	announcementVisible := !a.indexAnnounceTill.IsZero() &&
		a.nowFn().Before(a.indexAnnounceTill) && snap.QueryText != ""
	count := int(snap.Retained)
	if count == 0 && selIdx >= 0 {
		a.ClearSelection()
		selIdx = -1
	} else if count > 0 && selIdx >= count {
		a.SelectRow(count - 1)
		selIdx = count - 1
	}

	firstVis, lastVis := a.listState.Visible()
	a.EnsureViewportLoaded(snap, firstVis, lastVis)
	a.notifyVisibleIcons(snap, firstVis, lastVis)

	// Dual-mode workspace: Home Bento Launchpad when idle vs Search Results table.
	searchMode := snap.QueryText != "" || a.uiQueryBuf != "" || count > 0 || snap.Loading

	bar := c.TitleBar()
	titleH := bar.Height
	if titleH < 40 {
		titleH = 40
	}

	ui.Column(c).Fill().Background(pal.window).Children(func() {
		// Slim, cleanly aligned 40px integrated titlebar matching native OS controls.
		ui.Row(c).
			FillWidth().
			Height(titleH).
			Padding(0, bar.Right+12, 0, bar.Left+14).
			Gap(10).
			AlignItems(ui.Center).
			Background(pal.chrome).
			DragWindow().
			Children(func() {
				// Compact brand emblem.
				ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Box(c).
						Size(22, 22).
						Radius(6).
						Center().
						LinearGradient(ui.LinearGradient{
							Angle: 135,
							Stops: []ui.GradientStop{
								{At: 0, Color: pal.accent},
								{At: 1, Color: pal.shimmerHi},
							},
						}).
						Children(func() {
							ui.Icon(c, svgBrand).Size(11, 11).TextColor(pal.onAccent)
						})
					ui.Text(c, "Xift").FontSize(13).FontWeight(700).TextColor(pal.textStrong).SingleLine()
				})

				ui.Spacer(c)

				if searchMode {
					previewLabel := "预览"
					if previewOpen {
						previewLabel = "收起预览"
					}
					if iconButton(c, svgPreview, previewLabel, previewOpen, pal).Clicked() {
						a.TogglePreview()
					}
				}
				if iconButton(c, svgSettings, "设置", a.SettingsOpen(), pal).Clicked() {
					a.syncUIQueryAfterRender()
					a.ToggleSettings()
				}
			})
		ui.Box(c).FillWidth().Height(1).Background(pal.panelEdge)

		if len(warnings) > 0 {
			ui.Row(c.Key("warn-banner")).FillWidth().Padding(6, 16).Background(pal.warnBG).Transition(bannerAnim).Children(func() {
				ui.Text(c, strings.Join(warnings, " | ")).FontSize(12).TextColor(pal.warnText).SingleLine()
			})
		}

		if announcementVisible {
			ui.Row(c.Key("announce-banner")).FillWidth().Padding(6, 16).Background(pal.banner).Transition(bannerAnim).Children(func() {
				ui.Text(c, "索引已就绪，已为你刷新结果").FontSize(12).FontWeight(500).TextColor(pal.accent).SingleLine()
			})
		}

		if snap.Disconnected || snap.Error != "" {
			ui.Row(c.Key("err-banner")).FillWidth().Padding(7, 16).Gap(10).AlignItems(ui.Center).Background(pal.errorBG).Transition(bannerAnim).Children(func() {
				msg := snap.Error
				if msg == "" {
					msg = "未连接到本地 Xift Daemon"
				}
				ui.Text(c, msg).Grow(1).FontSize(12).TextColor(pal.errorText).SingleLine()
				if ghostActionButton(c, svgReset, "重试连接", pal).Clicked() {
					a.RetrySearch()
				}
			})
		}

		if !searchMode {
			// Home Mode: Hero Search + Bento Workspace Launchpad (no empty table header!).
			a.renderBentoHome(c, snap, wantFocus, pal)
		} else {
			// Search Mode: Compact search bar + 4-column clickable header + results + preview.
			a.renderSearchWorkspace(c, snap, count, selIdx, curSort, curDesc, previewOpen, wantFocus, pal)
		}

		// Integrated Footer Bar: contextual row actions / tactile keycaps + rolling summary + 4-state status pill.
		ui.Box(c).FillWidth().Height(1).Background(pal.panelEdge)
		ui.Row(c).FillWidth().Height(36).Padding(0, 14).Gap(8).AlignItems(ui.Center).Background(pal.window).Children(func() {
			if selIdx >= 0 && selIdx < count {
				if ghostActionButton(c, svgOpen, "打开", pal).Clicked() {
					_ = a.OpenSelected()
				}
				if ghostActionButton(c, svgFolder, "定位目录", pal).Clicked() {
					_ = a.RevealSelected()
				}
				ui.Box(c).Width(1).Height(14).Background(pal.panelEdge)
			}

			if summary := footerSummary(snap, statusMsg); summary != "" {
				ui.Text(c, summary).FontSize(12).TextColor(pal.textMuted).ContentTransition(numericRoll).SingleLine()
			} else if searchMode {
				renderShortcutHints(c, pal)
			} else {
				ui.Text(c, "直接输入关键词开始检索，支持中文与拼音首字母").FontSize(11.5).TextColor(pal.textFaint).SingleLine()
			}

			ui.Spacer(c)

			// The elevated build owns the index state while it runs, so the
			// anchor follows its published progress instead of the (empty,
			// daemon-less) snapshot.
			a.mu.Lock()
			fastRunning, fastProgress := a.fastIndexRunning, a.fastIndexProgress
			a.mu.Unlock()
			anchorSnap := snap
			if fastRunning {
				if view, ok := fastProgressView(fastProgress); ok {
					anchorSnap = view
				} else if fastProgress != nil && fastProgress.Phase == indexprogress.PhaseDone {
					// The child publishes done a moment before the host lifts the
					// fast-build flag and restarts the daemon: keep the anchor in a
					// loading state instead of dropping to "尚未建立索引".
					anchorSnap = SearchSnapshot{DaemonStarting: true, IndexedNodes: fastProgress.IndexedNodes}
				}
			}
			anchorDot, anchorLabel, anchorBG, anchorFG := indexAnchorState(anchorSnap, pal)
			if statusPill(c, anchorDot, anchorSnap.Indexing, anchorLabel, anchorBG, anchorFG, pal).Clicked() {
				a.syncUIQueryAfterRender()
				if !a.SettingsOpen() {
					a.ToggleSettings()
				}
				a.SetSettingsSection(SettingsSectionIndex)
			}
		})
	})

	a.renderSettingsModal(c, pal)
	a.renderFirstScanPromptModal(c, pal)
}

// renderBentoHome draws the warm editorial Bento launchpad when no query is active.
func (a *App) renderBentoHome(c *ui.Context, snap SearchSnapshot, wantFocus bool, pal palette) {
	ui.Column(c).
		Fill().
		Grow(1).
		Center().
		Padding(20, 28).
		LinearGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{At: 0, Color: pal.ambientTop},
				{At: 0.45, Color: pal.window},
				{At: 1, Color: pal.window},
			},
		}).
		Children(func() {
			ui.Column(c).Width(780).MaxWidthPercent(94).Gap(16).Children(func() {
				// Editorial Hero Heading + Elevated 52px Command Search Card.
				ui.Column(c.Key("home-hero")).FillWidth().Gap(10).Transition(staggeredCardMotion(0)).Children(func() {
					a.mu.Lock()
					fastRunning := a.fastIndexRunning
					a.mu.Unlock()
					heading := "搜索你的电脑"
					if snap.Indexing || fastRunning {
						heading = "正在为你的电脑建立搜索索引"
					}
					ui.Text(c, heading).FontSize(20).FontWeight(700).TextColor(pal.textStrong).SingleLine()

					heroBox := ui.Row(c).
						FillWidth().
						Height(52).
						Padding(0, 16).
						Gap(10).
						AlignItems(ui.Center).
						Radius(13).
						Background(pal.panel).
						Border(1, pal.panelEdge).
						Shadow(0, 8, 24, 0, pal.cardShadow).
						Transition(colorEase)
					heroBox.Children(func() {
						ui.Icon(c, svgSearch).Size(18, 18).TextColor(pal.accent)
						input := ui.TextInput(c, &a.uiQueryBuf).
							Placeholder("搜索文件名、拼音首字母，或输入过滤条件...").
							FontSize(14.5).
							Background(ui.Transparent).
							Border(0, ui.Transparent).
							Padding(0, 2).
							Grow(1)
						if wantFocus {
							input.Focus()
						}
						if input.Focused() {
							heroBox.Border(1.5, pal.accent).Shadow(0, 8, 26, 0, pal.accentGlow)
						}
					})
					a.syncUIQueryAfterRender()
				})

				// Bento Row 1: Quick Filter Tiles (left) + Index Vitality / First-Scan Card (right).
				ui.Row(c.Key("home-bento-row1")).FillWidth().Gap(14).AlignItems(ui.Stretch).Transition(cardMotion).Children(func() {
					// Left Card: 6 Tactile Quick Filter Tiles (2 columns x 3 rows).
					ui.Column(c).
						Grow(1.35).
						Padding(16, 18).
						Gap(12).
						Radius(14).
						Background(pal.panel).
						Border(1, pal.panelEdge).
						Shadow(0, 4, 16, 0, pal.cardShadow).
						Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								ui.Text(c, "快捷筛选").FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
								ui.Spacer(c)
								ui.Text(c, "点击立即检索").FontSize(11).TextColor(pal.textFaint).SingleLine()
							})

							ui.Row(c).FillWidth().Gap(8).Children(func() {
								if filterTile(c, svgFile, pal.catDoc, pal.catDocBG, "PDF 文档", "ext:pdf", pal).Clicked() {
									a.SetQueryInput("ext:pdf")
								}
								if filterTile(c, svgClock, pal.catTime, pal.catTimeBG, "最近 7 天", "dm:7d", pal).Clicked() {
									a.SetQueryInput("dm:7d")
								}
							})
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								if filterTile(c, svgSpark, pal.catSize, pal.catSizeBG, "大于 10MB", "size:>10mb", pal).Clicked() {
									a.SetQueryInput("size:>10mb")
								}
								if filterTile(c, svgImage, pal.catImage, pal.catImageBG, "图片素材", "ext:png|jpg|webp", pal).Clicked() {
									a.SetQueryInput("ext:png|jpg|webp")
								}
							})
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								if filterTile(c, svgCode, pal.catCode, pal.catCodeBG, "代码文件", "ext:go|ts|py", pal).Clicked() {
									a.SetQueryInput("ext:go|ts|py")
								}
								if filterTile(c, svgArchive, pal.catArchive, pal.catArchiveBG, "压缩包", "ext:zip|7z|rar", pal).Clicked() {
									a.SetQueryInput("ext:zip|7z|rar")
								}
							})
						})

					// Right Card: Index Vitality (Ready) or Live First-Scan Card (Indexing).
					a.renderIndexVitalityCard(c, snap, pal)
				})

				// Quiet frameless complementary syntax hint strip (zero overlap with the 6 tiles above).
				ui.Row(c.Key("home-bento-row2")).
					FillWidth().
					Padding(2, 4).
					Gap(6).
					AlignItems(ui.Center).
					Transition(staggeredCardMotion(60 * time.Millisecond)).
					Children(func() {
						ui.Text(c, "组合技巧").FontSize(11.5).FontWeight(500).TextColor(pal.textFaint).SingleLine()
						for _, h := range homeSyntaxHints {
							hint := h
							if syntaxChip(c, hint.token, hint.desc, pal).Clicked() {
								a.SetQueryInput(hint.token)
							}
						}
					})
			})
		})
}

// renderIndexVitalityCard draws the right-hand Bento card: either live
// first-scan progress with sweeping shimmer beam & volume badges, or the big
// editorial ready-index vitality panel.
func (a *App) renderIndexVitalityCard(c *ui.Context, snap SearchSnapshot, pal palette) {
	ui.Column(c).
		Grow(1).
		Padding(16, 18).
		Gap(12).
		Radius(14).
		Background(pal.panel).
		Border(1, pal.panelEdge).
		Shadow(0, 4, 16, 0, pal.cardShadow).
		Children(func() {
			a.mu.Lock()
			fastRunning, fastErr, fastProg := a.fastIndexRunning, a.fastIndexError, a.fastIndexProgress
			a.mu.Unlock()
			switch {
			case fastRunning:
				view, hasProgress := fastProgressView(fastProg)
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(28, 28).Radius(7).Center().Background(pal.accentSoft).Children(func() {
						ui.Icon(c, svgDrive).Size(14, 14).TextColor(pal.accent)
					})
					ui.Column(c).Gap(1).Children(func() {
						ui.Text(c, "极速 MFT 索引建立中").FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
						if view.CurrentVolume != "" {
							ui.Text(c, "当前: "+view.CurrentVolume).FontSize(11).TextColor(pal.textMuted).SingleLine()
						} else {
							ui.Text(c, "直读 NTFS 主文件表，完成后自动退出提权进程").FontSize(11).TextColor(pal.textMuted).SingleLine()
						}
					})
				})

				// The elevated child publishes its own counters; until the first
				// snapshot lands (or when an older binary runs without
				// --progress-file) the card stays indeterminate.
				if hasProgress {
					renderVolumeChips(c, view, pal)
					scanningSweepBar(c, view, pal)
					stats := "已收录 " + formatCount(view.IndexedNodes) + " 项"
					if elapsed := formatIndexElapsed(view.ElapsedMS); elapsed != "" {
						stats += " · 已用 " + elapsed
					}
					ui.Text(c, stats).FontSize(13).FontWeight(600).TextColor(pal.accent).
						ContentTransition(numericRoll).SingleLine()
				}

				ui.Spacer(c)
				ui.Text(c, "无需安装后台服务，建库完成后将自动载入索引。").
					FontSize(11).TextColor(pal.textFaint)
				if fastErr != "" {
					ui.Text(c, "已回退普通模式："+fastErr).FontSize(10.5).TextColor(pal.errorText)
				}
			case snap.Indexing:
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(28, 28).Radius(7).Center().Background(pal.accentSoft).Children(func() {
						ui.Icon(c, svgDrive).Size(14, 14).TextColor(pal.accent)
					})
					ui.Column(c).Gap(1).Children(func() {
						ui.Text(c, "本地索引建立中").FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
						if snap.CurrentVolume != "" {
							ui.Text(c, "当前: "+snap.CurrentVolume).FontSize(11).TextColor(pal.textMuted).SingleLine()
						}
					})
				})

				if len(snap.Volumes) > 0 {
					renderVolumeChips(c, snap, pal)
				}

				scanningSweepBar(c, snap, pal)

				stats := "已收录 " + formatCount(snap.IndexedNodes) + " 项"
				if elapsed := formatIndexElapsed(snap.ElapsedMS); elapsed != "" {
					stats += " · 已用 " + elapsed
				}
				ui.Text(c, stats).FontSize(13).FontWeight(600).TextColor(pal.accent).ContentTransition(numericRoll).SingleLine()

				if snap.CommittedNodes > 0 {
					ui.Row(c.Key("committed-hint")).FillWidth().Padding(7, 10).Gap(6).AlignItems(ui.Center).Radius(8).Background(pal.banner).Transition(bannerAnim).Children(func() {
						ui.Icon(c, svgSpark).Size(12, 12).TextColor(pal.accent)
						ui.Text(c, "已有 "+formatCount(snap.CommittedNodes)+" 项可立即搜索").
							FontSize(11.5).FontWeight(500).TextColor(pal.accent).SingleLine()
					})
				}

				ui.Spacer(c)
				ui.Text(c, "索引只读取文件名与元数据，不上传、不修改任何文件；关闭窗口后会继续在后台建立。").
					FontSize(10.5).TextColor(pal.textFaint)
				if fastErr != "" {
					ui.Text(c, "已回退普通模式："+fastErr).FontSize(10.5).TextColor(pal.errorText)
				}

			case snap.IndexDone:
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "本地索引").FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
					ui.Spacer(c)
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(7, 7).Radius(4).Background(pal.dotReady)
						ui.Text(c, "已就绪").FontSize(11).FontWeight(600).TextColor(pal.okText).SingleLine()
					})
				})

				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, formatCount(snap.IndexedNodes)).
						FontSize(34).FontWeight(700).TextColor(pal.textStrong).ContentTransition(numericRoll).SingleLine()
					ui.Text(c, "项文件与目录已建档").FontSize(12).TextColor(pal.textMuted).SingleLine()
				})

				// The build cost is the number users ask about after a first run;
				// it comes from the persisted summary so it survives restarts.
				if snap.HasLastBuild {
					duration := formatIndexElapsed(snap.LastBuild.DurationMS)
					if duration == "" {
						duration = "不足 1 秒"
					}
					line := "上次建库用时 " + duration
					if finished := snap.LastBuild.FinishedAt(); !finished.IsZero() {
						line += " · " + finished.Local().Format("01-02 15:04")
					}
					ui.Text(c, line).FontSize(11.5).TextColor(pal.textMuted).SingleLine()
				}

				if len(snap.Volumes) > 0 {
					ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
						for _, v := range snap.Volumes {
							name := strings.TrimRight(v.Root, `\/:`)
							if name == "" {
								name = v.Root
							}
							volumeChip(c, pal.dotReady, name+": 就绪", false, pal)
						}
					})
				} else {
					ui.Text(c, "只读监听磁盘变动 · 零上传").FontSize(11.5).TextColor(pal.textMuted).SingleLine()
				}

				ui.Spacer(c)
				ui.Box(c).FillWidth().Height(1).Background(pal.panelEdge)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "本地只读 · 零上传").FontSize(11).TextColor(pal.textFaint).SingleLine()
					ui.Spacer(c)
					if ghostActionButton(c, nil, "索引详情 →", pal).Clicked() {
						a.syncUIQueryAfterRender()
						if !a.SettingsOpen() {
							a.ToggleSettings()
						}
						a.SetSettingsSection(SettingsSectionIndex)
					}
				})

			case snap.DaemonStarting:
				// The host restarted the daemon and it is loading the index:
				// a normal handoff, so no reconnect affordance and no red state.
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "本地索引").FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
					ui.Spacer(c)
					ui.Box(c).Size(7, 7).Radius(4).Background(pal.dotBuilding)
				})
				ui.Text(c, "正在载入本地索引").FontSize(14).FontWeight(600).TextColor(pal.textBody).SingleLine()
				ui.Text(c, "本地服务正在启动，载入完成后即可检索。").FontSize(11.5).TextColor(pal.textMuted)
				ui.Spacer(c)

			case snap.DaemonPending:
				// No daemon by design: the user is choosing how to build the
				// first index, so there is nothing to reconnect to.
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "本地索引").FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
					ui.Spacer(c)
					ui.Box(c).Size(7, 7).Radius(4).Background(pal.dotWarn)
				})
				ui.Text(c, "尚未建立索引").FontSize(14).FontWeight(600).TextColor(pal.textBody).SingleLine()
				ui.Text(c, "在弹窗中选择建库方式后即可开始检索，扫描期间也能边扫边搜。").FontSize(11.5).TextColor(pal.textMuted)
				ui.Spacer(c)

			default:
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "本地索引").FontSize(12.5).FontWeight(600).TextColor(pal.textStrong).SingleLine()
					ui.Spacer(c)
					ui.Box(c).Size(7, 7).Radius(4).Background(pal.dotWarn)
				})
				ui.Text(c, "等待连接本地服务").FontSize(14).FontWeight(600).TextColor(pal.textBody).SingleLine()
				ui.Text(c, "输入关键词或 DSL 条件以检索文件，连接恢复后将自动同步状态。").FontSize(11.5).TextColor(pal.textMuted)
				ui.Spacer(c)
				if ghostActionButton(c, svgReset, "重新连接", pal).Clicked() {
					a.RetrySearch()
				}
			}
		})
}

// renderSearchWorkspace draws the active search mode: compact command search
// bar, clickable 4-column table header, virtualized list and optional preview.
func (a *App) renderSearchWorkspace(
	c *ui.Context,
	snap SearchSnapshot,
	count, selIdx int,
	curSort uint8,
	curDesc, previewOpen, wantFocus bool,
	pal palette,
) {
	// Compact elevated search strip at top of workspace.
	ui.Row(c).FillWidth().Padding(8, 14).Gap(8).AlignItems(ui.Center).Background(pal.window).Children(func() {
		searchBox := ui.Row(c).
			Grow(1).
			Height(38).
			Padding(0, 12).
			Gap(8).
			AlignItems(ui.Center).
			Radius(10).
			Background(pal.panel).
			Border(1, pal.panelEdge).
			Shadow(0, 2, 8, 0, pal.cardShadow).
			Transition(colorEase)
		searchBox.Children(func() {
			ui.Icon(c, svgSearch).Size(15, 15).TextColor(pal.accent)
			input := ui.TextInput(c, &a.uiQueryBuf).
				Placeholder("搜索文件或输入条件（例：报告 ext:pdf dm:7d !temp）").
				Background(ui.Transparent).
				Border(0, ui.Transparent).
				Padding(0, 2).
				Grow(1)
			if wantFocus {
				input.Focus()
			}
			if input.Focused() {
				searchBox.Border(1.5, pal.accent).Shadow(0, 0, 12, 0, pal.accentGlow)
			}
			if a.uiQueryBuf != "" {
				if iconButton(c, svgClose, "清除搜索", false, pal).Clicked() {
					a.SetQueryInput("")
					a.mu.Lock()
					a.focusSearchNextFrame = true
					a.mu.Unlock()
				}
			}
		})
	})
	a.syncUIQueryAfterRender()

	// Elevated split surface: 4-column table + optional animated preview pane.
	ui.Row(c).Fill().Grow(1).Padding(0, 14, 10, 14).Children(func() {
		ui.Row(c).
			Fill().
			Grow(1).
			Radius(12).
			Clip().
			Background(pal.panel).
			Border(1, pal.panelEdge).
			Shadow(0, 4, 16, 0, pal.cardShadow).
			Children(func() {
				ui.Column(c).Fill().Grow(1).Children(func() {
					if snap.Indexing && snap.QueryText != "" {
						ui.Row(c.Key("incomplete-banner")).FillWidth().Padding(6, 14).Background(pal.banner).Transition(bannerAnim).Children(func() {
							ui.Text(c, "索引仍在建立，结果可能不完整，完成后会自动刷新。").
								FontSize(12).TextColor(pal.accent).SingleLine()
						})
					}

					// Clickable 4-column header.
					toggleSort := func(order uint8) {
						if curSort == order {
							a.SetSort(order, !curDesc)
						} else {
							a.SetSort(order, false)
						}
					}
					ui.Row(c).FillWidth().Height(34).Padding(0, 14).Gap(12).AlignItems(ui.Center).Background(pal.header).Children(func() {
						if sortColumnHeader(c, "名称", curSort == uint8(query.SortByName), curDesc, 240, pal).Clicked() {
							toggleSort(uint8(query.SortByName))
						}
						ui.Row(c).Grow(1).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, "路径").FontSize(12).FontWeight(500).TextColor(pal.textMuted).SingleLine()
							if curSort != uint8(query.SortByRelevance) {
								if ghostActionButton(c, svgReset, "恢复相关度", pal).Clicked() {
									a.SetSort(uint8(query.SortByRelevance), false)
								}
							}
						})
						if sortColumnHeader(c, "大小", curSort == uint8(query.SortBySize), curDesc, 92, pal).Clicked() {
							toggleSort(uint8(query.SortBySize))
						}
						if sortColumnHeader(c, "修改时间", curSort == uint8(query.SortByModTime), curDesc, 136, pal).Clicked() {
							toggleSort(uint8(query.SortByModTime))
						}
					})
					ui.Box(c).FillWidth().Height(1).Background(pal.panelEdge)

					if count == 0 {
						switch {
						case snap.Loading:
							renderCenteredEmptyMessage(c, "正在查询...", "", pal)
						case snap.Indexing && snap.QueryText != "" && snap.Error == "" && !snap.Disconnected:
							renderCenteredEmptyMessage(c, "索引仍在建立，结果可能不完整，完成后会自动刷新。", "", pal)
						default:
							renderCenteredEmptyMessage(c, "未找到匹配文件", "尝试减少筛选条件或检查拼写", pal)
						}
					} else {
						ui.List(c, &a.listState, count, func(i int) {
							row, ok := snap.RowAt(i)
							selected := i == selIdx

							r := ui.Row(c).FillWidth().Height(38).AlignItems(ui.Center).Transition(colorEase)
							bg := pal.panel
							if selected {
								bg = pal.rowSelected
							} else if r.Hovered() {
								bg = pal.rowHover
							}
							r.Background(bg).Children(func() {
								barColor := bg
								if selected {
									barColor = pal.accent
								}
								ui.Box(c).Width(2).FillHeight().Background(barColor).Transition(colorEase)

								ui.Row(c).Fill().Grow(1).Padding(0, 12).Gap(12).AlignItems(ui.Center).Children(func() {
									if !ok {
										ui.Text(c, "加载视口中...").FontSize(12).TextColor(pal.textFaint).SingleLine()
										return
									}
									isDir := (row.Flags & storage.FlagDir) != 0
									nameColor := pal.text
									if selected {
										nameColor = pal.selectedText
									}
									ui.Row(c).Width(240).Gap(8).AlignItems(ui.Center).Children(func() {
										if bmp := a.icons.IconFor(row.Name, row.Path, isDir); bmp != nil {
											ui.Image(c, bmp).Size(18, 18)
										}
										spans := BuildHighlightSpans(row.Name, row.Highlights, nameColor, pal.hitText, pal.hitBG)
										ui.RichText(c, spans...).Grow(1).FontSize(13).SingleLine()
									})
									ui.Text(c, filepath.Dir(row.Path)).Grow(1).FontSize(12).TextColor(pal.textMuted).SingleLine()
									ui.Text(c, formatSize(row.Size, isDir)).Width(92).FontSize(12).TextColor(pal.textBody).SingleLine()
									ui.Text(c, formatModTime(row.ModTime)).Width(136).FontSize(12).TextColor(pal.textMuted).SingleLine()
								})
							})
							if ok {
								if cleanPath, err := platform.ValidateAbsolutePath(row.Path); err == nil {
									dragPath := cleanPath
									r.DragDataFrom(func() transfer.Data {
										d, err := transfer.FileData(dragPath)
										if err != nil {
											return transfer.Data{}
										}
										return d
									})
								}
							}
							if r.RowClicked() {
								a.SelectRow(i)
							}
							if r.RowDoubleClicked() {
								a.SelectRow(i)
								_ = a.OpenSelected()
							}
							if r.RightClicked() {
								a.ShowContextMenuForRow(i)
							}
						}).Fill().Grow(1)
					}
				})

				if previewOpen {
					ui.Row(c.Key("preview-pane")).FillHeight().Transition(previewMotion).Children(func() {
						ui.Box(c).Width(1).FillHeight().Background(pal.panelEdge)
						renderPreviewPane(c, a.previewMgr.Snapshot(), pal)
					})
				}
			})
	})
}

// renderShortcutHints draws tactile keycaps for primary keyboard actions when
// no result summary occupies the left side of the footer.
func renderShortcutHints(c *ui.Context, pal palette) {
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			kbdCap(c, "Enter", pal)
			ui.Text(c, "打开").FontSize(11).TextColor(pal.textMuted).SingleLine()
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			kbdCap(c, "Ctrl+Enter", pal)
			ui.Text(c, "定位").FontSize(11).TextColor(pal.textMuted).SingleLine()
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			kbdCap(c, "Tab", pal)
			ui.Text(c, "预览").FontSize(11).TextColor(pal.textMuted).SingleLine()
		})
	})
}

// footerSummary formats the left-side footer text in user-facing terms,
// returning "" when no query results or status message are active so keycaps show.
func footerSummary(snap SearchSnapshot, statusMsg string) string {
	var summary string
	switch {
	case snap.Truncated:
		summary = fmt.Sprintf("已显示前 %s / 共 %s 项 · %.1f ms",
			formatCount(uint64(snap.Retained)),
			formatCount(snap.Total),
			float64(snap.CostMicros)/1000.0,
		)
	case snap.Total > 0:
		summary = fmt.Sprintf("共 %s 项 · %.1f ms",
			formatCount(snap.Total),
			float64(snap.CostMicros)/1000.0,
		)
	}
	if statusMsg != "" {
		if summary != "" {
			return statusMsg + "  ·  " + summary
		}
		return statusMsg
	}
	return summary
}

// indexAnchorState derives the persistent four-state index anchor dot color,
// label text, pill background and foreground color.
func indexAnchorState(snap SearchSnapshot, pal palette) (ui.Color, string, ui.Color, ui.Color) {
	switch {
	case snap.Disconnected:
		return pal.dotError, "未连接本地 Daemon", pal.errorBG, pal.errorText
	// The host just lifted the pending flag and is bringing the daemon up: it
	// is loading, not broken, so the anchor stays quiet instead of red.
	case snap.DaemonStarting:
		return pal.dotBuilding, "正在载入本地索引", pal.banner, pal.accent
	// The host has not started the daemon yet (first-run choice, elevated
	// rebuild): nothing is broken, so the anchor stays quiet instead of red.
	case snap.DaemonPending && !snap.Indexing && !snap.IndexDone:
		return pal.dotWarn, "尚未建立索引", pal.chipBG, pal.textMuted
	case snap.Indexing:
		label := "正在建立索引"
		if pos := indexVolumePosition(snap); pos > 0 {
			label += fmt.Sprintf(" · 卷 %d/%d", pos, len(snap.Volumes))
		}
		label += " · " + formatCount(snap.IndexedNodes) + " 项"
		if elapsed := formatIndexElapsed(snap.ElapsedMS); elapsed != "" {
			label += " · 已用 " + elapsed
		}
		return pal.dotBuilding, label, pal.banner, pal.accent
	case !snap.IndexDone && (snap.IndexError != "" || snap.IndexedNodes > 0):
		return pal.dotWarn, "部分磁盘未完成 · 已索引 " + formatCount(snap.IndexedNodes) + " 项", pal.warnBG, pal.warnText
	case snap.IndexDone:
		return pal.dotReady, "索引已就绪 · " + formatCount(snap.IndexedNodes) + " 项", pal.chipBG, pal.textMuted
	default:
		return pal.dotError, "未连接本地 Daemon", pal.errorBG, pal.errorText
	}
}

// renderCenteredEmptyMessage renders a quiet centered message inside Search Mode.
func renderCenteredEmptyMessage(c *ui.Context, title, subtitle string, pal palette) {
	ui.Column(c).Fill().Grow(1).Center().Padding(24).Gap(6).Children(func() {
		ui.Text(c, title).FontSize(14).FontWeight(500).TextColor(pal.textBody).SingleLine()
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(12).TextColor(pal.textFaint).SingleLine()
		}
	})
}

// renderVolumeChips draws the per-volume state chips of a build in flight:
// everything before the current volume is done, the current one is scanning.
func renderVolumeChips(c *ui.Context, snap SearchSnapshot, pal palette) {
	current := indexVolumePosition(snap)
	ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
		for i, v := range snap.Volumes {
			state := "待扫描"
			dot := pal.textFaint
			active := false
			if current > 0 {
				switch {
				case i+1 < current:
					state = "完成"
					dot = pal.dotReady
				case i+1 == current:
					state = "扫描中"
					dot = pal.dotBuilding
					active = true
				}
			}
			name := strings.TrimRight(v.Root, `\/:`)
			if name == "" {
				name = v.Root
			}
			volumeChip(c, dot, name+": "+state, active, pal)
		}
	})
}

// fastProgressView adapts the elevated build's published progress to the
// snapshot shape the volume chips and sweep bar already understand. The second
// return value is false when there is nothing to show yet (no snapshot, or the
// build already finished), which keeps the card indeterminate.
func fastProgressView(p *indexprogress.Progress) (SearchSnapshot, bool) {
	if p == nil || !p.Started() || p.Phase == indexprogress.PhaseDone || p.Phase == indexprogress.PhaseFailed {
		return SearchSnapshot{}, false
	}
	view := SearchSnapshot{
		Indexing:      true,
		IndexedNodes:  p.IndexedNodes,
		ElapsedMS:     p.ElapsedMS,
		CurrentVolume: p.CurrentVolume,
	}
	view.Volumes = make([]ipc.VolumeScanStatus, 0, len(p.Volumes))
	for _, v := range p.Volumes {
		view.Volumes = append(view.Volumes, ipc.VolumeScanStatus{Root: v.Root})
	}
	return view, true
}

// indexVolumePosition reports the 1-based position of the volume being scanned
// within snap.Volumes, or 0 when it cannot be determined.
func indexVolumePosition(snap SearchSnapshot) int {
	if snap.CurrentVolume == "" || len(snap.Volumes) == 0 {
		return 0
	}
	want := normalizeVolumeRoot(snap.CurrentVolume)
	for i, v := range snap.Volumes {
		if normalizeVolumeRoot(v.Root) == want {
			return i + 1
		}
	}
	return 0
}

func normalizeVolumeRoot(root string) string {
	return strings.ToUpper(strings.TrimRight(strings.TrimSpace(root), `\/`))
}

func formatIndexElapsed(ms int64) string {
	if ms < 1000 {
		return ""
	}
	secs := ms / 1000
	if secs < 60 {
		return fmt.Sprintf("%d 秒", secs)
	}
	return fmt.Sprintf("%d 分 %d 秒", secs/60, secs%60)
}
