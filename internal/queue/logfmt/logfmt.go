// Package logfmt holds the producer log-line shape shared by the
// queue renderer, estimator and live view (#1248): the JSON event
// structs pinned from docs/queue-drainer.md plus the single-line value
// helpers, moved verbatim from internal/queue/logrender.go — decode-only
// struct shapes and rune-capped value formatting, no behavior change.
package logfmt

import (
	"encoding/json"
	"strings"
)

// MaxLogValueRunes caps rendered `key=value` values; longer values end
// in "…" and the raw log keeps the full text.
const MaxLogValueRunes = 100

// LogEvent is the producer's JSON log line shape, pinned from real
// producer output (docs/queue-drainer.md): one line per event with a
// top-level `type`, a millisecond-epoch `timestamp`, a `part` object
// whose layout varies per type, and — only for `background_wait` — a
// top-level `jobs` array. No known event carries a `level`; the level
// is derived when rendering.
type LogEvent struct {
	Type      string        `json:"type"`
	Timestamp any           `json:"timestamp"`
	Part      LogEventPart  `json:"part"`
	Jobs      []LogEventJob `json:"jobs"`
	// SessionID is the opencode session id stamped on every producer
	// event; the stall watcher reads it to name the session a
	// mid-run recovery turn would resume. Decode-only: never
	// re-marshaled into rendered logs.
	SessionID string `json:"sessionID"`
}

type LogEventPart struct {
	Text   string         `json:"text"`
	Tool   string         `json:"tool"`
	State  *ToolPartState `json:"state"`
	Reason string         `json:"reason"`
	Cost   float64        `json:"cost"`
	Tokens *TokenTotals   `json:"tokens"`
}

type ToolPartState struct {
	Status string          `json:"status"`
	Input  json.RawMessage `json:"input"`
	Output string          `json:"output"`
}

type TokenTotals struct {
	Input     float64 `json:"input"`
	Output    float64 `json:"output"`
	Reasoning float64 `json:"reasoning"`
}

type LogEventJob struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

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
