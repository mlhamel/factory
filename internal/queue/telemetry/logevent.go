package telemetry

import "encoding/json"

// The producer log event shapes, moved from logrender.go (#1186) for
// the parse side: estimate.go folds them toward the ETA, and the
// transcript readers decode them. logrender.go keeps the rendering
// half (#1188) and spells these names through package-queue aliases.
//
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
