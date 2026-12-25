// Package teamplan is the structured team mode plan artifact (#1128,
// split slice #1131): the roles (scout, planner-integrator, workers),
// the slices with their claimed file/module ownership and their
// Blocked-by DAG, the frozen interfaces that let two slices share a
// boundary, the integration order, the stop conditions, and the
// fallback-decision record (why team mode was declined, and the
// single-agent path chosen instead). Team mode is opt-in: a slice
// without a frozen interface never shares a boundary with another
// slice, and Validate rejects the artifact classes the later slices of
// the #1128 split act on.
//
// Package boundary only: parse + Validate + canonical marshal, no
// wiring into the queue, the drain prompt, or any label/state behavior.
package teamplan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
)

// The three roles a team plan may name. Anything else is an unknown
// role and the plan does not validate.
const (
	RoleScout             = "scout"
	RolePlannerIntegrator = "planner-integrator"
	RoleWorker            = "worker"
)

// knownRoles lists the roles in the order Validate reports them when a
// plan names something outside the set.
var knownRoles = []string{RoleScout, RolePlannerIntegrator, RoleWorker}

// Role is one team role assignment: which role the agent plays, and an
// optional free-form identifier (agent/session id) or note. The role
// string must be one of the Role* constants.
type Role struct {
	Role  string `json:"role"`
	Agent string `json:"agent"`
	Note  string `json:"note"`
}

// Slice is one implementation slice of the plan. Owns lists the file
// and module paths the slice claims; Acceptance lists the slice's own
// acceptance criteria; BlockedBy lists the slice ids this slice is
// blocked by. A slice may share a boundary with another slice only
// when a FrozenInterface covers it.
type Slice struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Owns       []string `json:"owns"`
	Acceptance []string `json:"acceptance"`
	BlockedBy  []string `json:"blocked_by"`
}

// FrozenInterface records an interface frozen at one boundary. Two
// slices whose ownership overlaps at path P may do so only when an
// interface frozen there covers the pair: Boundary names the path (P
// itself or a directory above P), and Between — when non-empty — names
// exactly the two overlapping slice ids. A FrozenInterface with no
// Between covers any pair crossing the boundary. Contract carries the
// frozen surface, e.g. the signatures or schema both sides code
// against.
type FrozenInterface struct {
	Boundary string   `json:"boundary"`
	Between  []string `json:"between"`
	Contract string   `json:"contract"`
}

// Plan is the whole team plan artifact as the #1128 slices exchange
// it: the roles, the slice DAG with ownership, the frozen interfaces,
// the integration order, and the stop conditions. Field order here is
// the canonical key order Marshal emits, which keeps round-trips
// byte-stable.
type Plan struct {
	Roles            []Role            `json:"roles"`
	Slices           []Slice           `json:"slices"`
	FrozenInterfaces []FrozenInterface `json:"frozen_interfaces"`
	IntegrationOrder []string          `json:"integration_order"`
	StopConditions   []string          `json:"stop_conditions"`
}

// ParsePlan parses a team plan artifact. It is strict: unknown JSON
// fields are rejected (a stale writer's typo must not validate as a
// silent gap) as is trailing data after the object.
func ParsePlan(data []byte) (Plan, error) {
	var plan Plan
	if err := decodeStrict(data, &plan); err != nil {
		return Plan{}, fmt.Errorf("parse team plan: %w", err)
	}
	plan.normalize()
	return plan, nil
}

// Marshal renders the plan canonically: fields always present in
// struct order, compact, no HTML escaping, so ParsePlan(Marshal(p))
// round-trips byte-stable. Two marshals of the same plan always
// produce the same bytes, and Marshal never mutates the plan it
// renders.
func (p Plan) Marshal() ([]byte, error) {
	c := p.clone()
	c.normalize()
	return encode(&c)
}

// clone deep-copies the two per-element slice fields normalize
// rewrites, so Marshal and Validate render and inspect copies and
// never write through to the caller's plan.
func (p Plan) clone() Plan {
	c := p
	c.Slices = append([]Slice(nil), p.Slices...)
	c.FrozenInterfaces = append([]FrozenInterface(nil), p.FrozenInterfaces...)
	return c
}

// decodeStrict decodes one JSON value into v, rejecting null and
// empty documents, unknown fields, and trailing data.
func decodeStrict(data []byte, v any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("empty document")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return errors.New("json null is not a valid document")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("unexpected trailing data after the JSON object")
	}
	return nil
}

// encode renders v as canonical bytes: no HTML escaping and no trailing
// newline, so authored artifacts compare byte-for-byte around a
// parse/marshal round trip.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// foldDuplicates folds a slice's blocked_by entries onto their first
// occurrence, order preserved. A dependency named twice blocks the
// same way once: the integration-order check would only re-witness the
// identical pair, and expansion renders one line per distinct blocker.
// The folded slice always gets its own backing array — normalize runs
// on clones whose element slices share the caller's backing arrays, so
// a write in place would mutate the plan Marshal renders.
func foldDuplicates(deps []string) []string {
	seen := make(map[string]struct{}, len(deps))
	folded := make([]string, 0, len(deps))
	for _, dep := range deps {
		if _, dup := seen[dep]; dup {
			continue
		}
		seen[dep] = struct{}{}
		folded = append(folded, dep)
	}
	return folded
}

// normalize fills absent slices with empty ones so a plan parsed from
// JSON and the same plan constructed in Go compare equal and marshal
// identically ([] not null, no omitted keys), canonicalizes the
// path claims with path.Clean, so a trailing slash or a ./ prefix
// cannot hide an overlap from Validate, and folds a slice's repeated
// blocked_by entries onto their first occurrence, so a dependency
// named twice cannot render as a second identical "Blocked by" line.
func (p *Plan) normalize() {
	if p.Roles == nil {
		p.Roles = []Role{}
	}
	if p.Slices == nil {
		p.Slices = []Slice{}
	}
	if p.FrozenInterfaces == nil {
		p.FrozenInterfaces = []FrozenInterface{}
	}
	if p.IntegrationOrder == nil {
		p.IntegrationOrder = []string{}
	}
	if p.StopConditions == nil {
		p.StopConditions = []string{}
	}
	for i := range p.Slices {
		s := &p.Slices[i]
		if s.Owns == nil {
			s.Owns = []string{}
		}
		for j, own := range s.Owns {
			if own != "" {
				s.Owns[j] = path.Clean(own)
			}
		}
		if s.Acceptance == nil {
			s.Acceptance = []string{}
		}
		if s.BlockedBy == nil {
			s.BlockedBy = []string{}
		}
		if folded := foldDuplicates(s.BlockedBy); len(folded) != len(s.BlockedBy) {
			s.BlockedBy = folded
		}
	}
	for i := range p.FrozenInterfaces {
		if p.FrozenInterfaces[i].Between == nil {
			p.FrozenInterfaces[i].Between = []string{}
		}
		if b := p.FrozenInterfaces[i].Boundary; b != "" {
			p.FrozenInterfaces[i].Boundary = path.Clean(b)
		}
	}
}
