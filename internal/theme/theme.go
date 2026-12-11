// Package theme is the single source of the steampunk palette shared by the
// sign and every HUD surface — the one 256-color ramp mirroring
// show_banner's lit list at banner.sh:62, so all colored output wears the
// same warmth. Surfaces take their escape sequences from For(w), which
// repeats the sign's gate: colors only on an interactive TTY with NO_COLOR
// unset.
//
// One role per meaning, the mapping as status and list — the style
// reference (countsLine and waveRule in status.go; the heading, roleColor
// and listRow in list.go) — render it today. Every surface colors through
// these roles, none invents its own meaning for a code:
//
//   - Heading, Or 220: the stand-out word in a heading line — the repo
//     name in the "factory list (…)" title, the ready count and the
//     ready section's label.
//   - Working, Accent 214: in-flight work — the working count and the
//     working section label.
//   - Done, Laiton 178: success — the polished finish, the done section
//     label.
//   - Blocked, Cuivre 173: warning — the blocked count in the status
//     counts line.
//   - Alarm, Brique 124: error — the human (needs-human) section label.
//   - Stamp, Bronze 137: stamps — issue numbers and the since/done/
//     next-pass clocks beside them.
//   - Dim, Fer 240: dim low-signal meta — progress, log paths, "none"
//     placeholders, whole PR and task detail lines.
//   - Rule, Wave: the separator — the wave sweep of rule runes under a
//     heading (also the banner letters' ramp).
//
// The per-role writers (Heading, Working, …) wrap one string in its
// role's code and Reset; an off palette passes the plain bytes through
// untouched.
package theme

import (
	"io"
	"os"
	"strconv"
	"strings"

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

// role dresses s in one role's code, Reset after — or passes the plain
// bytes through untouched when the palette is off (Reset empty), the
// queue's logPalette pattern. The per-role writers below are the only
// public surface; role stays here so every helper shares the one
// empty-palette guard.
func role(p Palette, c, s string) string {
	if p.Reset == "" {
		return s
	}
	return c + s + p.Reset
}

// Heading wraps s in the Or heading role: the stand-out word in a
// heading line, as the repo name in the "factory list (…)" title and the
// ready count in status's counts line.
func Heading(p Palette, s string) string { return role(p, p.Or, s) }

// Working wraps s in the Accent working role: in-flight work, as the
// working count and section label.
func Working(p Palette, s string) string { return role(p, p.Accent, s) }

// Done wraps s in the Laiton done role: success, the polished finish,
// as the done section label.
func Done(p Palette, s string) string { return role(p, p.Laiton, s) }

// Blocked wraps s in the Cuivre blocked role: warning, as the blocked
// count in status's counts line.
func Blocked(p Palette, s string) string { return role(p, p.Cuivre, s) }

// Alarm wraps s in the Brique alarm role: error, as the human
// (needs-human) section label.
func Alarm(p Palette, s string) string { return role(p, p.Brique, s) }

// Stamp wraps s in the Bronze stamp role: timestamps and ids — issue
// numbers and the since/done/next-pass clocks beside them.
func Stamp(p Palette, s string) string { return role(p, p.Bronze, s) }

// Dim wraps s in the Fer dim role: low-signal meta — progress, log
// paths, "none" placeholders, whole PR and task detail lines.
func Dim(p Palette, s string) string { return role(p, p.Fer, s) }

// Rule draws the wave separator: one sweep of the wave across 21 rule
// runes, reset at the end; phase advances the sweep one color per watch
// tick. An off palette writes nothing — the rule exists only on a live
// TTY, so piped, NO_COLOR and JSON bytes stay identical. status.go's
// waveRule renders this today; the helpers below are the shared shape
// for later surfaces.
func Rule(p Palette, phase int) string {
	if p.Reset == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < 21; i++ {
		b.WriteString(p.Wave[(i+phase)%len(p.Wave)])
		b.WriteString("─")
	}
	b.WriteString(p.Reset)
	return b.String() + "\n"
}
