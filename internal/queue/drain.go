package queue

// The drain-failure sentinel is the costs.jsonl record (kind "drain",
// outcome "error") a failed pass leaves behind (#942): a pass unit that
// died before its session could run — or before its normal outcome
// record — while the timer chain reports the parent unit's success.
// This file reads those sentinels back for the status surface.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// statusRecord is the one costs.jsonl line probe for the wedge gate:
// the writer stamps RFC3339 times, but older and synthetic logs can
// carry other shapes, so an unparseable time simply never counts as
// newer — the gate fails open, status stays honest.
type statusRecord struct {
	Time   string `json:"time"`
	Kind   string `json:"kind"`
	Issue  string `json:"issue"`
	Reason string `json:"reason"`
}

// drainFamilyKinds is the session-family vocabulary the wedge gate
// compares against: any outcome record from these lenses proves a
// session ran after the failed pass (consume.go hands kind "pr",
// review.go kinds review/conflicts/ci).
var drainFamilyKinds = map[string]bool{
	"pass":      true,
	"review":    true,
	"conflicts": true,
	"ci":        true,
	"pr":        true,
}

// drainSegmentReasonCap keeps the segment one HUD line wide: the full
// reason stays in costs.jsonl.
const drainSegmentReasonCap = 120

// recordPool classifies one cost record for the gate: the sentinel
// ("drain"), the session family ("family") or noise ("", dropped).
func recordPool(rec statusRecord) string {
	kind := strings.ToLower(strings.TrimSpace(rec.Kind))
	if kind == drainKind {
		return "drain"
	}
	if drainFamilyKinds[kind] {
		return "family"
	}
	return ""
}

func parseRFC3339(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, value)
	return t, err == nil
}

func statusCostPath(e *Env) string {
	if e == nil || e.CostFile == "" {
		return ""
	}
	return e.CostFile
}

// drainFailSeg renders the "last pass failed" segment: the sentinel is
// shown while it is the newest record in the file's session-family
// vocabulary — a later outcome record means a pass ran again and the
// wedge is history, so the gate self-hides on recovery. No sentinel,
// no readable cost log: no segment, fail-open.
func drainFailSeg(e *Env, now time.Time) string {
	path := statusCostPath(e)
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var drain, family *statusRecord
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			// The shared costs reader tolerates whatever the logs
			// mix in; the status probe just skips non-JSON lines.
			continue
		}
		var rec statusRecord
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		switch recordPool(rec) {
		case "drain":
			drain = &rec
		case "family":
			family = &rec
		}
	}
	if drain == nil {
		return ""
	}
	drainAt, ok := parseRFC3339(drain.Time)
	if !ok {
		return ""
	}
	if family != nil {
		if familyAt, ok := parseRFC3339(family.Time); ok && familyAt.After(drainAt) {
			return ""
		}
	}
	p := e.HUD
	reason := strings.TrimSpace(drain.Reason)
	// Cut the reason on runes, not bytes: reasons carry raw error
	// text (paths, quotes, non-ASCII), and a byte cut can tear a
	// multibyte rune and leave an invalid UTF-8 sequence on the HUD
	// line (#959). The cap counts runes; the walk is allocation-free.
	if utf8.RuneCountInString(reason) > drainSegmentReasonCap {
		count, cut := 0, len(reason)
		for i := range reason { // i is the byte offset of the rune with index count
			if count == drainSegmentReasonCap {
				cut = i
				break
			}
			count++
		}
		reason = reason[:cut] + "…"
	}
	return fmt.Sprintf("last %spass%s failed %s%s%s: %s",
		p.Bronze, p.Reset,
		p.Bronze, passClock(now, drainAt), p.Reset,
		reason)
}
