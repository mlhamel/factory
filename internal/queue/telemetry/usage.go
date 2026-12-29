package telemetry

import (
	"encoding/json"
	"os"
	"strings"
)

// SessionUsage is a finished session's best-effort token accounting.
// The zero value means the runner exposed no usable usage — extraction
// must degrade to unknown, never fail a session. Stall carries the
// #1120 evidence a stall-killed run rode out (silence shape, session,
// transport probe, recovery marker); nil for every other ending.
type SessionUsage struct {
	TokensIn  *int64
	TokensOut *int64
	Stall     *StallRide
}

// Counts unpacks a SessionUsage into its billing pair; false when the
// runner exposed no usable accounting (degrade to unknown, never
// fail a session — the same contract SessionUsage's doc carries).
func (u SessionUsage) Counts() (int64, int64, bool) {
	if u.TokensIn == nil || u.TokensOut == nil {
		return 0, 0, false
	}
	return *u.TokensIn, *u.TokensOut, true
}

// OcStepUsage mirrors the token counts of an `opencode run --format
// json` step_finish event (verified against opencode 2.4.1, where the
// usage nests under event.part; older binaries emit it top-level).
type OcStepUsage struct {
	Input  *float64 `json:"input"`
	Output *float64 `json:"output"`
	Total  *float64 `json:"total"`
}

type OcStepEvent struct {
	Type   string       `json:"type"`
	Part   *OcStepPart  `json:"part"`
	Tokens *OcStepUsage `json:"tokens"`
}

type OcStepPart struct {
	Tokens *OcStepUsage `json:"tokens"`
}

// StallRide is the stall evidence a killed run carries back to the
// requeue ladder and the claim comment through SessionUsage. The
// watcher folds shape and sessionID out of the transcript tail as it
// tails; the transport probe fills probe; recovered marks that an
// in-session recovery turn already ran and did not save the pass.
// Nothing here is interpreted before it reaches a verdict — the ride
// is evidence, the verdict is prose.
type StallRide struct {
	Shape     string // last reset-class activity before the silence
	SessionID string // the opencode session the transcript belongs to
	Probe     string // transport probe outcome: "", "up" or "down"
	Recovered bool   // a recovery turn ran; the pass still failed
}

// SalvageInfo is what a salvage sweep rescued from a failed session's
// slot — the pushed WIP branch, the artifact fallback, and a taste of
// the dirty paths it covered. The #919 unproductive diagnosis cites it
// per pass; an empty salvage note always rides with zero info.
type SalvageInfo struct {
	Branch   string
	Artifact string
	Files    []string
}

// ExtractSessionUsage sums the step_finish token usage in a session
// transcript, mirroring eval/run.mjs: prefer part.tokens, fall back to
// the top level, never sum both; a total-only event counts as input.
// Only fields the runner actually reported become non-nil: a total-only
// transcript yields tokens_out nil, not a faked 0. The transcript may be
// truncated (timeout: the steps that did finish still count) or
// interlaced with stderr — malformed lines, missing files and unusable
// shapes all degrade to the zero value, and all-zero totals do too:
// opencode's top-level tokens reported 0 on every 2.4.1 run, so zeros
// are the unreliable-output signal that stays null. Counts sum as
// JSON numbers and truncate to int64 at the end — opencode emits
// integers, far below float64's exact-integer range, so a fractional
// count (if a runner ever emits one) truncates honestly rather than
// failing the session.
func ExtractSessionUsage(transcriptPath string) SessionUsage {
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		return SessionUsage{}
	}
	var in, out float64
	var sawIn, sawOut bool
	for _, line := range strings.Split(string(data), "\n") {
		var ev OcStepEvent
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		if ev.Type != "step_finish" {
			continue
		}
		var t *OcStepUsage
		if ev.Part != nil {
			t = ev.Part.Tokens
		}
		if t == nil {
			t = ev.Tokens
		}
		if t == nil {
			continue
		}
		if t.Input != nil {
			in += *t.Input
			sawIn = true
		}
		if t.Output != nil {
			out += *t.Output
			sawOut = true
		}
		if t.Input == nil && t.Output == nil && t.Total != nil {
			in += *t.Total
			sawIn = true
		}
	}
	if (!sawIn && !sawOut) || (in <= 0 && out <= 0) {
		return SessionUsage{}
	}
	var tokIn, tokOut *int64
	if sawIn {
		v := int64(in)
		tokIn = &v
	}
	if sawOut {
		v := int64(out)
		tokOut = &v
	}
	return SessionUsage{TokensIn: tokIn, TokensOut: tokOut}
}

// OcErrorEvent mirrors the opencode error event an `opencode run
// --format json` transcript can close on: the session's terminal
// failure, with its class and the reader's message nested under
// event.error.
type OcErrorEvent struct {
	Type  string        `json:"type"`
	Error *OcErrorCause `json:"error"`
}

// OcErrorCause is the nested error payload of an opencode error event.
type OcErrorCause struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// SessionLogError extracts the first opencode error event in a session
// transcript as one quotable string — "<error.type>: <error.message>".
// #952's first-unproductive-pass diagnosis is best effort: a missing,
// unreadable or error-free transcript, and every line that parses to
// something else, all return "" and the caller keeps its regular
// routing. The transcript may be truncated (timeout: earlier events
// still count) or interlaced with stderr, so a line that fails to
// unmarshal is skipped rather than fatal — the same discipline
// ExtractSessionUsage applies. A typed but message-less event still
// counts: the class alone is the quoteable verdict.
func SessionLogError(transcriptPath string) string {
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		var ev OcErrorEvent
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		if ev.Type != "error" || ev.Error == nil {
			continue
		}
		kind := strings.TrimSpace(ev.Error.Type)
		msg := strings.TrimSpace(ev.Error.Message)
		switch {
		case kind == "" && msg == "":
			continue
		case kind == "":
			return msg
		case msg == "":
			return kind
		default:
			return kind + ": " + msg
		}
	}
	return ""
}
