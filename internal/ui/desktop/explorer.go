package desktop

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/query"
	"github.com/mr-dadong/Xift/internal/storage"
	"github.com/mr-dadong/Xift/internal/ui/platform"
)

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

	ui.Column(c).Fill().Padding(12).Gap(8).Background(pal.window).Children(func() {
		// Top search & DSL bar
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			input := ui.TextInput(c, &a.uiQueryBuf).
				Placeholder("搜索或 DSL 筛选（例：wdjg ext:pdf size:>1mb dm:7d !temp）").
				Grow(1)
			if wantFocus {
				input.Focus()
			}
			if ui.Button(c, "打开").Clicked() {
				_ = a.OpenSelected()
			}
			if ui.Button(c, "定位目录").Clicked() {
				_ = a.RevealSelected()
			}
			previewBtn := "预览"
			if previewOpen {
				previewBtn = "收起预览"
			}
			if ui.Button(c, previewBtn).Clicked() {
				a.TogglePreview()
			}
			settingsLabel := "设置"
			if ui.Button(c, settingsLabel).Clicked() {
				a.syncUIQueryAfterRender()
				a.ToggleSettings()
			}
		})

		a.syncUIQueryAfterRender()

		// Persistent index-state anchor: always visible, click opens the
		// settings index section.
		anchorLabel, anchorBG, anchorFG := indexAnchorLabel(snap, pal)
		ui.Row(c).FillWidth().Padding(2, 6).Radius(6).Background(anchorBG).Children(func() {
			if ui.Button(c, anchorLabel).TextColor(anchorFG).Grow(1).Clicked() {
				a.syncUIQueryAfterRender()
				if !a.SettingsOpen() {
					a.ToggleSettings()
				}
				a.SetSettingsSection(SettingsSectionIndex)
			}
		})

		// Sort controls
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, "排序:").FontSize(12).TextColor(pal.textMuted).SingleLine()
			sortButtons := []struct {
				label string
				order uint8
			}{
				{"相关度", uint8(query.SortByRelevance)},
				{"名称", uint8(query.SortByName)},
				{"大小", uint8(query.SortBySize)},
				{"修改时间", uint8(query.SortByModTime)},
			}
			for _, sb := range sortButtons {
				lbl := sb.label
				if curSort == sb.order {
					if curDesc {
						lbl += " ↓"
					} else {
						lbl += " ↑"
					}
				}
				if ui.Button(c, lbl).Clicked() {
					if curSort == sb.order {
						a.SetSort(sb.order, !curDesc)
					} else {
						a.SetSort(sb.order, false)
					}
				}
			}
		})

		if len(warnings) > 0 {
			ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(pal.warnBG).Children(func() {
				ui.Text(c, strings.Join(warnings, " | ")).FontSize(12).TextColor(pal.warnText).SingleLine()
			})
		}

		if announcementVisible {
			ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(pal.banner).Children(func() {
				ui.Text(c, "索引已就绪，已为你刷新结果").FontSize(12).TextColor(pal.accent).SingleLine()
			})
		}

		if snap.Disconnected || snap.Error != "" {
			ui.Row(c).FillWidth().Padding(8, 10).Gap(10).Radius(6).Background(pal.errorBG).Children(func() {
				msg := snap.Error
				if msg == "" {
					msg = "未连接到本地 Xift Daemon"
				}
				ui.Text(c, msg).Grow(1).FontSize(12).TextColor(pal.errorText).SingleLine()
				if ui.Button(c, "重试连接").Clicked() {
					a.RetrySearch()
				}
			})
		}

		// Main split body: 4-column table + optional non-blocking preview pane
		ui.Row(c).Fill().Grow(1).Gap(10).Children(func() {
			ui.Column(c).Fill().Grow(1).Gap(4).Children(func() {
				if snap.Indexing && snap.QueryText != "" {
					ui.Row(c).FillWidth().Padding(4, 10).Radius(6).Background(pal.banner).Children(func() {
						ui.Text(c, "索引仍在建立，结果可能不完整，完成后会自动刷新。").
							FontSize(12).TextColor(pal.accent).SingleLine()
					})
				}
				// Four-column header: Name, Path, Size, ModTime
				ui.Row(c).FillWidth().Padding(5, 10).Gap(12).Background(pal.header).Children(func() {
					ui.Text(c, "名称").Width(240).FontSize(12).TextColor(pal.textMuted).SingleLine()
					ui.Text(c, "路径").Grow(1).FontSize(12).TextColor(pal.textMuted).SingleLine()
					ui.Text(c, "大小").Width(92).FontSize(12).TextColor(pal.textMuted).SingleLine()
					ui.Text(c, "修改时间").Width(136).FontSize(12).TextColor(pal.textMuted).SingleLine()
				})

				// Virtualized 4-column list bounded strictly by snap.Retained
				if count == 0 {
					switch {
					case snap.Indexing && snap.QueryText == "" && snap.Error == "" && !snap.Disconnected:
						renderColdStartPanel(c, snap, pal)
					case snap.Loading:
						ui.Column(c).Fill().Grow(1).Padding(24).Children(func() {
							ui.Text(c, "正在查询...").FontSize(13).TextColor(pal.textMuted)
						})
					case snap.Indexing && snap.QueryText != "" && snap.Error == "" && !snap.Disconnected:
						ui.Column(c).Fill().Grow(1).Padding(24).Children(func() {
							ui.Text(c, "索引仍在建立，结果可能不完整，完成后会自动刷新。").FontSize(13).TextColor(pal.textMuted)
						})
					case snap.QueryText != "" && snap.Error == "" && !snap.Disconnected:
						ui.Column(c).Fill().Grow(1).Padding(24).Children(func() {
							ui.Text(c, "未找到匹配文件").FontSize(13).TextColor(pal.textMuted)
						})
					case snap.IndexDone && snap.Error == "" && !snap.Disconnected:
						ui.Column(c).Fill().Grow(1).Padding(24).Gap(6).Children(func() {
							ui.Text(c, "搜索你的电脑 · 已索引 "+formatCount(snap.IndexedNodes)+" 项").
								FontSize(15).TextColor(pal.textBody).SingleLine()
							ui.Text(c, "试试：报告 ext:pdf dm:7d，或输入中文/拼音首字母").
								FontSize(12).TextColor(pal.textMuted).SingleLine()
						})
					default:
						ui.Column(c).Fill().Grow(1).Padding(24).Children(func() {
							ui.Text(c, "输入关键词或 DSL 条件以检索文件").FontSize(13).TextColor(pal.textMuted)
						})
					}
				} else {
					ui.List(c, &a.listState, count, func(i int) {
						row, ok := snap.RowAt(i)
						bg := pal.window
						if i == selIdx {
							bg = pal.rowSelected
						} else if i%2 == 1 {
							bg = pal.rowAlt
						}

						r := ui.Row(c).FillWidth().Height(30).Padding(0, 10).Gap(10).Background(bg).Children(func() {
							if !ok {
								ui.Text(c, "加载视口中...").FontSize(12).TextColor(pal.textFaint).SingleLine()
								return
							}
							isDir := (row.Flags & storage.FlagDir) != 0
							if bmp := a.icons.IconFor(row.Name, row.Path, isDir); bmp != nil {
								ui.Image(c, bmp).Size(18, 18)
							}
							spans := BuildHighlightSpans(row.Name, row.Highlights, pal.text, pal.hitText, pal.hitBG)
							ui.RichText(c, spans...).Width(220).FontSize(13).SingleLine()
							ui.Text(c, filepath.Dir(row.Path)).Grow(1).FontSize(12).TextColor(pal.textMuted).SingleLine()
							ui.Text(c, formatSize(row.Size, isDir)).Width(92).FontSize(12).TextColor(pal.textBody).SingleLine()
							ui.Text(c, formatModTime(row.ModTime)).Width(136).FontSize(12).TextColor(pal.textMuted).SingleLine()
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
				renderPreviewPane(c, a.previewMgr.Snapshot(), pal)
			}
		})

		// Footer status bar
		summary := fmt.Sprintf("可浏览: %d 条", snap.Retained)
		if snap.Truncated {
			summary = fmt.Sprintf("可浏览: %d / 总命中: %d 条（仅保留前 %d 条）", snap.Retained, snap.Total, snap.Retained)
		} else if snap.Total > 0 {
			summary = fmt.Sprintf("共 %d 条 | 耗时 %.2f ms | 当前页 [%d..%d] | Tab 预览 · 右键菜单",
				snap.Retained,
				float64(snap.CostMicros)/1000.0,
				snap.PageOffset,
				snap.PageOffset+uint32(len(snap.Rows)),
			)
		}
		if statusMsg != "" {
			summary = statusMsg + "  |  " + summary
		}
		ui.Text(c, summary).FontSize(12).TextColor(pal.textMuted).SingleLine()
	})

	a.renderSettingsModal(c, pal)
}

// indexAnchorLabel derives the persistent index-state anchor text and colors.
// Exactly one of the four states is rendered: building, ready, partial or
// unreachable.
func indexAnchorLabel(snap SearchSnapshot, pal palette) (string, ui.Color, ui.Color) {
	switch {
	case snap.Disconnected:
		return "未连接本地 Daemon", pal.errorBG, pal.errorText
	case snap.Indexing:
		label := "正在建立索引"
		if pos := indexVolumePosition(snap); pos > 0 {
			label += fmt.Sprintf(" · 卷 %d/%d", pos, len(snap.Volumes))
		}
		label += " · " + formatCount(snap.IndexedNodes) + " 项"
		if elapsed := formatIndexElapsed(snap.ElapsedMS); elapsed != "" {
			label += " · 已用 " + elapsed
		}
		return label, pal.banner, pal.accent
	case !snap.IndexDone && (snap.IndexError != "" || snap.IndexedNodes > 0):
		return "部分磁盘未完成 · 已索引 " + formatCount(snap.IndexedNodes) + " 项", pal.warnBG, pal.warnText
	case snap.IndexDone:
		return "索引已就绪 · " + formatCount(snap.IndexedNodes) + " 项", pal.header, pal.textMuted
	default:
		return "未连接本地 Daemon", pal.errorBG, pal.errorText
	}
}

// renderColdStartPanel draws the first-scan panel that replaces the empty
// result area until the daemon finishes its initial index build.
func renderColdStartPanel(c *ui.Context, snap SearchSnapshot, pal palette) {
	ui.Column(c).Fill().Grow(1).Padding(24).Gap(6).Children(func() {
		ui.Text(c, "正在为你的电脑建立搜索索引").FontSize(15).TextColor(pal.textBody).SingleLine()
		if chips := indexVolumeChips(snap); chips != "" {
			ui.Text(c, chips).FontSize(12).TextColor(pal.textMuted).SingleLine()
		}
		if snap.CurrentVolume != "" {
			ui.Text(c, "当前: "+snap.CurrentVolume).FontSize(12).TextColor(pal.textMuted).SingleLine()
		}
		stats := "已收录 " + formatCount(snap.IndexedNodes) + " 项"
		if elapsed := formatIndexElapsed(snap.ElapsedMS); elapsed != "" {
			stats += " · 已用 " + elapsed
		}
		ui.Text(c, stats).FontSize(12).TextColor(pal.accent).SingleLine()
		ui.Text(c, "索引只读取文件名与元数据，不上传、不修改任何文件；关闭窗口后会继续在后台建立。").
			FontSize(11).TextColor(pal.textFaint).SingleLine()
	})
}

// indexVolumeChips renders one chip per volume with its phase derived from the
// current volume position.
func indexVolumeChips(snap SearchSnapshot) string {
	if len(snap.Volumes) == 0 {
		return ""
	}
	current := indexVolumePosition(snap)
	parts := make([]string, 0, len(snap.Volumes))
	for i, v := range snap.Volumes {
		state := "待扫描"
		if current > 0 {
			switch {
			case i+1 < current:
				state = "完成"
			case i+1 == current:
				state = "扫描中"
			}
		}
		name := strings.TrimRight(v.Root, `\/:`)
		if name == "" {
			name = v.Root
		}
		parts = append(parts, name+": "+state)
	}
	return strings.Join(parts, " | ")
}

// indexVolumePosition reports the 1-based position of the volume being scanned
// within snap.Volumes, or 0 when it cannot be determined.
func indexVolumePosition(snap SearchSnapshot) int {
	if snap.CurrentVolume == "" {
		return 0
	}
	for i, v := range snap.Volumes {
		if v.Root == snap.CurrentVolume {
			return i + 1
		}
	}
	return 0
}

func formatIndexElapsed(ms int64) string {
	if ms <= 0 {
		return ""
	}
	secs := ms / 1000
	if secs <= 0 {
		return "不足 1 秒"
	}
	return fmt.Sprintf("%d 秒", secs)
}
