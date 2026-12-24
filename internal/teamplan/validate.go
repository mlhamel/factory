package teamplan

import (
	"errors"
	"fmt"
	"strings"
)

// The rejection classes of Validate, one sentinel each so the later
// slices of the #1128 split can match them with errors.Is. The five
// the issue mandates — overlapping ownership without a frozen
// interface, a slice without declared ownership, a cyclic slice DAG,
// an integration order inconsistent with the DAG, and an unknown role —
// carry the names below as-is; the remaining classes are structural
// (dangling references or duplicates) that the same artifact cannot
// survive.
var (
	ErrOverlappingOwnership         = errors.New("overlapping ownership without a frozen interface")
	ErrSliceWithoutOwnership        = errors.New("slice without declared ownership")
	ErrCyclicSliceDAG               = errors.New("cyclic slice DAG")
	ErrIntegrationOrderInconsistent = errors.New("integration order inconsistent with the slice DAG")
	ErrUnknownRole                  = errors.New("unknown role")
	ErrNoRoles                      = errors.New("team plan without roles")
	ErrNoSlices                     = errors.New("team plan without slices")
	ErrSliceWithoutID               = errors.New("slice without id")
	ErrDuplicateSliceID             = errors.New("duplicate slice id")
	ErrUnknownSliceRef              = errors.New("unknown slice reference")
	ErrFrozenInterfaceBetweenArity  = errors.New("frozen interface between must name either zero or two slices")
)

// Validate rejects the invalid plan classes, in order: roles, slice
// structure, references, ownership overlaps, the DAG's acyclicity, and
// the integration order. Each error wraps one of the sentinels above
// with the offending slices and paths.
func (p Plan) Validate() error {
	c := p.clone()
	c.normalize()
	if err := c.validateRoles(); err != nil {
		return err
	}
	return c.validateSlices()
}

// validateRoles requires at least one role and only known role strings.
func (p Plan) validateRoles() error {
	if len(p.Roles) == 0 {
		return ErrNoRoles
	}
	for _, r := range p.Roles {
		if !isKnownRole(r.Role) {
			return fmt.Errorf("%w: %q (known roles: %s)", ErrUnknownRole, r.Role, strings.Join(knownRoles, ", "))
		}
	}
	return nil
}

func isKnownRole(role string) bool {
	for _, known := range knownRoles {
		if role == known {
			return true
		}
	}
	return false
}

// validateSlices walks the rest of the plan: structure, references,
// ownership overlaps, cycles, integration order.
func (p Plan) validateSlices() error {
	if len(p.Slices) == 0 {
		return ErrNoSlices
	}
	byID := make(map[string]Slice, len(p.Slices))
	for _, s := range p.Slices {
		if s.ID == "" {
			return fmt.Errorf("%w: slice titled %q", ErrSliceWithoutID, s.Title)
		}
		if _, ok := byID[s.ID]; ok {
			return fmt.Errorf("%w: %q", ErrDuplicateSliceID, s.ID)
		}
		byID[s.ID] = s
		if len(s.Owns) == 0 {
			return fmt.Errorf("%w: slice %q does not claim any file or module", ErrSliceWithoutOwnership, s.ID)
		}
		for _, own := range s.Owns {
			if own == "" {
				return fmt.Errorf("%w: slice %q claims an empty path", ErrSliceWithoutOwnership, s.ID)
			}
		}
	}
	for _, s := range p.Slices {
		for _, dep := range s.BlockedBy {
			if _, ok := byID[dep]; !ok {
				return fmt.Errorf("%w: slice %q is blocked by %q", ErrUnknownSliceRef, s.ID, dep)
			}
		}
	}
	for _, fi := range p.FrozenInterfaces {
		if len(fi.Between) != 0 && len(fi.Between) != 2 {
			return fmt.Errorf("%w: frozen interface at %q names %d slices", ErrFrozenInterfaceBetweenArity, fi.Boundary, len(fi.Between))
		}
		for _, id := range fi.Between {
			if _, ok := byID[id]; !ok {
				return fmt.Errorf("%w: frozen interface at %q names slice %q", ErrUnknownSliceRef, fi.Boundary, id)
			}
		}
	}
	if err := p.validateOverlaps(byID); err != nil {
		return err
	}
	if cycle, ok := p.findCycle(); ok {
		return fmt.Errorf("%w: %s", ErrCyclicSliceDAG, strings.Join(cycle, " -> "))
	}
	return p.validateIntegrationOrder(byID)
}

// validateOverlaps rejects ownership that two different slices claim
// where no frozen interface covers the boundary. Two claims overlap
// when one path equals the other or contains it (a slice owning a
// module overlaps a slice owning a file inside it); the overlap point
// is the deeper of the two paths.
func (p Plan) validateOverlaps(byID map[string]Slice) error {
	for i := range p.Slices {
		a := p.Slices[i]
		for j := i + 1; j < len(p.Slices); j++ {
			b := p.Slices[j]
			for _, ownsA := range a.Owns {
				for _, ownsB := range b.Owns {
					point, ok := overlapPoint(ownsA, ownsB)
					if !ok || coversBoundary(p.FrozenInterfaces, point, a.ID, b.ID) {
						continue
					}
					return fmt.Errorf("%w: slices %q and %q both claim %q", ErrOverlappingOwnership, a.ID, b.ID, point)
				}
			}
		}
	}
	return nil
}

// overlapPoint reports the shared path when one claim equals or
// contains the other (module claims swallow the files inside them).
func overlapPoint(a, b string) (string, bool) {
	switch {
	case a == b:
		return a, true
	case strings.HasPrefix(b, a+"/"):
		return b, true
	case strings.HasPrefix(a, b+"/"):
		return a, true
	default:
		return "", false
	}
}

// coversBoundary reports whether a frozen interface covers an overlap
// at point between slices idA and idB.
func coversBoundary(interfaces []FrozenInterface, point, idA, idB string) bool {
	for _, fi := range interfaces {
		if fi.Boundary != point && !strings.HasPrefix(point, fi.Boundary+"/") {
			continue
		}
		if len(fi.Between) == 0 || samePair(fi.Between, idA, idB) {
			return true
		}
	}
	return false
}

// samePair reports whether names is exactly the unordered pair idA, idB.
func samePair(names []string, idA, idB string) bool {
	if len(names) != 2 {
		return false
	}
	return (names[0] == idA && names[1] == idB) || (names[0] == idB && names[1] == idA)
}

// findCycle returns the first cycle the blocked-by DAG holds, as the
// chain of slice ids ending where it starts.
func (p Plan) findCycle() ([]string, bool) {
	deps := make(map[string][]string, len(p.Slices))
	for _, s := range p.Slices {
		deps[s.ID] = s.BlockedBy
	}
	var (
		color = make(map[string]int, len(p.Slices))
		stack []string
		found []string
	)
	const (
		white = iota
		gray
		black
	)
	var visit func(string) bool // true when a cycle was found
	visit = func(id string) bool {
		color[id] = gray
		stack = append(stack, id)
		for _, dep := range deps[id] {
			switch color[dep] {
			case gray:
				for start := len(stack) - 1; start >= 0; start-- {
					if stack[start] == dep {
						found = append(append([]string{}, stack[start:]...), dep)
						break
					}
				}
				return true
			case white:
				if visit(dep) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[id] = black
		return false
	}
	for _, s := range p.Slices {
		if color[s.ID] == white && visit(s.ID) {
			return found, true
		}
	}
	return nil, false
}

// validateIntegrationOrder requires every slice exactly once, in an
// order that never integrates a slice before the slices it is blocked
// by.
func (p Plan) validateIntegrationOrder(byID map[string]Slice) error {
	position := make(map[string]int, len(p.Slices))
	for index, id := range p.IntegrationOrder {
		if _, ok := byID[id]; !ok {
			return fmt.Errorf("%w: integration order names unknown slice %q", ErrUnknownSliceRef, id)
		}
		if _, seen := position[id]; seen {
			return fmt.Errorf("%w: slice %q appears more than once", ErrIntegrationOrderInconsistent, id)
		}
		position[id] = index
	}
	if len(position) != len(byID) {
		return fmt.Errorf("%w: %d of %d slices named", ErrIntegrationOrderInconsistent, len(position), len(byID))
	}
	for _, s := range p.Slices {
		for _, dep := range s.BlockedBy {
			if position[dep] > position[s.ID] {
				return fmt.Errorf("%w: slice %q integrates before %q, which it is blocked by",
					ErrIntegrationOrderInconsistent, s.ID, dep)
			}
		}
	}
	return nil
}
