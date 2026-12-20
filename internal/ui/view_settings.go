package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
)

func (v *AppView) renderSettings(c *ui.Context, st app.UIState, reduceMotion bool) {
	a := loadAssets()
	categories := []string{"内核与路径", "代理与更新", "系统与外观"}

	ui.Box(c).Fill().Padding(16, 22, 12, 22).Children(func() {
		// BA .ba-options shell: pale-blue left sidebar + light-gray/white right panel.
		shell := ui.Row(c).Fill().
			Radius(10).
			Background(ColorSurface).
			Border(1, ColorLine).
			Clip()
		if !IsSoftwareRenderMode() {
			shell.Shadow(0, 4, 14, 0, ColorCardShadow)
		}
		shell.Children(func() {
			// Left pale-blue category sidebar.
			ui.Column(c).Width(185).FillHeight().
				Background(ColorPaleBlue).
				BorderWidth(0, 1, 0, 0).BorderColor(ColorLine).
				Padding(14, 0, 12, 0).Gap(4).Children(func() {
				ui.Text(c, "选项分类").FontSize(11).Bold().TextColor(ColorIconBlue).Padding(0, 18, 8, 18)

				for idx, label := range categories {
					selected := v.settingsTab == idx
					item := ui.ButtonBase(c.Key("settings-cat-"+label)).
						FillWidth().Height(46).Padding(0, 18).
						Justify(ui.Start).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Label(label)
					if selected {
						item.Background(ColorWhite).BorderWidth(0, 0, 0, 4).BorderColor(ColorCyan).AccessSelected(true)
					} else {
						item.Draw(func(p *ui.Painter, r ui.Rect) {
							if item.Hovered() {
								p.Fill(r, ui.RGBA(255, 255, 255, 0.55), 0)
							}
						})
					}
					item.Children(func() {
						txt := ui.Text(c, label).FontSize(13.5).TextColor(ColorNavy)
						if selected {
							txt.Bold()
						}
					})
					if item.Clicked() {
						v.settingsTab = idx
					}
				}

				ui.Spacer(c)

				// Subtle △ × ＋ ○ meta decoration at sidebar footer (max 1x here).
				ui.Box(c).FillWidth().Center().Padding(8, 0, 2, 0).PassThrough().Children(func() {
					ui.Image(c, a.DecoShapesSVG).Size(72, 16).Opacity(0.55)
				})
			})

			// Right grouped settings pane + fixed footer.
			ui.Column(c).Grow(1).FillHeight().MinHeight(0).Children(func() {
				ui.Scroll(c.Key("settings-scroll")).FillWidth().Grow(1).MinHeight(0).Padding(18, 22).Gap(16).Children(func() {
					switch v.settingsTab {
					case 0:
						v.renderSettingsKernel(c, st, reduceMotion)
					case 1:
						v.renderSettingsProxyAndUpdate(c, st, reduceMotion)
					case 2:
						v.renderSettingsSystem(c, st)
					}
				})

				// Fixed footer.
				ui.Row(c).FillWidth().Padding(12, 22).Gap(10).
					Background(ColorWhite).
					BorderWidth(1, 0, 0, 0).BorderColor(ColorLine).
					AlignItems(ui.Center).Children(func() {
					if v.settingsErr != "" {
						ui.Text(c, v.settingsErr).Grow(1).FontSize(12.5).TextColor(ColorError)
					} else if v.settingsDirty {
						ui.Text(c, "有未保存的设置更改").Grow(1).FontSize(12).TextColor(ColorWarn)
					} else {
						ui.Text(c, "设置已同步至便携目录 data/state.json").Grow(1).FontSize(12).TextColor(ColorMutedText)
					}

					if BAButton(c, ButtonOpts{
						Key:          "settings-reset",
						Label:        "撤销更改",
						Variant:      BtnWhite,
						Shape:        ShapeSloped10,
						Disabled:     !v.settingsDirty,
						ReduceMotion: reduceMotion,
					}).Clicked() {
						v.settingsDraft = st.AppState.Settings
						v.settingsPortText = fmt.Sprintf("%d", st.AppState.Settings.SysProxyPort)
						v.settingsMixedPortText = fmt.Sprintf("%d", st.AppState.Settings.MixedListenPort)
						v.settingsDelayTimeoutText = fmt.Sprintf("%d", st.AppState.Settings.DelayTestTimeoutMs)
						v.settingsDirty = false
						v.settingsErr = ""
					}

					if BAButton(c, ButtonOpts{
						Key:          "settings-save",
						Label:        "保存设置",
						Variant:      BtnPrimary,
						Shape:        ShapeSloped10,
						ReduceMotion: reduceMotion,
					}).Clicked() {
						v.submitSettings(c)
					}
				})
			})
		})
	})
}

func settingGroup(c *ui.Context, title string, content func()) {
	ui.Column(c).FillWidth().Padding(16, 18).Gap(12).Radius(8).
		Background(ColorWhite).Border(1, ColorLine).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c).Size(4, 16).Radius(2).Background(ColorCyan)
				ui.Text(c, title).FontSize(14.5).Bold().TextColor(ColorNavy)
			})
			ui.Box(c).FillWidth().Height(1).BorderWidth(0, 0, 1, 0).BorderColor(ColorLine).BorderStyle(ui.BorderDashed)
		})
		content()
	})
}

func (v *AppView) renderSettingsKernel(c *ui.Context, st app.UIState, reduceMotion bool) {
	v.renderCoreCurrentGroup(c, st, reduceMotion)
	v.renderCoreListGroup(c, st, reduceMotion)

	settingGroup(c, "外部路径与自动查找（兜底）", func() {
		ui.Text(c, "未激活任何托管/导入内核时，将依次使用下方路径、程序同级目录和系统 PATH 中的 sing-box。").
			FontSize(12).TextColor(ColorSecondaryText)

		if BAInput(c, "set-sb-path", &v.settingsDraft.SingBoxPath, "留空自动查找 sing-box", false).Changed() {
			v.settingsDirty = true
			v.binCheckMu.Lock()
			v.binCheckOK = ""
			v.binCheckErr = ""
			v.binCheckMu.Unlock()
		}

		v.binCheckMu.Lock()
		checking := v.binCheckLoading
		okMsg := v.binCheckOK
		errMsg := v.binCheckErr
		v.binCheckMu.Unlock()

		ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
			lbl := "检测路径与版本"
			if checking {
				lbl = "检测中..."
			}
			if BAButton(c, ButtonOpts{
				Key:          "settings-check-bin",
				Label:        lbl,
				Variant:      BtnSecondary,
				Shape:        ShapeFlat,
				Compact:      true,
				Disabled:     checking,
				ReduceMotion: reduceMotion,
			}).Clicked() {
				v.binCheckMu.Lock()
				v.binCheckLoading = true
				v.binCheckOK = ""
				v.binCheckErr = ""
				v.binCheckMu.Unlock()
				path := v.settingsDraft.SingBoxPath
				svc := c.Services()
				go func() {
					res, err := v.ctrl.CheckBinary(path)
					v.binCheckMu.Lock()
					v.binCheckLoading = false
					if err != nil {
						v.binCheckErr = err.Error()
					} else {
						v.binCheckOK = res
					}
					v.binCheckMu.Unlock()
					svc.Invalidate()
				}()
			}

			if st.AppState.ActiveCoreID != "" {
				if BAButton(c, ButtonOpts{
					Key:          "settings-use-fallback-core",
					Label:        "切回自动/外部路径",
					Variant:      BtnWhite,
					Shape:        ShapeFlat,
					Compact:      true,
					ReduceMotion: reduceMotion,
				}).Clicked() {
					go func() { _ = v.ctrl.SwitchCore("") }()
				}
			}

			if okMsg != "" {
				ui.Text(c, okMsg).Grow(1).FontSize(12).TextColor(ColorOK).LetterSpacing(0)
			} else if errMsg != "" {
				ui.Text(c, errMsg).Grow(1).FontSize(12).TextColor(ColorError).LetterSpacing(0)
			}
		})
	})

	settingGroup(c, "便携数据目录", func() {
		ui.Text(c, "所有状态配置、订阅缓存、备份、托管内核（data/cores/）和 sing-box 运行工作目录均保存在以下便携位置：").
			FontSize(12).TextColor(ColorSecondaryText)
		ui.Row(c).FillWidth().Padding(10, 12).Radius(4).Background(ColorPaleBlue).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, st.DataDir).Grow(1).Font(MonoFontFamily()).FontSize(12).TextColor(ColorNavy).LetterSpacing(0)
			if BAButton(c, ButtonOpts{
				Key:          "copy-datadir",
				Label:        "复制",
				Variant:      BtnWhite,
				Shape:        ShapeFlat,
				Compact:      true,
				ReduceMotion: reduceMotion,
			}).Clicked() {
				c.Services().WriteClipboard(st.DataDir)
				c.Toast("已复制数据目录路径")
			}
		})
	})
}

func (v *AppView) renderSettingsProxyAndUpdate(c *ui.Context, st app.UIState, reduceMotion bool) {
	settingGroup(c, "订阅拉取设置", func() {
		ui.Field(c, "默认 User-Agent", func() {
			if BAInput(c, "set-ua", &v.settingsDraft.DefaultUserAgent, "sing-box", false).Changed() {
				v.settingsDirty = true
			}
		})

		ui.Field(c, "全局订阅拉取代理（留空则默认直连）", func() {
			if BAInput(c, "set-global-proxy", &v.settingsDraft.GlobalProxyURL, "例如 http://127.0.0.1:7890 或 socks5://127.0.0.1:7890", false).Changed() {
				v.settingsDirty = true
			}
		})
	})

	settingGroup(c, "订阅配置预处理 / 覆写", func() {
		ui.Field(c, "全局默认预处理命令（stdin → stdout，留空不启用）", func() {
			if BAInput(c, "set-preprocess-cmd", &v.settingsDraft.PreprocessCmd, `例如 jq '.log.level = "info"' 或 python3 patch.py`, false).Changed() {
				v.settingsDirty = true
				v.ppTestMu.Lock()
				v.ppTestOK = ""
				v.ppTestErr = ""
				v.ppTestMu.Unlock()
			}
		})
		ui.Textf(c, "工作目录为便携 data/ 目录（%s），可将脚本放于此目录方便迁移；通过 stdin 传入原始订阅、读取 stdout 作为最终配置，并注入 BOXARCHIVE_DATA_DIR / BOXARCHIVE_SUB_ID / BOXARCHIVE_SUB_NAME / BOXARCHIVE_PROFILE_PATH。", st.DataDir).
			FontSize(11.5).TextColor(ColorSecondaryText)

		v.ppTestMu.Lock()
		ppLoading := v.ppTestLoading
		ppOK := v.ppTestOK
		ppErr := v.ppTestErr
		v.ppTestMu.Unlock()

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			lbl := "测试预处理"
			if ppLoading {
				lbl = "测试中..."
			}
			if BAButton(c, ButtonOpts{
				Key:          "settings-test-preprocess",
				Label:        lbl,
				Variant:      BtnSecondary,
				Shape:        ShapeFlat,
				Compact:      true,
				Disabled:     ppLoading || strings.TrimSpace(v.settingsDraft.PreprocessCmd) == "",
				ReduceMotion: reduceMotion,
			}).Clicked() {
				v.ppTestMu.Lock()
				v.ppTestLoading = true
				v.ppTestOK = ""
				v.ppTestErr = ""
				v.ppTestMu.Unlock()
				cmdLine := v.settingsDraft.PreprocessCmd
				subID := st.AppState.ActiveSubID
				svc := c.Services()
				go func() {
					msg, err := v.ctrl.TestPreprocessCommand(subID, cmdLine)
					v.ppTestMu.Lock()
					v.ppTestLoading = false
					if err != nil {
						v.ppTestErr = err.Error()
					} else {
						v.ppTestOK = msg
					}
					v.ppTestMu.Unlock()
					svc.Invalidate()
				}()
			}
			if ppOK != "" {
				ui.Text(c, ppOK).Grow(1).FontSize(12).TextColor(ColorOK).LetterSpacing(0)
			} else if ppErr != "" {
				ui.Text(c, ppErr).Grow(1).FontSize(12).TextColor(ColorError).LetterSpacing(0)
			}
		})
	})

	settingGroup(c, "监听端口覆写（mixed 入站）", func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "启用监听端口覆写").FontSize(13).Bold().TextColor(ColorNavy)
				ui.Text(c, "在预处理完成后，覆写运行时配置中第一个 mixed 入站的端口与监听地址；若原配置无 mixed 入站则自动添加。").FontSize(11.5).TextColor(ColorSecondaryText)
			})
			if ui.Switch(c.Key("set-mixed-override"), &v.settingsDraft.OverrideMixedPort).Label("开启监听端口覆写").Changed() {
				v.settingsDirty = true
			}
		})

		if v.settingsDraft.OverrideMixedPort {
			ui.Field(c, "监听端口 (1–65535)", func() {
				if BAInput(c, "set-mixed-port", &v.settingsMixedPortText, "7890", false).Changed() {
					v.settingsDirty = true
				}
			})

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, "允许局域网连接（监听 0.0.0.0）").FontSize(13).Bold().TextColor(ColorNavy)
					ui.Text(c, "关闭时仅监听 127.0.0.1，开启后监听 0.0.0.0 供局域网设备连接").FontSize(11.5).TextColor(ColorSecondaryText)
				})
				if ui.Switch(c.Key("set-mixed-lan"), &v.settingsDraft.MixedAllowLAN).Label("开启局域网连接（监听 0.0.0.0）").Changed() {
					v.settingsDirty = true
				}
			})
		}
	})

	settingGroup(c, "系统代理地址解析", func() {
		preview := "未检测到有效的 mixed / http / socks 入站端口"
		if !v.settingsDraft.SysProxyManual && v.settingsDraft.OverrideMixedPort {
			preview = "跟随监听端口覆写: 127.0.0.1:" + strings.TrimSpace(v.settingsMixedPortText)
		} else if st.SysProxyPreview != "" && !v.settingsDraft.SysProxyManual {
			preview = "自动从当前订阅 inbounds 解析: " + st.SysProxyPreview
		}
		ui.Text(c, preview).FontSize(12.5).TextColor(ColorIconBlue)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "手动覆盖系统代理主机与端口").FontSize(13).Bold().TextColor(ColorNavy)
				ui.Text(c, "开启后托盘「系统代理」将优先使用下方手动填写的地址，不再从配置解析").FontSize(11.5).TextColor(ColorSecondaryText)
			})
			if ui.Switch(c.Key("set-sp-manual"), &v.settingsDraft.SysProxyManual).Label("手动覆盖系统代理主机与端口").Changed() {
				v.settingsDirty = true
			}
		})

		if v.settingsDraft.SysProxyManual {
			ui.Row(c).FillWidth().Gap(12).Children(func() {
				ui.Box(c).Grow(2).Children(func() {
					ui.Field(c, "代理主机", func() {
						if BAInput(c, "set-sp-host", &v.settingsDraft.SysProxyHost, "127.0.0.1", false).Changed() {
							v.settingsDirty = true
						}
					})
				})
				ui.Box(c).Grow(1).Children(func() {
					ui.Field(c, "端口 (1–65535)", func() {
						if BAInput(c, "set-sp-port", &v.settingsPortText, "7890", false).Changed() {
							v.settingsDirty = true
						}
					})
				})
			})
		}
	})

	settingGroup(c, "节点延迟测试（Clash API 回退）", func() {
		ui.Text(c, "使用 sing-box 1.14+ 原生 API 时由内核自身 URLTest 参数测速；在旧版本 Clash API 回退模式下将使用以下测速地址与超时时间。").
			FontSize(12).TextColor(ColorSecondaryText)
		ui.Row(c).FillWidth().Gap(12).Children(func() {
			ui.Box(c).Grow(2).Children(func() {
				ui.Field(c, "测速 URL", func() {
					if BAInput(c, "set-delay-url", &v.settingsDraft.DelayTestURL, "https://www.gstatic.com/generate_204", false).Changed() {
						v.settingsDirty = true
					}
				})
			})
			ui.Box(c).Grow(1).Children(func() {
				ui.Field(c, "超时毫秒 (500–30000)", func() {
					if BAInput(c, "set-delay-timeout", &v.settingsDelayTimeoutText, "5000", false).Changed() {
						v.settingsDirty = true
					}
				})
			})
		})
	})
}

func (v *AppView) renderSettingsSystem(c *ui.Context, st app.UIState) {
	settingGroup(c, "启动与托盘行为", func() {
		openAtLogin := st.OpenAtLogin
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "开机自动启动").FontSize(13).Bold().TextColor(ColorNavy)
				ui.Text(c, "开机自启时将静默隐藏到系统托盘；若上次退出前内核处于运行状态，将自动恢复启动").FontSize(11.5).TextColor(ColorSecondaryText)
			})
			if ui.Switch(c.Key("set-open-login"), &openAtLogin).Label("开机自动启动").Changed() {
				go func(target bool) { _ = v.ctrl.SetOpenAtLogin(target) }(openAtLogin)
			}
		})
	})

	settingGroup(c, "界面动效", func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "减少动态效果").FontSize(13).Bold().TextColor(ColorNavy)
				ui.Text(c, "暂停背景几何呼吸动画与按钮按下缩放动画").FontSize(11.5).TextColor(ColorSecondaryText)
			})
			if ui.Switch(c.Key("set-reduce-motion"), &v.settingsDraft.ReduceMotion).Label("减少动态效果").Changed() {
				v.settingsDirty = true
			}
		})
	})

	settingGroup(c, "渲染与性能", func() {
		gpuEnabled := !v.settingsDraft.DisableGPU
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "GPU 硬件加速").FontSize(13).Bold().TextColor(ColorNavy)
				ui.Text(c, "默认开启 GPU 硬件加速以获得最佳滚动与动效流畅度；关闭后将使用静态预合成背景的轻量软件渲染，修改后需重启客户端生效").FontSize(11.5).TextColor(ColorSecondaryText)
			})
			if ui.Switch(c.Key("set-enable-gpu"), &gpuEnabled).Label("启用 GPU 硬件加速").Changed() {
				v.settingsDraft.DisableGPU = !gpuEnabled
				v.settingsDirty = true
			}
		})
	})

	settingGroup(c, "关于 BoxArchive", func() {
		ui.Text(c, "BoxArchive · 轻量纯 Go 原生 sing-box 客户端").FontSize(13).Bold().TextColor(ColorNavy)
		ui.Text(c, "基于 egoist/mygo 原生 GPU UI 与外部 sing-box 进程管理；核心能力聚焦于订阅自动更新校验、变更安全重载（含失败回滚）、系统托盘与开机自启。").
			FontSize(12).TextColor(ColorSecondaryText)
	})
}

func (v *AppView) submitSettings(c *ui.Context) {
	draft := v.settingsDraft
	if draft.SysProxyManual {
		port, err := strconv.Atoi(strings.TrimSpace(v.settingsPortText))
		if err != nil {
			v.settingsErr = "手动系统代理端口必须是 1 到 65535 之间的整数"
			return
		}
		draft.SysProxyPort = port
	}
	if draft.OverrideMixedPort {
		port, err := strconv.Atoi(strings.TrimSpace(v.settingsMixedPortText))
		if err != nil {
			v.settingsErr = "监听端口覆写端口必须是 1 到 65535 之间的整数"
			return
		}
		draft.MixedListenPort = port
	}
	timeoutMs, err := strconv.Atoi(strings.TrimSpace(v.settingsDelayTimeoutText))
	if err != nil {
		v.settingsErr = "测速超时必须是 500 到 30000 之间的整数（毫秒）"
		return
	}
	draft.DelayTestTimeoutMs = timeoutMs
	if err := v.ctrl.SaveSettings(draft); err != nil {
		v.settingsErr = err.Error()
		return
	}
	v.settingsErr = ""
	v.settingsDirty = false
}
