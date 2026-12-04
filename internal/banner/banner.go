// Package banner renders the shared "factory" sign for the Go binary.
//
// The artwork and its display rules mirror banner.sh's show_banner
// (banner.sh:28-77): the sign renders only when the sink is an interactive
// TTY with NO_COLOR unset, and every other path returns nothing.
package banner

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mlhamel/factory/internal/term"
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

// lit is the steampunk palette, one 256-color code per letter (f a c t o r
// y), mirroring show_banner at banner.sh:62.
var lit = [...]int{220, 214, 178, 173, 137, 124, 240}

// isTTY is the terminal probe behind the gate, split out so tests pin it.
var isTTY = func(w io.Writer) bool { return term.IsTerminal(w) }

// Sign renders the factory sign for the sink w: the six glyph rows in the
// lit palette plus the gray tagline — when w is an interactive TTY and
// NO_COLOR is unset; every other path renders nothing. Mirrors show_banner's
// gate at banner.sh:58-61; the steampunk wave is the shell's opening
// flourish and only its final frame is rendered here.
func Sign(w io.Writer) string {
	if !gate(w) {
		return ""
	}
	return render()
}

// gate reproduces banner.sh:58-61 without its FACTORY_SIGN_SHOWN guard —
// deliberately omitted: the binary renders at most once per process, so the
// guard has no state to add. TTY-only, silent under NO_COLOR (empty or unset
// counts as color allowed).
func gate(w io.Writer) bool {
	return isTTY(w) && os.Getenv("NO_COLOR") == ""
}

func render() string {
	var b strings.Builder
	for row := 0; row < 6; row++ {
		for letter := range lit {
			fmt.Fprintf(&b, "\033[38;5;%dm%s\033[0m", lit[letter], glyphs[letter*6+row])
		}
		b.WriteByte('\n')
	}
	b.WriteString("\033[90m· agent canvas ·\033[0m\n\n")
	return b.String()
}
