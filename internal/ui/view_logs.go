package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
	"boxarchive/internal/core"
)

func (v *AppView) renderLogs(c *ui.Context, st app.UIState, reduceMotion bool) {
	if st.LogCount == 0 {
		v.cachedLogs = nil
		v.cachedLogSeq = st.LogSeq
	} else if v.cachedLogs == nil || st.LogSeq != v.cachedLogSeq {
		v.cachedLogs = v.ctrl.LogsCopy()
		v.cachedLogSeq = st.LogSeq
	}

	ui.Column(c).Fill().Padding(16, 22, 10, 22).Gap(12).Children(func() {
		// Flat 0° toolbar card.
		FlatContentCard(c, "logs-toolbar", true, func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, "运行日志").FontSize(16).Bold().TextColor(ColorNavy).LetterSpacing(-0.2)
					info := fmt.Sprintf("共 %d 条 · 便携数据目录: %s", st.LogCount, st.DataDir)
					ui.Text(c, info).FontSize(12).TextColor(ColorSecondaryText).SingleLine()
				})

				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, "自动滚动").FontSize(12.5).TextColor(ColorNavy)
					ui.Switch(c.Key("logs-autoscroll"), &v.logsAutoScroll).Label("自动滚动")
				})

				if BAButton(c, ButtonOpts{
					Key:          "logs-copy",
					Label:        "复制日志",
					Variant:      BtnSecondary,
					Shape:        ShapeFlat,
					Compact:      true,
					Disabled:     st.LogCount == 0,
					ReduceMotion: reduceMotion,
				}).Clicked() {
					var b strings.Builder
					for _, e := range v.ctrl.LogsCopy() {
						fmt.Fprintf(&b, "[%s] [%s/%s] %s\n",
							e.Time.Local().Format("15:04:05"), e.Source, e.Level, e.Message)
					}
					c.Services().WriteClipboard(b.String())
					c.Toast("已复制全部日志到剪贴板")
				}

				if BAButton(c, ButtonOpts{
					Key:          "logs-clear",
					Label:        "清空",
					Variant:      BtnWhite,
					Shape:        ShapeFlat,
					Compact:      true,
					Disabled:     st.LogCount == 0,
					ReduceMotion: reduceMotion,
				}).Clicked() {
					v.ctrl.Core().ClearLogs()
					v.cachedLogs = nil
					v.cachedLogSeq = 0
				}
			})
		})

		// Virtualized monospaced log list (only visible rows are built).
		listBox := ui.Box(c).FillWidth().Grow(1).MinHeight(0).
			Background(ColorWhite).
			Border(1, ColorLine).
			Radius(7)
		if !IsSoftwareRenderMode() {
			listBox.Shadow(0, 2, 7, 0, ui.RGBA(0x2D, 0x4C, 0x72, 0.06))
		}
		listBox.Children(func() {
			v.logList.Key = func(i int) any { return v.cachedLogs[i].Seq }
			v.logList.FollowEnd = v.logsAutoScroll

			ui.List(c.Key("logs-list"), &v.logList, len(v.cachedLogs), func(i int) {
				entry := v.cachedLogs[i]
				msgCol := ColorNavy
				tagCol := ColorIconBlue
				switch entry.Level {
				case "error":
					msgCol = ColorError
					tagCol = ColorError
				case "warn":
					msgCol = ColorWarn
					tagCol = ColorWarn
				}
				spans := make([]ui.Span, 0, 2+max(1, len(entry.Spans)))
				spans = append(spans,
					ui.Span{
						Text:  entry.Time.Local().Format("15:04:05") + " ",
						Color: ColorMutedText,
					},
					ui.Span{
						Text:   "[" + entry.Source + "] ",
						Weight: 700,
						Color:  tagCol,
					},
				)
				if len(entry.Spans) == 0 {
					spans = append(spans, ui.Span{
						Text:  entry.Message,
						Color: msgCol,
					})
				} else {
					for _, sp := range entry.Spans {
						fg := msgCol
						if sp.HasFG {
							if sp.Dim {
								fg = dimRGBOnWhite(sp.FG)
							} else {
								fg = ui.RGB(sp.FG.R, sp.FG.G, sp.FG.B)
							}
						} else if sp.Dim {
							fg = ColorSecondaryText
						}
						us := ui.Span{
							Text:      sp.Text,
							Color:     fg,
							Italic:    sp.Italic,
							Underline: sp.Underline,
						}
						if sp.Bold {
							us.Weight = 700
						}
						if sp.HasBG {
							us.Background = ui.RGBA(sp.BG.R, sp.BG.G, sp.BG.B, 0.16)
							us.Radius = 2
							us.PaddingX = 2
						}
						spans = append(spans, us)
					}
				}
				ui.RichText(c, spans...).Font(MonoFontFamily()).FontSize(12).Padding(4, 14).LetterSpacing(0)
			}).Fill().Padding(6, 0).KeepScrollbars(true).Selectable().Children(func() {
				if len(v.cachedLogs) == 0 {
					ui.Text(c, "暂无日志。启动 sing-box 或更新订阅后，校验与内核输出将显示在此处。").
						Font(MonoFontFamily()).FontSize(12).TextColor(ColorMutedText).Padding(14, 16)
				}
			})
		})
	})
}

func dimRGBOnWhite(c core.RGB) ui.Color {
	mix := func(v uint8) uint8 {
		return uint8(float64(v)*0.75 + 255.0*0.25 + 0.5)
	}
	return ui.RGB(mix(c.R), mix(c.G), mix(c.B))
}
