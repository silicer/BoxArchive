// Package ui implements BoxArchive's pure-Go native GPU UI using github.com/egoist/mygo/ui
// styled according to ba-frontend-style v3.3.3 (lightweight BA native mode).
package ui

import (
	"bytes"
	"image"
	"image/color"
	stdraw "image/draw"
	"image/png"
	"os"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	xdraw "golang.org/x/image/draw"

	"boxarchive/assets"
)

// BA Palette Tokens (strictly no purple; clickable buttons use only the 4 allowed fills).
var (
	ColorDeepBlue      = ui.Hex("#2D4C72")
	ColorNavy          = ui.Hex("#2D4664")
	ColorIconBlue      = ui.Hex("#466397")
	ColorCyan          = ui.Hex("#72DAFF") // Button fill #1 (Primary) + cyan bar
	ColorCyanHover     = ui.Hex("#8CE2FF")
	ColorPaleBlue      = ui.Hex("#EAF4FF") // Button fill #2 (Secondary) + settings sidebar
	ColorPaleBlueHover = ui.Hex("#D8ECFF")
	ColorWhite         = ui.Hex("#FFFFFF") // Button fill #3 (White) + cards/topbar
	ColorWhiteHover    = ui.Hex("#F5FAFF")
	ColorYellow        = ui.Hex("#FFD340") // Button fill #4 (Confirm)
	ColorYellowHover   = ui.Hex("#FFDD66")
	ColorYellowLine    = ui.RGBA(0xFF, 0xEE, 0x00, 0.937)

	ColorBgBase        = ui.Hex("#B7E0F6")
	ColorCardFoot      = ui.Hex("#D7F0FD")
	ColorSurface       = ui.Hex("#F8F8F8")
	ColorPopupBg       = ui.Hex("#F0F0F0")
	ColorPopupHeader   = ui.Hex("#EEF3F4")
	ColorPopupBorder   = ui.Hex("#D7DFE2")
	ColorInputBg       = ui.Hex("#F3F8FC")
	ColorInputBorder   = ui.Hex("#A6BFD1")
	ColorLine          = ui.Hex("#D4E2EB")
	ColorSecondaryText = ui.Hex("#4C5866")
	ColorMutedText     = ui.Hex("#5A626E")
	ColorDisabledFill  = ui.Hex("#DCE3E9")
	ColorDisabledText  = ui.Hex("#617386")
	ColorScrim         = ui.RGBA(0, 0, 0, 0.498)
	ColorCardShadow    = ui.RGBA(0x2D, 0x4C, 0x72, 0.16)
	ColorBtnShadow     = ui.RGBA(0x2D, 0x4C, 0x72, 0.18)

	// Semantic text/dot/border colors ONLY (never button fills).
	ColorOK    = ui.Hex("#1D7A4C")
	ColorWarn  = ui.Hex("#B87300")
	ColorError = ui.Hex("#A33B3B")
)

type decodedAssets struct {
	BrandLogo      *ui.Bitmap
	ScenarioBg     *ui.Bitmap
	PoliLight1     *ui.Bitmap
	PoliLight4     *ui.Bitmap
	AngleDeco      *ui.Bitmap
	TopMenuBg      *ui.Bitmap
	NavProxiesSVG  *ui.SVG
	NavSubsSVG     *ui.SVG
	NavLogsSVG     *ui.SVG
	NavSettingsSVG *ui.SVG
	DecoShapesSVG  *ui.SVG
	pixelsReleased bool
}

type popupAssets struct {
	PopupDeco1 *ui.Bitmap
	PopupDeco2 *ui.Bitmap
}

type bakedSoftBg struct {
	w, h int
	bmp  *ui.Bitmap
}

var (
	assetsMu      sync.Mutex
	baAssets      *decodedAssets
	baPopupAssets *popupAssets
	baSoftBg      *bakedSoftBg

	softwareModeDetected atomic.Bool

	emojiFontOnce   sync.Once
	emojiFontErr    error
	emojiFontLoaded atomic.Bool

	svgOnce    sync.Once
	svgProxies *ui.SVG
	svgSubs    *ui.SVG
	svgLogs    *ui.SVG
	svgSets    *ui.SVG
	svgShapes  *ui.SVG
)

// IsSoftwareRenderMode reports whether the window is running in software rendering mode.
func IsSoftwareRenderMode() bool {
	return os.Getenv("MYGO_GPU") == "0" || softwareModeDetected.Load()
}

func setSoftwareRenderMode(v bool) {
	softwareModeDetected.Store(v)
}

func getBakedSoftwareBackground(pw, ph int) *ui.Bitmap {
	if pw <= 0 || ph <= 0 {
		return nil
	}
	assetsMu.Lock()
	if baSoftBg != nil && baSoftBg.w == pw && baSoftBg.h == ph && baSoftBg.bmp != nil {
		bmp := baSoftBg.bmp
		assetsMu.Unlock()
		return bmp
	}
	assetsMu.Unlock()

	dst := image.NewRGBA(image.Rect(0, 0, pw, ph))
	// Fill base #B7E0F6 opaque.
	base := color.RGBA{R: 0xB7, G: 0xE0, B: 0xF6, A: 0xFF}
	stdraw.Draw(dst, dst.Bounds(), &image.Uniform{C: base}, image.Point{}, stdraw.Src)

	if img, err := png.Decode(bytes.NewReader(assets.ScenarioBgPNG)); err == nil {
		coverScaleImage(dst, img, 1.0)
	}
	fillDiagonalBand(dst, 0.16, 0.36, 0.52, 0.32, 0.35*0.28)
	fillDiagonalBand(dst, 0.66, 0.82, 0.92, 0.76, 0.22*0.28)

	if img, err := png.Decode(bytes.NewReader(assets.BGPoliLight1PNG)); err == nil {
		coverScaleImage(dst, img, 0.28*0.55)
	}
	if img, err := png.Decode(bytes.NewReader(assets.BGPoliLight4PNG)); err == nil {
		coverScaleImage(dst, img, 0.36*0.55)
	}
	// Guarantee fully opaque image for fast 1:1 software blit.
	for i := 3; i < len(dst.Pix); i += 4 {
		dst.Pix[i] = 255
	}

	bmp := ui.NewBitmap(dst)
	assetsMu.Lock()
	if baSoftBg != nil && baSoftBg.w == pw && baSoftBg.h == ph && baSoftBg.bmp != nil {
		existing := baSoftBg.bmp
		assetsMu.Unlock()
		return existing
	}
	baSoftBg = &bakedSoftBg{w: pw, h: ph, bmp: bmp}
	assetsMu.Unlock()
	return bmp
}

func coverScaleImage(dst *image.RGBA, src image.Image, alpha float64) {
	sb := src.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	db := dst.Bounds()
	dw, dh := float64(db.Dx()), float64(db.Dy())
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return
	}
	srcAspect := sw / sh
	dstAspect := dw / dh
	var sr image.Rectangle
	if srcAspect > dstAspect {
		cropW := sh * dstAspect
		x0 := int(float64(sb.Min.X) + (sw-cropW)/2)
		sr = image.Rect(x0, sb.Min.Y, x0+int(cropW+0.5), sb.Max.Y)
	} else {
		cropH := sw / dstAspect
		y0 := int(float64(sb.Min.Y) + (sh-cropH)/2)
		sr = image.Rect(sb.Min.X, y0, sb.Max.X, y0+int(cropH+0.5))
	}
	sr = sr.Intersect(sb)
	if sr.Empty() {
		return
	}
	if alpha >= 0.999 {
		xdraw.BiLinear.Scale(dst, db, src, sr, stdraw.Src, nil)
		return
	}
	if alpha <= 0 {
		return
	}
	layer := image.NewRGBA(db)
	xdraw.BiLinear.Scale(layer, db, src, sr, stdraw.Src, nil)
	mask := image.NewUniform(color.Alpha{A: uint8(alpha*255 + 0.5)})
	stdraw.DrawMask(dst, db, layer, image.Point{}, mask, image.Point{}, stdraw.Over)
}

func fillDiagonalBand(dst *image.RGBA, xBot0, xTop0, xTop1, xBot1, alpha float64) {
	w := float64(dst.Bounds().Dx())
	h := float64(dst.Bounds().Dy())
	if w <= 0 || h <= 0 || alpha <= 0 {
		return
	}
	a := alpha
	invA := 1.0 - a
	add := 255.0 * a
	for y := 0; y < dst.Bounds().Dy(); y++ {
		t := (float64(y) + 0.5) / h
		xl := int((xTop0 + (xBot0-xTop0)*t) * w)
		xr := int((xTop1 + (xBot1-xTop1)*t) * w)
		if xl < 0 {
			xl = 0
		}
		if xr > dst.Bounds().Dx() {
			xr = dst.Bounds().Dx()
		}
		rowOff := y * dst.Stride
		for x := xl; x < xr; x++ {
			i := rowOff + x*4
			dst.Pix[i] = uint8(float64(dst.Pix[i])*invA + add)
			dst.Pix[i+1] = uint8(float64(dst.Pix[i+1])*invA + add)
			dst.Pix[i+2] = uint8(float64(dst.Pix[i+2])*invA + add)
			dst.Pix[i+3] = 255
		}
	}
}

func loadSVGs() (*ui.SVG, *ui.SVG, *ui.SVG, *ui.SVG, *ui.SVG) {
	svgOnce.Do(func() {
		svgProxies = ui.MustParseSVG(assets.NavProxiesSVG)
		svgSubs = ui.MustParseSVG(assets.NavSubscriptionsSVG)
		svgLogs = ui.MustParseSVG(assets.NavLogsSVG)
		svgSets = ui.MustParseSVG(assets.NavSettingsSVG)
		svgShapes = ui.MustParseSVG(assets.DecoShapesSVG)
	})
	return svgProxies, svgSubs, svgLogs, svgSets, svgShapes
}

func loadAssets() *decodedAssets {
	assetsMu.Lock()
	defer assetsMu.Unlock()
	if baAssets == nil {
		s0, s1, s2, s3, s4 := loadSVGs()
		baAssets = &decodedAssets{
			BrandLogo:      mustDecodeBitmap(assets.BrandLogoPNG),
			ScenarioBg:     mustDecodeBitmap(assets.ScenarioBgPNG),
			PoliLight1:     mustDecodeBitmap(assets.BGPoliLight1PNG),
			PoliLight4:     mustDecodeBitmap(assets.BGPoliLight4PNG),
			AngleDeco:      mustDecodeBitmap(assets.AngleBtnDecoPNG),
			TopMenuBg:      mustDecodeBitmap(assets.TopMenuBgPNG),
			NavProxiesSVG:  s0,
			NavSubsSVG:     s1,
			NavLogsSVG:     s2,
			NavSettingsSVG: s3,
			DecoShapesSVG:  s4,
		}
	}
	return baAssets
}

func loadPopupAssets() *popupAssets {
	assetsMu.Lock()
	defer assetsMu.Unlock()
	if baPopupAssets == nil {
		baPopupAssets = &popupAssets{
			PopupDeco1: mustDecodeBitmap(assets.PopupDeco1PNG),
			PopupDeco2: mustDecodeBitmap(assets.PopupDeco2PNG),
		}
	}
	return baPopupAssets
}

func releasePopupAssets() {
	assetsMu.Lock()
	baPopupAssets = nil
	assetsMu.Unlock()
}

// ReleaseGPUPixels drops CPU-side decoded pixel copies once bitmaps have been
// uploaded to a GPU renderer.
func ReleaseGPUPixels() {
	assetsMu.Lock()
	a := baAssets
	if a == nil || a.pixelsReleased {
		assetsMu.Unlock()
		return
	}
	a.pixelsReleased = true
	bmps := []*ui.Bitmap{a.BrandLogo, a.ScenarioBg, a.PoliLight1, a.PoliLight4, a.AngleDeco, a.TopMenuBg}
	assetsMu.Unlock()

	for _, b := range bmps {
		if b != nil {
			b.ReleasePixels()
		}
	}
}

// ReleaseAssets drops decoded bitmaps from memory when the main window closes
// to the system tray; they are re-decoded lazily when the window reopens.
func ReleaseAssets() {
	assetsMu.Lock()
	baAssets = nil
	baPopupAssets = nil
	baSoftBg = nil
	assetsMu.Unlock()
}

func mustDecodeBitmap(data []byte) *ui.Bitmap {
	bmp, err := ui.DecodeBitmap(data)
	if err != nil {
		panic(err)
	}
	return bmp
}

// EmojiFontFamily is the registered family name of the embedded COLR/CPAL emoji font.
const EmojiFontFamily = "Twemoji Mozilla"

// RegisterEmbeddedFonts registers the soft-embedded Twemoji Mozilla font once
// before any window or tester creates its text engine. Returns nil when the font
// was not bundled (e.g., macOS or local clone before running -fonts-only).
func RegisterEmbeddedFonts() error {
	emojiFontOnce.Do(func() {
		data := assets.EmojiFontTTF()
		if len(data) == 0 {
			return
		}
		if err := ui.RegisterFont(data, EmojiFontFamily); err != nil {
			emojiFontErr = err
			return
		}
		emojiFontLoaded.Store(true)
	})
	return emojiFontErr
}

// EmojiFontLoaded reports whether Twemoji Mozilla was successfully registered.
func EmojiFontLoaded() bool {
	return emojiFontLoaded.Load()
}

// UIFontFamily returns the global UI font stack placing Twemoji Mozilla right
// after system-ui so it overrides Segoe UI Emoji for flags and emojis without
// hijacking ASCII digits, '#', or '*'.
func UIFontFamily() string {
	if emojiFontLoaded.Load() {
		return "system-ui, " + EmojiFontFamily
	}
	return ""
}

// MonoFontFamily returns the monospace font stack placing Twemoji Mozilla right
// after monospace for logs and paths.
func MonoFontFamily() string {
	if emojiFontLoaded.Load() {
		return "monospace, " + EmojiFontFamily
	}
	return "monospace"
}

func applyBATheme(c *ui.Context) {
	_ = RegisterEmbeddedFonts()
	t := *ui.LightTheme()
	t.Font = UIFontFamily()
	t.Background = ColorBgBase
	t.Surface = ColorWhite
	t.SurfaceHover = ColorPaleBlue
	t.SurfacePressed = ColorPaleBlueHover
	t.Border = ColorLine
	t.Text = ColorNavy
	t.TextMuted = ColorSecondaryText
	t.Accent = ColorCyan
	t.AccentHover = ColorCyanHover
	t.AccentPressed = ColorCyan
	t.AccentText = ColorNavy
	t.InactiveAccent = ColorCyan
	t.Danger = ColorError
	t.Warning = ColorWarn
	t.Success = ColorOK
	t.Focus = ColorNavy
	t.FocusRingWidth = 2
	t.FocusRingOffset = 2
	t.Inverse = ColorDeepBlue
	t.InverseText = ColorWhite
	t.Radius = 6
	t.FontSize = 13
	t.ScrollbarStyle = ui.ScrollbarStyle{
		Thumb:      ui.RGBA(0x46, 0x63, 0x97, 0.45),
		Hover:      ui.RGBA(0x2D, 0x4C, 0x72, 0.72),
		Active:     ui.RGBA(0x2D, 0x4C, 0x72, 0.90),
		Track:      ui.RGBA(0xEA, 0xF4, 0xFF, 0.55),
		TrackWidth: 8,
		ThumbWidth: 6,
		MinLength:  24,
	}
	c.SetTheme(&t)
}
