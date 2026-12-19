package core

import (
	"math"
	"strconv"
	"strings"
)

// RGB holds an 8-bit sRGB color.
type RGB struct {
	R, G, B uint8
}

// LogSpan represents a contiguous styled run within a parsed log line.
type LogSpan struct {
	Text      string
	HasFG     bool
	FG        RGB
	HasBG     bool
	BG        RGB
	Bold      bool
	Dim       bool
	Italic    bool
	Underline bool
}

func (s LogSpan) hasStyle() bool {
	return s.HasFG || s.HasBG || s.Bold || s.Dim || s.Italic || s.Underline
}

func (s LogSpan) sameStyle(o LogSpan) bool {
	return s.HasFG == o.HasFG && s.FG == o.FG &&
		s.HasBG == o.HasBG && s.BG == o.BG &&
		s.Bold == o.Bold && s.Dim == o.Dim &&
		s.Italic == o.Italic && s.Underline == o.Underline
}

const minLogContrastOnWhite = 4.5

// Curated light-mode palette for standard ANSI 16 colors (indices 0..15).
var ansi16Palette = [16]RGB{
	{0x2D, 0x46, 0x64}, // 0 black (navy)
	{0xC4, 0x36, 0x36}, // 1 red
	{0x1D, 0x7A, 0x4C}, // 2 green
	{0xB0, 0x6A, 0x00}, // 3 yellow/amber
	{0x24, 0x6B, 0xCE}, // 4 blue
	{0x9C, 0x3D, 0x8C}, // 5 magenta
	{0x0B, 0x7F, 0xA8}, // 6 cyan
	{0x5A, 0x62, 0x6E}, // 7 white/gray
	{0x6E, 0x7B, 0x8B}, // 8 bright black (muted slate)
	{0xD6, 0x3B, 0x3B}, // 9 bright red
	{0x1E, 0x8A, 0x55}, // 10 bright green
	{0xB8, 0x73, 0x00}, // 11 bright yellow
	{0x1E, 0x6F, 0xD9}, // 12 bright blue
	{0xA8, 0x40, 0x94}, // 13 bright magenta
	{0x0C, 0x8A, 0xB5}, // 14 bright cyan
	{0x4C, 0x58, 0x66}, // 15 bright white (dark slate on white bg)
}

var xtermCubeLevels = [6]uint8{0, 95, 135, 175, 215, 255}

func xterm256RGB(idx int) RGB {
	if idx < 0 {
		idx = 0
	}
	if idx < 16 {
		return ansi16Palette[idx]
	}
	if idx < 232 {
		n := idx - 16
		r := n / 36
		g := (n / 6) % 6
		b := n % 6
		return RGB{R: xtermCubeLevels[r], G: xtermCubeLevels[g], B: xtermCubeLevels[b]}
	}
	if idx > 255 {
		idx = 255
	}
	v := uint8(8 + 10*(idx-232))
	return RGB{R: v, G: v, B: v}
}

// ContrastOnWhite returns the WCAG contrast ratio between c and pure white (#FFFFFF).
func ContrastOnWhite(c RGB) float64 {
	l := relativeLuminance(c)
	return 1.05 / (l + 0.05)
}

func relativeLuminance(c RGB) float64 {
	lin := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// EnsureLightBgContrast darkens c in HSL lightness while keeping hue/saturation
// until its WCAG contrast ratio against #FFFFFF reaches at least minContrast.
func EnsureLightBgContrast(c RGB, minContrast float64) RGB {
	if ContrastOnWhite(c) >= minContrast {
		return c
	}
	h, s, l := rgbToHSL(c)
	lo, hi := 0.0, l
	best := RGB{0, 0, 0}
	for range 20 {
		mid := (lo + hi) * 0.5
		cand := hslToRGB(h, s, mid)
		if ContrastOnWhite(cand) >= minContrast {
			best = cand
			lo = mid
		} else {
			hi = mid
		}
	}
	return best
}

func rgbToHSL(c RGB) (h, s, l float64) {
	r := float64(c.R) / 255.0
	g := float64(c.G) / 255.0
	b := float64(c.B) / 255.0
	maxC := max(r, max(g, b))
	minC := min(r, min(g, b))
	l = (maxC + minC) * 0.5
	delta := maxC - minC
	if delta == 0 {
		return 0, 0, l
	}
	if l < 0.5 {
		s = delta / (maxC + minC)
	} else {
		s = delta / (2.0 - maxC - minC)
	}
	switch maxC {
	case r:
		h = (g - b) / delta
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/delta + 2
	default:
		h = (r-g)/delta + 4
	}
	h /= 6.0
	return h, s, l
}

func hslToRGB(h, s, l float64) RGB {
	if s == 0 {
		v := uint8(math.Round(l * 255.0))
		return RGB{R: v, G: v, B: v}
	}
	var q float64
	if l < 0.5 {
		q = l * (1.0 + s)
	} else {
		q = l + s - l*s
	}
	p := 2.0*l - q
	hue2rgb := func(t float64) uint8 {
		for t < 0 {
			t += 1
		}
		for t > 1 {
			t -= 1
		}
		var v float64
		switch {
		case t < 1.0/6.0:
			v = p + (q-p)*6.0*t
		case t < 0.5:
			v = q
		case t < 2.0/3.0:
			v = p + (q-p)*(2.0/3.0-t)*6.0
		default:
			v = p
		}
		return uint8(math.Round(max(0, min(1, v)) * 255.0))
	}
	return RGB{
		R: hue2rgb(h + 1.0/3.0),
		G: hue2rgb(h),
		B: hue2rgb(h - 1.0/3.0),
	}
}

// StripANSI removes ANSI escape sequences from s and returns clean plain text.
func StripANSI(s string) string {
	plain, _ := ParseANSILine(s, false, 0)
	return plain
}

// ParseANSILine parses ANSI SGR color/style codes into styled LogSpans while
// stripping non-SGR escape sequences, optionally folding redundant leading
// sing-box timestamps, and safely truncating visible UTF-8 bytes.
// When no span carries any style, spans is returned as nil.
func ParseANSILine(raw string, stripLeadingTimestamp bool, maxVisibleBytes int) (plain string, spans []LogSpan) {
	var cur LogSpan
	var built []LogSpan

	appendText := func(txt string) {
		if txt == "" {
			return
		}
		if len(built) > 0 && built[len(built)-1].sameStyle(cur) {
			built[len(built)-1].Text += txt
			return
		}
		sp := cur
		sp.Text = txt
		built = append(built, sp)
	}

	i := 0
	textStart := 0
	n := len(raw)
	for i < n {
		if raw[i] != 0x1b {
			i++
			continue
		}
		if i > textStart {
			appendText(raw[textStart:i])
		}
		if i+1 >= n {
			i = n
			textStart = n
			break
		}
		switch raw[i+1] {
		case '[':
			// CSI sequence: params (0x30-0x3f), intermediates (0x20-0x2f), final (0x40-0x7e)
			j := i + 2
			paramStart := j
			for j < n && raw[j] >= 0x30 && raw[j] <= 0x3f {
				j++
			}
			paramEnd := j
			for j < n && raw[j] >= 0x20 && raw[j] <= 0x2f {
				j++
			}
			if j < n && raw[j] >= 0x40 && raw[j] <= 0x7e {
				if raw[j] == 'm' && paramEnd == j {
					applySGR(&cur, raw[paramStart:paramEnd])
				}
				i = j + 1
			} else {
				// Truncated/unterminated CSI at end of buffer: drop cleanly.
				i = j
			}
			textStart = i
		case ']':
			// OSC sequence: terminated by BEL (0x07) or ST (ESC \)
			j := i + 2
			for j < n {
				if raw[j] == 0x07 {
					j++
					break
				}
				if raw[j] == 0x1b && j+1 < n && raw[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			i = j
			textStart = i
		default:
			// Other 2-byte ESC sequence.
			i += 2
			textStart = i
		}
	}
	if textStart < n {
		appendText(raw[textStart:])
	}

	var plainBuf strings.Builder
	for _, sp := range built {
		plainBuf.WriteString(sp.Text)
	}
	plain = plainBuf.String()

	if stripLeadingTimestamp {
		if drop := leadingTimestampLen(plain); drop > 0 {
			plain = plain[drop:]
			built = trimLeadingBytes(built, drop)
		}
	}

	if maxVisibleBytes > 0 && len(plain) > maxVisibleBytes {
		cut := maxVisibleBytes - 3
		if cut < 0 {
			cut = 0
		}
		for cut > 0 && (plain[cut]&0xC0) == 0x80 {
			cut--
		}
		plain = plain[:cut] + "..."
		built = truncateSpansBytes(built, cut, "...")
	}

	hasAnyStyle := false
	for _, sp := range built {
		if sp.hasStyle() {
			hasAnyStyle = true
			break
		}
	}
	if !hasAnyStyle {
		return plain, nil
	}
	return plain, built
}

func applySGR(st *LogSpan, paramStr string) {
	if paramStr == "" {
		*st = LogSpan{}
		return
	}
	parts := strings.Split(paramStr, ";")
	for idx := 0; idx < len(parts); idx++ {
		tok := parts[idx]
		if strings.Contains(tok, ":") {
			applyColonSGR(st, tok)
			continue
		}
		code := 0
		if tok != "" {
			v, err := strconv.Atoi(tok)
			if err != nil {
				continue
			}
			code = v
		}
		switch {
		case code == 0:
			*st = LogSpan{}
		case code == 1:
			st.Bold = true
		case code == 2:
			st.Dim = true
		case code == 3:
			st.Italic = true
		case code == 4:
			st.Underline = true
		case code == 22:
			st.Bold = false
			st.Dim = false
		case code == 23:
			st.Italic = false
		case code == 24:
			st.Underline = false
		case code >= 30 && code <= 37:
			st.HasFG = true
			st.FG = EnsureLightBgContrast(ansi16Palette[code-30], minLogContrastOnWhite)
		case code >= 90 && code <= 97:
			st.HasFG = true
			st.FG = EnsureLightBgContrast(ansi16Palette[8+(code-90)], minLogContrastOnWhite)
		case code == 39:
			st.HasFG = false
			st.FG = RGB{}
		case code >= 40 && code <= 47:
			st.HasBG = true
			st.BG = ansi16Palette[code-40]
		case code >= 100 && code <= 107:
			st.HasBG = true
			st.BG = ansi16Palette[8+(code-100)]
		case code == 49:
			st.HasBG = false
			st.BG = RGB{}
		case code == 38 || code == 48:
			isFG := code == 38
			if idx+1 >= len(parts) {
				break
			}
			mode, err := strconv.Atoi(parts[idx+1])
			if err != nil {
				continue
			}
			switch mode {
			case 5:
				if idx+2 >= len(parts) {
					return
				}
				cIdx, err := strconv.Atoi(parts[idx+2])
				idx += 2
				if err != nil || cIdx < 0 || cIdx > 255 {
					continue
				}
				rgb := xterm256RGB(cIdx)
				if isFG {
					st.HasFG = true
					st.FG = EnsureLightBgContrast(rgb, minLogContrastOnWhite)
				} else {
					st.HasBG = true
					st.BG = rgb
				}
			case 2:
				if idx+4 >= len(parts) {
					return
				}
				r, err1 := strconv.Atoi(parts[idx+2])
				g, err2 := strconv.Atoi(parts[idx+3])
				b, err3 := strconv.Atoi(parts[idx+4])
				idx += 4
				if err1 != nil || err2 != nil || err3 != nil {
					continue
				}
				rgb := RGB{R: clampU8(r), G: clampU8(g), B: clampU8(b)}
				if isFG {
					st.HasFG = true
					st.FG = EnsureLightBgContrast(rgb, minLogContrastOnWhite)
				} else {
					st.HasBG = true
					st.BG = rgb
				}
			}
		}
	}
}

func applyColonSGR(st *LogSpan, tok string) {
	sub := strings.Split(tok, ":")
	if len(sub) < 3 {
		return
	}
	code, err := strconv.Atoi(sub[0])
	if err != nil || (code != 38 && code != 48) {
		return
	}
	isFG := code == 38
	mode, err := strconv.Atoi(sub[1])
	if err != nil {
		return
	}
	switch mode {
	case 5:
		cIdx, err := strconv.Atoi(sub[2])
		if err != nil || cIdx < 0 || cIdx > 255 {
			return
		}
		rgb := xterm256RGB(cIdx)
		if isFG {
			st.HasFG = true
			st.FG = EnsureLightBgContrast(rgb, minLogContrastOnWhite)
		} else {
			st.HasBG = true
			st.BG = rgb
		}
	case 2:
		// Support both 38:2::R:G:B (colorspace slot) and 38:2:R:G:B.
		off := 2
		if len(sub) >= 6 {
			off = 3
		} else if len(sub) < 5 {
			return
		}
		r, err1 := strconv.Atoi(sub[off])
		g, err2 := strconv.Atoi(sub[off+1])
		b, err3 := strconv.Atoi(sub[off+2])
		if err1 != nil || err2 != nil || err3 != nil {
			return
		}
		rgb := RGB{R: clampU8(r), G: clampU8(g), B: clampU8(b)}
		if isFG {
			st.HasFG = true
			st.FG = EnsureLightBgContrast(rgb, minLogContrastOnWhite)
		} else {
			st.HasBG = true
			st.BG = rgb
		}
	}
}

func clampU8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func trimLeadingBytes(spans []LogSpan, drop int) []LogSpan {
	if drop <= 0 {
		return spans
	}
	rem := drop
	for i, sp := range spans {
		if len(sp.Text) <= rem {
			rem -= len(sp.Text)
			continue
		}
		out := make([]LogSpan, 0, len(spans)-i)
		first := sp
		first.Text = first.Text[rem:]
		out = append(out, first)
		out = append(out, spans[i+1:]...)
		return out
	}
	return nil
}

func truncateSpansBytes(spans []LogSpan, cut int, suffix string) []LogSpan {
	if cut <= 0 {
		return []LogSpan{{Text: suffix}}
	}
	out := make([]LogSpan, 0, len(spans)+1)
	rem := cut
	for _, sp := range spans {
		if rem <= 0 {
			break
		}
		if len(sp.Text) <= rem {
			out = append(out, sp)
			rem -= len(sp.Text)
			continue
		}
		part := sp
		part.Text = part.Text[:rem]
		out = append(out, part)
		rem = 0
	}
	if len(out) > 0 {
		out[len(out)-1].Text += suffix
	} else if suffix != "" {
		out = append(out, LogSpan{Text: suffix})
	}
	return out
}

// leadingTimestampLen returns the byte length of a redundant leading sing-box
// timestamp (including trailing spaces), or 0 when s does not start with one.
func leadingTimestampLen(s string) int {
	pos := 0
	// Format 1: [+-]DDDD DDDD-DD-DD DD:DD:DD(.digits)? <spaces>
	if len(s) >= 26 && (s[0] == '+' || s[0] == '-') && allDigits(s[1:5]) && s[5] == ' ' {
		pos = 6
	}
	end := matchDateTime(s, pos)
	if end < 0 {
		return 0
	}
	// Require at least one separating space and non-empty message afterwards.
	if end >= len(s) || s[end] != ' ' {
		return 0
	}
	for end < len(s) && s[end] == ' ' {
		end++
	}
	if end >= len(s) {
		return 0
	}
	return end
}

func matchDateTime(s string, pos int) int {
	// DDDD-DD-DD[T ]DD:DD:DD
	if pos+19 > len(s) {
		return -1
	}
	if !allDigits(s[pos:pos+4]) || s[pos+4] != '-' ||
		!allDigits(s[pos+5:pos+7]) || s[pos+7] != '-' ||
		!allDigits(s[pos+8:pos+10]) ||
		(s[pos+10] != ' ' && s[pos+10] != 'T') ||
		!allDigits(s[pos+11:pos+13]) || s[pos+13] != ':' ||
		!allDigits(s[pos+14:pos+16]) || s[pos+16] != ':' ||
		!allDigits(s[pos+17:pos+19]) {
		return -1
	}
	end := pos + 19
	// Optional fractional seconds (.digits)
	if end < len(s) && s[end] == '.' {
		j := end + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > end+1 {
			end = j
		}
	}
	// Optional ISO timezone suffix (Z or [+-]DD:?DD)
	if pos == 0 && end < len(s) {
		if s[end] == 'Z' {
			end++
		} else if (s[end] == '+' || s[end] == '-') && end+5 <= len(s) && allDigits(s[end+1:end+3]) {
			if end+6 <= len(s) && s[end+3] == ':' && allDigits(s[end+4:end+6]) {
				end += 6
			} else if allDigits(s[end+3 : end+5]) {
				end += 5
			}
		}
	}
	return end
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
