package queue

import (
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/teamplan"
)

// planJSON is the minimal two-slice plan the gate accepts: a scout and
// a worker role, two owned slices in a DAG order.
const plan2SlicesJSON = `{"roles":[{"role":"scout"},{"role":"worker"}],` +
	`"slices":[` +
	`{"id":"s1","title":"Front","owns":["internal/front"],"acceptance":["a"]},` +
	`{"id":"s2","title":"Back","owns":["internal/back"],"acceptance":["b"],"blocked_by":["s1"]}],` +
	`"frozen_interfaces":[],"integration_order":["s1","s2"],"stop_conditions":["done"]}`

// plan1SliceJSON is a valid single-slice plan: single-agent work in a
// team-plan costume — the gate must decline it while the validator
// itself accepts it.
const plan1SliceJSON = `{"roles":[{"role":"worker"}],"slices":[{"id":"s1","title":"A","owns":["p"],"acceptance":["a"]}],"frozen_interfaces":[],"integration_order":["s1"],"stop_conditions":["x"]}`

func TestTeamMarked(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{"exact line", "# Issue\n\nteam-mode: opt-in\n\nrest", true},
		{"indented line", "team-mode: opt-in", true},
		{"prose mention is not the opt-in", "the marker is team-mode: opt-in in prose", false},
		{"list entry is not the opt-in", "- team-mode: opt-in", false},
		{"absent", "# Issue\n\nplain body", false},
		{"substring of a longer line", "team-mode: opt-in-now", false},
		{"different opt-in", "team-mode: opt-out", false},
		{"empty body", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := teamMarked(tt.body); got != tt.want {
				t.Fatalf("teamMarked(%q) = %v, want %v", tt.body, got, tt.want)
			}
		})
	}
}

func TestLastFence(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
		ok   bool
	}{
		{
			name: "single plan fence",
			body: "draft follows\n\n```teamplan\n{\"roles\":[]}\n```\n\ncomments",
			want: "{\"roles\":[]}",
			ok:   true,
		},
		{
			name: "last fence wins",
			body: "```teamplan\n{\"a\":1}\n```\nrevised:\n```teamplan\n{\"b\":2}\n```",
			want: "{\"b\":2}",
			ok:   true,
		},
		{
			name: "other info strings are ignored",
			body: "```json\n{\"a\":1}\n```\n```team-fallback\n{\"b\":2}\n```",
			want: "",
			ok:   false,
		},
		{
			name: "info strings with suffixes do not match",
			body: "```teamplanx\n{\"a\":1}\n```",
			want: "",
			ok:   false,
		},
		{
			name: "unterminated fence is no plan",
			body: "```teamplan\n{\"a\":1}",
			want: "",
			ok:   false,
		},
		{
			name: "closing fence with info does not close",
			body: "```teamplan\n{\"a\":1}\n```teamplan",
			want: "{\"a\":1}",
			ok:   true,
		},
		{
			name: "inner text keeps its own newlines",
			body: "```teamplan\n{\"a\":1}\n{\"b\":2}\n```",
			want: "{\"a\":1}\n{\"b\":2}",
			ok:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := lastFence(tt.body, teamplanFence)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("lastFence(%q) = (%q, %v), want (%q, %v)", tt.body, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestLastFencedComments(t *testing.T) {
	older := reconComment{Body: "scout draft\n```teamplan\n{\"v\":1}\n```"}
	newer := reconComment{Body: "revised\n```teamplan\n{\"v\":2}\n```"}
	got, ok := lastFenced([]reconComment{older, newer}, teamplanFence)
	if !ok || got != "{\"v\":2}" {
		t.Fatalf("lastFenced = (%q, %v), want the newest fence", got, ok)
	}
	if _, ok := lastFenced([]reconComment{older, {Body: "no fence"}}, teamverdictFence); ok {
		t.Fatal("verdict fence found in a ledger that holds none")
	}
}

func TestTeamRouteOf(t *testing.T) {
	verdict := reconComment{Body: "drainer record\n```" + teamverdictFence + "\n{\"judgment\":\"eligible\"}\n```"}
	fallback := reconComment{Body: "drainer record\n```" + teamfallbackFence + "\n{\"reason\":\"r\",\"single_agent_path\":\"p\"}\n```"}
	neither := reconComment{Body: "claim comment, no records"}
	tests := []struct {
		name     string
		comments []reconComment
		want     teamRoute
	}{
		{"no records routes scout", []reconComment{neither}, teamRouteScout},
		{"fallback routes single", []reconComment{neither, fallback}, teamRouteSingle},
		{"verdict routes planned", []reconComment{neither, verdict}, teamRoutePlanned},
		{"verdict outranks fallback", []reconComment{fallback, verdict}, teamRoutePlanned},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := teamRouteOf(tt.comments); got != tt.want {
				t.Fatalf("teamRouteOf = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTeamGate(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"two disjoint slices pass", plan2SlicesJSON, true},
		{"one slice is single-agent work", plan1SliceJSON, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			plan, perr := teamplan.ParsePlan([]byte(tt.body))
			if perr != nil {
				t.Fatalf("fixture does not parse: %v", perr)
			}
			got, _ := teamGate(plan)
			if got != tt.want {
				t.Fatalf("teamGate = %v, want %v", got, tt.want)
			}
		})
	}
	single, perr := teamplan.ParsePlan([]byte(plan1SliceJSON))
	if perr != nil {
		t.Fatalf("single fixture does not parse: %v", perr)
	}
	_, reason := teamGate(single)
	if !strings.Contains(reason, "at least two genuinely disjoint slices") {
		t.Fatalf("single-slice reason is not the two-slice bar: %q", reason)
	}
	bad, perr := teamplan.ParsePlan([]byte(`{"roles":[{"role":"scout"}],"slices":[{"id":"s1","title":"A","owns":["p"],"acceptance":["a"]},{"id":"s2","title":"B","owns":["p"],"acceptance":["b"]}],"frozen_interfaces":[],"integration_order":["s1","s2"],"stop_conditions":["x"]}`))
	if perr != nil {
		t.Fatalf("overlap fixture does not parse: %v", perr)
	}
	_, reason = teamGate(bad)
	if !strings.Contains(reason, "overlapping ownership") {
		t.Fatalf("two-claims-one-path reason is not the validator's disjointness check: %q", reason)
	}
}

func TestTeamGateCoveredOverlapEligible(t *testing.T) {
	body := `{"roles":[{"role":"worker"}],` +
		`"slices":[` +
		`{"id":"s1","title":"A","owns":["pkg"],"acceptance":["a"]},` +
		`{"id":"s2","title":"B","owns":["pkg/api"],"acceptance":["b"]}],` +
		`"frozen_interfaces":[{"boundary":"pkg/api","between":["s1","s2"],"contract":"shared types"}],` +
		`"integration_order":["s1","s2"],"stop_conditions":["x"]}`
	plan, err := teamplan.ParsePlan([]byte(body))
	if err != nil {
		t.Fatalf("fixture does not parse: %v", err)
	}
	eligible, reason := teamGate(plan)
	if !eligible {
		t.Fatalf("a frozen-interface-covered overlap must stay eligible (reason %q)", reason)
	}
}

func TestReviewTeamScout(t *testing.T) {
	t.Run("no plan posted", func(t *testing.T) {
		review := reviewTeamScout([]reconComment{{Body: "claim comment"}})
		if review.found {
			t.Fatal("no fence must be found=false")
		}
	})
	t.Run("unparseable draft falls back", func(t *testing.T) {
		review := reviewTeamScout([]reconComment{{Body: "```teamplan\nnot json\n```"}})
		if !review.found || review.eligible {
			t.Fatalf("found=%v eligible=%v — a posted but broken draft is found and falls back", review.found, review.eligible)
		}
		assertFallbackRecord(t, review)
	})
	t.Run("single slice falls back", func(t *testing.T) {
		one := `{"roles":[{"role":"worker"}],"slices":[{"id":"s1","title":"A","owns":["p"],"acceptance":["a"]}],"frozen_interfaces":[],"integration_order":["s1"],"stop_conditions":["x"]}`
		review := reviewTeamScout([]reconComment{{Body: "```teamplan\n" + one + "\n```"}})
		if review.eligible {
			t.Fatal("one slice must not be eligible")
		}
		assertFallbackRecord(t, review)
	})
	t.Run("two disjoint slices verdict", func(t *testing.T) {
		review := reviewTeamScout([]reconComment{{Body: "```teamplan\n" + plan2SlicesJSON + "\n```"}})
		if !review.found || !review.eligible {
			t.Fatalf("found=%v eligible=%v — want an eligible verdict", review.found, review.eligible)
		}
		if len(review.Slices) != 2 || review.Slices[0] != "s1" || review.Slices[1] != "s2" {
			t.Fatalf("verdict slices = %v, want [s1 s2]", review.Slices)
		}
		if !strings.Contains(string(review.record), "\"judgment\":\"eligible\"") {
			t.Fatalf("verdict record lacks the judgment field: %s", review.record)
		}
		if strings.Contains(string(review.record), "```") {
			t.Fatal("record payload must be the bare JSON, not a pre-fenced block")
		}
	})
}

// assertFallbackRecord checks the review carries a well-formed
// fallback decision: parseable via the teamplan record API, both
// halves set, and the payload bare (the caller does the fencing).
func assertFallbackRecord(t *testing.T, review teamReview) {
	t.Helper()
	if len(review.record) == 0 {
		t.Fatal("fallback review carries no record")
	}
	decision, err := teamplan.ParseFallback(review.record)
	if err != nil {
		t.Fatalf("fallback record does not parse: %v (record %s)", err, review.record)
	}
	if decision.Reason == "" || decision.SingleAgentPath != teamSingleAgentPath {
		t.Fatalf("fallback decision %q / %q is not the recorded single-agent shape", decision.Reason, decision.SingleAgentPath)
	}
	if strings.Contains(string(review.record), "```") {
		t.Fatalf("record payload must be the bare JSON, not a pre-fenced block: %s", review.record)
	}
}

func TestFenceRecordRoundTrip(t *testing.T) {
	payload := []byte(plan2SlicesJSON)
	fenced := fenceRecord(teamplanFence, payload)
	got, ok := lastFence(fenced, teamplanFence)
	if !ok || strings.TrimSpace(got) != plan2SlicesJSON {
		t.Fatalf("fenceRecord round-trip lost the payload: ok=%v content=%q", ok, got)
	}
	if _, ok := lastFence(fenced, teamfallbackFence); ok {
		t.Fatal("fence matches an info string it does not carry")
	}
}
