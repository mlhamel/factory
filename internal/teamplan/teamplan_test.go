package teamplan

import (
	"reflect"
	"strings"
	"testing"
)

// validPlan is a small but complete plan the rejection tables mutate:
// two workers on disjoint modules, a scout and a planner-integrator,
// an integration order that agrees with the empty blocked-by DAG.
func validPlan() Plan {
	return Plan{
		Roles: []Role{
			{Role: RoleScout, Agent: "scout-1"},
			{Role: RolePlannerIntegrator, Agent: "integrator-1"},
			{Role: RoleWorker, Agent: "worker-1"},
			{Role: RoleWorker, Agent: "worker-2"},
		},
		Slices: []Slice{
			{
				ID:         "slice-1",
				Title:      "Queue drain slice",
				Owns:       []string{"internal/one"},
				Acceptance: []string{"make test-go PKG=./internal/one is green"},
				BlockedBy:  []string{},
			},
			{
				ID:         "slice-2",
				Title:      "Status display slice",
				Owns:       []string{"internal/two"},
				Acceptance: []string{"make test-go PKG=./internal/two is green"},
				BlockedBy:  []string{},
			},
		},
		IntegrationOrder: []string{"slice-1", "slice-2"},
		StopConditions:   []string{"a second conflict on the same file", "wall time past the single-agent baseline"},
	}
}

// The canonical form of the empty plan, written exactly as Marshal
// emits it; the round-trip test compares authored bytes against the
// re-marshal.
const emptyPlanJSON = `{"roles":[],"slices":[],"frozen_interfaces":[],"integration_order":[],"stop_conditions":[]}`

// An authored plan in human shape: pretty, key order shuffled, blank
// lines, sub-objects naming their keys in yet another order. ParsePlan
// must accept it and Marshal must canonicalize it to its own fixed
// point.
const authoredPlanJSON = `
{
  "stop_conditions": ["integration fails twice"],
  "integration_order": ["slice-1", "slice-2"],
  "frozen_interfaces": [],
  "slices": [
    {
      "blocked_by": [],
      "acceptance": ["make test-go PKG=./internal/one is green"],
      "owns": ["internal/one"],
      "title": "Queue drain slice",
      "id": "slice-1"
    },
    {
      "blocked_by": [],
      "acceptance": ["make test-go PKG=./internal/two is green"],
      "owns": ["internal/two"],
      "title": "Status display slice",
      "id": "slice-2"
    }
  ],
  "roles": [{"note": "", "agent": "scout-1", "role": "scout"}]
}
`

func TestParsePlanCanonicalDocumentRoundTripsByteStable(t *testing.T) {
	plan, err := ParsePlan([]byte(emptyPlanJSON))
	if err != nil {
		t.Fatalf("ParsePlan: %v", err)
	}
	out, err := plan.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(out) != emptyPlanJSON {
		t.Errorf("round trip = %s, want %s", out, emptyPlanJSON)
	}
}

func TestParsePlanAuthoredDocumentHasFixpointMarshal(t *testing.T) {
	first, err := ParsePlan([]byte(authoredPlanJSON))
	if err != nil {
		t.Fatalf("ParsePlan: %v", err)
	}
	if err := first.Validate(); err != nil {
		t.Fatalf("authored plan should validate before the canonical-form check: %v", err)
	}
	once, err := first.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	twice, err := ParsePlan(once)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	again, err := twice.Marshal()
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if string(once) != string(again) {
		t.Errorf("marshal is not a fixed point:\n%s\nvs\n%s", once, again)
	}
	if !reflect.DeepEqual(first, twice) {
		t.Errorf("re-parsed plan differs from the first parse: %+v vs %+v", first, twice)
	}
}

func TestPlanMarshalIsDeterministic(t *testing.T) {
	plan := validPlan()
	plan.FrozenInterfaces = []FrozenInterface{{
		Boundary: "shared/",
		Between:  []string{"slice-1", "slice-2"},
		Contract: "both slices code against the frozen Shared API",
	}}
	plan.StopConditions = append(plan.StopConditions, "a < b & c > d is a stop condition, not markup")
	first, err := plan.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	second, err := plan.Marshal()
	if err != nil {
		t.Fatalf("second Marshal: %v", err)
	}
	if string(first) != string(second) {
		t.Errorf("two marshals of one plan differ:\n%s\nvs\n%s", first, second)
	}
	if !strings.Contains(string(first), "a < b & c > d") {
		t.Errorf("marshal HTML-escaped the raw characters: %s", first)
	}
	back, err := ParsePlan(first)
	if err != nil {
		t.Fatalf("ParsePlan(marshal): %v", err)
	}
	want := plan.clone()
	want.normalize()
	if !reflect.DeepEqual(back, want) {
		t.Errorf("round trip through JSON differs from the plan's canonical form:\n got %+v\nwant %+v", back, want)
	}
	cycle, err := back.Marshal()
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if string(cycle) != string(first) {
		t.Errorf("re-marshal differs from the first marshal:\n%s\nvs\n%s", cycle, first)
	}
}

// TestMarshalDoesNotMutateThePlan: a plan with nil inner slices is a
// caller's plan too — Marshal must normalize without writing through
// the shared backing arrays.
func TestMarshalDoesNotMutateThePlan(t *testing.T) {
	plan := validPlan()
	plan.Slices[1].Owns = nil
	plan.IntegrationOrder = nil
	if _, err := plan.Marshal(); err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if plan.Slices[1].Owns != nil {
		t.Errorf("Marshal rewrote the caller's Owns to %v", plan.Slices[1].Owns)
	}
	if plan.IntegrationOrder != nil {
		t.Errorf("Marshal rewrote the caller's IntegrationOrder to %v", plan.IntegrationOrder)
	}
}

// dupBlockedByJSON shows the human side of a plan that names one
// blocker twice (slice-2) and one that interleaves the dups
// (slice-3): ParsePlan folds both to the canonical form — one entry
// per distinct blocker, first occurrence kept, order preserved — so
// expansion renders one "Blocked by" line per blocker, and the
// marshal fixpoint holds through the fold.
const dupBlockedByJSON = `
{
  "stop_conditions": ["integration fails twice"],
  "integration_order": ["slice-1", "slice-2", "slice-3"],
  "frozen_interfaces": [],
  "slices": [
    {
      "blocked_by": [],
      "acceptance": ["make test-go PKG=./internal/one is green"],
      "owns": ["internal/one"],
      "title": "Queue drain slice",
      "id": "slice-1"
    },
    {
      "blocked_by": ["slice-1", "slice-1"],
      "acceptance": ["make test-go PKG=./internal/two is green"],
      "owns": ["internal/two"],
      "title": "Status display slice",
      "id": "slice-2"
    },
    {
      "blocked_by": ["slice-1", "slice-2", "slice-1", "slice-2"],
      "acceptance": ["make test-go PKG=./internal/three is green"],
      "owns": ["internal/three"],
      "title": "Integration display slice",
      "id": "slice-3"
    }
  ],
  "roles": [{"note": "", "agent": "scout-1", "role": "scout"}]
}
`

func TestParsePlanFoldsDuplicateBlockedBy(t *testing.T) {
	plan, err := ParsePlan([]byte(dupBlockedByJSON))
	if err != nil {
		t.Fatalf("ParsePlan: %v", err)
	}
	if err := plan.Validate(); err != nil {
		t.Fatalf("the folded plan should pass the gate: %v", err)
	}
	if !reflect.DeepEqual(plan.Slices[1].BlockedBy, []string{"slice-1"}) {
		t.Errorf("slice-2 blocked_by = %v, want the pair folded onto one entry", plan.Slices[1].BlockedBy)
	}
	if !reflect.DeepEqual(plan.Slices[2].BlockedBy, []string{"slice-1", "slice-2"}) {
		t.Errorf("slice-3 blocked_by = %v, want the interleaved dups folded in first-occurrence order", plan.Slices[2].BlockedBy)
	}
	out, err := plan.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, want := range []string{
		`"blocked_by":["slice-1"]`,
		`"blocked_by":["slice-1","slice-2"]`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("Marshal = %s, wants %s", out, want)
		}
	}
	if strings.Contains(string(out), `"slice-1","slice-1"`) {
		t.Errorf("Marshal = %s, still renders a duplicated dependency", out)
	}
	// The fold is canonical: re-parsing the marshal parses to the
	// same plan and re-marshals to the same bytes.
	twice, err := ParsePlan(out)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if !reflect.DeepEqual(plan, twice) {
		t.Errorf("re-parsed plan differs from the first parse:\n%+v\nvs\n%+v", plan, twice)
	}
	again, err := twice.Marshal()
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if string(out) != string(again) {
		t.Errorf("marshal is not a fixed point through the fold:\n%s\nvs\n%s", out, again)
	}
}

// TestMarshalFoldsBlockedByWithoutWritingThroughTheCaller: Marshal
// renders the folded form while the caller's plan keeps what it was
// built with (duplicates included) — the fold runs on a copy, so it
// must not compact through the shared backing arrays.
func TestMarshalFoldsBlockedByWithoutWritingThroughTheCaller(t *testing.T) {
	plan := validPlan()
	plan.Slices[1].BlockedBy = []string{"slice-1", "slice-1"}
	want := append([]string(nil), plan.Slices[1].BlockedBy...)
	out, err := plan.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(out), `"blocked_by":["slice-1"]`) {
		t.Errorf("Marshal = %s, want the dup folded in the rendered copy", out)
	}
	if !reflect.DeepEqual(plan.Slices[1].BlockedBy, want) {
		t.Errorf("Marshal rewrote the caller's BlockedBy to %v", plan.Slices[1].BlockedBy)
	}
}

func TestParsePlanRejectsBrokenDocuments(t *testing.T) {
	for _, tc := range []struct {
		name  string
		doc   string
		lacks string
	}{
		{"not json at all", "slices, just slices", "parse team plan"},
		{"an unknown field from a stale writer", `{"roles":[],"slices":[],"owners":[]}`, "unknown field"},
		{"trailing data after the object", emptyPlanJSON + ` {"roles":[]}`, "trailing data"},
		{"a top-level null", `null`, "not a valid document"},
		{"an empty document", "   ", "empty document"},
	} {
		_, err := ParsePlan([]byte(tc.doc))
		if err == nil {
			t.Errorf("%s: ParsePlan accepted a broken document", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.lacks) {
			t.Errorf("%s: error %q lacks %q", tc.name, err, tc.lacks)
		}
	}
}
