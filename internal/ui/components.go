package ui

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// ButtonVariant strictly constrains clickable buttons to the 4 BA fills.
type ButtonVariant uint8

const (
	BtnPrimary   ButtonVariant = iota // #72DAFF
	BtnSecondary                      // #EAF4FF
	BtnWhite                          // #FFFFFF
	BtnConfirm                        // #FFD340
)

// ButtonShape controls the skewed plate angle (0, 10, or 30 degrees).
type ButtonShape uint8

const (
	ShapeSloped10 ButtonShape = iota
	ShapeSloped30
	ShapeFlat
)

// ButtonOpts configures a BA-styled button.
type ButtonOpts struct {
	Key          any
	Label        string
	Variant      ButtonVariant
	Shape        ButtonShape
	Compact      bool
	Disabled     bool
	ReduceMotion bool
	MinWidth     float32
}

// BAButton renders a BA button with an independent parallelogram plate and
// upright label, plus 167ms 0.95 scale press feedback (disabled when
// ReduceMotion is true), without transformed clip coverage masks.
func BAButton(c *ui.Context, opts ButtonOpts) ui.Element {
	ctx := c
	if opts.Key != nil {
		ctx = c.Key(opts.Key)
	}

	var skewDeg float32
	switch opts.Shape {
	case ShapeSloped10:
		skewDeg = -10
	case ShapeSloped30:
		skewDeg = -24 // visual 30°-style slant keeping compact desktop footprint
	default:
		skewDeg = 0
	}

	minH := float32(42)
	padX := float32(18)
	padY := float32(9)
	fontSize := float32(13.5)
	if opts.Compact {
		minH = 34
		padX = 12
		padY = 6
		fontSize = 12.5
	}

	btn := ui.ButtonBase(ctx).
		Disabled(opts.Disabled).
		DimDisabled(false).
		Cursor(ui.CursorPointer).
		MinHeight(minH).
		Padding(padY, padX).
		Center()
	if opts.MinWidth > 0 {
		btn.MinWidth(opts.MinWidth)
	}
	if skewDeg != 0 {
		btn.MarginX(4)
	}
	btn.Label(opts.Label)

	fill, hoverFill, textCol := resolveButtonColors(opts.Variant, opts.Disabled)

	// 167ms press scale down to 0.95 unless ReduceMotion or software mode is active.
	if !opts.Disabled {
		targetScale := float32(1.0)
		if btn.Pressed() {
			targetScale = 0.95
		}
		if opts.ReduceMotion || c.Preferences().ReduceMotion || IsSoftwareRenderMode() {
			if btn.Pressed() {
				btn.Scale(0.95, 0.95)
			}
		} else {
			scale := btn.AnimateWith("press-scale", targetScale, 167*time.Millisecond, ui.CubicBezier(0.42, 0.34, 0.12, 1))
			if scale != 1.0 {
				btn.Scale(scale, scale)
			}
		}
	}

	btn.Children(func() {
		// Direct vector parallelogram plate (no Skew+Clip transform mask overhead).
		// Read btn.Hovered() inside Draw so hovering never rebuilds the view tree.
		ui.Box(c).Absolute().Fill().PassThrough().ZIndex(-1).Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 0 || r.H <= 0 {
				return
			}
			bgCol := fill
			if !opts.Disabled && btn.Hovered() {
				bgCol = hoverFill
			}
			if skewDeg == 0 {
				if !opts.Disabled {
					if p.Accelerated() {
						p.Shadow(r, 4, 0, 2, 4, 0, ColorBtnShadow)
					} else {
						p.Fill(ui.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: r.H}, ColorBtnShadow, 4)
					}
				}
				p.Fill(r, bgCol, 4)
				if !opts.Disabled {
					p.Clip(r, 4, func() {
						var stripe ui.Path
						x0 := r.X + r.W*0.58
						x1 := r.X + r.W*0.77
						shift := r.H * 0.38
						stripe.MoveTo(x0, r.Y+r.H).
							LineTo(x0+shift, r.Y).
							LineTo(x1+shift, r.Y).
							LineTo(x1, r.Y+r.H).
							Close()
						p.FillPath(&stripe, ui.RGBA(255, 255, 255, 0.22))
					})
				} else {
					p.Stroke(r, ui.Hex("#C3CFD9"), 4, 1)
				}
				return
			}

			dx := r.H * float32(math.Tan(float64(-skewDeg)*math.Pi/180.0)) * 0.5
			if dx > r.W*0.35 {
				dx = r.W * 0.35
			}
			tlX, trX := r.X+dx, r.X+r.W+dx
			blX, brX := r.X-dx, r.X+r.W-dx
			topY, botY := r.Y, r.Y+r.H

			if !opts.Disabled {
				var sh ui.Path
				sh.MoveTo(tlX, topY+2).
					LineTo(trX, topY+2).
					LineTo(brX, botY+3).
					LineTo(blX, botY+3).
					Close()
				p.FillPath(&sh, ColorBtnShadow)
			}

			var body ui.Path
			body.MoveTo(tlX, topY).
				LineTo(trX, topY).
				LineTo(brX, botY).
				LineTo(blX, botY).
				Close()
			p.FillPath(&body, bgCol)

			if !opts.Disabled {
				// Highlight band bounded cleanly inside the parallelogram edges.
				var stripe ui.Path
				t0, t1 := float32(0.58), float32(0.77)
				shift := float32(0.10)
				stripe.MoveTo(blX+(brX-blX)*t0, botY).
					LineTo(tlX+(trX-tlX)*min(1, t0+shift), topY).
					LineTo(tlX+(trX-tlX)*min(1, t1+shift), topY).
					LineTo(blX+(brX-blX)*t1, botY).
					Close()
				p.FillPath(&stripe, ui.RGBA(255, 255, 255, 0.22))
			} else {
				p.StrokePath(&body, 1, ui.Hex("#C3CFD9"))
			}
		})

		// Upright text label.
		ui.Text(c, opts.Label).
			FontSize(fontSize).
			Bold().
			SingleLine().
			TextColor(textCol).
			LetterSpacing(-0.2)
	})

	return btn
}

func resolveButtonColors(v ButtonVariant, disabled bool) (fill, hover, text ui.Color) {
	if disabled {
		return ColorDisabledFill, ColorDisabledFill, ColorDisabledText
	}
	switch v {
	case BtnPrimary:
		return ColorCyan, ColorCyanHover, ColorNavy
	case BtnSecondary:
		return ColorPaleBlue, ColorPaleBlueHover, ColorNavy
	case BtnWhite:
		return ColorWhite, ColorWhiteHover, ColorNavy
	case BtnConfirm:
		return ColorYellow, ColorYellowHover, ColorDeepBlue
	default:
		return ColorCyan, ColorCyanHover, ColorNavy
	}
}

func coverSrcRect(bmp *ui.Bitmap, dstW, dstH float32) ui.Rect {
	bw, bh := ui.ImageSize(bmp)
	if bw <= 0 || bh <= 0 || dstW <= 0 || dstH <= 0 {
		return ui.Rect{}
	}
	imgAspect := bw / bh
	dstAspect := dstW / dstH
	if imgAspect > dstAspect {
		cropW := bh * dstAspect
		return ui.Rect{X: (bw - cropW) / 2, Y: 0, W: cropW, H: bh}
	}
	cropH := bw / dstAspect
	return ui.Rect{X: 0, Y: 0, W: bw, H: cropH}
}

// BreathingBackground renders Scenario_Bg and two anti-phase breathing polygon
// light layers (0.2 <-> 0.5, 1.25s each way) on GPU renderers. On software
// renderers it pre-composites a single opaque 1:1 static bitmap matching the
// snapped viewport pixel dimensions so scroll damage stays local and fast.
func BreathingBackground(c *ui.Context, reduceMotion bool) {
	a := loadAssets()

	ui.Box(c).Absolute().Fill().PassThrough().ZIndex(-10).Background(ColorBgBase).
		Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 0 || r.H <= 0 {
				return
			}
			accel := p.Accelerated()
			setSoftwareRenderMode(!accel)

			if !accel {
				scale := p.Scale()
				if scale <= 0 {
					scale = 1
				}
				x0 := math.Round(float64(r.X * scale))
				y0 := math.Round(float64(r.Y * scale))
				x1 := math.Round(float64((r.X + r.W) * scale))
				y1 := math.Round(float64((r.Y + r.H) * scale))
				pw, ph := int(x1-x0), int(y1-y0)
				if baked := getBakedSoftwareBackground(pw, ph); baked != nil {
					p.ImageRegion(baked, ui.Rect{W: float32(pw), H: float32(ph)}, r, ui.ImageOptions{})
				}
				return
			}

			p.ImageRegion(a.ScenarioBg, coverSrcRect(a.ScenarioBg, r.W, r.H), r, ui.ImageOptions{})

			var op1, op2 float32
			if reduceMotion || p.Preferences().ReduceMotion {
				op1 = 0.28
				op2 = 0.36
			} else {
				const halfPeriodMs = 1250.0
				ms := float64(p.Now().UnixMilli() % 2500)
				phase := ms / halfPeriodMs
				if phase > 1.0 {
					phase = 2.0 - phase
				}
				op1 = 0.20 + float32(0.30*phase)
				op2 = 0.50 - float32(0.30*phase)
				p.AnimationFrameRate(24)
			}

			var band1 ui.Path
			band1.MoveTo(r.X+r.W*0.16, r.Y+r.H).
				LineTo(r.X+r.W*0.36, r.Y).
				LineTo(r.X+r.W*0.52, r.Y).
				LineTo(r.X+r.W*0.32, r.Y+r.H).
				Close()
			p.FillPath(&band1, ui.RGBA(255, 255, 255, 0.35*op1))

			var band2 ui.Path
			band2.MoveTo(r.X+r.W*0.66, r.Y+r.H).
				LineTo(r.X+r.W*0.82, r.Y).
				LineTo(r.X+r.W*0.92, r.Y).
				LineTo(r.X+r.W*0.76, r.Y+r.H).
				Close()
			p.FillPath(&band2, ui.RGBA(255, 255, 255, 0.22*op1))

			p.ImageRegion(a.PoliLight1, coverSrcRect(a.PoliLight1, r.W, r.H), r, ui.ImageOptions{
				Tint: ui.RGBA(255, 255, 255, op1*0.55),
			})
			p.ImageRegion(a.PoliLight4, coverSrcRect(a.PoliLight4, r.W, r.H), r, ui.ImageOptions{
				Tint: ui.RGBA(255, 255, 255, op2*0.55),
			})

			ReleaseGPUPixels()
		})
}

// SlopedHeroCard renders a BA 30°-style sloped white summary card with a continuous
// left cyan border, lower-left pale triangle foot, and right-side fading deco,
// drawn directly via Painter paths without Skew+Clip transform mask caches.
func SlopedHeroCard(c *ui.Context, key any, content func()) {
	a := loadAssets()
	ctx := c
	if key != nil {
		ctx = c.Key(key)
	}

	outer := ui.Box(ctx).FillWidth().MarginX(14).Padding(18, 24, 18, 28)
	outer.Children(func() {
		ui.Box(c).Absolute().Fill().PassThrough().ZIndex(-1).MarginX(10).
			Draw(func(p *ui.Painter, r ui.Rect) {
				if r.W <= 0 || r.H <= 0 {
					return
				}
				dx := r.H * 0.20
				if dx > r.W*0.25 {
					dx = r.W * 0.25
				}
				tlX, trX := r.X+dx, r.X+r.W+dx
				blX, brX := r.X-dx, r.X+r.W-dx
				topY, botY := r.Y, r.Y+r.H

				var sh ui.Path
				sh.MoveTo(tlX, topY+3).
					LineTo(trX, topY+3).
					LineTo(brX, botY+4).
					LineTo(blX, botY+4).
					Close()
				p.FillPath(&sh, ColorCardShadow)

				var body ui.Path
				body.MoveTo(tlX, topY).
					LineTo(trX, topY).
					LineTo(brX, botY).
					LineTo(blX, botY).
					Close()
				p.FillPath(&body, ColorWhite)

				// Lower-left pale blue triangular foot along the left slant.
				footH := min(float32(52), r.H*0.58)
				footY := botY - footH
				footTopX := blX + (tlX-blX)*(footH/r.H)
				var foot ui.Path
				foot.MoveTo(blX, botY).
					LineTo(footTopX, footY).
					LineTo(min(brX, blX+76), botY).
					Close()
				p.FillPath(&foot, ColorCardFoot)

				// Continuous 8px cyan left edge matching the card's slant.
				const barW = float32(8)
				var cyanBar ui.Path
				cyanBar.MoveTo(tlX, topY).
					LineTo(tlX+barW, topY).
					LineTo(blX+barW, botY).
					LineTo(blX, botY).
					Close()
				p.FillPath(&cyanBar, ColorCyan)

				// Right-side fading polygon decoration kept inside the right edge.
				decoW := min(float32(200), max(0, (brX-blX)-dx-24))
				if decoW > 24 {
					dst := ui.Rect{
						X: brX - decoW - 6,
						Y: topY + 2,
						W: decoW,
						H: max(0, r.H-4),
					}
					p.ImageRegion(a.AngleDeco, coverSrcRect(a.AngleDeco, dst.W, dst.H), dst, ui.ImageOptions{
						Tint: ui.RGBA(255, 255, 255, 0.85),
					})
				}
			})

		// Upright foreground content.
		ui.Box(c).FillWidth().Children(content)
	})
}

// FlatContentCard renders an upright rounded white card for multi-column records,
// long URLs, and repeated items, with a thin left cyan bar when active.
func FlatContentCard(c *ui.Context, key any, active bool, content func()) {
	ctx := c
	if key != nil {
		ctx = c.Key(key)
	}
	card := ui.Box(ctx).FillWidth().
		Background(ColorWhite).
		Radius(7).
		Padding(14, 16, 14, 18)
	if !IsSoftwareRenderMode() {
		card.Shadow(0, 2, 7, 0, ui.RGBA(0x2D, 0x4C, 0x72, 0.08))
	}
	if active {
		card.BorderWidth(1, 1, 1, 5).BorderColor(ColorCyan)
	} else {
		card.Border(1, ColorLine)
	}
	card.Children(content)
}

// SectionBadge renders a compact BA deep-blue pill/tag.
func SectionBadge(c *ui.Context, text string, bg, fg ui.Color) {
	ui.Box(c).Padding(2, 8).Radius(3).Background(bg).Children(func() {
		ui.Text(c, text).FontSize(11).Bold().SingleLine().TextColor(fg)
	})
}

// StatusPill renders a concise upright status chip (dot + text).
func StatusPill(c *ui.Context, label string, dotColor, bgColor, textColor ui.Color) {
	ui.Row(c).Padding(5, 11).Radius(999).Background(bgColor).Border(1, ColorLine).
		AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Box(c).Size(8, 8).Radius(999).Background(dotColor)
		ui.Text(c, label).FontSize(12).Bold().SingleLine().TextColor(textColor)
	})
}

// BADialog renders a BA-styled modal dialog with lazily decoded popup decos
// released automatically on unmount:
// - fixed header featuring Popup_Img_Deco_2, centered navy title, short yellow underline, frameless close X
// - scrollable body with Popup_Img_Deco_1 at bottom-right
// - fixed footer with 10° BA buttons
func BADialog(c *ui.Context, open *bool, title string, width float32, bodyFn func(), footerFn func()) {
	ui.DialogBase(c, open, func(backdrop, panel ui.Element) {
		pa := loadPopupAssets()
		panel.OnUnmount(releasePopupAssets)

		backdrop.Background(ColorScrim).Padding(20)
		panel.Width(width).MaxWidthPercent(94).MaxHeightPercent(88).
			Radius(12).Background(ColorPopupBg).
			Border(1, ui.RGBA(255, 255, 255, 0.72)).
			Shadow(0, 18, 48, 0, ui.RGBA(0x17, 0x2B, 0x40, 0.35)).
			Clip()

		// Bottom-right popup deco behind body & footer.
		ui.Image(c, pa.PopupDeco1).
			Absolute().Right(0).Bottom(0).Width(280).Height(190).
			PassThrough().ZIndex(0).Fit(ui.Contain).ObjectPosition(1, 1).Opacity(0.58)

		// Fixed Header.
		ui.Box(c).FillWidth().Height(64).Background(ColorPopupHeader).
			BorderWidth(0, 0, 2, 0).BorderColor(ColorPopupBorder).ZIndex(1).Children(func() {
			ui.Image(c, pa.PopupDeco2).
				Absolute().Left(0).Top(0).Bottom(0).Width(220).
				PassThrough().Fit(ui.Cover).ObjectPosition(0, 0.5).Opacity(0.85)

			ui.Column(c).Fill().Center().Gap(4).Children(func() {
				ui.Text(c, title).FontSize(19).Bold().TextColor(ColorNavy).LetterSpacing(-0.4)
				ui.Box(c).Size(52, 3.5).Radius(2).Background(ColorYellowLine)
			})

			closeBtn := ui.ButtonBase(c.Key("dialog-close")).
				Absolute().Right(10).Top(10).Size(44, 44).Center().
				Cursor(ui.CursorPointer).Label("关闭弹窗")
			closeColor := ColorNavy
			if closeBtn.Hovered() {
				closeColor = ui.Hex("#168DC3")
			}
			closeBtn.Children(func() {
				ui.Box(c).Size(20, 20).Draw(func(p *ui.Painter, r ui.Rect) {
					pad := float32(3)
					p.Line(r.X+pad, r.Y+pad, r.X+r.W-pad, r.Y+r.H-pad, 2.4, closeColor)
					p.Line(r.X+r.W-pad, r.Y+pad, r.X+pad, r.Y+r.H-pad, 2.4, closeColor)
				})
			})
			if closeBtn.Clicked() {
				*open = false
			}
		})

		// Scrollable Body.
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Padding(18, 22).ZIndex(1).Children(func() {
			ui.Column(c).FillWidth().Gap(12).Children(bodyFn)
		})

		// Fixed Footer.
		if footerFn != nil {
			ui.Row(c).FillWidth().Padding(12, 22).Gap(10).
				Justify(ui.End).AlignItems(ui.Center).
				Background(ui.RGBA(0xF0, 0xF2, 0xF3, 0.88)).
				BorderWidth(1, 0, 0, 0).BorderColor(ui.Hex("#D2DCE1")).ZIndex(1).
				Children(footerFn)
		}
	})
}

// BAInput styles a single-line TextInput according to BA form controls.
func BAInput(c *ui.Context, key any, val *string, placeholder string, invalid bool) ui.Element {
	in := ui.TextInput(c.Key(key), val).
		Placeholder(placeholder).
		MinHeight(40).
		Padding(8, 12).
		Radius(4).
		Background(ColorInputBg).
		TextColor(ColorNavy).
		FontSize(13).
		LetterSpacing(0)
	if invalid {
		in.Border(1.5, ColorError).Invalid(true)
	} else {
		in.Border(1, ColorInputBorder)
	}
	return in
}

// NavTab identifies the 4 main pages in the bottom navigation bar.
type NavTab int

const (
	TabProxies NavTab = iota
	TabSubscriptions
	TabLogs
	TabSettings
)

// BottomNav renders the BA-style bottom navigation bar with 4 items and subtle
// △ × ＋ ○ meta decoration on the right edge.
func BottomNav(c *ui.Context, active *NavTab, badgeSubs int) {
	a := loadAssets()
	items := []struct {
		tab   NavTab
		label string
		icon  *ui.SVG
	}{
		{TabProxies, "代理", a.NavProxiesSVG},
		{TabSubscriptions, "订阅", a.NavSubsSVG},
		{TabLogs, "日志", a.NavLogsSVG},
		{TabSettings, "设置", a.NavSettingsSVG},
	}

	nav := ui.Row(c).FillWidth().Height(66).Padding(0, 18).Gap(10).
		AlignItems(ui.Center).
		Background(ui.RGBA(255, 255, 255, 0.94)).
		BorderWidth(2, 0, 0, 0).BorderColor(ColorCyan)
	if !IsSoftwareRenderMode() {
		nav.Shadow(0, -2, 10, 0, ui.RGBA(0x2D, 0x4C, 0x72, 0.08))
	}
	nav.Children(func() {
		for _, it := range items {
			selected := *active == it.tab
			btn := ui.ButtonBase(c.Key(it.label)).
				Grow(1).MaxWidth(150).Height(54).
				Padding(4, 10).Radius(6).
				Cursor(ui.CursorPointer).
				Label(it.label)
			if selected {
				btn.Background(ColorPaleBlue).AccessSelected(true)
			} else {
				btn.Draw(func(p *ui.Painter, r ui.Rect) {
					if btn.Hovered() {
						p.Fill(r, ui.RGBA(0xEA, 0xF4, 0xFF, 0.55), 6)
					}
				})
			}

			btn.Children(func() {
				ui.Column(c).Fill().Center().Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Image(c, it.icon).Size(24, 24)
						if it.tab == TabSubscriptions && badgeSubs > 0 {
							ui.Box(c).Padding(1, 5).Radius(999).Background(ColorDeepBlue).Children(func() {
								ui.Textf(c, "%d", badgeSubs).FontSize(10).Bold().TextColor(ColorWhite)
							})
						}
					})
					txt := ui.Text(c, it.label).FontSize(11.5).SingleLine().TextColor(ColorNavy)
					if selected {
						txt.Bold()
					}
				})
				if selected {
					ui.Box(c).Absolute().Bottom(0).Left(16).Right(16).Height(3).Radius(2).Background(ColorYellow)
				}
			})

			if btn.Clicked() {
				*active = it.tab
			}
		}

		ui.Spacer(c)

		// Subtle △ × ＋ ○ meta decoration on right slot (max 1x in bottom nav).
		ui.Row(c).AlignItems(ui.Center).Gap(8).PassThrough().Children(func() {
			ui.Image(c, a.DecoShapesSVG).Size(72, 16).Opacity(0.65)
		})
	})
}
