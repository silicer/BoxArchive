package core

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseANSILineSingBoxExample(t *testing.T) {
	raw := "+0800 2026-12-19 20:16:24 \x1b[36mINFO\x1b[0m [\x1b[38;5;225m4203691985\x1b[0m 271ms] outbound/vless[🇯🇵 日本1←A2·1倍·Vision#6958]: outbound connection to api.github.com:443"
	plain, spans := ParseANSILine(raw, true, 512)

	wantPlain := "INFO [4203691985 271ms] outbound/vless[🇯🇵 日本1←A2·1倍·Vision#6958]: outbound connection to api.github.com:443"
	if plain != wantPlain {
		t.Fatalf("plain = %q, want %q", plain, wantPlain)
	}
	if strings.Contains(plain, "\x1b") || strings.Contains(plain, "[36m") || strings.Contains(plain, "[38;5;225m") {
		t.Fatalf("plain contains raw escape codes: %q", plain)
	}
	if len(spans) == 0 {
		t.Fatal("expected styled spans")
	}

	var foundInfo, foundConnID bool
	for _, sp := range spans {
		if sp.Text == "INFO" {
			foundInfo = true
			if !sp.HasFG || sp.FG != EnsureLightBgContrast(ansi16Palette[6], minLogContrastOnWhite) {
				t.Fatalf("INFO span unexpected style: %+v", sp)
			}
		}
		if sp.Text == "4203691985" {
			foundConnID = true
			if !sp.HasFG {
				t.Fatal("expected HasFG on connection ID span")
			}
			if cr := ContrastOnWhite(sp.FG); cr < minLogContrastOnWhite {
				t.Fatalf("connection ID contrast %.2f < %.2f (RGB=%+v)", cr, minLogContrastOnWhite, sp.FG)
			}
			if sp.FG == xterm256RGB(225) {
				t.Fatalf("expected pale 38;5;225 color to be darkened on white bg, got raw %+v", sp.FG)
			}
		}
	}
	if !foundInfo || !foundConnID {
		t.Fatalf("missing expected spans: foundInfo=%v foundConnID=%v spans=%+v", foundInfo, foundConnID, spans)
	}
}

func TestAll256AndLightTrueColorContrast(t *testing.T) {
	for i := range 256 {
		raw := fmt.Sprintf("\x1b[38;5;%dmX\x1b[0m", i)
		plain, spans := ParseANSILine(raw, false, 0)
		if plain != "X" || len(spans) != 1 || !spans[0].HasFG {
			t.Fatalf("xterm %d parse failed: plain=%q spans=%+v", i, plain, spans)
		}
		if cr := ContrastOnWhite(spans[0].FG); cr < minLogContrastOnWhite {
			t.Fatalf("xterm %d contrast %.2f < %.2f (RGB=%+v)", i, cr, minLogContrastOnWhite, spans[0].FG)
		}
	}

	lightColors := []RGB{
		{255, 255, 255},
		{255, 255, 170},
		{204, 245, 255},
		{255, 215, 255},
	}
	for _, c := range lightColors {
		raw := fmt.Sprintf("\x1b[38;2;%d;%d;%dmT\x1b[0m", c.R, c.G, c.B)
		_, spans := ParseANSILine(raw, false, 0)
		if len(spans) != 1 || !spans[0].HasFG {
			t.Fatalf("truecolor %+v parse failed", c)
		}
		if cr := ContrastOnWhite(spans[0].FG); cr < minLogContrastOnWhite {
			t.Fatalf("truecolor %+v contrast %.2f < %.2f (adjusted=%+v)", c, cr, minLogContrastOnWhite, spans[0].FG)
		}
	}
}

func TestSGRVariantsControlStrippingAndTruncation(t *testing.T) {
	// Styles, colon subparameters, background, OSC, and non-SGR CSI.
	raw := "\x1b]0;window title\x07\x1b[2K\x1b[1;2;3;4;38:5:225;48;5;230mHi\x1b[22;23;24;39;49m plain \x1b[38:2::255:215:255mRGB\x1b[0m"
	plain, spans := ParseANSILine(raw, false, 0)
	if plain != "Hi plain RGB" {
		t.Fatalf("plain = %q, want %q", plain, "Hi plain RGB")
	}
	if len(spans) != 3 {
		t.Fatalf("len(spans) = %d, want 3 (%+v)", len(spans), spans)
	}
	hi := spans[0]
	if !hi.Bold || !hi.Dim || !hi.Italic || !hi.Underline || !hi.HasFG || !hi.HasBG {
		t.Fatalf("unexpected Hi span styles: %+v", hi)
	}
	if spans[1].hasStyle() {
		t.Fatalf("expected reset plain span, got %+v", spans[1])
	}
	if !spans[2].HasFG || ContrastOnWhite(spans[2].FG) < minLogContrastOnWhite {
		t.Fatalf("expected contrasted colon truecolor span, got %+v", spans[2])
	}

	// Plain text returns nil spans.
	p, sp := ParseANSILine("plain log without escapes", false, 0)
	if p != "plain log without escapes" || sp != nil {
		t.Fatalf("expected nil spans for plain line, got (%q, %+v)", p, sp)
	}

	// UTF-8 safe truncation with ANSI codes.
	longRaw := "\x1b[36m" + strings.Repeat("中文日志", 40) + "\x1b[0m"
	truncPlain, truncSpans := ParseANSILine(longRaw, false, 40)
	if !utf8.ValidString(truncPlain) || len(truncPlain) > 40 || !strings.HasSuffix(truncPlain, "...") {
		t.Fatalf("invalid truncation: valid=%v len=%d text=%q", utf8.ValidString(truncPlain), len(truncPlain), truncPlain)
	}
	var joined strings.Builder
	for _, s := range truncSpans {
		joined.WriteString(s.Text)
	}
	if joined.String() != truncPlain {
		t.Fatalf("spans text %q != plain %q", joined.String(), truncPlain)
	}
}

func TestLeadingTimestampFolding(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"+0800 2026-12-19 20:16:24 INFO ok", "INFO ok"},
		{"-0500 2026-12-19 20:16:24 WARN slow", "WARN slow"},
		{"2026-12-19 20:16:24 ERROR boom", "ERROR boom"},
		{"2026-12-19T20:16:24.123Z DEBUG trace", "DEBUG trace"},
		{"2026-12-19T20:16:24+08:00 INFO tz", "INFO tz"},
		{"\x1b[90m+0800 2026-12-19 20:16:24\x1b[0m \x1b[36mINFO\x1b[0m hi", "INFO hi"},
		{"INFO no timestamp here", "INFO no timestamp here"},
		{"+0800 2026-12-19 20:16:24 ", "+0800 2026-12-19 20:16:24 "},
	}
	for _, tc := range cases {
		got, _ := ParseANSILine(tc.in, true, 0)
		if got != tc.want {
			t.Errorf("ParseANSILine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := StripANSI("\x1b[31mERR\x1b[0m"); got != "ERR" {
		t.Fatalf("StripANSI = %q, want ERR", got)
	}
}
