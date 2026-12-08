// Package theme is the single source of the steampunk palette shared by the
// sign and every HUD surface — the one 256-color ramp mirroring
// show_banner's lit list at banner.sh:62, so all colored output wears the
// same warmth. Surfaces take their escape sequences from For(w), which
// repeats the sign's gate: colors only on an interactive TTY with NO_COLOR
// unset.
package theme

import (
	"io"
	"os"
	"strconv"

	"github.com/mlhamel/factory/internal/term"
)

// The steampunk codes, one per role: the banner letters and, by extension,
// any surface that wants the same colors (or gold, accent orange, laiton
// brass, cuivre copper, bronze for timestamps, brique for alarms, fer for
// dim low-signal text).
const (
	Or     = 220
	Accent = 214
	Laiton = 178
	Cuivre = 173
	Bronze = 137
	Brique = 124
	Fer    = 240
)

// Palette carries the escape sequences for one sink. The zero Palette means
// "colors are off — write bytes through untouched" (the queue's logPalette
// pattern), so line writers can thread a palette and stay byte-identical
// when it is empty.
type Palette struct {
	Reset string

	Or     string
	Accent string
	Laiton string
	Cuivre string
	Bronze string
	Brique string
	Fer    string

	// Wave is the lit ramp in banner order (f a c t o r y): the per-letter
	// sign colors, and the wave sequence for bars.
	Wave [7]string
}

func code(c int) string { return "\033[38;5;" + strconv.Itoa(c) + "m" }

var full = Palette{
	Reset:  "\033[0m",
	Or:     code(Or),
	Accent: code(Accent),
	Laiton: code(Laiton),
	Cuivre: code(Cuivre),
	Bronze: code(Bronze),
	Brique: code(Brique),
	Fer:    code(Fer),
	Wave: [7]string{
		code(Or), code(Accent), code(Laiton), code(Cuivre),
		code(Bronze), code(Brique), code(Fer),
	},
}

// Probe is the terminal check behind For, split out so tests pin it —
// banner's tests stub it the way they used to stub their own gate.
var Probe = func(w io.Writer) bool { return term.IsTerminal(w) }

// For returns the palette for sink w: the full steampunk ramp when w is an
// interactive TTY and NO_COLOR is unset (empty or unset counts as color
// allowed), and the zero palette otherwise — banner.sh:58-61's gate, held
// in one place.
func For(w io.Writer) Palette {
	if !Probe(w) || os.Getenv("NO_COLOR") != "" {
		return Palette{}
	}
	return full
}
