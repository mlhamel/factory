package teamplan

import (
	"errors"
	"fmt"
)

// ErrInvalidFallbackRecord rejects a fallback-decision record without
// its two halves: why team mode was declined, and the single-agent
// path chosen instead.
var ErrInvalidFallbackRecord = errors.New("fallback-decision record without a reason and a single-agent path")

// FallbackDecision is the record a session leaves when it declines
// team mode for its issue (the #1128 opt-in trigger): the reason the
// team path was declined, and the single-agent path that was taken
// instead. Field order is the canonical key order Marshal emits, which
// keeps round-trips byte-stable.
type FallbackDecision struct {
	Reason          string `json:"reason"`
	SingleAgentPath string `json:"single_agent_path"`
}

// ParseFallback parses a fallback-decision record. Strict like ParsePlan:
// unknown fields and trailing data are rejected.
func ParseFallback(data []byte) (FallbackDecision, error) {
	var record FallbackDecision
	if err := decodeStrict(data, &record); err != nil {
		return FallbackDecision{}, fmt.Errorf("parse fallback-decision record: %w", err)
	}
	return record, nil
}

// Marshal renders the record canonically so
// ParseFallback(Marshal(r)) round-trips byte-stable.
func (f FallbackDecision) Marshal() ([]byte, error) {
	return encode(&f)
}

// Validate requires the record to say both why team mode was declined
// and what single-agent path was chosen.
func (f FallbackDecision) Validate() error {
	if f.Reason == "" || f.SingleAgentPath == "" {
		return fmt.Errorf("%w: reason %q, single_agent_path %q", ErrInvalidFallbackRecord, f.Reason, f.SingleAgentPath)
	}
	return nil
}
