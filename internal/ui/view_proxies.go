package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
	"boxarchive/internal/core"
)

func (v *AppView) renderProxies(c *ui.Context, st app.UIState, reduceMotion bool) {
	if len(st.AppState.Subscriptions) == 0 {
		ui.Box(c).Fill().Padding(16, 22, 12, 22).Center().Children(func() {
			FlatContentCard(c, "proxies-empty-subs", true, func() {
				ui.Column(c).FillWidth().Padding(24, 16).Center().Gap(12).Children(func() {
					ui.Text(c, "尚未添加订阅").FontSize(18).Bold().TextColor(ColorNavy)
					ui.Text(c, "请先前往「订阅」页添加并更新一份 sing-box JSON 订阅配置，即可在此管理代理组与节点延迟。").
						FontSize(13).TextColor(ColorSecondaryText)
					if BAButton(c, ButtonOpts{
						Key:          "proxies-goto-subs",
						Label:        "去添加订阅",
						Variant:      BtnPrimary,
						Shape:        ShapeSloped10,
						ReduceMotion: reduceMotion,
					}).Clicked() {
						v.activeTab = TabSubscriptions
					}
				})
			})
		})
		return
	}

	running := st.Core.Status == core.StatusRunning ||
		st.Core.Status == core.StatusStarting ||
		st.Core.Status == core.StatusReloading
	live := running && !st.Proxy.Offline && st.Proxy.Mode != core.ControlModeNone

	groups := st.Proxy.Groups
	selectedIdx := -1
	if v.selectedProxyGroup != "" {
		for i, g := range groups {
			if g.Tag == v.selectedProxyGroup {
				selectedIdx = i
				break
			}
		}
	}
	if selectedIdx < 0 && len(groups) > 0 {
		selectedIdx = 0
		v.selectedProxyGroup = groups[0].Tag
	}

	ui.Box(c).Fill().Padding(16, 22, 12, 22).Children(func() {
		// BA .ba-options split shell: pale-blue left group sidebar + right node panel.
		shell := ui.Row(c).Fill().
			Radius(10).
			Background(ColorSurface).
			Border(1, ColorLine).
			Clip()
		if !IsSoftwareRenderMode() {
			shell.Shadow(0, 4, 14, 0, ColorCardShadow)
		}
		shell.Children(func() {
			// Left pale-blue proxy group sidebar.
			ui.Column(c).Width(205).FillHeight().
				Background(ColorPaleBlue).
				BorderWidth(0, 1, 0, 0).BorderColor(ColorLine).
				Padding(14, 0, 10, 0).Gap(8).Children(func() {
				ui.Column(c).FillWidth().Padding(0, 14).Gap(6).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "代理组").FontSize(11.5).Bold().TextColor(ColorIconBlue)
						ui.Spacer(c)
						dotCol, modeLabel, txtCol := proxyModeStyle(live, st.Proxy.Mode)
						StatusPill(c, modeLabel, dotCol, ColorWhite, txtCol)
					})
				})

				if len(groups) == 0 {
					ui.Box(c).FillWidth().Grow(1).Padding(18, 16).Children(func() {
						msg := "当前订阅未解析到 selector 或 urltest 代理组"
						if st.AppState.ActiveSubID == "" {
							msg = "请先在「订阅」页启用一个订阅"
						} else if st.Proxy.LastError != "" {
							msg = "加载代理组失败"
						}
						ui.Text(c, msg).FontSize(12).TextColor(ColorSecondaryText)
					})
				} else {
					ui.Scroll(c.Key("proxy-groups-scroll")).FillWidth().Grow(1).MinHeight(0).Padding(0, 0, 6, 0).Gap(2).Children(func() {
						for i, g := range groups {
							isSel := i == selectedIdx
							grpTag := g.Tag
							item := ui.ButtonBase(c.Key("proxy-group-"+grpTag)).
								FillWidth().Padding(10, 14).
								Justify(ui.Start).AlignItems(ui.Center).
								Cursor(ui.CursorPointer).Label(grpTag)
							if isSel {
								item.Background(ColorWhite).BorderWidth(0, 0, 0, 4).BorderColor(ColorCyan).AccessSelected(true)
							} else {
								item.Draw(func(p *ui.Painter, r ui.Rect) {
									if item.Hovered() {
										p.Fill(r, ui.RGBA(255, 255, 255, 0.55), 0)
									}
								})
							}
							item.Children(func() {
								ui.Column(c).FillWidth().MinWidth(0).Gap(3).Children(func() {
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
										title := ui.Text(c, grpTag).Grow(1).MinWidth(0).FontSize(13).TextColor(ColorNavy).SingleLine()
										if isSel {
											title.Bold()
										}
										badgeTxt := "自动"
										badgeBg := ColorCardFoot
										if g.Selectable {
											badgeTxt = "手动"
											badgeBg = ColorPaleBlue
											if isSel {
												badgeBg = ColorCardFoot
											}
										}
										SectionBadge(c, badgeTxt, badgeBg, ColorIconBlue)
									})
									cur := g.Selected
									if cur == "" {
										cur = "—"
									}
									ui.Text(c, cur).FontSize(11.5).TextColor(ColorSecondaryText).SingleLine()
								})
							})
							if item.Clicked() {
								v.selectedProxyGroup = grpTag
							}
						}
					})
				}
			})

			// Right panel: optional offline banner + header toolbar + virtualized 2-column node grid.
			ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Padding(14, 18, 12, 18).Gap(10).Children(func() {
				if !running {
					ui.Row(c).FillWidth().Padding(10, 14).Radius(7).
						Background(ColorPaleBlue).BorderWidth(1, 1, 1, 4).BorderColor(ColorCyan).
						AlignItems(ui.Center).Gap(10).Children(func() {
						ui.Text(c, "内核未运行，当前显示本地配置离线预览（只读）").
							Grow(1).FontSize(12.5).Bold().TextColor(ColorNavy)
						if BAButton(c, ButtonOpts{
							Key:          "proxies-start-core",
							Label:        "立即启动内核",
							Variant:      BtnPrimary,
							Shape:        ShapeSloped10,
							Compact:      true,
							Disabled:     st.AppState.ActiveSubID == "",
							ReduceMotion: reduceMotion,
						}).Clicked() {
							go func() { _ = v.ctrl.StartCore() }()
						}
					})
				}

				if st.Proxy.LastError != "" {
					ui.Row(c).FillWidth().Padding(8, 12).Radius(6).
						Background(ColorWhite).BorderWidth(1, 1, 1, 4).BorderColor(ColorError).Children(func() {
						ui.Text(c, st.Proxy.LastError).Grow(1).FontSize(12).TextColor(ColorError)
					})
				}

				if selectedIdx < 0 || selectedIdx >= len(groups) {
					ui.Box(c).FillWidth().Grow(1).Center().Children(func() {
						ui.Text(c, "暂无可展示的代理组").FontSize(13.5).TextColor(ColorSecondaryText)
					})
					return
				}

				group := groups[selectedIdx]
				items := filterAndSortProxyItems(group.Items, v.proxySearch, v.proxySortByDelay)
				testingGroup := st.Proxy.TestingGroup == group.Tag

				// Header card with search, sort, refresh, and whole-group delay test.
				FlatContentCard(c, "proxy-header-card", true, func() {
					ui.Column(c).FillWidth().Gap(10).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, group.Tag).FontSize(16).Bold().TextColor(ColorNavy).SingleLine()
							typeBadge := "urltest"
							if group.Selectable {
								typeBadge = "selector"
							}
							SectionBadge(c, typeBadge, ColorDeepBlue, ColorWhite)
							ui.Textf(c, "当前：%s · 共 %d 项", fallbackDash(group.Selected), len(items)).
								Grow(1).MinWidth(0).FontSize(12).TextColor(ColorSecondaryText).SingleLine()
						})

						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Box(c).Grow(1).MinWidth(140).Children(func() {
								BAInput(c, "proxy-search", &v.proxySearch, "搜索节点名称或协议...", false)
							})

							sortLabel := "默认顺序"
							sortVariant := BtnWhite
							if v.proxySortByDelay {
								sortLabel = "延迟升序"
								sortVariant = BtnSecondary
							}
							if BAButton(c, ButtonOpts{
								Key:          "proxy-sort-toggle",
								Label:        sortLabel,
								Variant:      sortVariant,
								Shape:        ShapeFlat,
								Compact:      true,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								v.proxySortByDelay = !v.proxySortByDelay
							}

							if BAButton(c, ButtonOpts{
								Key:          "proxy-refresh",
								Label:        "刷新",
								Variant:      BtnWhite,
								Shape:        ShapeFlat,
								Compact:      true,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								go func() { _ = v.ctrl.RefreshProxies() }()
							}

							grpBtnLabel := "整组测速"
							if testingGroup {
								grpBtnLabel = "测速中..."
							}
							if BAButton(c, ButtonOpts{
								Key:          "proxy-test-group",
								Label:        grpBtnLabel,
								Variant:      BtnPrimary,
								Shape:        ShapeSloped10,
								Compact:      true,
								Disabled:     !live || testingGroup || len(group.Items) == 0,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								gTag := group.Tag
								v.ctrl.TestProxyGroupDelay(gTag)
							}
						})
					})
				})

				if len(items) == 0 {
					ui.Box(c).FillWidth().Grow(1).Center().Children(func() {
						ui.Text(c, "没有匹配的节点").FontSize(13).TextColor(ColorSecondaryText)
					})
					return
				}

				rowCount := (len(items) + 1) / 2
				v.proxyGridList.Key = func(i int) any {
					idx := i * 2
					if idx < len(items) {
						return group.Tag + "::row::" + items[idx].Tag
					}
					return i
				}

				ui.Box(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
					ui.List(c.Key("proxy-nodes-list"), &v.proxyGridList, rowCount, func(rowIdx int) {
						ui.Row(c).FillWidth().Gap(10).Padding(0, 0, 10, 0).Children(func() {
							leftIdx := rowIdx * 2
							v.renderProxyNodeCard(c, group, items[leftIdx], live, st.Proxy.TestingNodes[items[leftIdx].Tag])

							rightIdx := leftIdx + 1
							if rightIdx < len(items) {
								v.renderProxyNodeCard(c, group, items[rightIdx], live, st.Proxy.TestingNodes[items[rightIdx].Tag])
							} else {
								ui.Box(c).Grow(1).MinWidth(0)
							}
						})
					})
				})
			})
		})
	})
}

// renderProxyNodeCard uses sibling ButtonBase elements (node selection area +
// latency test pill) so interactive targets are never nested.
func (v *AppView) renderProxyNodeCard(c *ui.Context, group core.ProxyGroup, item core.ProxyItem, live bool, testing bool) {
	isActive := group.Selected == item.Tag
	canSelect := live && group.Selectable

	card := ui.Row(c.Key("proxy-card-" + group.Tag + "-" + item.Tag)).
		Grow(1).MinWidth(0).Height(66).
		Background(ColorWhite).Radius(7).
		AlignItems(ui.Center).
		Clip()
	if !IsSoftwareRenderMode() {
		card.Shadow(0, 1, 5, 0, ui.RGBA(0x2D, 0x4C, 0x72, 0.06))
	}
	if isActive {
		card.BorderWidth(1, 1, 1, 4).BorderColor(ColorCyan)
	} else {
		card.Border(1, ColorLine)
	}

	card.Children(func() {
		// Left sibling: select node button.
		selBtn := ui.ButtonBase(c.Key("proxy-sel-"+group.Tag+"-"+item.Tag)).
			Grow(1).MinWidth(0).FillHeight().
			Padding(8, 10, 8, 12).
			Justify(ui.Start).AlignItems(ui.Center).
			Disabled(!canSelect).DimDisabled(false).
			Label(item.Tag)
		if canSelect {
			selBtn.Cursor(ui.CursorPointer)
			selBtn.Draw(func(p *ui.Painter, r ui.Rect) {
				if selBtn.Hovered() {
					p.Fill(r, ColorWhiteHover, 0)
				}
			})
		}
		selBtn.Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(4).Children(func() {
				title := ui.Text(c, item.Tag).FontSize(13).TextColor(ColorNavy).SingleLine()
				if isActive {
					title.Bold()
				}
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					if item.Type != "" {
						SectionBadge(c, item.Type, ColorPaleBlue, ColorIconBlue)
					}
					if isActive {
						ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
							ui.Box(c).Size(6, 6).Radius(999).Background(ColorOK)
							ui.Text(c, "当前选中").FontSize(11).Bold().TextColor(ColorOK).SingleLine()
						})
					}
				})
			})
		})
		if selBtn.Clicked() && canSelect {
			gTag, nTag := group.Tag, item.Tag
			go func() { _ = v.ctrl.SelectProxyOutbound(gTag, nTag) }()
		}

		// Subtle vertical divider separating the two sibling buttons.
		ui.Box(c).Width(1).Height(38).Background(ColorLine)

		// Right sibling: clickable latency test pill.
		delayLabel, delayCol := formatProxyDelay(item.DelayMs, testing)
		delayDisabled := !live || testing
		delayBtn := ui.ButtonBase(c.Key("proxy-delay-"+group.Tag+"-"+item.Tag)).
			Width(78).FillHeight().Padding(4, 8).
			Center().
			Disabled(delayDisabled).DimDisabled(false).
			Label("测速 " + item.Tag)
		if !delayDisabled {
			delayBtn.Cursor(ui.CursorPointer)
		}
		delayBtn.Draw(func(p *ui.Painter, r ui.Rect) {
			if !delayDisabled && delayBtn.Hovered() {
				p.Fill(r, ColorPaleBlue, 0)
			}
		})
		delayBtn.Children(func() {
			txt := ui.Text(c, delayLabel).FontSize(12).SingleLine().TextColor(delayCol)
			if testing || item.DelayMs != 0 {
				txt.Bold()
			}
		})
		if delayBtn.Clicked() && !delayDisabled {
			v.ctrl.TestProxyNodeDelay(item.Tag)
		}
	})
}

func proxyModeStyle(live bool, mode core.ControlMode) (dot ui.Color, label string, text ui.Color) {
	if !live {
		return ColorMutedText, "离线预览", ColorSecondaryText
	}
	switch mode {
	case core.ControlModeSingBoxAPI:
		return ColorOK, "1.14 API", ColorOK
	case core.ControlModeClashAPI:
		return ColorCyan, "Clash API", ColorNavy
	default:
		return ColorMutedText, "离线预览", ColorSecondaryText
	}
}

func formatProxyDelay(delayMs int, testing bool) (string, ui.Color) {
	if testing {
		return "测速中...", ColorWarn
	}
	switch {
	case delayMs < 0:
		return "超时", ColorError
	case delayMs == 0:
		return "测速", ColorSecondaryText
	case delayMs < 150:
		return fmt.Sprintf("%d ms", delayMs), ColorOK
	case delayMs <= 400:
		return fmt.Sprintf("%d ms", delayMs), ColorWarn
	default:
		return fmt.Sprintf("%d ms", delayMs), ColorError
	}
}

func filterAndSortProxyItems(src []core.ProxyItem, query string, sortByDelay bool) []core.ProxyItem {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]core.ProxyItem, 0, len(src))
	for _, it := range src {
		if q != "" {
			if !strings.Contains(strings.ToLower(it.Tag), q) && !strings.Contains(strings.ToLower(it.Type), q) {
				continue
			}
		}
		out = append(out, it)
	}
	if sortByDelay {
		sort.SliceStable(out, func(i, j int) bool {
			ri, rj := delaySortRank(out[i].DelayMs), delaySortRank(out[j].DelayMs)
			if ri != rj {
				return ri < rj
			}
			if ri == 0 && out[i].DelayMs != out[j].DelayMs {
				return out[i].DelayMs < out[j].DelayMs
			}
			return strings.ToLower(out[i].Tag) < strings.ToLower(out[j].Tag)
		})
	}
	return out
}

func delaySortRank(delayMs int) int {
	switch {
	case delayMs > 0:
		return 0
	case delayMs == 0:
		return 1
	default:
		return 2
	}
}

func fallbackDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
