# Theme style guide

The factory's CLI output wears one steampunk palette, defined once in
`internal/theme` and reused by every surface. This page documents the
canonical role→meaning mapping: what each palette code means on the
CLI, so the next surface colors the same idea with the same role. The
package doc comment in `internal/theme/theme.go` is the source of
truth; this page mirrors it.

## The reference

The mapping is captured from how `factory queue status` and
`factory queue list` render today — the style reference the theme
conversion slices (#526 and children) align to. The inspected call
sites:

- `internal/queue/list.go` — the `"queue list (…)"` heading, the
  per-section labels through `roleColor`, and `listRow`'s issue
  numbers, clocks, progress and log paths.
- `internal/queue/status.go` — `waveRule`'s separator sweep, the
  `countsLine` (ready/working/blocked), the "next pass at" clocks, and
  the dimmed PR and task detail lines.

## The roles

One role per meaning: an idea rendered anywhere on the CLI gets the
same code everywhere it appears.

| Role    | Code       | Meaning                                         |
| ------- | ---------- | ----------------------------------------------- |
| Heading | Or 220     | the stand-out word in a heading line            |
| Working | Accent 214 | in-flight work                                  |
| Done    | Laiton 178 | success — the polished finish                   |
| Blocked | Cuivre 173 | warning                                         |
| Alarm   | Brique 124 | error                                           |
| Stamp   | Bronze 137 | timestamps and ids                              |
| Dim     | Fer 240    | dim low-signal meta                             |
| Rule    | Wave [7]   | the separator sweep (also the banner's letters) |

- **Heading (Or 220)** — the stand-out word in a heading line: the
  repo name in `queue list (…)` and the ready count in the status
  counts line.
- **Working (Accent 214)** — in-flight work: the working count, the
  working section label and its rows' roles.
- **Done (Laiton 178)** — success, the polished finish: the done
  section label.
- **Blocked (Cuivre 173)** — warning: the blocked count in the status
  counts line.
- **Alarm (Brique 124)** — error: the human (`needs-human`) section
  label.
- **Stamp (Bronze 137)** — timestamps and ids: issue numbers
  (`#539`) and the since/done/next-pass clocks beside them.
- **Dim (Fer 240)** — dim low-signal meta: progress, log paths, the
  `none` placeholder, and whole PR/task detail lines in status.
- **Rule (Wave)** — the separator: one wave-color sweep across 21
  rule runes under a heading. `Wave` is also the banner letters' ramp
  (`f a c t o r y`).

## Rules for new surfaces

- Color through the roles above; never invent a new meaning for an
  existing code, and never add a palette code without first changing
  `internal/theme` (the #202 one-ramp rule).
- Wrap a span in its role with the matching helper — `theme.Heading`,
  `theme.Working`, `theme.Done`, `theme.Blocked`, `theme.Alarm`,
  `theme.Stamp`, `theme.Dim` — one string in, one dressed string out;
  the separator is `theme.Rule(p, phase)`.
- Take the palette from `theme.For(w)`: colors only on an interactive
  TTY with `NO_COLOR` unset. An off (zero) palette passes plain bytes
  through untouched — every helper's own guard — so piped, `NO_COLOR`
  and JSON output stays byte-identical with colors on.
- Never emit a role code without its `Reset` after the span; a helper
  adds it, a hand-rolled line must too.
