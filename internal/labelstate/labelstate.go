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
// set as keeps, adds and removes over the machine-tracked labels — the
// six queue states and, since #1039, the tracker parent state. Labels
// outside that set are not part of the machine: Resolve ignores them in
// the input — non-state labels are the caller's property and are never
// kept, added or removed — and no Target field ever names one.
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
//     completed parent is un-completed and returns to tracking (#1039):
//     tracker rides alone and the done mark goes with the other queue
//     state labels. With its sub-issues all closed the completion mint in the
//     ladder re-affirms agent-done as the sole state label and the
//     tracker marker drops.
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
//  1. Tracked parent (#1039): the object is open, has at least one
//     direct sub-issue and one of them is open. Survivor among the six:
//     none — tracker rides alone, kept or added by the tracker arm, and
//     every queue state label present is a conflict to remove, whatever
//     combination it arrives in. This lane outranks all others: a
//     tracked parent is not queue work, so a live claim does not
//     survive it and neither does a stale done mark — a completed
//     parent with a reopened child returns to tracking instead of the
//     #922 demotion. A caller that never harvests sub-issue links
//     reports zero evidence and never reaches this lane.
//  2. agent-working present: a live claim. Survivor: agent-working, plus
//     needs-human when present beside it. A running session outranks all
//     bookkeeping: needs-triage beside it is stale (the session's own
//     handoff sets the next state), agent-ready and agent-blocked were
//     superseded by the claim, agent-done beside the claim is residue.
//  3. Parent completion evidence (#922): the object has at least one
//     direct sub-issue and none of them is open. Survivor: agent-done,
//     minted as the sole state label when the observed set is not empty
//     — an object without labels keeps the empty lane's no-op. A
//     completed parent outranks the bookkeeping it may still carry:
//     needs-triage, agent-ready, agent-blocked, stale needs-human and
//     done residue all fold into the one survivor. Rule 2 still outranks
//     it: a live claim never ends because its children did. Rule 1
//     overturns it when children open again — the object un-completes
//     back to tracking (#1039) — and a tracker marker on the completed
//     parent drops here, the mint re-affirming agent-done while the
//     tracker arm removes the served marker. A caller that cannot
//     harvest sub-issue links reports no evidence and this rule never
//     fires.
//  4. needs-triage present, with neither agent-ready nor needs-human
//     beside it (#989): undecided. Survivor: needs-triage, added when
//     absent. A triage flag is a human-facing reset that outranks the
//     machine-internal agent-blocked hold. The two queue flags outrank
//     the reset instead: an agent-ready beside it is the human's
//     explicit release to the queue and resolves to agent-ready alone
//     (rule 8), and a needs-human beside it stands — an escalation must
//     not be silently undone merely because needs-triage is also
//     present (rule 7). An evidence-justified hold is not lost by the
//     reset: once the human triages, the caller's blocked-by evidence
//     re-derives the hold.
//  5. agent-done present: done residue on an open object, read through
//     the sub-issue lens of #922. An open direct sub-issue never
//     reaches this lane — rule 1 has already returned the object to
//     tracking (#1039). Parked-review evidence (#929) keeps the done
//     mark standing: an open PR closing the object means the review is
//     in flight and its merge does the closing for real. Without
//     backing it stays reopen residue — the close row stamped the
//     provenance and the reopen row answered with needs-triage — so
//     survivor: needs-triage, added when absent (#764). A fully closed
//     sub-issue set never reaches this rule: rule 3 already minted the
//     done mark back.
//  6. agent-blocked present: a hold, resolved by blocked-by evidence.
//     With an open cited blocker the hold is justified — survivor:
//     agent-blocked, and agent-ready beside it is removed (the #902
//     rule: an open cited blocker keeps agent-blocked and removes
//     agent-ready). Without one the blocker landed or the hold went
//     stale — survivor: agent-ready, added when absent, so the released
//     item re-enters the queue. A needs-human flag beside the hold is
//     stale escalation bookkeeping and goes with the rest.
//  7. needs-human present: escalation stands — survivor: needs-human
//     alone. Beside agent-ready it outranks the queue flag, and beside
//     needs-triage it outranks the reset for the same reason (#989):
//     an escalated item parks for a human, and requeueing or resetting
//     it would silently undo the escalation.
//  8. agent-ready present: queued — survivor: agent-ready alone,
//     including beside a needs-triage reset (#989): the human's
//     explicit release outranks the stale undecided flag.
//  9. No state label present: no-op — an all-empty target.
//
// A closed object skips the ladder: the survivor is agent-done when
// present, otherwise nothing — removals only, never a mint, and
// needs-human goes with the actives (the closed-state rule of #764). A
// tracker marker rides the removals too: closed provenance is
// agent-done or nothing (#1039). An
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

// LabelTracker is the #1039 parent state: an open issue with at least
// one direct sub-issue and an open one among them is a tracker, not
// queue work. It is deliberately not one of the six queue states — it
// never enters StateLabels, so the mirror and the claim paths see none
// of it — but it is machine-tracked: Resolve keeps, adds and removes it
// through the same Target vocabulary as the six.
const LabelTracker Label = "tracker"

// LabelHumanVerification is the #1106 gate identity: a separate,
// non-drainable issue that carries a human's manual verification
// (listening, hardware, an account the agents do not have) is marked
// with it, and the drainer must never take such an issue for queue
// work — even when a queue-state label sits beside it through a triage
// slip. Like LabelTracker it is deliberately not one of the six queue
// states and never enters StateLabels, so the mirror and the claim
// paths see none of it; unlike the tracker it is not machine-tracked
// at all — SetOf filters it out like any caller-owned label, and
// nothing in this package mints, keeps, moves or removes the marker
// itself. The gate is the queue-side guards' property: their presence
// test treats it as a hard non-work signal. #1107 owns the gate's
// lifecycle transitions through ResolveGate below — needs-human riding
// a gate is that machine's verdict, not a slip to strip.
const LabelHumanVerification Label = "human-verification"

// LabelTeamMode is the #1132 team-mode opt-in: a human labels a queue
// issue with it to route the issue's next drain through the read-only
// team-plan scout instead of a work pass. Like LabelTracker it is
// deliberately not one of the six queue states and never enters
// StateLabels, and it is not machine-tracked — SetOf filters it out
// like any caller-owned label, and nothing here mints or keeps it. It
// is one-shot: the drain's team scout episode is its only machine
// consumer, and the episode strips it when it records whichever
// verdict, so the next drain reads the recorded outcome instead of
// re-scouting — a human re-applying it re-arms the scout.
const LabelTeamMode Label = "team-mode"

// LabelTeamIntegrate is the #1135 integration marker: a team tracker
// whose worker slices have all landed arms itself for the integrator
// pass — the queue guard relabels it agent-ready and team-integrate
// and strips the plain tracker parking, so the next drain can claim
// the parent, and the claim routes it through the integrator session
// (branch assembly, one PR) instead of a work pass. It is not one of
// the six queue states and never enters StateLabels, but unlike the
// scout's opt-in it IS machine-tracked: SetOf keeps it and Resolve's
// integrate lane carries it through every recompute — the armed
// parent keeps the claim state the guard left (agent-ready, or the
// working/needs-human state an in-flight or blocked integration
// kept) and never re-mints the tracker parking the arm removed, or
// the next pass would park the run the arm just armed. It outlives
// the run it arms: the label stays on after the integrator's PR
// opens, the processed marker of the run recorded on the issue.
const LabelTeamIntegrate Label = "team-integrate"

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
	// ACBlocked (#1040): the completion lane's acceptance gate could
	// not confirm the parent's criteria — an unchecked box with no
	// compliant (#N) mapping or a degraded one blocks the auto-close,
	// a mapped box whose children are not all confirmed closed does,
	// and a line demanding human verification parks until a human
	// checks it. The caller derives it from a body scan before
	// Resolve; the mint arm turns it into the park pair — agent-done
	// as the completed-evidence mark beside needs-human as the human
	// hold — instead of a bare mint, and the close stays off.
	ACBlocked bool
	// OpenGates (#1108): open human-verification gates among the
	// object's direct sub-issues. A gate is human work, never agent
	// work: it does not count as an open child — no #1039 tracker
	// lane, the parent is not blocked — but an open gate parks the
	// completion mint like ACBlocked (agent-done beside needs-human)
	// and holds the auto-close off until the gate closes. #1107's
	// ResolveGate runs the gate's own lifecycle; this field only makes
	// the gate legible to the parent's verdict, derived from the
	// sub-issue listing's row labels. A closed gate row is an
	// ordinary child and folds into the closed set.
	OpenGates int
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
// keeping only the machine-tracked labels — the six queue states,
// #1039's tracker and, since #1135, the team-integrate marker — so
// the result is a valid Resolve input; every other label is the
// caller's property and is filtered out here. #1106's
// human-verification gate and #1132's team-mode opt-in remain among
// the filtered: a gate is not a state the machine arbitrates and the
// opt-in is the claim read's routing signal, so their presence must
// reach the queue-side guards exactly as observed, never through
// Resolve.
func SetOf(names []string) Set {
	s := make(Set, len(names))
	for _, n := range names {
		if l := Label(n); IsStateLabel(l) || l == LabelTracker || l == LabelTeamIntegrate {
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
// removes a label outside the machine-tracked set — the six queue
// states, #1039's tracker and #1135's team-integrate marker; only
// Resolve populates the fields.
type Target struct {
	Keep   Set
	Add    Set
	Remove Set
}

// Resolve applies the machine to one object's observable state and
// returns the target label set. present is filtered to the
// machine-tracked labels — the six queue states, tracker and the
// team-integrate marker — before use and is not mutated; unknown or
// empty state values run the open rules.
func Resolve(state State, present Set, ev Evidence) Target {
	live := normalize(present)
	// #1039 parent: an open object with at least one direct sub-issue
	// and an open one among them. Unknown state values run the open
	// rules, so "open" here is anything but closed.
	integrated := live.Has(LabelTeamIntegrate)
	parent := state != StateClosed && ev.HasChildren && ev.OpenChildren > 0
	survivor := NewSet()
	if state == StateClosed {
		if live.Has(LabelAgentDone) {
			survivor.add(LabelAgentDone)
		}
	} else {
		switch {
		case parent && integrated:
			// #1135 integrate lane: the armed parent outranks the
			// plain #1039 parent lane — the guard's arm already
			// recorded its claim state, and the recompute must
			// preserve exactly that, not strip it back to bare
			// tracker. The ladder keeps an in-flight or held state
			// standing where it is observed (a claim, a block, a
			// needs-human hold each describe the live integration),
			// keeps a done mark riding an open integration PR the
			// way #929's parked-review evidence does, and re-arms
			// the ready claim the guard minted — including a
			// half-applied arm that landed its marker but lost the
			// relabel.
			if live.Has(LabelAgentWorking) {
				survivor.add(LabelAgentWorking)
			}
			if live.Has(LabelAgentBlocked) {
				survivor.add(LabelAgentBlocked)
			}
			if live.Has(LabelNeedsHuman) {
				survivor.add(LabelNeedsHuman)
			}
			if len(survivor) == 0 {
				if live.Has(LabelAgentDone) {
					survivor.add(LabelAgentDone)
				} else {
					survivor.add(LabelAgentReady)
				}
			}
		case parent:
			// The #1039 parent lane outranks every other open rule:
			// children are open, so the object tracks its sub-issues
			// and none of the six queue states belongs on it. The
			// six survivor set stays empty whatever combination is
			// present — a live claim and a stale done mark included
			// — and the tracker arm below carries the verdict.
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
			//
			// #1040 park: when the acceptance gate cannot confirm the
			// criteria, the mint grows the human-facing hold —
			// agent-done beside needs-human. A later pass whose boxes
			// read clean drops the hold and resumes the mint; a
			// reopened child returns through #1039's tracker lane,
			// which outranks this arm entirely.
			//
			// #1108 gate hold: an open human-verification gate among
			// the children parks the same pair. The gate is human
			// work, not agent work — the agent children reaching
			// done still mints agent-done, but the parent holds
			// needs-human until the gate closes, and the gate's own
			// lifecycle rides ResolveGate, never this arm.
			if len(live) > 0 {
				survivor.add(LabelAgentDone)
				if ev.ACBlocked || ev.OpenGates > 0 {
					survivor.add(LabelNeedsHuman)
				}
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
			// #1039 tracker lane has already decided — consistent
			// parent evidence never reaches this case — so this
			// needs-human demotion arm (#922) stands only behind
			// inconsistent zero-value evidence (open children with
			// HasChildren unset). Without open children, parked-review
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
	// #1039 tracker arm: a tracked parent keeps tracker when present
	// and adds it when the object carries labels — an unlabeled object
	// keeps the empty lane's no-op, as in the mint lane, and a caller
	// that skips label-free rows never sees the add. A closed object, or
	// an open non-parent riding a stale marker (children all closed —
	// the completion mint has already re-affirmed agent-done), drops it.
	// The closed lane keeps only agent-done as provenance, so tracker
	// never survives closed.
	//
	// #1135 integrate arm: the armed parent is past the plain tracker
	// — its arm stripped the parking so the drainer can claim it — and
	// the recompute must not re-mint what the claim would immediately
	// park on again: the marker wins the switch, the tracker parking
	// goes if a concurrent pass re-added it, and team-integrate itself
	// rides through untouched in Keep. Everywhere else the marker is
	// caller-observed state the arm never wrote on this shape — a
	// non-parent, a closed parent — and the existing lanes decide.
	switch {
	case parent && integrated:
		target.Keep.add(LabelTeamIntegrate)
		if live.Has(LabelTracker) {
			target.Remove.add(LabelTracker)
		}
	case parent && live.Has(LabelTracker):
		target.Keep.add(LabelTracker)
	case parent && len(live) > 0:
		target.Add.add(LabelTracker)
	case live.Has(LabelTracker):
		target.Remove.add(LabelTracker)
	}
	return target
}

// #1107 gate lifecycle: a gate moves through two phases the machine
// never gives the six — blocked while the work its body cites is
// still open, needs-human once that work has landed, and back to
// blocked when a recorded verification fails, the cited work reopened
// in the same breath. The machine is deliberately separate from
// Resolve: Resolve's present set never sees the gate (SetOf filters
// the marker like any caller-owned label) and the verdict speaks its
// own vocabulary, never the six-label Target.

// GateBlocker is one blocked-by citation on the gate body as the
// caller observed it. Number is the cited issue or pull request; Open
// reports it still open — the gate is genuinely blocked behind it, and
// a citation whose state could not be resolved at all reads the same
// fail-closed way; Landed reports it closed or merged — the work done;
// Reopenable reports it closed through completion, the flavor a
// failed verification may reopen (a merged pull request is landed
// code, not a reopen target).
type GateBlocker struct {
	Number     int
	Open       bool
	Landed     bool
	Reopenable bool
}

// GateEvidence carries the facts the caller harvested for one gate:
// Blockers are the body's blocked-by citations with their observed
// states, NeedsHuman reports needs-human currently present, Checklist
// reports the body already carrying the machine's rendered checklist
// section, and Failed reports a failed verification recorded in that
// section's Outcome slot. The caller reads the states and scans the
// body; the machine only arbitrates.
type GateEvidence struct {
	Blockers   []GateBlocker
	NeedsHuman bool
	Checklist  bool
	Failed     bool
}

// GatePhase is the phase a gate's verdict lands in.
type GatePhase string

const (
	// GateBlocked: an open blocker stands, or a failed verification
	// just sent the cited work back.
	GateBlocked GatePhase = "blocked"
	// GateNeedsHuman: the cited work landed; a human must verify.
	GateNeedsHuman GatePhase = "needs-human"
)

// GateTarget is the gate machine's verdict. Phase states where the
// gate stands. WantNeedsHuman reports needs-human belongs on the gate
// and WantChecklist that the body should carry the rendered checklist
// section — both false in the blocked phase, where a surviving
// checklist is left exactly as the human marked it. ReopenWork lists
// cited closed blockers the failed-verification lane must reopen and
// reset to needs-triage; empty when the recorded failure names no
// work of the machine's to reopen — the human files or spawns the
// follow-up and cites it from the gate body.
type GateTarget struct {
	Phase          GatePhase
	WantNeedsHuman bool
	WantChecklist  bool
	ReopenWork     []int
}

// ResolveGate applies the gate machine to one gate's observed facts
// and returns the verdict. It never consults or mutates its input and
// never mints, keeps or drops the gate marker itself — every verdict
// assumes the marker present. The branch order is the lifecycle's: an
// open blocker outranks a recorded failure, which outranks the
// needs-human phase itself.
func ResolveGate(ev GateEvidence) GateTarget {
	for _, bl := range ev.Blockers {
		if bl.Open {
			return GateTarget{Phase: GateBlocked}
		}
	}
	if ev.Failed {
		var redo []int
		for _, bl := range ev.Blockers {
			if bl.Reopenable {
				redo = append(redo, bl.Number)
			}
		}
		return GateTarget{Phase: GateBlocked, ReopenWork: redo}
	}
	landed := false
	for _, bl := range ev.Blockers {
		if bl.Landed {
			landed = true
		}
	}
	if landed || ev.NeedsHuman || ev.Checklist {
		return GateTarget{Phase: GateNeedsHuman, WantNeedsHuman: true, WantChecklist: true}
	}
	// An unwired gate — nothing cited, no needs-human, no checklist —
	// has started blocked and stays there: with nothing cited the
	// machine cannot see work land, and the verdict never runs ahead
	// of the body it follows.
	return GateTarget{Phase: GateBlocked}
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
		if IsStateLabel(l) || l == LabelTracker || l == LabelTeamIntegrate {
			live.add(l)
		}
	}
	return live
}
