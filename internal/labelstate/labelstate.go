// Package labelstate holds the queue's single authoritative label-state
// transition machine as pure functions: the rule that keeps the six queue
// state labels — needs-triage, agent-ready, agent-working, agent-blocked,
// agent-done and needs-human — mutually consistent. It is a pure port of
// the seeded enforce-label-state script
// (internal/queue/templates/enforce-label-state, decisions from #678,
// #764 and #899, reconciliation contract from #902): no gh, no
// filesystem, no environment. State in, target out, everything
// deterministic.
//
// Input is the observable state a reconciler can see: whether the object
// is open or closed, which state labels are present, and blocked-by
// evidence the caller computed (e.g. an issue cited as "blocked by #N"
// in the body whose blocker issue is open). Output is the target label
// set as keeps, adds and removes over the six labels. Labels outside the
// six are not part of the machine: Resolve ignores them in the input —
// non-state labels are the caller's property and are never kept, added
// or removed — and no Target field ever names one.
//
// Invariants carried forward from the seeded script:
//
//   - Single-active exclusivity: at most one active state label at a
//     time; the survivor set is a singleton, except for the one
//     sanctioned pairing below. Multi-active inputs are drift: a
//     reconciler cannot observe label events, so it cannot know which
//     label was set last, and the precedence ladder below resolves every
//     combination deterministically instead.
//   - needs-human keeps agent-working beside it (the script's decision
//     1): the blocked-session flag must not hide a still-running claim.
//   - A closed object keeps only agent-done among the state labels, as
//     provenance. Removals only: the machine never mints agent-done. In
//     fact the only labels Resolve can ever add are needs-triage (reopen
//     residue and undecided resets) and agent-ready (a released hold);
//     it never mints agent-working, agent-blocked or needs-human.
//   - agent-done on an open object is reopen residue: the close row
//     stamped it as provenance and the reopen row answered with
//     needs-triage, so Resolve normalizes it to needs-triage.
//   - Removals stay blind like the script's DELETE loop: the machine
//     never treats an absent label as an error. Target.Remove lists
//     exactly the state labels the observed set carries that must not
//     survive; the caller applying a target keeps the script's HTTP 404
//     tolerance, because the observed set can go stale between Resolve
//     and the removals it issues.
//
// Precedence ladder (open objects; the first rule whose condition holds
// decides — a total order, so every multi-active combination resolves
// deterministically):
//
//  1. agent-working present: a live claim. Survivor: agent-working, plus
//     needs-human when present beside it. A running session outranks all
//     bookkeeping: needs-triage beside it is stale (the session's own
//     handoff sets the next state), agent-ready and agent-blocked were
//     superseded by the claim, agent-done beside the claim is residue.
//  2. needs-triage or agent-done present: undecided, or reopen residue.
//     Survivor: needs-triage, added when absent. A triage flag is a
//     human-facing reset that outranks the machine-internal
//     agent-ready and agent-blocked states and a stale needs-human flag
//     (the reopen row evicts needs-human with the rest, and the seed's
//     reopen decision 2 makes needs-triage win over everything). An
//     evidence-justified hold is not lost by the reset: once the human
//     triages, the caller's blocked-by evidence re-derives the hold.
//  3. agent-blocked present: a hold, resolved by blocked-by evidence.
//     With an open cited blocker the hold is justified — survivor:
//     agent-blocked, and agent-ready beside it is removed (the #902
//     rule: an open cited blocker keeps agent-blocked and removes
//     agent-ready). Without one the blocker landed or the hold went
//     stale — survivor: agent-ready, added when absent, so the released
//     item re-enters the queue. A needs-human flag beside the hold is
//     stale escalation bookkeeping and goes with the rest.
//  4. needs-human present: escalation stands — survivor: needs-human
//     alone. Beside agent-ready it outranks the queue flag: an escalated
//     item parks for a human, and requeueing it would silently undo the
//     escalation.
//  5. agent-ready present: queued — survivor: agent-ready alone.
//  6. No state label present: no-op — an all-empty target.
//
// A closed object skips the ladder: the survivor is agent-done when
// present, otherwise nothing — removals only, never a mint, and
// needs-human goes with the actives (the closed-state rule of #764). An
// unknown or empty state value runs the open rules, mirroring the
// script's empty-LS_STATE fallback.
//
// Resolve does not mutate its input.
package labelstate

import "sort"

// Label is one of the six queue state labels.
type Label string

const (
	LabelNeedsTriage  Label = "needs-triage"
	LabelAgentReady   Label = "agent-ready"
	LabelAgentWorking Label = "agent-working"
	LabelAgentBlocked Label = "agent-blocked"
	LabelAgentDone    Label = "agent-done"
	LabelNeedsHuman   Label = "needs-human"
)

// StateLabels lists the six machine labels in canonical order.
var StateLabels = []Label{
	LabelNeedsTriage,
	LabelAgentReady,
	LabelAgentWorking,
	LabelAgentBlocked,
	LabelAgentDone,
	LabelNeedsHuman,
}

// IsStateLabel reports whether l is one of the six machine labels.
func IsStateLabel(l Label) bool {
	for _, s := range StateLabels {
		if l == s {
			return true
		}
	}
	return false
}

// State is the object state the input was observed in, exactly as
// GitHub reports it: StateOpen or StateClosed (a merged PR reports
// closed). Any other value — empty or unrecognized — runs the open
// rules, Resolve's documented fallback.
type State string

const (
	StateOpen   State = "open"
	StateClosed State = "closed"
)

// Evidence carries the blocked-by facts the caller computed from the
// object body: OpenBlocker is true when an issue cited as blocking the
// object is itself open.
type Evidence struct {
	OpenBlocker bool
}

// Set is a set of state labels.
type Set map[Label]struct{}

// NewSet builds a set from zero or more labels.
func NewSet(labels ...Label) Set {
	s := make(Set, len(labels))
	for _, l := range labels {
		s[l] = struct{}{}
	}
	return s
}

// SetOf builds a set from raw label names as observed on an object,
// keeping only the six state labels: non-state labels are the caller's
// property and are filtered out here, so the result is a valid Resolve
// input.
func SetOf(names []string) Set {
	s := make(Set, len(names))
	for _, n := range names {
		if l := Label(n); IsStateLabel(l) {
			s.add(l)
		}
	}
	return s
}

func (s Set) add(l Label) { s[l] = struct{}{} }

// Has reports whether the set contains l.
func (s Set) Has(l Label) bool {
	_, ok := s[l]
	return ok
}

// Names returns the set's labels sorted by name.
func (s Set) Names() []string {
	names := make([]string, 0, len(s))
	for l := range s {
		names = append(names, string(l))
	}
	sort.Strings(names)
	return names
}

// Target is the label-state machine's verdict for one object: the state
// labels to keep, the state labels absent from the input that must be
// set, and the state labels present in the input that must not survive.
// Keep and Remove together equal exactly the observed state labels, and
// Add is disjoint from both, naming only labels absent from the input;
// the applier keeps the script's 404 tolerance for labels that vanish
// between Resolve and application. The machine never keeps, adds or
// removes a label outside the six; only Resolve populates the fields.
type Target struct {
	Keep   Set
	Add    Set
	Remove Set
}

// Resolve applies the machine to one object's observable state and
// returns the target label set. present is filtered to the six state
// labels before use and is not mutated; unknown or empty state values
// run the open rules.
func Resolve(state State, present Set, ev Evidence) Target {
	live := normalize(present)
	survivor := NewSet()
	if state == StateClosed {
		if live.Has(LabelAgentDone) {
			survivor.add(LabelAgentDone)
		}
	} else {
		switch {
		case live.Has(LabelAgentWorking):
			survivor.add(LabelAgentWorking)
			if live.Has(LabelNeedsHuman) {
				survivor.add(LabelNeedsHuman)
			}
		case live.Has(LabelNeedsTriage), live.Has(LabelAgentDone):
			survivor.add(LabelNeedsTriage)
		case live.Has(LabelAgentBlocked):
			if ev.OpenBlocker {
				survivor.add(LabelAgentBlocked)
			} else {
				survivor.add(LabelAgentReady)
			}
		case live.Has(LabelNeedsHuman):
			survivor.add(LabelNeedsHuman)
		case live.Has(LabelAgentReady):
			survivor.add(LabelAgentReady)
		}
	}
	target := Target{Keep: NewSet(), Add: NewSet(), Remove: NewSet()}
	for _, l := range StateLabels {
		switch {
		case survivor.Has(l) && live.Has(l):
			target.Keep.add(l)
		case survivor.Has(l):
			target.Add.add(l)
		case live.Has(l):
			target.Remove.add(l)
		}
	}
	return target
}

// Apply folds one target into the object's full label set — state labels
// and the caller's non-state labels alike — and returns the new full set.
// It is the machine's pure statement of the script's removal semantics:
// removing an absent label is not an error but a silent no-op (the
// script's HTTP 404 path), and every label outside Target.Add and
// Target.Remove — non-state labels included — passes through untouched.
// Apply never consults or mutates its inputs.
func Apply(all Set, t Target) Set {
	out := make(Set, len(all))
	for l := range all {
		out.add(l)
	}
	for l := range t.Remove {
		delete(out, l) // absent label: the 404-tolerant no-op
	}
	for l := range t.Add {
		out.add(l)
	}
	return out
}

func normalize(present Set) Set {
	live := NewSet()
	for l := range present {
		if IsStateLabel(l) {
			live.add(l)
		}
	}
	return live
}
