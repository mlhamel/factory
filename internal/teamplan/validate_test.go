package teamplan

import (
	"errors"
	"strings"
	"testing"
)

// TestValidateRejectsNamedClasses walks one case per rejection class:
// the five the issue mandates, plus the structural sentinels. Each
// case starts from validPlan and mutates exactly one thing, so a
// failure points at the class that broke, not at a fixture.
func TestValidateRejectsNamedClasses(t *testing.T) {
	for _, tc := range []struct {
		name string
		mut  func(*Plan)
		want error
	}{
		{
			name: "overlapping ownership without a frozen interface",
			mut: func(p *Plan) {
				p.Slices[1].Owns = []string{"internal/one/fs.go"}
			},
			want: ErrOverlappingOwnership,
		},
		{
			name: "slice without declared ownership",
			mut: func(p *Plan) {
				p.Slices[1].Owns = nil
			},
			want: ErrSliceWithoutOwnership,
		},
		{
			name: "cyclic slice DAG",
			mut: func(p *Plan) {
				p.Slices[0].Owns = []string{"internal/one"}
				p.Slices[1].Owns = []string{"internal/two"}
				p.Slices[0].BlockedBy = []string{"slice-2"}
				p.Slices[1].BlockedBy = []string{"slice-1"}
				p.IntegrationOrder = nil
			},
			want: ErrCyclicSliceDAG,
		},
		{
			name: "integration order inconsistent with the slice DAG",
			mut: func(p *Plan) {
				p.Slices[1].BlockedBy = []string{"slice-1"}
				p.IntegrationOrder = []string{"slice-2", "slice-1"}
			},
			want: ErrIntegrationOrderInconsistent,
		},
		{
			name: "integration order missing a slice",
			mut: func(p *Plan) {
				p.IntegrationOrder = []string{"slice-1"}
			},
			want: ErrIntegrationOrderInconsistent,
		},
		{
			name: "integration order with an unknown slice",
			mut: func(p *Plan) {
				p.IntegrationOrder = []string{"slice-1", "slice-9"}
			},
			want: ErrUnknownSliceRef,
		},
		{
			name: "integration order with a repeated slice",
			mut: func(p *Plan) {
				p.IntegrationOrder = []string{"slice-1", "slice-1", "slice-2"}
			},
			want: ErrIntegrationOrderInconsistent,
		},
		{
			name: "slice with an empty ownership claim",
			mut: func(p *Plan) {
				p.Slices[1].Owns = []string{"internal/two", ""}
			},
			want: ErrSliceWithoutOwnership,
		},
		{
			name: "frozen interface between a single slice",
			mut: func(p *Plan) {
				p.FrozenInterfaces = []FrozenInterface{{
					Boundary: "shared",
					Between:  []string{"slice-1"},
					Contract: "half a pair is not a pair",
				}}
			},
			want: ErrFrozenInterfaceBetweenArity,
		},
		{
			name: "frozen interface between three slices",
			mut: func(p *Plan) {
				p.FrozenInterfaces = []FrozenInterface{{
					Boundary: "shared",
					Between:  []string{"slice-1", "slice-2", "slice-3"},
					Contract: "a crowd around one boundary",
				}}
			},
			want: ErrFrozenInterfaceBetweenArity,
		},
		{
			name: "trailing-slash ownership overlaps its module and stays rejected",
			mut: func(p *Plan) {
				p.Slices[1].Owns = []string{"internal/one/"}
			},
			want: ErrOverlappingOwnership,
		},
		{
			name: "unknown role",
			mut: func(p *Plan) {
				p.Roles = append(p.Roles, Role{Role: "intern", Agent: "x"})
			},
			want: ErrUnknownRole,
		},
		{
			name: "plan without roles",
			mut: func(p *Plan) {
				p.Roles = nil
			},
			want: ErrNoRoles,
		},
		{
			name: "plan without slices",
			mut: func(p *Plan) {
				p.Slices = nil
			},
			want: ErrNoSlices,
		},
		{
			name: "slice without id",
			mut: func(p *Plan) {
				p.Slices[1].ID = ""
			},
			want: ErrSliceWithoutID,
		},
		{
			name: "duplicate slice id",
			mut: func(p *Plan) {
				p.Slices[1].ID = "slice-1"
			},
			want: ErrDuplicateSliceID,
		},
		{
			name: "blocked by an unknown slice",
			mut: func(p *Plan) {
				p.Slices[0].BlockedBy = []string{"slice-9"}
			},
			want: ErrUnknownSliceRef,
		},
		{
			name: "frozen interface naming an unknown slice",
			mut: func(p *Plan) {
				p.FrozenInterfaces = []FrozenInterface{{
					Boundary: "internal/one",
					Between:  []string{"slice-1", "slice-9"},
					Contract: "the shared API",
				}}
			},
			want: ErrUnknownSliceRef,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := validPlan()
			tc.mut(&plan)
			err := plan.Validate()
			if err == nil {
				t.Fatalf("Validate accepted a plan the table wants rejected: %s", tc.name)
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("error class = %v, want %v (full: %v)", err, tc.want, err)
			}
		})
	}
}

// TestOverlapWithoutFrozenInterfaceIsRejected pins the concrete pair
// the rule exists for: two workers claiming the same file and a module
// above it, with no frozen interface anywhere.
func TestOverlapWithoutFrozenInterfaceIsRejected(t *testing.T) {
	plan := validPlan()
	plan.Slices[0].Owns = []string{"internal/one"}
	plan.Slices[1].Owns = []string{"internal/one/queue/drain.go", "internal/other"}
	err := plan.Validate()
	if !errors.Is(err, ErrOverlappingOwnership) {
		t.Fatalf("error class = %v, want %v", err, ErrOverlappingOwnership)
	}
	if !containsAll(err.Error(), "slice-1", "slice-2", "internal/one/queue/drain.go") {
		t.Errorf("error %q does not name both slices and the overlap point", err)
	}
}

// TestOverlappingOwnershipWithFrozenInterfaceValidates is the "unless
// an interface is frozen for that boundary" half of the rule: the same
// overlap, now covered, must validate.
func TestOverlappingOwnershipWithFrozenInterfaceValidates(t *testing.T) {
	plan := validPlan()
	plan.Slices[1].Owns = []string{"internal/one/fs.go"}
	plan.FrozenInterfaces = []FrozenInterface{{
		Boundary: "internal/one",
		Between:  []string{"slice-1", "slice-2"},
		Contract: "queue.Drain(ctx, job) (Result, error) is the frozen surface",
	}}
	if err := plan.Validate(); err != nil {
		t.Fatalf("Validate rejected a plan with the boundary frozen: %v", err)
	}
}

// TestFrozenInterfaceWithoutBetweenCoversAnyPair: an interface frozen
// for the boundary alone lets any two slices cross it.
func TestFrozenInterfaceWithoutBetweenCoversAnyPair(t *testing.T) {
	plan := validPlan()
	plan.Slices[1].Owns = []string{"internal/one/fs.go"}
	plan.FrozenInterfaces = []FrozenInterface{{
		Boundary: "internal/one/fs.go",
		Contract: "the frozen file contract",
	}}
	if err := plan.Validate(); err != nil {
		t.Fatalf("Validate rejected a boundary-wide frozen interface: %v", err)
	}
}

// TestFrozenInterfaceForADifferentPairDoesNotCover: frozen between
// slice-1 and slice-3, the slice-1/slice-2 overlap stays rejected.
func TestFrozenInterfaceForADifferentPairDoesNotCover(t *testing.T) {
	plan := validPlan()
	plan.Slices = append(plan.Slices, Slice{ID: "slice-3", Title: "Third", Owns: []string{"internal/three"}})
	plan.Slices[1].Owns = []string{"internal/one/fs.go"}
	plan.FrozenInterfaces = []FrozenInterface{{
		Boundary: "internal/one/fs.go",
		Between:  []string{"slice-1", "slice-3"},
		Contract: "frozen for someone else",
	}}
	plan.IntegrationOrder = []string{"slice-1", "slice-2", "slice-3"}
	err := plan.Validate()
	if !errors.Is(err, ErrOverlappingOwnership) {
		t.Fatalf("error class = %v, want %v", err, ErrOverlappingOwnership)
	}
}

// TestSelfOverlapNeedsNoFrozenInterface: one slice may claim nested
// paths of its own, and two sibling files never touch.
func TestSelfOverlapNeedsNoFrozenInterface(t *testing.T) {
	plan := validPlan()
	plan.Slices[0].Owns = []string{"internal/one", "internal/one/queue"}
	if err := plan.Validate(); err != nil {
		t.Fatalf("Validate rejected a slice owning nested paths of its own: %v", err)
	}
}

// TestSharedDependencyValidates: two slices blocked by the same third
// slice — the DFS must visit the shared dependency once, mark it
// black, and find no cycle.
func TestSharedDependencyValidates(t *testing.T) {
	plan := validPlan()
	plan.Slices = append(plan.Slices, Slice{ID: "slice-3", Title: "Shared dependency", Owns: []string{"internal/three"}})
	plan.Slices[0].BlockedBy = []string{"slice-3"}
	plan.Slices[1].BlockedBy = []string{"slice-3"}
	plan.IntegrationOrder = []string{"slice-3", "slice-1", "slice-2"}
	if err := plan.Validate(); err != nil {
		t.Fatalf("Validate rejected a DAG sharing one dependency: %v", err)
	}
}

// TestDuplicateBlockedByValidates: a slice blocked by the same slice
// twice — the duplicates fold onto their first occurrence, so the DAG,
// reference and integration-order checks see one entry (they re-check
// only the identical pair) and the gate accepts the plan.
func TestDuplicateBlockedByValidates(t *testing.T) {
	plan := validPlan()
	plan.Slices[1].BlockedBy = []string{"slice-1", "slice-1"}
	if err := plan.Validate(); err != nil {
		t.Fatalf("Validate rejected a slice naming one blocker twice: %v", err)
	}
}

// containsAll reports whether s carries every needle.
func containsAll(s string, needles ...string) bool {
	for _, n := range needles {
		if !strings.Contains(s, n) {
			return false
		}
	}
	return true
}
