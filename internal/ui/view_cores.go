package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
	"boxarchive/internal/config"
	"boxarchive/internal/core"
)

func (v *AppView) renderCoreCurrentGroup(c *ui.Context, st app.UIState, reduceMotion bool) {
	settingGroup(c, "当前 sing-box 内核", func() {
		sourceLabel := "自动/外部路径"
		sourceBg := ColorPaleBlue
		sourceFg := ColorIconBlue
		if st.AppState.ActiveCoreID != "" {
			for _, mc := range st.AppState.ManagedCores {
				if mc.ID == st.AppState.ActiveCoreID {
					if mc.Source == config.CoreSourceDownload {
						sourceLabel = "托管下载"
						sourceBg = ColorCyan
						sourceFg = ColorNavy
					} else {
						sourceLabel = "本地导入"
						sourceBg = ColorPaleBlue
						sourceFg = ColorNavy
					}
					break
				}
			}
		}

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			SectionBadge(c, sourceLabel, sourceBg, sourceFg)
			ui.Text(c, st.ActiveCoreLabel).FontSize(14).Bold().TextColor(ColorNavy).SingleLine()
			ui.Spacer(c)
			if st.Core.Status == core.StatusRunning {
				StatusPill(c, fmt.Sprintf("运行中 (PID %d)", st.Core.PID), ColorOK, ColorSurface, ColorOK)
			}
		})

		pathText := st.ActiveCorePath
		if strings.TrimSpace(pathText) == "" {
			pathText = "尚未启动或未检测到可用 sing-box 可执行文件"
		}
		ui.Box(c).FillWidth().Padding(8, 12).Radius(4).Background(ColorPaleBlue).Children(func() {
			ui.Text(c, pathText).Font(MonoFontFamily()).FontSize(12).TextColor(ColorNavy).LetterSpacing(0)
		})

		v.coreCheckMu.Lock()
		checking := v.coreCheckLoading
		checkTarget := v.coreCheckTarget
		checkOK := v.coreCheckOK
		checkErr := v.coreCheckErr
		v.coreCheckMu.Unlock()

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if BAButton(c, ButtonOpts{
				Key:          "core-open-releases",
				Label:        "在线下载版本",
				Variant:      BtnPrimary,
				Shape:        ShapeFlat,
				Compact:      true,
				ReduceMotion: reduceMotion,
			}).Clicked() {
				v.openCoreReleasesModal(c, st)
			}

			if BAButton(c, ButtonOpts{
				Key:          "core-open-import",
				Label:        "导入本地内核",
				Variant:      BtnSecondary,
				Shape:        ShapeFlat,
				Compact:      true,
				ReduceMotion: reduceMotion,
			}).Clicked() {
				v.openCoreImportModal()
			}

			chkLbl := "检测当前内核"
			if checking && checkTarget == st.AppState.ActiveCoreID {
				chkLbl = "检测中..."
			}
			if BAButton(c, ButtonOpts{
				Key:          "core-check-active",
				Label:        chkLbl,
				Variant:      BtnWhite,
				Shape:        ShapeFlat,
				Compact:      true,
				Disabled:     checking,
				ReduceMotion: reduceMotion,
			}).Clicked() {
				v.runCoreCheck(c, st.AppState.ActiveCoreID)
			}
		})

		if !checking && (checkOK != "" || checkErr != "") {
			if checkOK != "" {
				ui.Text(c, checkOK).FontSize(12).TextColor(ColorOK).LetterSpacing(0)
			} else {
				ui.Text(c, checkErr).FontSize(12).TextColor(ColorError).LetterSpacing(0)
			}
		}

		v.renderCoreDownloadBanner(c, st, reduceMotion)
	})
}

func (v *AppView) renderCoreDownloadBanner(c *ui.Context, st app.UIState, reduceMotion bool) {
	dl := st.CoreDownload
	if dl.Active {
		ratio := 0.0
		if dl.Total > 0 {
			ratio = float64(dl.Downloaded) / float64(dl.Total)
			if ratio < 0 {
				ratio = 0
			} else if ratio > 1 {
				ratio = 1
			}
		}
		meta := fmt.Sprintf("%s · %s", dl.Tag, coreStageLabel(dl.Stage))
		if dl.Total > 0 {
			meta += fmt.Sprintf("（%s / %s）", formatBytesMB(dl.Downloaded), formatBytesMB(dl.Total))
		} else if dl.Downloaded > 0 {
			meta += fmt.Sprintf("（%s）", formatBytesMB(dl.Downloaded))
		}

		ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(6).
			Background(ColorPaleBlue).Border(1, ColorLine).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, meta).Grow(1).FontSize(12).Bold().TextColor(ColorNavy)
				if BAButton(c, ButtonOpts{
					Key:          "core-dl-cancel",
					Label:        "取消下载",
					Variant:      BtnWhite,
					Shape:        ShapeFlat,
					Compact:      true,
					ReduceMotion: reduceMotion,
				}).Clicked() {
					v.ctrl.CancelCoreDownload()
				}
			})
			ui.Progress(c, ratio).FillWidth().Height(8)
		})
		return
	}

	if dl.LastInstalledID != "" && dl.LastInstalledID != st.AppState.ActiveCoreID {
		for _, item := range st.AppState.ManagedCores {
			if item.ID == dl.LastInstalledID {
				ui.Row(c).FillWidth().Padding(9, 12).Gap(10).Radius(6).
					Background(ColorPaleBlue).Border(1, ColorCyan).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "已就绪：%s（当前未启用）", item.Name).Grow(1).FontSize(12.5).Bold().TextColor(ColorNavy)
					if BAButton(c, ButtonOpts{
						Key:          "core-dl-activate-now",
						Label:        "立即启用",
						Variant:      BtnPrimary,
						Shape:        ShapeFlat,
						Compact:      true,
						ReduceMotion: reduceMotion,
					}).Clicked() {
						go func(id string) { _ = v.ctrl.SwitchCore(id) }(item.ID)
					}
				})
				break
			}
		}
	} else if dl.Err != "" {
		ui.Box(c).FillWidth().Padding(8, 12).Radius(4).
			Background(ui.RGBA(0xA3, 0x3B, 0x3B, 0.08)).
			Border(1, ui.RGBA(0xA3, 0x3B, 0x3B, 0.28)).Children(func() {
			ui.Text(c, dl.Err).FontSize(12).TextColor(ColorError).LetterSpacing(0)
		})
	}
}

func (v *AppView) renderCoreListGroup(c *ui.Context, st app.UIState, reduceMotion bool) {
	paths := v.ctrl.Store().Paths()
	running := v.ctrl.Core().IsRunning()

	settingGroup(c, "已管理内核版本", func() {
		if len(st.AppState.ManagedCores) == 0 {
			ui.Text(c, "暂无已管理内核。可通过上方「在线下载版本」获取官方 Release，或「导入本地内核」引用已有文件。").
				FontSize(12).TextColor(ColorMutedText)
			return
		}

		for _, mc := range st.AppState.ManagedCores {
			item := mc
			isActive := item.ID == st.AppState.ActiveCoreID
			resolvedPath := config.ResolveManagedCorePath(paths, item)
			inUseRunning := running && isCoreRunningEntry(st, item, resolvedPath)

			FlatContentCard(c, "core-row-"+item.ID, isActive, func() {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, item.Name).FontSize(14).Bold().TextColor(ColorNavy).SingleLine()
						if item.Source == config.CoreSourceDownload {
							SectionBadge(c, "在线下载", ColorPaleBlue, ColorIconBlue)
						} else {
							SectionBadge(c, "本地导入", ColorSurface, ColorSecondaryText)
						}
						if item.PreRelease {
							SectionBadge(c, "预发布", ui.RGBA(0xB8, 0x73, 0x00, 0.14), ColorWarn)
						}
						if isActive {
							SectionBadge(c, "当前启用", ColorCyan, ColorNavy)
						}

						ui.Spacer(c)

						if isActive {
							BAButton(c, ButtonOpts{
								Key:          "core-active-" + item.ID,
								Label:        "已启用",
								Variant:      BtnSecondary,
								Shape:        ShapeFlat,
								Compact:      true,
								Disabled:     true,
								ReduceMotion: reduceMotion,
							})
						} else {
							if BAButton(c, ButtonOpts{
								Key:          "core-use-" + item.ID,
								Label:        "启用",
								Variant:      BtnPrimary,
								Shape:        ShapeFlat,
								Compact:      true,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								go func(id string) { _ = v.ctrl.SwitchCore(id) }(item.ID)
							}
						}

						if BAButton(c, ButtonOpts{
							Key:          "core-chk-" + item.ID,
							Label:        "校验",
							Variant:      BtnWhite,
							Shape:        ShapeFlat,
							Compact:      true,
							ReduceMotion: reduceMotion,
						}).Clicked() {
							v.runCoreCheck(c, item.ID)
						}

						if BAButton(c, ButtonOpts{
							Key:          "core-del-" + item.ID,
							Label:        "删除",
							Variant:      BtnWhite,
							Shape:        ShapeFlat,
							Compact:      true,
							Disabled:     inUseRunning,
							ReduceMotion: reduceMotion,
						}).Clicked() {
							v.coreDelModal = coreDeleteModalState{
								Open:   true,
								CoreID: item.ID,
								Name:   item.Name,
								Source: item.Source,
								Tag:    item.Tag,
							}
						}
					})

					if item.Version != "" {
						ui.Text(c, item.Version).FontSize(12).TextColor(ColorSecondaryText).SingleLine()
					}
					if resolvedPath != "" {
						ui.Text(c, resolvedPath).Font(MonoFontFamily()).FontSize(11.5).TextColor(ColorMutedText).SingleLine().LetterSpacing(0)
					}
				})
			})
		}
	})
}

func isCoreRunningEntry(st app.UIState, mc config.ManagedCore, resolvedPath string) bool {
	if st.AppState.ActiveCoreID == mc.ID {
		return true
	}
	if st.Core.BinaryPath != "" && resolvedPath != "" {
		return filepath.Clean(st.Core.BinaryPath) == filepath.Clean(resolvedPath)
	}
	return false
}

func (v *AppView) runCoreCheck(c *ui.Context, coreID string) {
	v.coreCheckMu.Lock()
	if v.coreCheckLoading {
		v.coreCheckMu.Unlock()
		return
	}
	v.coreCheckLoading = true
	v.coreCheckTarget = coreID
	v.coreCheckOK = ""
	v.coreCheckErr = ""
	v.coreCheckMu.Unlock()

	svc := c.Services()
	go func() {
		res, err := v.ctrl.CheckManagedCore(coreID)
		v.coreCheckMu.Lock()
		v.coreCheckLoading = false
		if err != nil {
			v.coreCheckErr = err.Error()
		} else {
			v.coreCheckOK = res
		}
		v.coreCheckMu.Unlock()
		svc.Invalidate()
	}()
}

func (v *AppView) openCoreReleasesModal(c *ui.Context, st app.UIState) {
	v.coreRelModal = coreReleasesModalState{
		Open:       true,
		ProxyMode:  st.AppState.Settings.CoreProxyMode,
		MirrorURL:  st.AppState.Settings.GitHubMirrorURL,
		IncludePre: st.AppState.Settings.CoreIncludePreRelease,
	}
	v.releasesMu.Lock()
	shouldFetch := !v.releasesDone && !v.releasesLoad
	v.releasesMu.Unlock()
	if shouldFetch {
		v.triggerFetchReleases(c)
	}
}

func (v *AppView) triggerFetchReleases(c *ui.Context) {
	proxyMode := v.coreRelModal.ProxyMode
	mirrorURL := strings.TrimSpace(v.coreRelModal.MirrorURL)
	includePre := v.coreRelModal.IncludePre

	v.coreRelModal.ActionErr = ""
	v.releasesMu.Lock()
	if v.releasesLoad {
		v.releasesMu.Unlock()
		return
	}
	v.releasesLoad = true
	v.releasesErr = ""
	v.releasesMu.Unlock()

	svc := c.Services()
	go func() {
		list, err := v.ctrl.FetchCoreReleases(context.Background(), includePre, proxyMode, mirrorURL)
		v.releasesMu.Lock()
		v.releasesLoad = false
		v.releasesDone = true
		if err != nil {
			v.releasesErr = err.Error()
		} else {
			v.releasesList = list
			v.releasesErr = ""
		}
		v.releasesMu.Unlock()
		svc.Invalidate()
	}()
}

func (v *AppView) saveCoreDownloadPrefsAsync() {
	v.coreRelModal.MirrorDirty = false
	proxyMode := v.coreRelModal.ProxyMode
	mirrorURL := strings.TrimSpace(v.coreRelModal.MirrorURL)
	includePre := v.coreRelModal.IncludePre
	go func() { _ = v.ctrl.UpdateCoreDownloadPrefs(proxyMode, mirrorURL, includePre) }()
}

func (v *AppView) flushCoreMirrorPrefsIfDirty() {
	if v.coreRelModal.MirrorDirty {
		v.saveCoreDownloadPrefsAsync()
	}
}

func (v *AppView) renderCoreReleasesModal(c *ui.Context, st app.UIState, reduceMotion bool) {
	if !v.coreRelModal.Open {
		return
	}

	proxyLabels := []string{"跟随全局代理", "直连（不走代理）", "走当前运行内核代理"}
	selectedLabel := proxyLabels[0]
	switch v.coreRelModal.ProxyMode {
	case config.CoreProxyDirect:
		selectedLabel = proxyLabels[1]
	case config.CoreProxyActive:
		selectedLabel = proxyLabels[2]
	}

	BADialog(c, &v.coreRelModal.Open, "在线下载 sing-box 内核", 640, func() {
		ui.Row(c).FillWidth().AlignItems(ui.End).Gap(10).Children(func() {
			ui.Box(c).Width(175).Children(func() {
				ui.Field(c, "下载代理策略", func() {
					if ui.Select(c.Key("core-rel-proxy"), &selectedLabel, proxyLabels).Label("下载代理策略").Changed() {
						switch selectedLabel {
						case proxyLabels[1]:
							v.coreRelModal.ProxyMode = config.CoreProxyDirect
						case proxyLabels[2]:
							v.coreRelModal.ProxyMode = config.CoreProxyActive
						default:
							v.coreRelModal.ProxyMode = config.CoreProxyInherit
						}
						v.saveCoreDownloadPrefsAsync()
					}
				})
			})
			ui.Box(c).Grow(1).Children(func() {
				ui.Field(c, "GitHub 加速镜像前缀（可选）", func() {
					mirrorIn := BAInput(c, "core-rel-mirror", &v.coreRelModal.MirrorURL, "留空走官方，例如 https://gh-proxy.com/", false).Label("GitHub 加速镜像地址")
					if mirrorIn.Changed() {
						v.coreRelModal.MirrorDirty = true
					}
					if v.coreRelModal.MirrorDirty && (mirrorIn.FocusLeft() || mirrorIn.Submitted()) {
						v.saveCoreDownloadPrefsAsync()
					}
				})
			})
		})

		v.releasesMu.Lock()
		loading := v.releasesLoad
		fetchErr := v.releasesErr
		releases := append([]core.ReleaseInfo(nil), v.releasesList...)
		v.releasesMu.Unlock()

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			if ui.Switch(c.Key("core-rel-pre"), &v.coreRelModal.IncludePre).Label("显示预发布版 (Beta / Alpha)").Changed() {
				v.saveCoreDownloadPrefsAsync()
				v.triggerFetchReleases(c)
			}
			ui.Text(c, "显示预发布版 (Beta / Alpha)").FontSize(12.5).TextColor(ColorNavy)
			ui.Spacer(c)

			refLabel := "刷新列表"
			if loading {
				refLabel = "查询中..."
			}
			if BAButton(c, ButtonOpts{
				Key:          "core-rel-refresh",
				Label:        refLabel,
				Variant:      BtnSecondary,
				Shape:        ShapeFlat,
				Compact:      true,
				Disabled:     loading,
				ReduceMotion: reduceMotion,
			}).Clicked() {
				v.saveCoreDownloadPrefsAsync()
				v.triggerFetchReleases(c)
			}
		})

		v.renderCoreDownloadBanner(c, st, reduceMotion)

		if v.coreRelModal.ActionErr != "" {
			ui.Box(c).FillWidth().Padding(8, 12).Radius(4).
				Background(ui.RGBA(0xA3, 0x3B, 0x3B, 0.08)).
				Border(1, ColorError).Children(func() {
				ui.Text(c, v.coreRelModal.ActionErr).FontSize(12).TextColor(ColorError)
			})
		}

		if fetchErr != "" {
			ui.Box(c).FillWidth().Padding(8, 12).Radius(4).
				Background(ui.RGBA(0xA3, 0x3B, 0x3B, 0.08)).
				Border(1, ui.RGBA(0xA3, 0x3B, 0x3B, 0.28)).Children(func() {
				ui.Text(c, fetchErr).FontSize(12).TextColor(ColorError).LetterSpacing(0)
			})
		}

		if loading && len(releases) == 0 {
			ui.Text(c, "正在从 GitHub Releases 获取可用版本...").FontSize(12.5).TextColor(ColorSecondaryText).Padding(12, 4)
			return
		}
		if !loading && len(releases) == 0 && fetchErr == "" {
			ui.Text(c, "暂无匹配当前系统平台的 Release 版本，可尝试开启预发布版或点击「刷新列表」。").FontSize(12.5).TextColor(ColorMutedText).Padding(12, 4)
			return
		}

		installedByTag := make(map[string]config.ManagedCore, len(st.AppState.ManagedCores))
		for _, mc := range st.AppState.ManagedCores {
			if mc.Source == config.CoreSourceDownload && mc.Tag != "" {
				installedByTag[mc.Tag] = mc
			}
		}

		for _, rel := range releases {
			rCopy := rel
			installed, hasInstalled := installedByTag[rCopy.Tag]
			isActive := hasInstalled && installed.ID == st.AppState.ActiveCoreID

			FlatContentCard(c, "rel-"+rCopy.Tag, isActive, func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Column(c).Grow(1).Gap(3).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, rCopy.Tag).FontSize(13.5).Bold().TextColor(ColorNavy)
							if rCopy.PreRelease {
								SectionBadge(c, "预发布", ui.RGBA(0xB8, 0x73, 0x00, 0.14), ColorWarn)
							} else {
								SectionBadge(c, "稳定版", ColorPaleBlue, ColorIconBlue)
							}
							if hasInstalled {
								SectionBadge(c, "已安装", ColorCyan, ColorNavy)
							}
						})
						meta := rCopy.Asset.Name
						if rCopy.Asset.Size > 0 {
							meta += " · " + formatBytesMB(rCopy.Asset.Size)
						}
						if !rCopy.PublishedAt.IsZero() {
							meta += " · " + rCopy.PublishedAt.Local().Format("2006-01-02")
						}
						ui.Text(c, meta).FontSize(11.5).TextColor(ColorMutedText).SingleLine().LetterSpacing(0)
					})

					if hasInstalled {
						if isActive {
							BAButton(c, ButtonOpts{
								Key:          "rel-active-" + rCopy.Tag,
								Label:        "已启用",
								Variant:      BtnSecondary,
								Shape:        ShapeFlat,
								Compact:      true,
								Disabled:     true,
								ReduceMotion: reduceMotion,
							})
						} else {
							if BAButton(c, ButtonOpts{
								Key:          "rel-enable-" + rCopy.Tag,
								Label:        "立即启用",
								Variant:      BtnPrimary,
								Shape:        ShapeFlat,
								Compact:      true,
								ReduceMotion: reduceMotion,
							}).Clicked() {
								go func(id string) { _ = v.ctrl.SwitchCore(id) }(installed.ID)
							}
						}
					} else {
						if BAButton(c, ButtonOpts{
							Key:          "rel-dl-" + rCopy.Tag,
							Label:        "下载安装",
							Variant:      BtnPrimary,
							Shape:        ShapeFlat,
							Compact:      true,
							Disabled:     st.CoreDownload.Active,
							ReduceMotion: reduceMotion,
						}).Clicked() {
							v.flushCoreMirrorPrefsIfDirty()
							v.coreRelModal.ActionErr = ""
							if err := v.ctrl.StartDownloadCore(rCopy, v.coreRelModal.ProxyMode, v.coreRelModal.MirrorURL); err != nil {
								v.coreRelModal.ActionErr = err.Error()
							}
						}
					}
				})
			})
		}
	}, func() {
		if BAButton(c, ButtonOpts{
			Key:          "core-rel-close",
			Label:        "关闭",
			Variant:      BtnSecondary,
			Shape:        ShapeSloped10,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			v.flushCoreMirrorPrefsIfDirty()
			v.coreRelModal.Open = false
		}
	})
	if !v.coreRelModal.Open && v.coreRelModal.MirrorDirty {
		v.saveCoreDownloadPrefsAsync()
	}
}

func (v *AppView) openCoreImportModal() {
	v.coreImportModal = coreImportModalState{Open: true}
	v.coreImportMu.Lock()
	v.coreImportPickDone = false
	v.coreImportPickPath = ""
	v.coreImportPickErr = ""
	v.coreImportSubmitDone = false
	v.coreImportSubmitErr = ""
	v.coreImportMu.Unlock()
}

func (v *AppView) renderCoreImportModal(c *ui.Context, reduceMotion bool) {
	// Drain async picker/submit results on the UI thread to keep modal state race-free.
	v.coreImportMu.Lock()
	if v.coreImportPickDone {
		v.coreImportModal.Picking = false
		if v.coreImportPickErr != "" {
			v.coreImportModal.Err = v.coreImportPickErr
		} else if v.coreImportPickPath != "" {
			v.coreImportModal.Path = v.coreImportPickPath
		}
		v.coreImportPickDone = false
		v.coreImportPickPath = ""
		v.coreImportPickErr = ""
	}
	if v.coreImportSubmitDone {
		v.coreImportModal.Loading = false
		if v.coreImportSubmitErr != "" {
			v.coreImportModal.Err = v.coreImportSubmitErr
		} else {
			v.coreImportModal.Open = false
		}
		v.coreImportSubmitDone = false
		v.coreImportSubmitErr = ""
	}
	v.coreImportMu.Unlock()

	if !v.coreImportModal.Open {
		return
	}

	picking := v.coreImportModal.Picking
	loading := v.coreImportModal.Loading
	errMsg := v.coreImportModal.Err

	BADialog(c, &v.coreImportModal.Open, "导入本地 sing-box 内核", 520, func() {
		ui.Text(c, "本地导入仅保存外部文件路径引用，不会复制原文件；从列表移除时也不会删除原文件。").
			FontSize(12).TextColor(ColorSecondaryText)

		ui.Field(c, "可执行文件路径", func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c).Grow(1).Children(func() {
					BAInput(c, "core-import-path", &v.coreImportModal.Path, "请选择或填写 sing-box 可执行文件绝对路径", false)
				})
				pickLbl := "选择文件"
				if picking {
					pickLbl = "打开中..."
				}
				if BAButton(c, ButtonOpts{
					Key:          "core-import-pick",
					Label:        pickLbl,
					Variant:      BtnSecondary,
					Shape:        ShapeFlat,
					Compact:      true,
					Disabled:     picking || loading,
					ReduceMotion: reduceMotion,
				}).Clicked() {
					v.coreImportModal.Picking = true
					v.coreImportModal.Err = ""
					svc := c.Services()
					go func() {
						chosen, err := v.ctrl.PickCoreBinaryFile()
						v.coreImportMu.Lock()
						v.coreImportPickDone = true
						v.coreImportPickPath = chosen
						if err != nil {
							v.coreImportPickErr = err.Error()
						} else {
							v.coreImportPickErr = ""
						}
						v.coreImportMu.Unlock()
						svc.Invalidate()
					}()
				}
			})
		})

		ui.Field(c, "显示名称（可选，留空自动使用版本号）", func() {
			BAInput(c, "core-import-name", &v.coreImportModal.Name, "例如：本地定制内核 1.12", false)
		})

		if errMsg != "" {
			ui.Box(c).FillWidth().Padding(8, 12).Radius(4).
				Background(ui.RGBA(0xA3, 0x3B, 0x3B, 0.10)).
				Border(1, ColorError).Children(func() {
				ui.Text(c, errMsg).FontSize(12.5).TextColor(ColorError)
			})
		}
	}, func() {
		if BAButton(c, ButtonOpts{
			Key:          "core-import-cancel",
			Label:        "取消",
			Variant:      BtnSecondary,
			Shape:        ShapeSloped10,
			Disabled:     loading,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			v.coreImportModal.Open = false
		}

		saveLbl := "校验并导入"
		if loading {
			saveLbl = "校验中..."
		}
		if BAButton(c, ButtonOpts{
			Key:          "core-import-submit",
			Label:        saveLbl,
			Variant:      BtnPrimary,
			Shape:        ShapeSloped10,
			Disabled:     loading,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			v.coreImportModal.Loading = true
			v.coreImportModal.Err = ""
			pathVal := v.coreImportModal.Path
			nameVal := v.coreImportModal.Name

			svc := c.Services()
			go func() {
				_, err := v.ctrl.ImportLocalCore(pathVal, nameVal)
				v.coreImportMu.Lock()
				v.coreImportSubmitDone = true
				if err != nil {
					v.coreImportSubmitErr = err.Error()
				} else {
					v.coreImportSubmitErr = ""
				}
				v.coreImportMu.Unlock()
				svc.Invalidate()
			}()
		}
	})
}

func (v *AppView) renderCoreDeleteModal(c *ui.Context, reduceMotion bool) {
	if !v.coreDelModal.Open {
		return
	}
	BADialog(c, &v.coreDelModal.Open, "确认删除内核", 440, func() {
		ui.Textf(c, "确定要删除内核「%s」吗？", v.coreDelModal.Name).FontSize(14).Bold().TextColor(ColorNavy)
		if v.coreDelModal.Source == config.CoreSourceDownload {
			ui.Textf(c, "这将同时移除便携目录 data/cores/%s 下的内核文件。", v.coreDelModal.Tag).
				FontSize(12.5).TextColor(ColorSecondaryText)
		} else {
			ui.Text(c, "该条目为本地导入引用，确认后仅从管理列表中移除，不会删除原始可执行文件。").
				FontSize(12.5).TextColor(ColorSecondaryText)
		}
	}, func() {
		if BAButton(c, ButtonOpts{
			Key:          "core-del-cancel",
			Label:        "取消",
			Variant:      BtnSecondary,
			Shape:        ShapeSloped10,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			v.coreDelModal.Open = false
		}
		if BAButton(c, ButtonOpts{
			Key:          "core-del-confirm",
			Label:        "确认删除",
			Variant:      BtnConfirm,
			Shape:        ShapeSloped10,
			ReduceMotion: reduceMotion,
		}).Clicked() {
			id := v.coreDelModal.CoreID
			v.coreDelModal.Open = false
			go func() { _ = v.ctrl.DeleteCore(id) }()
		}
	})
}

func coreStageLabel(stage string) string {
	switch stage {
	case "verifying":
		return "SHA256 校验中"
	case "extracting":
		return "解压安装中"
	case "checking":
		return "版本自检中"
	default:
		return "下载中"
	}
}

func formatBytesMB(n int64) string {
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	}
	return fmt.Sprintf("%.2f MB", float64(n)/(1024.0*1024.0))
}
