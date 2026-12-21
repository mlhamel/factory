// Package labelstate holds the queue's single authoritative label-state
// transition machine as pure functions: the rule that keeps the six queue
// state labels — needs-triage, agent-ready, agent-working, agent-blocked,
// agent-done and needs-human — mutually consistent. It is a pure port of
// the enforce-label-state script (removed with #902,
// decisions from #678,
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
//     provenance. Removals stay blind; the machine mints agent-done in
//     exactly one place (#922): an open parent whose direct sub-issues
//     have all closed, evidenced by parent completion evidence. The
//     open-lane mints are needs-triage (reopen residue and undecided
//     resets), agent-ready (a released hold) and that one agent-done
//     lane; the machine never mints agent-working, agent-blocked, and
//     needs-human only as a demotion of a completed parent that an open
//     sub-issue un-completes.
//   - agent-done on an open object is reopen residue when the object
//     carries no open sub-issue and no parked-review backing (#929):
//     the close row stamped it as provenance and the reopen row
//     answered with needs-triage, so Resolve normalizes it to
//     needs-triage. Parked-review backing — an open PR carrying a
//     closing reference — keeps the done mark standing while the
//     review runs. With an open sub-issue the
//     completed parent is un-completed and demotes to needs-human
//     (#922); with its sub-issues all closed the completion mint in the
//     ladder re-affirms agent-done as the sole state label.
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
//  2. Parent completion evidence (#922): the object has at least one
//     direct sub-issue and none of them is open. Survivor: agent-done,
//     minted as the sole state label when the observed set is not empty
//     — an object without labels keeps the empty lane's no-op. A
//     completed parent outranks the bookkeeping it may still carry:
//     needs-triage, agent-ready, agent-blocked, stale needs-human and
//     done residue all fold into the one survivor. Rule 1 still outranks
//     it: a live claim never ends because its children did. A caller
//     that cannot harvest sub-issue links reports no evidence and this
//     rule never fires.
//  3. needs-triage present, with neither agent-ready nor needs-human
//     beside it (#989): undecided. Survivor: needs-triage, added when
//     absent. A triage flag is a human-facing reset that outranks the
//     machine-internal agent-blocked hold. The two queue flags outrank
//     the reset instead: an agent-ready beside it is the human's
//     explicit release to the queue and resolves to agent-ready alone
//     (rule 7), and a needs-human beside it stands — an escalation must
//     not be silently undone merely because needs-triage is also
//     present (rule 6). An evidence-justified hold is not lost by the
//     reset: once the human triages, the caller's blocked-by evidence
//     re-derives the hold.
//  4. agent-done present: done residue on an open object, read through
//     the sub-issue lens of #922. With an open direct sub-issue the
//     completed parent is no longer complete — survivor: needs-human,
//     because a human must decide the reopened work's next move.
//     Without one, parked-review evidence (#929) keeps the done mark
//     standing: an open PR closing the object means the review is in
//     flight and its merge does the closing for real. Without backing
//     it stays reopen residue — the close row stamped the
//     provenance and the reopen row answered with needs-triage — so
//     survivor: needs-triage, added when absent (#764). A fully closed
//     sub-issue set never reaches this rule: rule 2 already minted the
//     done mark back.
//  5. agent-blocked present: a hold, resolved by blocked-by evidence.
//     With an open cited blocker the hold is justified — survivor:
//     agent-blocked, and agent-ready beside it is removed (the #902
//     rule: an open cited blocker keeps agent-blocked and removes
//     agent-ready). Without one the blocker landed or the hold went
//     stale — survivor: agent-ready, added when absent, so the released
//     item re-enters the queue. A needs-human flag beside the hold is
//     stale escalation bookkeeping and goes with the rest.
//  6. needs-human present: escalation stands — survivor: needs-human
//     alone. Beside agent-ready it outranks the queue flag, and beside
//     needs-triage it outranks the reset for the same reason (#989):
//     an escalated item parks for a human, and requeueing or resetting
//     it would silently undo the escalation.
//  7. agent-ready present: queued — survivor: agent-ready alone,
//     including beside a needs-triage reset (#989): the human's
//     explicit release outranks the stale undecided flag.
//  8. No state label present: no-op — an all-empty target.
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

// Evidence carries the facts the caller harvested for one object:
// OpenBlocker records the blocked-by evidence computed from the object
// body — true when an issue cited as blocking the object is itself open
// — and HasChildren/OpenChildren carry the parent-completion evidence of
// #922, computed from the object's real sub-issue links: HasChildren is
// true when the object has at least one direct sub-issue, OpenChildren
// counts the open ones. A caller that never harvests sub-issues leaves
// both at their zero values, which keeps the parent lanes out of the
// machine's decisions.
type Evidence struct {
	OpenBlocker  bool
	HasChildren  bool
	OpenChildren int
	// ParkedReview (#929): an open issue backed by an open pull
	// request whose body carries a closing reference to it — the
	// parked lane keeps the done mark standing while the review
	// runs. The caller derives it from the PR listing it already
	// holds; the machine only arbitrates.
	ParkedReview bool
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
		case ev.HasChildren && ev.OpenChildren == 0:
			// #922 parent completion: the object has direct sub-issues
			// and none of them is open, so its work is done. Survivor:
			// agent-done as the sole state label — needs-triage,
			// agent-ready, agent-blocked, stale needs-human and done
			// residue all fold into it. The mint only applies to an
			// observed, labeled object: an unlabeled one keeps the
			// empty lane's no-op so a caller's blank evidence cannot
			// conjure labels out of nothing.
			if len(live) > 0 {
				survivor.add(LabelAgentDone)
			}
		case live.Has(LabelNeedsTriage) && !live.Has(LabelAgentReady) && !live.Has(LabelNeedsHuman):
			// Undecided reset: a human-facing flag that outranks the
			// machine-internal hold. The two queue flags outrank the
			// reset (#989): agent-ready beside it is the human's
			// explicit release and needs-human a standing escalation,
			// and neither may the reset silently undo — both fall
			// through to their own ladder lanes instead.
			survivor.add(LabelNeedsTriage)
		case live.Has(LabelAgentDone):
			// agent-done on an open object. With an open sub-issue the
			// completed parent is no longer complete (#922): a human
			// must decide the reopen's next move, so the demotion
			// survivor is needs-human. Without one, parked-review
			// evidence (#929) keeps the done mark standing — an open
			// pull request closing the object has its merge in flight,
			// and the merge does the closing for the closed lane to
			// stamp the provenance for real. Without backing it stays
			// the reopen residue of #764: the close row stamped the
			// provenance and the reopen row answered with needs-triage.
			if ev.OpenChildren > 0 {
				survivor.add(LabelNeedsHuman)
			} else if ev.ParkedReview {
				survivor.add(LabelAgentDone)
			} else {
				survivor.add(LabelNeedsTriage)
			}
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
