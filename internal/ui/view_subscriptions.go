package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
	"boxarchive/internal/config"
	"boxarchive/internal/sub"
)

func (v *AppView) renderSubscriptions(c *ui.Context, st app.UIState, reduceMotion bool) {
	var activeSub *config.Subscription
	for i := range st.AppState.Subscriptions {
		if st.AppState.Subscriptions[i].ID == st.AppState.ActiveSubID {
			activeSub = &st.AppState.Subscriptions[i]
			break
		}
	}

	ui.Column(c).Fill().Padding(16, 22, 8, 22).Gap(14).Children(func() {
		// Sloped BA Hero Summary Card.
		SlopedHeroCard(c, "sub-hero", func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(14).Children(func() {
				ui.Column(c).Grow(1).Gap(6).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						SectionBadge(c, "ACTIVE PROFILE", ColorDeepBlue, ColorWhite)
						if activeSub != nil {
							ui.Text(c, activeSub.Name).FontSize(19).Bold().TextColor(ColorNavy).LetterSpacing(-0.3).SingleLine()
						} else {
							ui.Text(c, "尚未启用订阅").FontSize(19).Bold().TextColor(ColorNavy).LetterSpacing(-0.3)
						}
					})

					if activeSub != nil {
						meta := "本地未拉取"
						if activeSub.HasConfig && !activeSub.LastUpdated.IsZero() {
							meta = "更新于 " + activeSub.LastUpdated.Local().Format("2006-01-02 15:04")
						}
						if st.SysProxyPreview != "" {
							meta += " · 入站代理 " + st.SysProxyPreview
						}
						if st.Core.PID > 0 {
							meta += fmt.Sprintf(" · PID %d", st.Core.PID)
						}
						ui.Text(c, meta).FontSize(12.5).TextColor(ColorSecondaryText)
					} else {
						ui.Text(c, "添加返回 sing-box JSON 的订阅链接，支持 sing-box check 校验、变更重载与自动回滚。").
							FontSize(12.5).TextColor(ColorSecondaryText)
					}
				})

				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					updLabel := "更新全部"
					if st.UpdatingAll {
						updLabel = "更新中..."
					}
					if BAButton(c, ButtonOpts{
						Key:          "hero-update-all",
						Label:        updLabel,
						Variant:      BtnSecondary,
						Shape:        ShapeSloped30,
						Disabled:     len(st.AppState.Subscriptions) == 0 || st.UpdatingAll,
						ReduceMotion: reduceMotion,
					}).Clicked() {
						go v.ctrl.UpdateAll()
					}

					if BAButton(c, ButtonOpts{
						Key:          "hero-new-sub",
						Label:        "+ 新建订阅",
						Variant:      BtnPrimary,
						Shape:        ShapeSloped30,
						ReduceMotion: reduceMotion,
					}).Clicked() {
						v.openCreateSubModal()
					}
				})
			})
		})

		// Scrollable list of flat subscription cards.
		ui.Scroll(c.Key("subs-scroll")).FillWidth().Grow(1).MinHeight(0).Padding(2, 4, 8, 4).Gap(10).Children(func() {
			if len(st.AppState.Subscriptions) == 0 {
				FlatContentCard(c, "subs-empty", false, func() {
					ui.Column(c).FillWidth().Padding(14, 8).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "订阅列表为空").FontSize(15).Bold().TextColor(ColorNavy)
						ui.Text(c, "点击右上角「+ 新建订阅」添加配置链接，所有订阅缓存均保存在便携 data/ 目录中。").
							FontSize(12.5).TextColor(ColorSecondaryText)
					})
				})
				return
			}

			for _, item := range st.AppState.Subscriptions {
				itemCopy := item
				isActive := itemCopy.ID == st.AppState.ActiveSubID
				isBusy := st.BusySubIDs[itemCopy.ID]

				FlatContentCard(c, itemCopy.ID, isActive, func() {
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						// Title + badges + actions row.
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, itemCopy.Name).FontSize(15.5).Bold().TextColor(ColorNavy).SingleLine()

							if isActive {
								SectionBadge(c, "启用中", ColorCyan, ColorNavy)
							}
							vDot, vText, vCol := subStatusStyle(itemCopy)
							StatusPill(c, vText, vDot, ColorSurface, vCol)

							if itemCopy.AutoUpdate {
								SectionBadge(c, fmt.Sprintf("每%dh自动", itemCopy.IntervalHours), ColorPaleBlue, ColorIconBlue)
							}

							ui.Spacer(c)

							// Row action buttons (flat 0° in dense rows).
							if isActive {
								BAButton(c, ButtonOpts{
									Key:          "active-" + itemCopy.ID,
									Label:        "已启用",
									Variant:      BtnSecondary,
									Shape:        ShapeFlat,
									Compact:      true,
									Disabled:     true,
									ReduceMotion: reduceMotion,
								})
							} else {
								if BAButton(c, ButtonOpts{
									Key:          "use-" + itemCopy.ID,
									Label:        "启用",
									Variant:      BtnPrimary,
									Shape:        ShapeFlat,
									Compact:      true,
									Disabled:     isBusy,
									ReduceMotion: reduceMotion,
								}).Clicked() {
									go func(id string) { _ = v.ctrl.SwitchSubscription(id) }(itemCopy.ID)
								}
							}

							updTxt := "更新"
							if isBusy {
								updTxt = "更新中..."
							}
							if BAButton(c, ButtonOpts{
								Key:          "upd-" + itemCopy.ID,
								Label:        updTxt,
								Variant:      BtnSecondary,
								Shape:        ShapeFlat,
								Compact:      true,
								Disabled:     isBusy,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								go func(id string) { v.ctrl.UpdateSubscription(id) }(itemCopy.ID)
							}

							if BAButton(c, ButtonOpts{
								Key:          "chk-" + itemCopy.ID,
								Label:        "校验",
								Variant:      BtnWhite,
								Shape:        ShapeFlat,
								Compact:      true,
								Disabled:     !itemCopy.HasConfig || isBusy,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								go func(id string) { _ = v.ctrl.ValidateSubscription(id) }(itemCopy.ID)
							}

							if BAButton(c, ButtonOpts{
								Key:          "edit-" + itemCopy.ID,
								Label:        "编辑",
								Variant:      BtnWhite,
								Shape:        ShapeFlat,
								Compact:      true,
								Disabled:     isBusy,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								v.openEditSubModal(itemCopy)
							}

							if BAButton(c, ButtonOpts{
								Key:          "del-" + itemCopy.ID,
								Label:        "删除",
								Variant:      BtnWhite,
								Shape:        ShapeFlat,
								Compact:      true,
								Disabled:     isBusy,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								v.delModal = deleteModalState{
									Open:    true,
									SubID:   itemCopy.ID,
									SubName: itemCopy.Name,
								}
							}
						})

						// URL line.
						urlTxt := ui.Text(c, itemCopy.URL).FontSize(12).TextColor(ColorMutedText).SingleLine().LetterSpacing(0)
						if urlTxt.Truncated() {
							urlTxt.Tooltip(itemCopy.URL)
						}

						// Timing + UserInfo line.
						var metaParts []string
						if itemCopy.HasConfig && !itemCopy.LastUpdated.IsZero() {
							metaParts = append(metaParts, "上次更新: "+itemCopy.LastUpdated.Local().Format("2006-01-02 15:04:05"))
						} else {
							metaParts = append(metaParts, "尚未拉取配置")
						}
						if itemCopy.UserAgent != "" {
							metaParts = append(metaParts, "UA: "+itemCopy.UserAgent)
						}
						switch itemCopy.ProxyMode {
						case config.ProxyModeDirect:
							metaParts = append(metaParts, "拉取: 直连")
						case config.ProxyModeCustom:
							metaParts = append(metaParts, "拉取: 自定义代理")
						default:
							metaParts = append(metaParts, "拉取: 跟随全局")
						}
						if uiSummary := sub.FormatUserInfoSummary(itemCopy.UserInfo); uiSummary != "" {
							metaParts = append(metaParts, uiSummary)
						}
						ui.Text(c, strings.Join(metaParts, "  |  ")).FontSize(12).TextColor(ColorSecondaryText)

						// Last validation / update error banner (if any).
						if itemCopy.LastStatus == config.SubStatusError && itemCopy.LastError != "" {
							ui.Box(c).FillWidth().Padding(8, 12).Radius(4).
								Background(ui.RGBA(0xA3, 0x3B, 0x3B, 0.08)).
								Border(1, ui.RGBA(0xA3, 0x3B, 0x3B, 0.28)).
								Selectable().
								Children(func() {
									ui.Text(c, itemCopy.LastError).FontSize(12).TextColor(ColorError).LetterSpacing(0)
								})
						}
					})
				})
			}
		})
	})
}

func subStatusStyle(s config.Subscription) (dot ui.Color, label string, text ui.Color) {
	switch s.LastStatus {
	case config.SubStatusOK:
		return ColorOK, "校验通过", ColorOK
	case config.SubStatusError:
		return ColorError, "更新/校验失败", ColorError
	default:
		return ColorMutedText, "待更新", ColorSecondaryText
	}
}

func (v *AppView) openCreateSubModal() {
	v.subModal = subModalState{
		Open:           true,
		AutoUpdate:     true,
		IntervalText:   "24",
		ProxyMode:      config.ProxyModeInherit,
		PreprocessMode: config.PreprocessModeInherit,
		UpdateNow:      true,
	}
	v.clearSubPPTest()
}

func (v *AppView) openEditSubModal(s config.Subscription) {
	interval := s.IntervalHours
	if interval <= 0 {
		interval = config.DefaultIntervalHours
	}
	ppMode := s.PreprocessMode
	if ppMode == "" {
		ppMode = config.PreprocessModeInherit
	}
	v.subModal = subModalState{
		Open:           true,
		EditingID:      s.ID,
		Name:           s.Name,
		URL:            s.URL,
		AutoUpdate:     s.AutoUpdate,
		IntervalText:   strconv.Itoa(interval),
		UserAgent:      s.UserAgent,
		ProxyMode:      s.ProxyMode,
		ProxyURL:       s.ProxyURL,
		PreprocessMode: ppMode,
		PreprocessCmd:  s.PreprocessCmd,
		UpdateNow:      false,
	}
	v.clearSubPPTest()
}

func (v *AppView) clearSubPPTest() {
	v.subPPTestMu.Lock()
	v.subPPTestLoading = false
	v.subPPTestOK = ""
	v.subPPTestErr = ""
	v.subPPTestMu.Unlock()
}

func (v *AppView) renderSubModal(c *ui.Context, reduceMotion bool) {
	if !v.subModal.Open {
		return
	}
	title := "新建订阅"
	if v.subModal.EditingID != "" {
		title = "编辑订阅"
	}

	proxyLabels := []string{"跟随全局拉取设置", "直连（不走代理）", "自定义代理"}
	selectedProxyLabel := proxyLabels[0]
	switch v.subModal.ProxyMode {
	case config.ProxyModeDirect:
		selectedProxyLabel = proxyLabels[1]
	case config.ProxyModeCustom:
		selectedProxyLabel = proxyLabels[2]
	}

	BADialog(c, &v.subModal.Open, title, 540, func() {
		ui.Field(c, "订阅名称", func() {
			BAInput(c, "sub-name", &v.subModal.Name, "例如：主力节点配置", false).AutoFocus()
		})

		ui.Field(c, "订阅链接 (返回完整 sing-box JSON)", func() {
			BAInput(c, "sub-url", &v.subModal.URL, "https://example.com/sing-box.json", false)
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "自动更新").FontSize(13).Bold().TextColor(ColorNavy)
				ui.Text(c, "启动后补拉过期配置，并按间隔定时检查更新").FontSize(11.5).TextColor(ColorSecondaryText)
			})
			ui.Switch(c.Key("sub-auto-update"), &v.subModal.AutoUpdate).Label("自动更新")
		})

		if v.subModal.AutoUpdate {
			ui.Field(c, "更新间隔（小时，1–720）", func() {
				BAInput(c, "sub-interval", &v.subModal.IntervalText, "24", false)
			})
		}

		ui.Field(c, "自定义 User-Agent（留空使用全局默认 sing-box）", func() {
			BAInput(c, "sub-ua", &v.subModal.UserAgent, "sing-box", false)
		})

		ui.Field(c, "拉取网络策略", func() {
			if ui.Select(c.Key("sub-proxy-mode"), &selectedProxyLabel, proxyLabels).Label("拉取网络策略").Changed() {
				switch selectedProxyLabel {
				case proxyLabels[1]:
					v.subModal.ProxyMode = config.ProxyModeDirect
				case proxyLabels[2]:
					v.subModal.ProxyMode = config.ProxyModeCustom
				default:
					v.subModal.ProxyMode = config.ProxyModeInherit
				}
			}
		})

		if v.subModal.ProxyMode == config.ProxyModeCustom {
			ui.Field(c, "自定义代理地址", func() {
				BAInput(c, "sub-proxy-url", &v.subModal.ProxyURL, "socks5://127.0.0.1:7890", false)
			})
		}

		ppLabels := []string{"跟随全局预处理命令", "禁用预处理", "自定义预处理命令"}
		selectedPPLabel := ppLabels[0]
		switch v.subModal.PreprocessMode {
		case config.PreprocessModeDisabled:
			selectedPPLabel = ppLabels[1]
		case config.PreprocessModeCustom:
			selectedPPLabel = ppLabels[2]
		}
		ui.Field(c, "配置预处理 / 覆写", func() {
			if ui.Select(c.Key("sub-preprocess-mode"), &selectedPPLabel, ppLabels).Label("配置预处理 / 覆写").Changed() {
				switch selectedPPLabel {
				case ppLabels[1]:
					v.subModal.PreprocessMode = config.PreprocessModeDisabled
				case ppLabels[2]:
					v.subModal.PreprocessMode = config.PreprocessModeCustom
				default:
					v.subModal.PreprocessMode = config.PreprocessModeInherit
				}
				v.clearSubPPTest()
			}
		})

		if v.subModal.PreprocessMode == config.PreprocessModeCustom {
			ui.Field(c, "自定义预处理命令", func() {
				if BAInput(c, "sub-preprocess-cmd", &v.subModal.PreprocessCmd, `例如 jq '.log.level = "info"'`, false).Changed() {
					v.clearSubPPTest()
				}
			})
			ui.Text(c, "工作目录：便携 data/ 目录（stdin → stdout）").FontSize(11.5).TextColor(ColorSecondaryText)

			v.subPPTestMu.Lock()
			subPPLoading := v.subPPTestLoading
			subPPOK := v.subPPTestOK
			subPPErr := v.subPPTestErr
			v.subPPTestMu.Unlock()

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				lbl := "测试预处理"
				if subPPLoading {
					lbl = "测试中..."
				}
				if BAButton(c, ButtonOpts{
					Key:          "sub-test-preprocess",
					Label:        lbl,
					Variant:      BtnSecondary,
					Shape:        ShapeFlat,
					Compact:      true,
					Disabled:     subPPLoading || strings.TrimSpace(v.subModal.PreprocessCmd) == "",
					ReduceMotion: reduceMotion,
				}).Clicked() {
					v.subPPTestMu.Lock()
					v.subPPTestLoading = true
					v.subPPTestOK = ""
					v.subPPTestErr = ""
					v.subPPTestMu.Unlock()
					cmdLine := v.subModal.PreprocessCmd
					subID := v.subModal.EditingID
					svc := c.Services()
					go func() {
						msg, err := v.ctrl.TestPreprocessCommand(subID, cmdLine)
						v.subPPTestMu.Lock()
						v.subPPTestLoading = false
						if err != nil {
							v.subPPTestErr = err.Error()
						} else {
							v.subPPTestOK = msg
						}
						v.subPPTestMu.Unlock()
						svc.Invalidate()
					}()
				}
				if subPPOK != "" {
					ui.Text(c, subPPOK).Grow(1).FontSize(12).TextColor(ColorOK).LetterSpacing(0)
				} else if subPPErr != "" {
					ui.Text(c, subPPErr).Grow(1).FontSize(12).TextColor(ColorError).LetterSpacing(0)
				}
			})
		}

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c, "保存后立即拉取并校验配置").Grow(1).FontSize(13).Bold().TextColor(ColorNavy)
			ui.Switch(c.Key("sub-update-now"), &v.subModal.UpdateNow).Label("保存后立即拉取并校验配置")
		})

		if v.subModal.Err != "" {
			ui.Box(c).FillWidth().Padding(8, 12).Radius(4).
				Background(ui.RGBA(0xA3, 0x3B, 0x3B, 0.10)).
				Border(1, ColorError).Children(func() {
				ui.Text(c, v.subModal.Err).FontSize(12.5).TextColor(ColorError)
			})
		}
	}, func() {
		if BAButton(c, ButtonOpts{
			Key:          "sub-modal-cancel",
			Label:        "取消",
			Variant:      BtnSecondary,
			Shape:        ShapeSloped10,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			v.subModal.Open = false
		}

		if BAButton(c, ButtonOpts{
			Key:          "sub-modal-save",
			Label:        "保存",
			Variant:      BtnPrimary,
			Shape:        ShapeSloped10,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			v.submitSubModal()
		}
	})
}

func (v *AppView) submitSubModal() {
	interval := config.DefaultIntervalHours
	if v.subModal.AutoUpdate {
		parsed, err := strconv.Atoi(strings.TrimSpace(v.subModal.IntervalText))
		if err != nil {
			v.subModal.Err = "自动更新间隔必须是有效整数（小时）"
			return
		}
		interval = parsed
	}

	subCfg := config.Subscription{
		ID:             v.subModal.EditingID,
		Name:           v.subModal.Name,
		URL:            v.subModal.URL,
		UserAgent:      v.subModal.UserAgent,
		AutoUpdate:     v.subModal.AutoUpdate,
		IntervalHours:  interval,
		ProxyMode:      v.subModal.ProxyMode,
		ProxyURL:       v.subModal.ProxyURL,
		PreprocessMode: v.subModal.PreprocessMode,
		PreprocessCmd:  v.subModal.PreprocessCmd,
	}
	if _, err := v.ctrl.SaveSubscription(subCfg, v.subModal.UpdateNow); err != nil {
		v.subModal.Err = err.Error()
		return
	}
	v.subModal.Err = ""
	v.subModal.Open = false
}

func (v *AppView) renderDeleteModal(c *ui.Context, reduceMotion bool) {
	if !v.delModal.Open {
		return
	}
	BADialog(c, &v.delModal.Open, "确认删除订阅", 440, func() {
		ui.Textf(c, "确定要删除订阅「%s」吗？", v.delModal.SubName).FontSize(14).Bold().TextColor(ColorNavy)
		ui.Text(c, "该订阅的本地缓存与回滚备份文件将一并删除；若当前正在使用此订阅运行内核，将先停止 sing-box。").
			FontSize(12.5).TextColor(ColorSecondaryText)
	}, func() {
		if BAButton(c, ButtonOpts{
			Key:          "del-cancel",
			Label:        "取消",
			Variant:      BtnSecondary,
			Shape:        ShapeSloped10,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			v.delModal.Open = false
		}
		if BAButton(c, ButtonOpts{
			Key:          "del-confirm",
			Label:        "确认删除",
			Variant:      BtnConfirm,
			Shape:        ShapeSloped10,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			id := v.delModal.SubID
			v.delModal.Open = false
			go func() { _ = v.ctrl.DeleteSubscription(id) }()
		}
	})
}
