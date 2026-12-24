package teamplan

import (
	"errors"
	"strings"
	"testing"
)

// The canonical fallback record, written exactly as Marshal emits it;
// the round-trip test compares the authored bytes against the
// re-marshal.
const fallbackJSON = `{"reason":"single slice, one seam, short checks","single_agent_path":"drain the issue directly in one session"}`

// TestFallbackRecordRoundTripsByteStable: the parsed record marshals
// back to the authored bytes, and parsing those bytes again yields the
// same record.
func TestFallbackRecordRoundTripsByteStable(t *testing.T) {
	record, err := ParseFallback([]byte(fallbackJSON))
	if err != nil {
		t.Fatalf("ParseFallback: %v", err)
	}
	if err := record.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	out, err := record.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(out) != fallbackJSON {
		t.Errorf("round trip = %s, want %s", out, fallbackJSON)
	}
	again, err := ParseFallback(out)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if again != record {
		t.Errorf("re-parsed record differs: %+v vs %+v", again, record)
	}
}

// TestFallbackRecordToleranceIsZero: unknown fields, trailing data and
// broken JSON do not parse.
func TestFallbackRecordToleranceIsZero(t *testing.T) {
	for _, tc := range []struct {
		name  string
		doc   string
		lacks string
	}{
		{"an unknown field from a stale writer", `{"reason":"r","single_agent_path":"p","taken":true}`, "unknown field"},
		{"trailing data after the object", fallbackJSON + "{}", "trailing data"},
		{"not json at all", "nope", "parse fallback-decision record"},
	} {
		_, err := ParseFallback([]byte(tc.doc))
		if err == nil {
			t.Errorf("%s: ParseFallback accepted a broken record", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.lacks) {
			t.Errorf("%s: error %q lacks %q", tc.name, err, tc.lacks)
		}
	}
}

// TestFallbackRecordRequiresBothHalves: a record missing the reason or
// the single-agent path does not validate, with the named class.
func TestFallbackRecordRequiresBothHalves(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record FallbackDecision
	}{
		{"no reason", FallbackDecision{SingleAgentPath: "p"}},
		{"no single-agent path", FallbackDecision{Reason: "r"}},
		{"empty record", FallbackDecision{}},
	} {
		err := tc.record.Validate()
		if !errors.Is(err, ErrInvalidFallbackRecord) {
			t.Errorf("%s: error class = %v, want %v", tc.name, err, ErrInvalidFallbackRecord)
		}
	}
}
