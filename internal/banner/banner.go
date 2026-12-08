// Package banner renders the shared "factory" sign for the Go binary.
//
// The artwork and its display rules mirror banner.sh's show_banner
// (banner.sh:28-77): the sign renders only when the sink is an interactive
// TTY with NO_COLOR unset, and every other path returns nothing.
package banner

import (
	"io"
	"strings"

	"github.com/mlhamel/factory/internal/theme"
)

// The sign glyphs, column-major: glyphs[letter*6+row] holds the row of that
// letter, 6 rows for each of the 7 letters (f a c t o r y). Copied from
// banner.sh's FACTORY_GLYPHS at banner.sh:43-53 — keep the two renders in
// sync knowingly.
var glyphs = []string{
	" ███████╗", " ██╔════╝", " █████╗  ", " ██╔══╝  ", " ██║     ", " ╚═╝     ",
	" █████╗ ", "██╔══██╗", "███████║", "██╔══██║", "██║  ██║", "╚═╝  ╚═╝",
	" ██████╗ ", "██╔════╝ ", "██║      ", "██║      ", "╚██████╗ ", " ╚═════╝ ",
	"████████╗ ", "╚══██╔══╝ ", "   ██║    ", "   ██║    ", "   ██║    ", "   ╚═╝    ",
	" ██████╗ ", "██╔═══██╗", "██║   ██║", "██║   ██║", "╚██████╔╝", " ╚═════╝ ",
	"██████╗ ", "██╔══██╗", "██████╔╝", "██╔══██╗", "██║  ██║", "╚═╝  ╚═╝",
	"██╗   ██╗", "╚██╗ ██╔╝", " ╚████╔╝ ", "  ╚██╔╝  ", "   ██║   ", "   ╚═╝   ",
}

// Sign renders the factory sign for the sink w: the six glyph rows in the
// shared theme's lit palette plus the gray tagline — when w is an
// interactive TTY and NO_COLOR is unset; every other path renders nothing.
// Mirrors show_banner's gate at banner.sh:58-61 via theme.For; the steampunk
// wave is the shell's opening flourish and only its final frame is rendered
// here.
func Sign(w io.Writer) string {
	p := theme.For(w)
	if p.Reset == "" {
		return ""
	}
	return render(p)
}

func render(p theme.Palette) string {
	var b strings.Builder
	for row := 0; row < 6; row++ {
		for letter := range p.Wave {
			b.WriteString(p.Wave[letter])
			b.WriteString(glyphs[letter*6+row])
			b.WriteString(p.Reset)
		}
		b.WriteByte('\n')
	}
	b.WriteString("\033[90m· agent canvas ·\033[0m\n\n")
	return b.String()
}
