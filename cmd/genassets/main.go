// Command genassets generates BoxArchive's unique BA-style brand logo PNG,
// system tray icon PNGs, 1024x1024 application icon PNG, and Windows amd64
// COFF resource object (rsrc_windows_amd64.syso).
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

const (
	twemojiVersion  = "v0.7.0"
	twemojiURL      = "https://github.com/mozilla/twemoji-colr/releases/download/v0.7.0/Twemoji.Mozilla.ttf"
	twemojiSHA256   = "6d90152ee0d29e82fe2a87793af5aa4b7ad13e6538360889e141e81ed299ee8e"
	maxEmojiFontLen = 16 << 20
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	sysoOnly := flag.Bool("syso-only", false, "regenerate rsrc_windows_<arch>.syso from existing assets/app-icon.png")
	fontsOnly := flag.Bool("fonts-only", false, "download and verify assets/fonts/TwemojiMozilla.ttf")
	mirrorFlag := flag.String("mirror", "", "optional GitHub mirror URL prefix for font downloads")
	archFlag := flag.String("arch", "amd64", "target Windows architecture (amd64, arm64, 386)")
	versionFlag := flag.String("version", "0.1.0", "Windows version resource string")
	flag.Parse()

	if *fontsOnly {
		dstPath := filepath.Join("assets", "fonts", "TwemojiMozilla.ttf")
		return fetchEmojiFont(dstPath, *mirrorFlag)
	}

	if *sysoOnly {
		appIconBytes, err := os.ReadFile(filepath.Join("assets", "app-icon.png"))
		if err != nil {
			return fmt.Errorf("read assets/app-icon.png: %w", err)
		}
		syso, err := buildWindowsSyso(*archFlag, *versionFlag, appIconBytes)
		if err != nil {
			return fmt.Errorf("build windows syso: %w", err)
		}
		outPath := fmt.Sprintf("rsrc_windows_%s.syso", *archFlag)
		if err := os.WriteFile(outPath, syso, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", outPath, err)
		}
		fmt.Printf("Generated %s (%d bytes, version %s)\n", outPath, len(syso), *versionFlag)
		return nil
	}

	skillLogoDir := filepath.Join(".agents", "skills", "ba-frontend-style", "assets", "brand-logo")
	haloImg, err := loadPNG(filepath.Join(skillLogoDir, "halo.png"))
	if err != nil {
		return fmt.Errorf("load halo.png: %w", err)
	}
	crossImg, err := loadPNG(filepath.Join(skillLogoDir, "cross.png"))
	if err != nil {
		return fmt.Errorf("load cross.png: %w", err)
	}

	logo, err := generateBrandLogo("Box", "Archive", haloImg, crossImg)
	if err != nil {
		return fmt.Errorf("generate brand logo: %w", err)
	}
	if err := savePNG(filepath.Join("assets", "brand-logo.png"), logo); err != nil {
		return err
	}

	if err := savePNG(filepath.Join("assets", "tray-idle.png"), generateTrayIcon(false)); err != nil {
		return err
	}
	if err := savePNG(filepath.Join("assets", "tray-active.png"), generateTrayIcon(true)); err != nil {
		return err
	}

	appIcon := generateAppIcon(1024)
	appIconPath := filepath.Join("assets", "app-icon.png")
	if err := savePNG(appIconPath, appIcon); err != nil {
		return err
	}
	appIconBytes, err := os.ReadFile(appIconPath)
	if err != nil {
		return err
	}

	syso, err := buildWindowsSyso("amd64", *versionFlag, appIconBytes)
	if err != nil {
		return fmt.Errorf("build windows syso: %w", err)
	}
	if err := os.WriteFile("rsrc_windows_amd64.syso", syso, 0o644); err != nil {
		return fmt.Errorf("write rsrc_windows_amd64.syso: %w", err)
	}

	fmt.Printf("Generated assets/brand-logo.png (%dx%d), tray icons, assets/app-icon.png (1024x1024), and rsrc_windows_amd64.syso (%d bytes)\n",
		logo.Bounds().Dx(), logo.Bounds().Dy(), len(syso))
	return nil
}

func fetchEmojiFont(dstPath, mirrorURL string) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return fmt.Errorf("create fonts dir: %w", err)
	}
	if existing, err := os.ReadFile(dstPath); err == nil {
		sum := sha256.Sum256(existing)
		if hex.EncodeToString(sum[:]) == twemojiSHA256 {
			fmt.Printf("Emoji font already present and verified: %s (%d bytes, %s)\n", dstPath, len(existing), twemojiVersion)
			return nil
		}
	}

	targetURL := twemojiURL
	if trimmed := strings.TrimRight(strings.TrimSpace(mirrorURL), "/"); trimmed != "" {
		targetURL = trimmed + "/" + twemojiURL
	}

	client := &http.Client{
		Transport: http.DefaultTransport,
		Timeout:   60 * time.Second,
	}
	resp, err := client.Get(targetURL)
	if err != nil {
		return fmt.Errorf("download %s: %w", targetURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: unexpected HTTP %d", targetURL, resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxEmojiFontLen+1))
	if err != nil {
		return fmt.Errorf("read font body: %w", err)
	}
	if len(data) > maxEmojiFontLen {
		return fmt.Errorf("downloaded font exceeds %d bytes limit", maxEmojiFontLen)
	}
	sum := sha256.Sum256(data)
	gotSHA := hex.EncodeToString(sum[:])
	if gotSHA != twemojiSHA256 {
		return fmt.Errorf("emoji font SHA256 mismatch: got %s, want %s", gotSHA, twemojiSHA256)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".tmp-font-*")
	if err != nil {
		return fmt.Errorf("create temp font file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp font file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp font file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp font file: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		if runtime.GOOS == "windows" {
			_ = os.Remove(dstPath)
			if rerr := os.Rename(tmpPath, dstPath); rerr != nil {
				return fmt.Errorf("replace %s: %w", dstPath, rerr)
			}
		} else {
			return fmt.Errorf("replace %s: %w", dstPath, err)
		}
	}
	tmpPath = ""
	fmt.Printf("Downloaded and verified %s (%d bytes, sha256=%s)\n", dstPath, len(data), gotSHA)
	return nil
}

func loadPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return png.Decode(f)
}

func savePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// generateBrandLogo replicates nulla2011/bluearchive-logo (adapted in generator.js):
// left in #128AFA -> halo.png -> 12px destination-out stroke of right -> right in #2B2B2B ->
// diagonal polygon cutout -> cross.png -> trim transparent bounds + 10px margin.
func generateBrandLogo(left, right string, haloSrc, crossSrc image.Image) (image.Image, error) {
	fnt, err := sfnt.Parse(gobold.TTF)
	if err != nil {
		return nil, err
	}

	const (
		fontSize = 84.0
		tilt     = -0.4
		baseY    = 170.0
		height   = 250
	)
	ppem := fixed.Int26_6(fontSize * 64)
	var buf sfnt.Buffer
	metrics, err := fnt.Metrics(&buf, ppem, font.HintingNone)
	if err != nil {
		return nil, err
	}
	ascent := float64(metrics.Ascent) / 64.0
	descent := float64(metrics.Descent) / 64.0

	leftW, err := measureWidth(fnt, &buf, ppem, left)
	if err != nil {
		return nil, err
	}
	rightW, err := measureWidth(fnt, &buf, ppem, right)
	if err != nil {
		return nil, err
	}

	wl := leftW - (baseY+descent)*tilt
	wr := rightW + (baseY-ascent)*tilt
	middle := math.Max(450, wl+10)
	width := int(math.Ceil(middle + math.Max(450, wr+10)))

	canvas := image.NewNRGBA(image.Rect(0, 0, width, height))

	// 1. Left text ("Box") in #128AFA, right-aligned at (middle, baseY), sheared by tilt=-0.4.
	leftMask, err := rasterizeText(fnt, &buf, ppem, width, height, left, middle-leftW, baseY, tilt)
	if err != nil {
		return nil, err
	}
	paintMaskOver(canvas, leftMask, color.NRGBA{R: 0x12, G: 0x8A, B: 0xFA, A: 0xFF})

	// 2. Halo image (250x250) at x = middle - 125 - 15.
	xPos := int(math.Round(middle - 125 - 15))
	haloScaled := scaleToNRGBA(haloSrc, 250, 250)
	draw.Draw(canvas, image.Rect(xPos, 0, xPos+250, 250), haloScaled, image.Point{}, draw.Over)

	// 3. 12px destination-out stroke cutout of right text ("Archive").
	rightMask, err := rasterizeText(fnt, &buf, ppem, width, height, right, middle, baseY, tilt)
	if err != nil {
		return nil, err
	}
	cutoutMask := dilateAlpha(rightMask, 6.0)
	destinationOut(canvas, cutoutMask)

	// 4. Fill right text ("Archive") in #2B2B2B.
	paintMaskOver(canvas, rightMask, color.NRGBA{R: 0x2B, G: 0x2B, B: 0x2B, A: 0xFF})

	// 5. Diagonal polygon cutout matching generator.js: [[284,136],[321,153],[159,410],[148,403]] / 2.
	polyMask := rasterizePolygon(width, height, [][2]float64{
		{float64(xPos) + 284.0/2.0, 136.0 / 2.0},
		{float64(xPos) + 321.0/2.0, 153.0 / 2.0},
		{float64(xPos) + 159.0/2.0, 410.0 / 2.0},
		{float64(xPos) + 148.0/2.0, 403.0 / 2.0},
	})
	destinationOut(canvas, polyMask)

	// 6. Cross overlay (250x250) at (xPos, 0).
	crossScaled := scaleToNRGBA(crossSrc, 250, 250)
	draw.Draw(canvas, image.Rect(xPos, 0, xPos+250, 250), crossScaled, image.Point{}, draw.Over)

	// 7. Trim transparent margins and pad by 10px on every side.
	return trimAndPad(canvas, 10), nil
}

func measureWidth(fnt *sfnt.Font, buf *sfnt.Buffer, ppem fixed.Int26_6, s string) (float64, error) {
	var total fixed.Int26_6
	var prev sfnt.GlyphIndex
	for i, r := range s {
		gid, err := fnt.GlyphIndex(buf, r)
		if err != nil {
			return 0, err
		}
		if i > 0 {
			if k, err := fnt.Kern(buf, prev, gid, ppem, font.HintingNone); err == nil {
				total += k
			}
		}
		adv, err := fnt.GlyphAdvance(buf, gid, ppem, font.HintingNone)
		if err != nil {
			return 0, err
		}
		total += adv
		prev = gid
	}
	return float64(total) / 64.0, nil
}

func rasterizeText(fnt *sfnt.Font, buf *sfnt.Buffer, ppem fixed.Int26_6, w, h int, s string, originX, baseY, tilt float64) (*image.Alpha, error) {
	ras := vector.NewRasterizer(w, h)
	penX := originX
	var prev sfnt.GlyphIndex
	shearPt := func(gx, gy float64) (float32, float32) {
		x := penX + gx
		y := baseY + gy
		return float32(x + tilt*y), float32(y)
	}

	for i, r := range s {
		gid, err := fnt.GlyphIndex(buf, r)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			if k, err := fnt.Kern(buf, prev, gid, ppem, font.HintingNone); err == nil {
				penX += float64(k) / 64.0
			}
		}
		segs, err := fnt.LoadGlyph(buf, gid, ppem, nil)
		if err != nil {
			return nil, err
		}
		for _, seg := range segs {
			switch seg.Op {
			case sfnt.SegmentOpMoveTo:
				x, y := shearPt(float64(seg.Args[0].X)/64.0, float64(seg.Args[0].Y)/64.0)
				ras.MoveTo(x, y)
			case sfnt.SegmentOpLineTo:
				x, y := shearPt(float64(seg.Args[0].X)/64.0, float64(seg.Args[0].Y)/64.0)
				ras.LineTo(x, y)
			case sfnt.SegmentOpQuadTo:
				cx, cy := shearPt(float64(seg.Args[0].X)/64.0, float64(seg.Args[0].Y)/64.0)
				x, y := shearPt(float64(seg.Args[1].X)/64.0, float64(seg.Args[1].Y)/64.0)
				ras.QuadTo(cx, cy, x, y)
			case sfnt.SegmentOpCubeTo:
				c1x, c1y := shearPt(float64(seg.Args[0].X)/64.0, float64(seg.Args[0].Y)/64.0)
				c2x, c2y := shearPt(float64(seg.Args[1].X)/64.0, float64(seg.Args[1].Y)/64.0)
				x, y := shearPt(float64(seg.Args[2].X)/64.0, float64(seg.Args[2].Y)/64.0)
				ras.CubeTo(c1x, c1y, c2x, c2y, x, y)
			}
		}
		adv, err := fnt.GlyphAdvance(buf, gid, ppem, font.HintingNone)
		if err != nil {
			return nil, err
		}
		penX += float64(adv) / 64.0
		prev = gid
	}

	out := image.NewAlpha(image.Rect(0, 0, w, h))
	ras.Draw(out, out.Bounds(), image.Opaque, image.Point{})
	return out, nil
}

func rasterizePolygon(w, h int, pts [][2]float64) *image.Alpha {
	ras := vector.NewRasterizer(w, h)
	for i, pt := range pts {
		if i == 0 {
			ras.MoveTo(float32(pt[0]), float32(pt[1]))
		} else {
			ras.LineTo(float32(pt[0]), float32(pt[1]))
		}
	}
	ras.ClosePath()
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	ras.Draw(out, out.Bounds(), image.Opaque, image.Point{})
	return out
}

func rasterizeRoundedRect(w, h int, x0, y0, x1, y1, r float64) *image.Alpha {
	ras := vector.NewRasterizer(w, h)
	const k = 0.5522847498
	c := r * k

	ras.MoveTo(float32(x0+r), float32(y0))
	ras.LineTo(float32(x1-r), float32(y0))
	ras.CubeTo(float32(x1-r+c), float32(y0), float32(x1), float32(y0+r-c), float32(x1), float32(y0+r))
	ras.LineTo(float32(x1), float32(y1-r))
	ras.CubeTo(float32(x1), float32(y1-r+c), float32(x1-r+c), float32(y1), float32(x1-r), float32(y1))
	ras.LineTo(float32(x0+r), float32(y1))
	ras.CubeTo(float32(x0+r-c), float32(y1), float32(x0), float32(y1-r+c), float32(x0), float32(y1-r))
	ras.LineTo(float32(x0), float32(y0+r))
	ras.CubeTo(float32(x0), float32(y0+r-c), float32(x0+r-c), float32(y0), float32(x0+r), float32(y0))
	ras.ClosePath()

	out := image.NewAlpha(image.Rect(0, 0, w, h))
	ras.Draw(out, out.Bounds(), image.Opaque, image.Point{})
	return out
}

func dilateAlpha(src *image.Alpha, radius float64) *image.Alpha {
	b := src.Bounds()
	dst := image.NewAlpha(b)
	r := int(math.Ceil(radius))
	type offset struct{ dx, dy int }
	var offsets []offset
	r2 := radius * radius
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if float64(dx*dx+dy*dy) <= r2 {
				offsets = append(offsets, offset{dx, dy})
			}
		}
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if src.AlphaAt(x, y).A == 0 {
				continue
			}
			a := src.AlphaAt(x, y).A
			for _, off := range offsets {
				nx, ny := x+off.dx, y+off.dy
				if nx >= b.Min.X && nx < b.Max.X && ny >= b.Min.Y && ny < b.Max.Y {
					idx := dst.PixOffset(nx, ny)
					if a > dst.Pix[idx] {
						dst.Pix[idx] = a
					}
				}
			}
		}
	}
	return dst
}

func paintMaskOver(dst *image.NRGBA, mask *image.Alpha, col color.NRGBA) {
	b := dst.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			ma := mask.AlphaAt(x, y).A
			if ma == 0 {
				continue
			}
			sa := uint32(ma) * uint32(col.A) / 255
			if sa == 0 {
				continue
			}
			c := dst.NRGBAAt(x, y)
			da := uint32(c.A)
			invSA := 255 - sa
			outA := sa + (da*invSA+127)/255
			if outA == 0 {
				continue
			}
			outR := (uint32(col.R)*sa + uint32(c.R)*da*invSA/255 + outA/2) / outA
			outG := (uint32(col.G)*sa + uint32(c.G)*da*invSA/255 + outA/2) / outA
			outB := (uint32(col.B)*sa + uint32(c.B)*da*invSA/255 + outA/2) / outA
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(min(255, outR)),
				G: uint8(min(255, outG)),
				B: uint8(min(255, outB)),
				A: uint8(min(255, outA)),
			})
		}
	}
}

func destinationOut(dst *image.NRGBA, mask *image.Alpha) {
	b := dst.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			ma := mask.AlphaAt(x, y).A
			if ma == 0 {
				continue
			}
			c := dst.NRGBAAt(x, y)
			if c.A == 0 {
				continue
			}
			c.A = uint8(uint32(c.A) * uint32(255-ma) / 255)
			dst.SetNRGBA(x, y, c)
		}
	}
}

func intersectAlpha(a, b *image.Alpha) *image.Alpha {
	bounds := a.Bounds()
	out := image.NewAlpha(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			aa := uint16(a.AlphaAt(x, y).A)
			ba := uint16(b.AlphaAt(x, y).A)
			out.SetAlpha(x, y, color.Alpha{A: uint8((aa*ba + 127) / 255)})
		}
	}
	return out
}

func scaleToNRGBA(src image.Image, w, h int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	return dst
}

func trimAndPad(src *image.NRGBA, pad int) *image.NRGBA {
	b := src.Bounds()
	x0, y0 := b.Max.X, b.Max.Y
	x1, y1 := b.Min.X, b.Min.Y
	found := false
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if src.NRGBAAt(x, y).A > 0 {
				found = true
				if x < x0 {
					x0 = x
				}
				if x > x1 {
					x1 = x
				}
				if y < y0 {
					y0 = y
				}
				if y > y1 {
					y1 = y
				}
			}
		}
	}
	if !found {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	cw := x1 - x0 + 1
	ch := y1 - y0 + 1
	out := image.NewNRGBA(image.Rect(0, 0, cw+2*pad, ch+2*pad))
	draw.Draw(out, image.Rect(pad, pad, pad+cw, pad+ch), src, image.Point{X: x0, Y: y0}, draw.Over)
	return out
}

// generateTrayIcon draws a 64x64 BA-style cube/prism icon.
func generateTrayIcon(active bool) image.Image {
	const size = 64
	canvas := image.NewNRGBA(image.Rect(0, 0, size, size))

	navy := color.NRGBA{R: 0x2D, G: 0x4C, B: 0x72, A: 0xFF}
	white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	leftCol := color.NRGBA{R: 0xEA, G: 0xF4, B: 0xFF, A: 0xFF}
	rightCol := color.NRGBA{R: 0xB8, G: 0xD2, B: 0xE6, A: 0xFF}
	topCol := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	if active {
		topCol = color.NRGBA{R: 0xA8, G: 0xEC, B: 0xFF, A: 0xFF}
		leftCol = color.NRGBA{R: 0x72, G: 0xDA, B: 0xFF, A: 0xFF}
		rightCol = color.NRGBA{R: 0x35, G: 0xAD, B: 0xDF, A: 0xFF}
	}

	outer := rasterizePolygon(size, size, [][2]float64{
		{32, 4}, {57, 17}, {57, 45}, {32, 59}, {7, 45}, {7, 17},
	})
	paintMaskOver(canvas, outer, navy)

	topFace := rasterizePolygon(size, size, [][2]float64{
		{32, 9}, {52, 20}, {32, 31}, {12, 20},
	})
	paintMaskOver(canvas, topFace, topCol)

	leftFace := rasterizePolygon(size, size, [][2]float64{
		{11, 22}, {30.5, 32.5}, {30.5, 53.5}, {11, 43},
	})
	paintMaskOver(canvas, leftFace, leftCol)

	rightFace := rasterizePolygon(size, size, [][2]float64{
		{53, 22}, {33.5, 32.5}, {33.5, 53.5}, {53, 43},
	})
	paintMaskOver(canvas, rightFace, rightCol)

	inner := rasterizePolygon(size, size, [][2]float64{
		{32, 14}, {43, 20}, {32, 26}, {21, 20},
	})
	paintMaskOver(canvas, inner, white)

	if active {
		ring := rasterizeCircle(size, size, 51, 50, 9.5)
		paintMaskOver(canvas, ring, navy)
		dot := rasterizeCircle(size, size, 51, 50, 6.8)
		paintMaskOver(canvas, dot, color.NRGBA{R: 0xFF, G: 0xD3, B: 0x40, A: 0xFF})
	}

	return canvas
}

// generateAppIcon produces a crisp square BA-styled application icon (e.g. 1024x1024)
// suitable for Windows Explorer, taskbar, and macOS/Linux bundles.
func generateAppIcon(size int) image.Image {
	canvas := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size) / 1024.0

	navy := color.NRGBA{R: 0x2D, G: 0x4C, B: 0x72, A: 0xFF}
	cyan := color.NRGBA{R: 0x72, G: 0xDA, B: 0xFF, A: 0xFF}
	cyanDeep := color.NRGBA{R: 0x2F, G: 0xA8, B: 0xDC, A: 0xFF}
	cyanTop := color.NRGBA{R: 0xB8, G: 0xF1, B: 0xFF, A: 0xFF}
	white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	pale := color.NRGBA{R: 0xEA, G: 0xF4, B: 0xFF, A: 0xFF}
	yellow := color.NRGBA{R: 0xFF, G: 0xD3, B: 0x40, A: 0xFF}

	// Soft drop shadow base.
	shadowTile := rasterizeRoundedRect(size, size, 64*s, 78*s, 960*s, 974*s, 210*s)
	paintMaskOver(canvas, shadowTile, color.NRGBA{R: 0x17, G: 0x2B, B: 0x40, A: 0x44})

	// Outer navy rounded tile border.
	outerTile := rasterizeRoundedRect(size, size, 64*s, 54*s, 960*s, 950*s, 210*s)
	paintMaskOver(canvas, outerTile, navy)

	// Inner sky-blue gradient tile.
	innerMask := rasterizeRoundedRect(size, size, 92*s, 82*s, 932*s, 922*s, 184*s)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			ma := innerMask.AlphaAt(x, y).A
			if ma == 0 {
				continue
			}
			t := (0.45*float64(x) + 0.55*float64(y)) / float64(size)
			r := uint8(math.Round(246 - 42*t))
			g := uint8(math.Round(251 - 24*t))
			b := uint8(255)
			prev := canvas.NRGBAAt(x, y)
			sa := uint32(ma)
			invSA := 255 - sa
			outR := (uint32(r)*sa + uint32(prev.R)*invSA + 127) / 255
			outG := (uint32(g)*sa + uint32(prev.G)*invSA + 127) / 255
			outB := (uint32(b)*sa + uint32(prev.B)*invSA + 127) / 255
			canvas.SetNRGBA(x, y, color.NRGBA{
				R: uint8(min(255, outR)),
				G: uint8(min(255, outG)),
				B: uint8(min(255, outB)),
				A: max(prev.A, ma),
			})
		}
	}

	// Clipped BA cyan bottom-left wedge & white diagonal light stripe inside tile.
	leftWedge := intersectAlpha(innerMask, rasterizePolygon(size, size, [][2]float64{
		{64 * s, 680 * s}, {380 * s, 940 * s}, {64 * s, 940 * s},
	}))
	paintMaskOver(canvas, leftWedge, color.NRGBA{R: 0x72, G: 0xDA, B: 0xFF, A: 0x75})

	stripe := intersectAlpha(innerMask, rasterizePolygon(size, size, [][2]float64{
		{520 * s, 54 * s}, {720 * s, 54 * s}, {460 * s, 950 * s}, {260 * s, 950 * s},
	}))
	paintMaskOver(canvas, stripe, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x99})

	// Left cyan accent bar inside tile edge.
	cyanStripe := intersectAlpha(innerMask, rasterizePolygon(size, size, [][2]float64{
		{90 * s, 80 * s}, {136 * s, 80 * s}, {136 * s, 924 * s}, {90 * s, 924 * s},
	}))
	paintMaskOver(canvas, cyanStripe, cyan)

	// Central isometric cube (BoxArchive motif).
	cubeOuter := rasterizePolygon(size, size, [][2]float64{
		{512 * s, 188 * s},
		{804 * s, 344 * s},
		{804 * s, 666 * s},
		{512 * s, 822 * s},
		{220 * s, 666 * s},
		{220 * s, 344 * s},
	})
	paintMaskOver(canvas, cubeOuter, navy)

	cubeTop := rasterizePolygon(size, size, [][2]float64{
		{512 * s, 232 * s},
		{756 * s, 362 * s},
		{512 * s, 492 * s},
		{268 * s, 362 * s},
	})
	paintMaskOver(canvas, cubeTop, cyanTop)

	cubeLeft := rasterizePolygon(size, size, [][2]float64{
		{256 * s, 386 * s},
		{496 * s, 514 * s},
		{496 * s, 772 * s},
		{256 * s, 644 * s},
	})
	paintMaskOver(canvas, cubeLeft, cyan)

	cubeRight := rasterizePolygon(size, size, [][2]float64{
		{768 * s, 386 * s},
		{528 * s, 514 * s},
		{528 * s, 772 * s},
		{768 * s, 644 * s},
	})
	paintMaskOver(canvas, cubeRight, cyanDeep)

	// Crisp white inner prism on top face + subtle pale highlights on left face.
	topPrism := rasterizePolygon(size, size, [][2]float64{
		{512 * s, 294 * s},
		{646 * s, 362 * s},
		{512 * s, 430 * s},
		{378 * s, 362 * s},
	})
	paintMaskOver(canvas, topPrism, white)

	leftHighlight := rasterizePolygon(size, size, [][2]float64{
		{298 * s, 456 * s},
		{454 * s, 540 * s},
		{454 * s, 594 * s},
		{298 * s, 510 * s},
	})
	paintMaskOver(canvas, leftHighlight, pale)

	// Signature BA yellow accent badge at bottom-right.
	badgeOuter := rasterizeCircle(size, size, 776*s, 756*s, 128*s)
	paintMaskOver(canvas, badgeOuter, navy)
	badgeInner := rasterizeCircle(size, size, 776*s, 756*s, 96*s)
	paintMaskOver(canvas, badgeInner, yellow)
	badgeGloss := rasterizePolygon(size, size, [][2]float64{
		{776 * s, 696 * s},
		{834 * s, 756 * s},
		{776 * s, 816 * s},
		{718 * s, 756 * s},
	})
	paintMaskOver(canvas, badgeGloss, white)

	return canvas
}

func rasterizeCircle(w, h int, cx, cy, r float64) *image.Alpha {
	const steps = 64
	pts := make([][2]float64, steps)
	for i := 0; i < steps; i++ {
		ang := 2 * math.Pi * float64(i) / float64(steps)
		pts[i] = [2]float64{cx + r*math.Cos(ang), cy + r*math.Sin(ang)}
	}
	return rasterizePolygon(w, h, pts)
}

// --- Windows PE COFF .rsrc (.syso) builder (matches egoist/mygo winres.go) ---

var windowsIconSizes = []int{16, 24, 32, 48, 64, 128, 256}

func buildWindowsSyso(goarch, version string, iconPNG []byte) ([]byte, error) {
	if strings.TrimSpace(version) == "" {
		version = "0.1.0"
	}
	arch, ok := map[string]struct{ machine, relocation uint16 }{
		"amd64": {0x8664, 0x0003}, // IMAGE_REL_AMD64_ADDR32NB
		"arm64": {0xAA64, 0x0002}, // IMAGE_REL_ARM64_ADDR32NB
		"386":   {0x014C, 0x0007}, // IMAGE_REL_I386_DIR32NB
	}[goarch]
	if !ok {
		return nil, fmt.Errorf("unsupported windows arch: %s", goarch)
	}

	const (
		rtIcon      = 3
		rtGroupIcon = 14
		rtVersion   = 16
		rtManifest  = 24
		langENUS    = 0x0409
	)

	images, err := renderIconSizes(iconPNG)
	if err != nil {
		return nil, err
	}

	res := map[uint16]map[uint16][]byte{
		rtIcon:      {},
		rtGroupIcon: {},
		rtVersion:   {1: buildVersionInfo(version)},
		rtManifest:  {1: []byte(buildManifest(version))},
	}

	var group bytes.Buffer
	_ = binary.Write(&group, binary.LittleEndian, [3]uint16{0, 1, uint16(len(images))})
	for i, img := range images {
		id := uint16(i + 1)
		res[rtIcon][id] = img
		dim := byte(windowsIconSizes[i])
		if windowsIconSizes[i] >= 256 {
			dim = 0
		}
		group.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&group, binary.LittleEndian, [2]uint16{1, 32})
		_ = binary.Write(&group, binary.LittleEndian, uint32(len(img)))
		_ = binary.Write(&group, binary.LittleEndian, id)
	}
	res[rtGroupIcon][1] = group.Bytes()

	types := sortedMapKeys(res)
	dirSize := func(n int) int { return 16 + 8*n }
	size := dirSize(len(types))
	for _, t := range types {
		size += dirSize(len(res[t])) + len(res[t])*dirSize(1)
	}
	entriesAt := size
	count := 0
	for _, t := range types {
		count += len(res[t])
	}
	dataAt := entriesAt + 16*count

	raw := make([]byte, dataAt)
	le := binary.LittleEndian
	dir := func(at, n int) {
		le.PutUint16(raw[at+14:], uint16(n))
	}
	var relocs []uint32
	var data bytes.Buffer
	dir(0, len(types))
	next := dirSize(len(types))
	entry := entriesAt
	for i, t := range types {
		le.PutUint32(raw[16+8*i:], uint32(t))
		le.PutUint32(raw[16+8*i+4:], uint32(next)|0x80000000)
		ids := sortedMapKeys(res[t])
		idDir := next
		dir(idDir, len(ids))
		next += dirSize(len(ids))
		for j, id := range ids {
			le.PutUint32(raw[idDir+16+8*j:], uint32(id))
			le.PutUint32(raw[idDir+16+8*j+4:], uint32(next)|0x80000000)
			dir(next, 1)
			le.PutUint32(raw[next+16:], langENUS)
			le.PutUint32(raw[next+20:], uint32(entry))
			next += dirSize(1)

			for data.Len()%8 != 0 {
				data.WriteByte(0)
			}
			le.PutUint32(raw[entry:], uint32(dataAt+data.Len()))
			le.PutUint32(raw[entry+4:], uint32(len(res[t][id])))
			relocs = append(relocs, uint32(entry))
			entry += 16
			data.Write(res[t][id])
		}
	}
	raw = append(raw, data.Bytes()...)
	for len(raw)%4 != 0 {
		raw = append(raw, 0)
	}

	var out bytes.Buffer
	const headerSize, sectionHeaderSize = 20, 40
	rawAt := headerSize + sectionHeaderSize
	relocAt := rawAt + len(raw)
	symbolsAt := relocAt + 10*len(relocs)
	_ = binary.Write(&out, le, struct {
		Machine, Sections                   uint16
		Time, Symbols, SymbolCount          uint32
		OptionalHeaderSize, Characteristics uint16
	}{arch.machine, 1, 0, uint32(symbolsAt), 1, 0, 0})
	_ = binary.Write(&out, le, struct {
		Name                                        [8]byte
		VirtualSize, VirtualAddress, RawSize, RawAt uint32
		RelocAt, LineNumbersAt                      uint32
		Relocs, LineNumbers                         uint16
		Characteristics                             uint32
	}{[8]byte{'.', 'r', 's', 'r', 'c'}, 0, 0, uint32(len(raw)), uint32(rawAt), uint32(relocAt), 0, uint16(len(relocs)), 0, 0x40000040})
	out.Write(raw)
	for _, r := range relocs {
		_ = binary.Write(&out, le, r)
		_ = binary.Write(&out, le, uint32(0))
		_ = binary.Write(&out, le, arch.relocation)
	}
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0))
	_ = binary.Write(&out, le, uint16(1))
	_ = binary.Write(&out, le, uint16(0))
	out.Write([]byte{3, 0})
	_ = binary.Write(&out, le, uint32(4))
	return out.Bytes(), nil
}

func renderIconSizes(srcPNG []byte) ([][]byte, error) {
	img, err := png.Decode(bytes.NewReader(srcPNG))
	if err != nil {
		return nil, err
	}
	images := make([][]byte, len(windowsIconSizes))
	for i, s := range windowsIconSizes {
		var p bytes.Buffer
		if err := png.Encode(&p, resizePremul(img, s)); err != nil {
			return nil, err
		}
		images[i] = p.Bytes()
	}
	return images, nil
}

func resizePremul(img image.Image, size int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	if w == 0 || h == 0 {
		return dst
	}
	sx, sy := float64(w)/float64(size), float64(h)/float64(size)
	at := func(x, y int) (float64, float64, float64, float64) {
		c := color.NRGBAModel.Convert(img.At(b.Min.X+min(max(x, 0), w-1), b.Min.Y+min(max(y, 0), h-1))).(color.NRGBA)
		a := float64(c.A)
		return float64(c.R) * a, float64(c.G) * a, float64(c.B) * a, a
	}
	for y := range size {
		for x := range size {
			var r, g, bl, a, n float64
			x0, x1 := int(float64(x)*sx), max(int(float64(x+1)*sx), int(float64(x)*sx)+1)
			y0, y1 := int(float64(y)*sy), max(int(float64(y+1)*sy), int(float64(y)*sy)+1)
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					cr, cg, cb, ca := at(xx, yy)
					r, g, bl, a, n = r+cr, g+cg, bl+cb, a+ca, n+1
				}
			}
			if a == 0 || n == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(min(255, int(r/a+0.5))),
				G: uint8(min(255, int(g/a+0.5))),
				B: uint8(min(255, int(bl/a+0.5))),
				A: uint8(min(255, int(a/n+0.5))),
			})
		}
	}
	return dst
}

func sortedMapKeys[V any](m map[uint16]V) []uint16 {
	keys := make([]uint16, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func parseWinVersion(v string) [4]uint16 {
	var out [4]uint16
	v, _, _ = strings.Cut(v, "-")
	for i, part := range strings.SplitN(v, ".", 4) {
		n, _ := strconv.Atoi(part)
		out[i] = uint16(n)
	}
	return out
}

func buildManifest(version string) string {
	v := parseWinVersion(version)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="io.boxarchive.app" version="%d.%d.%d.%d" processorArchitecture="*"/>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <activeCodePage xmlns="http://schemas.microsoft.com/SMI/2019/WindowsSettings">UTF-8</activeCodePage>
    </windowsSettings>
  </application>
</assembly>
`, v[0], v[1], v[2], v[3])
}

func buildVersionInfo(version string) []byte {
	v := parseWinVersion(version)
	fixed := make([]byte, 52)
	le := binary.LittleEndian
	le.PutUint32(fixed[0:], 0xFEEF04BD)
	le.PutUint32(fixed[4:], 0x00010000)
	le.PutUint32(fixed[8:], uint32(v[0])<<16|uint32(v[1]))
	le.PutUint32(fixed[12:], uint32(v[2])<<16|uint32(v[3]))
	copy(fixed[16:24], fixed[8:16])
	le.PutUint32(fixed[24:], 0x3F)
	le.PutUint32(fixed[32:], 0x00040004)
	le.PutUint32(fixed[36:], 1)

	var table []verNode
	for _, s := range [][2]string{
		{"FileDescription", "BoxArchive"},
		{"FileVersion", version},
		{"InternalName", "box-archive.exe"},
		{"OriginalFilename", "box-archive.exe"},
		{"ProductName", "BoxArchive"},
		{"ProductVersion", version},
	} {
		text := utf16.Encode([]rune(s[1] + "\x00"))
		value := make([]byte, 2*len(text))
		for i, u := range text {
			le.PutUint16(value[2*i:], u)
		}
		table = append(table, verNode{key: s[0], text: true, value: value, valueLen: len(text)})
	}
	root := verNode{
		key:      "VS_VERSION_INFO",
		value:    fixed,
		valueLen: len(fixed),
		children: []verNode{
			{key: "StringFileInfo", text: true, children: []verNode{
				{key: "040904b0", text: true, children: table},
			}},
			{key: "VarFileInfo", text: true, children: []verNode{
				{key: "Translation", value: []byte{0x09, 0x04, 0xB0, 0x04}, valueLen: 4},
			}},
		},
	}
	return root.encode()
}

type verNode struct {
	key      string
	text     bool
	value    []byte
	valueLen int
	children []verNode
}

func (n verNode) encode() []byte {
	b := make([]byte, 6)
	for _, u := range utf16.Encode([]rune(n.key + "\x00")) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	pad := func() {
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	pad()
	b = append(b, n.value...)
	for _, child := range n.children {
		pad()
		b = append(b, child.encode()...)
	}
	binary.LittleEndian.PutUint16(b[0:], uint16(len(b)))
	binary.LittleEndian.PutUint16(b[2:], uint16(n.valueLen))
	if n.text {
		binary.LittleEndian.PutUint16(b[4:], 1)
	}
	return b
}
