package telemetry

import "strings"

// MaxLogValueRunes caps rendered `key=value` values; longer values end
// in "…" and the raw log keeps the full text.
const MaxLogValueRunes = 100

// OneLine collapses interior line breaks in single-line values so a
// rendered event stays one physical line per message: key=value extras
// annotate the event's head line, multi-line raw output stays in the
// log file (--raw shows it).
func OneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "\n", " ")
}

// TruncLogValue shortens an over-long value to MaxLogValueRunes runes,
// ending in "…".
func TruncLogValue(s string) string {
	r := []rune(s)
	if len(r) <= MaxLogValueRunes {
		return s
	}
	return string(r[:MaxLogValueRunes-1]) + "…"
}
