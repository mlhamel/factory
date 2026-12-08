package banner

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/theme"
)

// golden mirrors banner.sh:45-53 glyph for glyph; a drift here fails the
// test so the two renders stay in sync knowingly.
var golden = [...]string{
	" ███████╗", " ██╔════╝", " █████╗  ", " ██╔══╝  ", " ██║     ", " ╚═╝     ",
	" █████╗ ", "██╔══██╗", "███████║", "██╔══██║", "██║  ██║", "╚═╝  ╚═╝",
	" ██████╗ ", "██╔════╝ ", "██║      ", "██║      ", "╚██████╗ ", " ╚═════╝ ",
	"████████╗ ", "╚══██╔══╝ ", "   ██║    ", "   ██║    ", "   ██║    ", "   ╚═╝    ",
	" ██████╗ ", "██╔═══██╗", "██║   ██║", "██║   ██║", "╚██████╔╝", " ╚═════╝ ",
	"██████╗ ", "██╔══██╗", "██████╔╝", "██╔══██╗", "██║  ██║", "╚═╝  ╚═╝",
	"██╗   ██╗", "╚██╗ ██╔╝", " ╚████╔╝ ", "  ╚██╔╝  ", "   ██║   ", "   ╚═╝   ",
}

func TestSignSilenced(t *testing.T) {
	orig := theme.Probe
	defer func() { theme.Probe = orig }()
	theme.Probe = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "1")
	if got := Sign(&bytes.Buffer{}); got != "" {
		t.Fatalf("NO_COLOR must silence the sign, got %q", got)
	}
}

func TestGlyphsMirrorBannerSh(t *testing.T) {
	if len(glyphs) != len(golden) {
		t.Fatalf("glyph table: want %d entries, got %d", len(golden), len(glyphs))
	}
	for i := range golden {
		if glyphs[i] != golden[i] {
			t.Fatalf("glyphs[%d]: drift from banner.sh:45-53\nwant: %q\ngot:  %q", i, golden[i], glyphs[i])
		}
	}
}

func TestGlyphShape(t *testing.T) {
	var widths [7]int
	for i, g := range glyphs {
		letter := i / 6
		if strings.ContainsAny(g, "\033\n") {
			t.Fatalf("glyphs[%d]: must hold no escapes or newlines: %q", i, g)
		}
		for _, r := range g {
			if r == ' ' || (r >= 0x2500 && r <= 0x259F) {
				continue
			}
			t.Fatalf("glyphs[%d]: space, box-drawing and block-element runes only, got %q in %q", i, string(r), g)
		}
		if w := len([]rune(g)); widths[letter] == 0 {
			widths[letter] = w
		} else if widths[letter] != w {
			t.Fatalf("letter %d rows must share one width: glyphs[%d] is %d wide, expected %d", letter, i, w, widths[letter])
		}
	}
	wantTotal := 0
	wave := theme.Palette{}.Wave
	for letter := range wave {
		wantTotal += widths[letter]
	}
	for row := 0; row < 6; row++ {
		rowWidth := 0
		for letter := range wave {
			rowWidth += widths[letter]
		}
		if rowWidth != wantTotal {
			t.Fatalf("row %d: width %d, expected %d", row, rowWidth, wantTotal)
		}
	}
}

func TestRenderShape(t *testing.T) {
	orig := theme.Probe
	defer func() { theme.Probe = orig }()
	theme.Probe = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	p := theme.For(&bytes.Buffer{})
	out := render(p)
	if !strings.HasSuffix(out, "\033[0m\n\n") {
		t.Fatalf("must end with the tagline line and exactly one blank line: %q", out)
	}
	body := strings.TrimSuffix(out, "\n\n")
	lines := strings.Split(body, "\n")
	if len(lines) != 7 {
		t.Fatalf("want 6 glyph rows + the tagline, got %d lines:\n%q", len(lines), body)
	}
	for row := 0; row < 6; row++ {
		var want strings.Builder
		for letter := range p.Wave {
			fmt.Fprintf(&want, "%s%s%s", p.Wave[letter], glyphs[letter*6+row], p.Reset)
		}
		if lines[row] != want.String() {
			t.Fatalf("row %d:\nwant: %q\ngot:  %q", row, want.String(), lines[row])
		}
	}
	if lines[6] != "\033[90m· agent canvas ·\033[0m" {
		t.Fatalf("tagline:\nwant: %q\ngot:  %q", "\033[90m· agent canvas ·\033[0m", lines[6])
	}
}

func TestSignRendersBehindGate(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	orig := theme.Probe
	defer func() { theme.Probe = orig }()
	theme.Probe = func(io.Writer) bool { return true }
	if got := Sign(&bytes.Buffer{}); got != render(theme.For(&bytes.Buffer{})) {
		t.Fatal("a gated-terminal sink must receive the full sign render")
	}
}
