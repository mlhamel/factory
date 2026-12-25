package labelstate

import (
	"fmt"
	"reflect"
	"sort"
	"testing"
)

// setOf builds a set from raw label names, state labels or not, for tests
// that exercise sets carrying non-state labels.
func setOf(names ...string) Set {
	s := make(Set, len(names))
	for _, n := range names {
		s.add(Label(n))
	}
	return s
}

func sameSet(a, b Set) bool {
	return reflect.DeepEqual(a.Names(), b.Names())
}

func sameTarget(a, b Target) bool {
	return sameSet(a.Keep, b.Keep) && sameSet(a.Add, b.Add) && sameSet(a.Remove, b.Remove)
}

func targetNames(t Target) string {
	return fmt.Sprintf("keep=%v add=%v remove=%v", t.Keep.Names(), t.Add.Names(), t.Remove.Names())
}

// TestSeededTransitions walks the seeded script's transitions as snapshots:
// each case is one observable state a reconciler can see, named after the
// transition it carries forward.
func TestSeededTransitions(t *testing.T) {
	tests := []struct {
		name    string
		state   State
		present Set
		ev      Evidence
		want    Target
	}{
		// The empty label set is a no-op.
		{
			name:    "empty set on an open object is a no-op",
			state:   StateOpen,
			present: NewSet(),
			want:    Target{Keep: NewSet(), Add: NewSet(), Remove: NewSet()},
		},
		// Labeled events on the four live actives: the flag just set is the
		// single active and survives as-is.
		{
			name:    "labeled agent-ready keeps the queued flag",
			state:   StateOpen,
			present: NewSet(LabelAgentReady),
			want:    Target{Keep: NewSet(LabelAgentReady)},
		},
		{
			name:    "labeled agent-working keeps the live claim",
			state:   StateOpen,
			present: NewSet(LabelAgentWorking),
			want:    Target{Keep: NewSet(LabelAgentWorking)},
		},
		// agent-ready vs agent-blocked from blocked-by evidence.
		{
			name:    "hold with a landed blocker returns to agent-ready",
			state:   StateOpen,
			present: NewSet(LabelAgentBlocked),
			want:    Target{Add: NewSet(LabelAgentReady), Remove: NewSet(LabelAgentBlocked)},
		},
		{
			name:    "hold with an open cited blocker stays agent-blocked",
			state:   StateOpen,
			present: NewSet(LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelAgentBlocked)},
		},
		{
			name:    "open blocker over drifted hold+ready: hold wins, ready goes",
			state:   StateOpen,
			present: NewSet(LabelAgentReady, LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelAgentBlocked), Remove: NewSet(LabelAgentReady)},
		},
		{
			name:    "landed blocker over drifted hold+ready: ready is the only survivor",
			state:   StateOpen,
			present: NewSet(LabelAgentReady, LabelAgentBlocked),
			want:    Target{Keep: NewSet(LabelAgentReady), Remove: NewSet(LabelAgentBlocked)},
		},
		{
			name:    "open blocker without a hold flag never mints one",
			state:   StateOpen,
			present: NewSet(LabelAgentReady),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelAgentReady)},
		},
		// Triage flags.
		{
			name:    "labeled needs-triage keeps the undecided flag",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage),
			want:    Target{Keep: NewSet(LabelNeedsTriage)},
		},
		{
			name:    "a ready flag outranks the triage reset (#989)",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentReady),
			want:    Target{Keep: NewSet(LabelAgentReady), Remove: NewSet(LabelNeedsTriage)},
		},
		// #989: the pair in isolation, and with the higher-precedence
		// company a reset must not override.
		{
			name:    "the pair beside a live claim stays the claim",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentReady, LabelAgentWorking),
			want:    Target{Keep: NewSet(LabelAgentWorking), Remove: NewSet(LabelNeedsTriage, LabelAgentReady)},
		},
		{
			name:    "the pair beside completed-parent evidence mints agent-done",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentReady),
			ev:      Evidence{HasChildren: true},
			want:    Target{Add: NewSet(LabelAgentDone), Remove: NewSet(LabelNeedsTriage, LabelAgentReady)},
		},
		{
			name:    "the pair beside an open cited blocker keeps the hold",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentReady, LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelAgentBlocked), Remove: NewSet(LabelNeedsTriage, LabelAgentReady)},
		},
		{
			name:    "the pair beside an escalation keeps the escalation",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentReady, LabelNeedsHuman),
			want:    Target{Keep: NewSet(LabelNeedsHuman), Remove: NewSet(LabelNeedsTriage, LabelAgentReady)},
		},
		{
			name:    "triage reset outranks a hold, even an evidence-justified one",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelNeedsTriage), Remove: NewSet(LabelAgentBlocked)},
		},
		{
			name:    "stale triage beside a live claim goes with the rest",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentWorking),
			want:    Target{Keep: NewSet(LabelAgentWorking), Remove: NewSet(LabelNeedsTriage)},
		},
		// Reopen residue: agent-done on an open object.
		{
			name:    "agent-done on an open object is reopen residue going back to needs-triage",
			state:   StateOpen,
			present: NewSet(LabelAgentDone),
			want:    Target{Add: NewSet(LabelNeedsTriage), Remove: NewSet(LabelAgentDone)},
		},
		{
			name:    "parked review: a backing open PR keeps the done mark standing",
			state:   StateOpen,
			present: NewSet(LabelAgentDone),
			ev:      Evidence{ParkedReview: true},
			want:    Target{Keep: NewSet(LabelAgentDone)},
		},
		{
			name:    "an open sub-issue outranks the parked backing: back to tracking (#1039)",
			state:   StateOpen,
			present: NewSet(LabelAgentDone),
			ev:      Evidence{ParkedReview: true, HasChildren: true, OpenChildren: 1},
			want:    Target{Add: NewSet(LabelTracker), Remove: NewSet(LabelAgentDone)},
		},
		{
			name:    "triage reset outranks the parked backing: a human call wins",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentDone),
			ev:      Evidence{ParkedReview: true},
			want:    Target{Keep: NewSet(LabelNeedsTriage), Remove: NewSet(LabelAgentDone)},
		},
		{
			name:    "reopen residue beside stale ready and held flags: needs-triage evicts all",
			state:   StateOpen,
			present: NewSet(LabelAgentDone, LabelAgentReady, LabelAgentBlocked),
			want:    Target{Add: NewSet(LabelNeedsTriage), Remove: NewSet(LabelAgentDone, LabelAgentReady, LabelAgentBlocked)},
		},
		{
			name:    "reopen residue outranks a stale escalation flag",
			state:   StateOpen,
			present: NewSet(LabelAgentDone, LabelNeedsHuman),
			want:    Target{Add: NewSet(LabelNeedsTriage), Remove: NewSet(LabelAgentDone, LabelNeedsHuman)},
		},
		{
			name:    "agent-done residue beside a live claim stays residue",
			state:   StateOpen,
			present: NewSet(LabelAgentWorking, LabelAgentDone),
			want:    Target{Keep: NewSet(LabelAgentWorking), Remove: NewSet(LabelAgentDone)},
		},
		// #922 parent completion: the mint lane and the demotion lane,
		// both driven by sub-issue evidence.
		{
			name:    "a parent whose last sub-issue closed mints agent-done over triage",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage),
			ev:      Evidence{HasChildren: true},
			want:    Target{Add: NewSet(LabelAgentDone), Remove: NewSet(LabelNeedsTriage)},
		},
		{
			name:    "the completion mint folds ready, a hold and a stale escalation into agent-done",
			state:   StateOpen,
			present: NewSet(LabelAgentReady, LabelAgentBlocked, LabelNeedsHuman),
			ev:      Evidence{HasChildren: true},
			want:    Target{Add: NewSet(LabelAgentDone), Remove: NewSet(LabelAgentReady, LabelAgentBlocked, LabelNeedsHuman)},
		},
		{
			name:    "the completion mint keeps the done mark and drops the residue beside it",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentDone),
			ev:      Evidence{HasChildren: true},
			want:    Target{Keep: NewSet(LabelAgentDone), Remove: NewSet(LabelNeedsTriage)},
		},
		{
			name:    "an already-correct completed parent asks for no change",
			state:   StateOpen,
			present: NewSet(LabelAgentDone),
			ev:      Evidence{HasChildren: true},
			want:    Target{Keep: NewSet(LabelAgentDone)},
		},
		{
			name:    "a live claim outranks the parent-completion mint",
			state:   StateOpen,
			present: NewSet(LabelAgentWorking, LabelNeedsTriage),
			ev:      Evidence{HasChildren: true},
			want:    Target{Keep: NewSet(LabelAgentWorking), Remove: NewSet(LabelNeedsTriage)},
		},
		{
			name:    "the completion mint outranks a hold its closed children supersede",
			state:   StateOpen,
			present: NewSet(LabelAgentBlocked),
			ev:      Evidence{HasChildren: true},
			want:    Target{Add: NewSet(LabelAgentDone), Remove: NewSet(LabelAgentBlocked)},
		},
		{
			name:    "a fully closed sub-issue set mints nothing on an unlabeled object",
			state:   StateOpen,
			present: NewSet(),
			ev:      Evidence{HasChildren: true},
			want:    Target{Keep: NewSet(), Add: NewSet(), Remove: NewSet()},
		},
		{
			name:    "a reopened child un-completes the parent back to tracking (#1039)",
			state:   StateOpen,
			present: NewSet(LabelAgentDone),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Add: NewSet(LabelTracker), Remove: NewSet(LabelAgentDone)},
		},
		{
			name:    "a reopened parent tracks instead of a needs-human demotion (#1039)",
			state:   StateOpen,
			present: NewSet(LabelAgentDone, LabelNeedsHuman),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Add: NewSet(LabelTracker), Remove: NewSet(LabelAgentDone, LabelNeedsHuman)},
		},
		{
			name:    "a tracked parent keeps tracker alone: the queued flag is a conflict (#1039)",
			state:   StateOpen,
			present: NewSet(LabelTracker, LabelAgentReady),
			ev:      Evidence{HasChildren: true, OpenChildren: 2},
			want:    Target{Keep: NewSet(LabelTracker), Remove: NewSet(LabelAgentReady)},
		},
		{
			name:    "a working parent still tracks: the live claim is a conflict (#1039)",
			state:   StateOpen,
			present: NewSet(LabelTracker, LabelAgentWorking),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Keep: NewSet(LabelTracker), Remove: NewSet(LabelAgentWorking)},
		},
		{
			name:    "a tracked parent wears tracker beside a full queue-state pile (#1039)",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentWorking, LabelAgentBlocked, LabelAgentDone, LabelNeedsHuman, LabelTracker),
			ev:      Evidence{OpenBlocker: true, HasChildren: true, OpenChildren: 3},
			want:    Target{Keep: NewSet(LabelTracker), Remove: NewSet(LabelNeedsTriage, LabelAgentWorking, LabelAgentBlocked, LabelAgentDone, LabelNeedsHuman)},
		},
		{
			name:    "an unlabeled parent keeps the empty lane's no-op",
			state:   StateOpen,
			present: NewSet(),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Keep: NewSet(), Add: NewSet(), Remove: NewSet()},
		},
		{
			name:    "a closed parent drops tracker onto closed provenance (#1039)",
			state:   StateClosed,
			present: NewSet(LabelTracker, LabelAgentDone),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Keep: NewSet(LabelAgentDone), Remove: NewSet(LabelTracker)},
		},
		{
			name:    "a closed parent with only a tracker marker removes it (#1039)",
			state:   StateClosed,
			present: NewSet(LabelTracker),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Remove: NewSet(LabelTracker)},
		},
		{
			name:    "a completed parent swaps its tracker marker for the done mint (#922, #1039)",
			state:   StateOpen,
			present: NewSet(LabelTracker),
			ev:      Evidence{HasChildren: true, OpenChildren: 0},
			want:    Target{Add: NewSet(LabelAgentDone), Remove: NewSet(LabelTracker)},
		},
		{
			name:    "an unknown state value runs the open rules: a merged parent still tracks (#1039)",
			state:   State("merged"),
			present: NewSet(LabelAgentReady, LabelTracker),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Keep: NewSet(LabelTracker), Remove: NewSet(LabelAgentReady)},
		},
		{
			name:    "an undecided triage flag on a tracked parent is a conflict to remove (#1039)",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage, LabelAgentDone),
			ev:      Evidence{HasChildren: true, OpenChildren: 1},
			want:    Target{Add: NewSet(LabelTracker), Remove: NewSet(LabelNeedsTriage, LabelAgentDone)},
		},
		{
			name:    "closed keeps skipping the parent lanes",
			state:   StateClosed,
			present: NewSet(LabelNeedsTriage, LabelAgentDone),
			ev:      Evidence{HasChildren: true},
			want:    Target{Keep: NewSet(LabelAgentDone), Remove: NewSet(LabelNeedsTriage)},
		},
		// needs-human and decision 1's pairing.
		{
			name:    "needs-human alone parks without minting the claim",
			state:   StateOpen,
			present: NewSet(LabelNeedsHuman),
			want:    Target{Keep: NewSet(LabelNeedsHuman)},
		},
		{
			name:    "needs-human keeps the running claim beside it",
			state:   StateOpen,
			present: NewSet(LabelNeedsHuman, LabelAgentWorking),
			want:    Target{Keep: NewSet(LabelNeedsHuman, LabelAgentWorking)},
		},
		{
			name:    "needs-human outranks the ready flag",
			state:   StateOpen,
			present: NewSet(LabelNeedsHuman, LabelAgentReady),
			want:    Target{Keep: NewSet(LabelNeedsHuman), Remove: NewSet(LabelAgentReady)},
		},
		{
			name:    "needs-human outranks the triage reset (#989)",
			state:   StateOpen,
			present: NewSet(LabelNeedsHuman, LabelNeedsTriage),
			want:    Target{Keep: NewSet(LabelNeedsHuman), Remove: NewSet(LabelNeedsTriage)},
		},
		{
			name:    "needs-human beside an evidence-justified hold is stale bookkeeping",
			state:   StateOpen,
			present: NewSet(LabelNeedsHuman, LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelAgentBlocked), Remove: NewSet(LabelNeedsHuman)},
		},
		{
			name:    "needs-human beside a landed hold releases to agent-ready",
			state:   StateOpen,
			present: NewSet(LabelNeedsHuman, LabelAgentBlocked),
			want:    Target{Add: NewSet(LabelAgentReady), Remove: NewSet(LabelNeedsHuman, LabelAgentBlocked)},
		},
		{
			name:    "pairing survives triage and hold drift",
			state:   StateOpen,
			present: NewSet(LabelNeedsHuman, LabelAgentWorking, LabelNeedsTriage, LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelNeedsHuman, LabelAgentWorking), Remove: NewSet(LabelNeedsTriage, LabelAgentBlocked)},
		},
		// Closed objects: agent-done as provenance, removals only.
		{
			name:    "closed keeps agent-done as provenance",
			state:   StateClosed,
			present: NewSet(LabelAgentDone),
			want:    Target{Keep: NewSet(LabelAgentDone)},
		},
		{
			name:    "closed never mints agent-done",
			state:   StateClosed,
			present: NewSet(),
			want:    Target{Keep: NewSet(), Add: NewSet(), Remove: NewSet()},
		},
		{
			name:    "closed evicts the actives and the flag the drift carried (#664)",
			state:   StateClosed,
			present: NewSet(LabelNeedsHuman, LabelAgentDone),
			want:    Target{Keep: NewSet(LabelAgentDone), Remove: NewSet(LabelNeedsHuman)},
		},
		{
			name:    "closed evicts the live claim with its flag",
			state:   StateClosed,
			present: NewSet(LabelAgentWorking, LabelNeedsHuman),
			want:    Target{Remove: NewSet(LabelAgentWorking, LabelNeedsHuman)},
		},
		{
			name:    "closed skips the evidence ladder",
			state:   StateClosed,
			present: NewSet(LabelAgentReady, LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Remove: NewSet(LabelAgentReady, LabelAgentBlocked)},
		},
		{
			name:    "closed evicts an undecided triage flag",
			state:   StateClosed,
			present: NewSet(LabelNeedsTriage),
			want:    Target{Remove: NewSet(LabelNeedsTriage)},
		},
		// Unknown or empty state values run the open rules (the script's
		// state-blind fallback).
		{
			name:    "unknown state runs the open rules",
			state:   State("merged"),
			present: NewSet(LabelAgentReady),
			want:    Target{Keep: NewSet(LabelAgentReady)},
		},
		{
			name:    "empty state runs the open rules",
			state:   "",
			present: NewSet(LabelAgentBlocked),
			ev:      Evidence{OpenBlocker: true},
			want:    Target{Keep: NewSet(LabelAgentBlocked)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Resolve(tt.state, tt.present, tt.ev)
			if !sameTarget(got, tt.want) {
				t.Errorf("Resolve(%q, %v, %+v) = %s, want %s",
					tt.state, tt.present.Names(), tt.ev, targetNames(got), targetNames(tt.want))
			}
		})
	}
}

// TestExhaustiveCombos drives Resolve over every subset of the six labels
// crossed with the object states and a spread of evidence values covering
// the seeded blocker lane and the #922 parent lanes: the precedence
// ladder is a total order, so every multi-active combination must resolve
// deterministically under the machine's invariants.
func TestExhaustiveCombos(t *testing.T) {
	wireLabels := []string{
		"needs-triage", "agent-ready", "agent-working",
		"agent-blocked", "agent-done", "needs-human",
	}
	for mask := 0; mask < 1<<len(StateLabels); mask++ {
		present := NewSet()
		for i, l := range StateLabels {
			if mask&(1<<i) != 0 {
				present.add(l)
			}
		}
		t.Run(fmt.Sprintf("present=%v", present.Names()), func(t *testing.T) {
			for _, state := range []State{StateOpen, StateClosed, "merged", ""} {
				for _, ev := range []Evidence{
					{},
					{OpenBlocker: true},
					{HasChildren: true},
					{HasChildren: true, OpenChildren: 1},
					{OpenBlocker: true, HasChildren: true, OpenChildren: 2},
					{HasChildren: true, ACBlocked: true},
					{HasChildren: true, OpenGates: 1},
					{HasChildren: true, OpenGates: 2, ACBlocked: true},
					{HasChildren: true, OpenChildren: 1, OpenGates: 1},
				} {
					got := Resolve(state, present, ev)
					if again := Resolve(state, present, ev); !sameTarget(got, again) {
						t.Errorf("state=%q ev=%+v: not deterministic: %s vs %s",
							state, ev, targetNames(got), targetNames(again))
					}
					checkTargetInvariants(t, state, present, ev, got, wireLabels)

					// Non-state labels never enter the machine.
					noisy := make(Set, len(present)+2)
					for l := range present {
						noisy.add(l)
					}
					noisy.add("bug")
					noisy.add("priority:high")
					if withJunk := Resolve(state, noisy, ev); !sameTarget(withJunk, got) {
						t.Errorf("state=%q ev=%+v: junk labels changed the verdict: %s vs %s",
							state, ev, targetNames(withJunk), targetNames(got))
					}

					// The empty state set is a no-op.
					if mask == 0 && !sameTarget(got, Target{Keep: NewSet(), Add: NewSet(), Remove: NewSet()}) {
						t.Errorf("state=%q ev=%+v: empty set must be a no-op, got %s",
							state, ev, targetNames(got))
					}
				}
			}
		})
	}
}

func checkTargetInvariants(t *testing.T, state State, present Set, ev Evidence, got Target, wireLabels []string) {
	t.Helper()
	ctx := fmt.Sprintf("state=%q ev=%+v present=%v", state, ev, present.Names())
	// Keep∪Add∪Remove partition the observed set: Keep and Remove track
	// exactly what was observed, Add exactly what was not.
	for _, wire := range wireLabels {
		l := Label(wire)
		hits := 0
		for _, has := range []bool{got.Keep.Has(l), got.Add.Has(l), got.Remove.Has(l)} {
			if has {
				hits++
			}
		}
		if hits > 1 {
			t.Errorf("%s: %s named in more than one field of %s", ctx, wire, targetNames(got))
		}
		observed := present.Has(l)
		if !observed && (got.Keep.Has(l) || got.Remove.Has(l)) {
			t.Errorf("%s: %s not observed but named in %s", ctx, wire, targetNames(got))
		}
		if observed && hits == 0 {
			t.Errorf("%s: observed %s dropped from %s", ctx, wire, targetNames(got))
		}
	}
	// The survivor set (Keep∪Add) is empty, a singleton, or the one
	// sanctioned needs-human+agent-working pairing.
	var survivor []Label
	for _, l := range StateLabels {
		if got.Keep.Has(l) || got.Add.Has(l) {
			survivor = append(survivor, l)
		}
	}
	switch {
	case state == StateClosed:
		if len(survivor) > 1 {
			t.Errorf("%s: closed survivor must be empty or {agent-done}, got %v", ctx, survivor)
		}
		for _, l := range survivor {
			if l != LabelAgentDone {
				t.Errorf("%s: closed survivor may only be agent-done, got %v", ctx, survivor)
			}
		}
		if len(got.Add) > 0 {
			t.Errorf("%s: closed never mints a label, got add=%v", ctx, got.Add.Names())
		}
	case len(survivor) > 1:
		// The two sanctioned pairs: the live claim beside its flag —
		// the #989 escalation — and the #1040/#1108 park pair, the
		// completed-evidence mark beside its human hold.
		pair := NewSet(survivor...)
		if len(survivor) != 2 ||
			(!sameSet(pair, NewSet(LabelNeedsHuman, LabelAgentWorking)) &&
				!sameSet(pair, NewSet(LabelNeedsHuman, LabelAgentDone))) {
			t.Errorf("%s: open survivor must be a singleton or a sanctioned pair, got %v", ctx, survivor)
		}
	}
	// The machine mints needs-triage and agent-ready on the seeded open
	// lanes; #922 adds agent-done (a completed parent whose sub-issues
	// all closed); #1039 adds tracker (a tracked parent). The needs-human
	// mint of a reopened completed parent stands only behind the tracker
	// lane — consistent parent evidence never reaches it.
	for l := range got.Add {
		switch l {
		case LabelNeedsTriage, LabelAgentReady:
			// The seeded open-lane mints stand unchanged.
		case LabelTracker:
			if state == StateClosed || !ev.HasChildren || ev.OpenChildren == 0 || len(present) == 0 {
				t.Errorf("%s: machine must not mint %s outside a tracked parent, got add=%v", ctx, l, got.Add.Names())
			}
		case LabelAgentDone:
			if state == StateClosed || !ev.HasChildren || ev.OpenChildren != 0 {
				t.Errorf("%s: machine must not mint %s without a fully closed sub-issue set, got add=%v", ctx, l, got.Add.Names())
			}
		case LabelNeedsHuman:
			// #1039: behind an open sub-issue — the demotion of a
			// reopened completed parent's residue. #1040/#1108: the
			// park pair mints it beside agent-done when the
			// acceptance gate blocked or a human-verification gate
			// is open, with every sub-issue closed.
			if state == StateClosed || (ev.OpenChildren == 0 && ev.OpenGates == 0 && !ev.ACBlocked) {
				t.Errorf("%s: machine must not mint %s outside an open sub-issue or a park hold, got add=%v", ctx, l, got.Add.Names())
			}
		default:
			t.Errorf("%s: machine must not mint %s, got add=%v", ctx, l, got.Add.Names())
		}
	}
	// #1039 tracker parity: a tracked parent keeps or adds tracker —
	// exactly one, Keep implying observed and Add implying absent — and
	// nothing else carries tracker forward; a present tracker outside a
	// tracked parent (closed object, completed parent, childless object)
	// is a removal and only that.
	isParent := state != StateClosed && ev.HasChildren && ev.OpenChildren > 0 && len(present) > 0
	switch {
	case isParent && present.Has(LabelTracker):
		if got.Add.Has(LabelTracker) || got.Remove.Has(LabelTracker) {
			t.Errorf("%s: tracked parent must keep tracker, got %s", ctx, targetNames(got))
		}
	case isParent:
		if got.Keep.Has(LabelTracker) || got.Remove.Has(LabelTracker) {
			t.Errorf("%s: tracked parent must add tracker, got %s", ctx, targetNames(got))
		}
	case present.Has(LabelTracker):
		if got.Keep.Has(LabelTracker) || got.Add.Has(LabelTracker) {
			t.Errorf("%s: tracker outside a tracked parent must be removed, got %s", ctx, targetNames(got))
		}
	}
}

// TestApply pins the machine's pure statement of the script's removal
// semantics: blind removals, absent labels are no-ops, non-state labels
// untouched.
func TestApply(t *testing.T) {
	tests := []struct {
		name   string
		all    Set
		target Target
		want   Set
	}{
		{
			name:   "removing an absent label is a silent no-op, not an error",
			all:    setOf("bug"),
			target: Target{Remove: NewSet(LabelAgentReady)},
			want:   setOf("bug"),
		},
		{
			name:   "removing a present label drops it",
			all:    setOf("bug", "agent-ready", "needs-triage"),
			target: Target{Remove: NewSet(LabelNeedsTriage)},
			want:   setOf("bug", "agent-ready"),
		},
		{
			name:   "adding an absent label sets it",
			all:    setOf("agent-ready"),
			target: Target{Add: NewSet(LabelNeedsTriage)},
			want:   setOf("agent-ready", "needs-triage"),
		},
		{
			name:   "adding a present label is idempotent",
			all:    setOf("needs-triage"),
			target: Target{Add: NewSet(LabelNeedsTriage)},
			want:   setOf("needs-triage"),
		},
		{
			name:   "keeping a present label leaves it in place",
			all:    setOf("agent-working", "needs-human"),
			target: Target{Keep: NewSet(LabelAgentWorking, LabelNeedsHuman)},
			want:   setOf("agent-working", "needs-human"),
		},
		{
			name:   "non-state labels pass through untouched",
			all:    setOf("bug", "priority:high", "needs-triage"),
			target: Target{Remove: NewSet(LabelNeedsTriage), Add: NewSet(LabelAgentReady)},
			want:   setOf("bug", "priority:high", "agent-ready"),
		},
		{
			name:   "zero target is a copy",
			all:    setOf("bug", "agent-ready"),
			target: Target{},
			want:   setOf("bug", "agent-ready"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Apply(tt.all, tt.target)
			if !sameSet(got, tt.want) {
				t.Errorf("Apply(%v, %+v) = %v, want %v",
					tt.all.Names(), tt.target, got.Names(), tt.want.Names())
			}
		})
	}
}

// TestResolveThenApply composes the machine end to end on one drifted
// object, the way a reconciler would.
func TestResolveThenApply(t *testing.T) {
	all := setOf("bug", "agent-ready", "agent-blocked")
	target := Resolve(StateOpen, SetOf(all.Names()), Evidence{})
	got := Apply(all, target)
	want := setOf("bug", "agent-ready")
	if !sameSet(got, want) {
		t.Errorf("Resolve{%s} applied to %v = %v, want %v",
			targetNames(target), all.Names(), got.Names(), want.Names())
	}
}

func TestSetOf(t *testing.T) {
	tests := []struct {
		name  string
		names []string
		want  Set
	}{
		{name: "filters non-state labels out", names: []string{"bug", "agent-ready", "priority:high", "needs-triage"}, want: NewSet(LabelAgentReady, LabelNeedsTriage)},
		// #1067: provenance labels are the machine's most prominent
		// non-state passengers — a colon-prefixed spelling that rhymes
		// with no state name, and SetOf must still not take the bait.
		{name: "drops provenance labels alone", names: []string{"agent:factory", "model:glm-5.3-flash"}, want: NewSet()},
		{name: "drops provenance beside state labels", names: []string{"agent:factory", "agent-ready", "model:glm-5.3-flash", "needs-triage"}, want: NewSet(LabelAgentReady, LabelNeedsTriage)},
		{name: "empty list gives an empty set", names: []string{}, want: NewSet()},
		{name: "nil list gives an empty set", names: nil, want: NewSet()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SetOf(tt.names)
			if !sameSet(got, tt.want) {
				t.Errorf("SetOf(%q) = %v, want %v", tt.names, got.Names(), tt.want.Names())
			}
		})
	}
}

// #1106: the human-verification gate is an identity, not a state. It
// must sit exactly where LabelTracker sits — outside the six
// StateLabels — but unlike the tracker it is not machine-tracked: no
// Resolve vocabulary, no mirror participation, SetOf drops it so the
// presence the queue-side guards test against is the raw observed
// label.
func TestLabelHumanVerificationIdentity(t *testing.T) {
	if LabelHumanVerification == "" {
		t.Fatal("LabelHumanVerification must carry its label string")
	}
	if IsStateLabel(LabelHumanVerification) {
		t.Errorf("LabelHumanVerification must not be a state label, like LabelTracker")
	}
	for _, l := range StateLabels {
		if l == LabelHumanVerification {
			t.Errorf("StateLabels must not list the gate marker")
		}
	}
	got := SetOf([]string{"bug", string(LabelHumanVerification), "agent-ready"})
	want := NewSet(LabelAgentReady)
	if !sameSet(got, want) {
		t.Errorf("SetOf with the gate marker = %v, want it filtered out (%v)", got.Names(), want.Names())
	}
	// Resolve never trades in the gate: through the machine vocabulary
	// it is just another non-state label beside the observed states.
	target := Resolve(StateOpen, NewSet(LabelAgentReady), Evidence{})
	if target.Add.Has(LabelHumanVerification) || target.Remove.Has(LabelHumanVerification) || target.Keep.Has(LabelHumanVerification) {
		t.Errorf("Resolve must leave the gate out of its Target entirely (%v)", targetNames(target))
	}
}

// TestProvenanceNotStateClassified pins the #1067 provenance seam in
// the classifier's own package, on the literal wire names a session
// mints: `agent:<runner>` and `model:<canonical>` are cargo the machine
// carries, not state it reads — IsStateLabel refuses them, SetOf
// filters them, Resolve's verdict never names them in any arm, and the
// apply leaves them exactly where they stood. If a relabel diff ever
// enumerated the full label set instead of the state diff, the apply
// below is where the loss would show first.
func TestProvenanceNotStateClassified(t *testing.T) {
	prov := []string{"agent:factory", "model:glm-5.3-flash"}
	for _, name := range prov {
		if IsStateLabel(Label(name)) {
			t.Errorf("IsStateLabel(%q) = true, want false — provenance is not state", name)
		}
	}
	if got := SetOf(prov); len(got) != 0 {
		t.Errorf("SetOf(%q) = %v, want empty", prov, got.Names())
	}

	live := setOf(append(append(prov, "agent-working"), "bug")...)
	target := Resolve(StateOpen, live, Evidence{})
	for arm, names := range map[string][]string{
		"keep":   target.Keep.Names(),
		"add":    target.Add.Names(),
		"remove": target.Remove.Names(),
	} {
		for _, name := range names {
			for _, p := range prov {
				if name == p {
					t.Errorf("Resolve's %s arm carries provenance label %q", arm, p)
				}
			}
		}
	}

	after := Apply(live, target)
	for _, p := range prov {
		if !after.Has(Label(p)) {
			t.Errorf("Apply dropped provenance label %q: %v", p, after.Names())
		}
	}
}

// TestWireNames pins the exact spellings the machine shares with GitHub's
// REST labels and the seeded script's STATE_LABELS list.
func TestWireNames(t *testing.T) {
	want := []string{
		"needs-triage", "agent-ready", "agent-working",
		"agent-blocked", "agent-done", "needs-human",
	}
	var got []string
	for _, l := range StateLabels {
		got = append(got, string(l))
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StateLabels = %v, want %v", got, want)
	}
	if StateOpen != State("open") || StateClosed != State("closed") {
		t.Errorf("state constants drifted: %q %q", StateOpen, StateClosed)
	}
}

// TestResolveDoesNotMutateInput guards the machine's purity: Resolve
// never touches the set it is given.
func TestResolveDoesNotMutateInput(t *testing.T) {
	inputs := []struct {
		name    string
		present Set
	}{
		{
			name:    "ladder survivor",
			present: NewSet(LabelAgentWorking, LabelNeedsHuman),
		},
		{
			name:    "evidence hold",
			present: NewSet(LabelAgentBlocked, LabelNeedsTriage, LabelNeedsHuman),
		},
	}
	for _, tt := range inputs {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.present.Names()
			Resolve(StateOpen, tt.present, Evidence{OpenBlocker: true})
			if after := tt.present.Names(); !reflect.DeepEqual(before, after) {
				t.Errorf("Resolve mutated its input: %v -> %v", before, after)
			}
		})
	}
}

// TestApplyDoesNotMutateInput guards Apply's copy semantics: the input
// set and the target keep their exact contents, and mutating the result
// never leaks into the input.
func TestApplyDoesNotMutateInput(t *testing.T) {
	all := setOf("bug", "agent-ready", "agent-blocked")
	target := Target{
		Remove: NewSet(LabelAgentBlocked),
		Add:    NewSet(LabelNeedsTriage),
	}
	allBefore := all.Names()
	targetBefore := targetNames(target)
	got := Apply(all, target)
	if after := all.Names(); !reflect.DeepEqual(allBefore, after) {
		t.Errorf("Apply mutated its input set: %v -> %v", allBefore, after)
	}
	if after := targetNames(target); !reflect.DeepEqual(targetBefore, after) {
		t.Errorf("Apply mutated its target: %s -> %s", targetBefore, after)
	}
	got.add(LabelNeedsHuman) // results are copies, never the input
	if after := all.Names(); !reflect.DeepEqual(allBefore, after) {
		t.Errorf("Apply returned an aliased set: result mutation changed %v -> %v", allBefore, after)
	}
}

// #1107: the gate lifecycle machine is its own arbiter — ResolveGate
// turns the harvested facts (cited blocker states, needs-human, the
// checklist section, a recorded failed verdict) into the phase the
// gate must sit in, never consulting and never minting the gate
// marker itself. The table walks the lifecycle's branch order: an
// open blocker outranks a recorded failure, the failure outranks the
// needs-human phase, and an unwired fresh gate stays blocked because
// the verdict never runs ahead of the body it follows.
func TestResolveGateLifecycle(t *testing.T) {
	landed := GateBlocker{Number: 44, Landed: true, Reopenable: true}
	merged := GateBlocker{Number: 45, Landed: true}
	open := GateBlocker{Number: 46, Open: true}
	cases := []struct {
		name string
		ev   GateEvidence
		want GateTarget
	}{
		{
			name: "fresh unwired gate stays blocked",
			ev:   GateEvidence{},
			want: GateTarget{Phase: GateBlocked},
		},
		{
			name: "open cited blocker blocks",
			ev:   GateEvidence{Blockers: []GateBlocker{landed, open}},
			want: GateTarget{Phase: GateBlocked},
		},
		{
			name: "open blocker outranks a recorded failure",
			ev:   GateEvidence{Blockers: []GateBlocker{landed, open}, Failed: true, NeedsHuman: true, Checklist: true},
			want: GateTarget{Phase: GateBlocked},
		},
		{
			name: "failed verification reopens cited closed work",
			ev:   GateEvidence{Blockers: []GateBlocker{landed, merged}, Failed: true},
			want: GateTarget{Phase: GateBlocked, ReopenWork: []int{44}},
		},
		{
			name: "failed with only merged citations reopens nothing",
			ev:   GateEvidence{Blockers: []GateBlocker{merged}, Failed: true},
			want: GateTarget{Phase: GateBlocked},
		},
		{
			name: "failed on an unwired gate reopens nothing",
			ev:   GateEvidence{Failed: true},
			want: GateTarget{Phase: GateBlocked},
		},
		{
			name: "landed citations move the gate to needs-human",
			ev:   GateEvidence{Blockers: []GateBlocker{landed}},
			want: GateTarget{Phase: GateNeedsHuman, WantNeedsHuman: true, WantChecklist: true},
		},
		{
			name: "merged alone also reads landed",
			ev:   GateEvidence{Blockers: []GateBlocker{merged}},
			want: GateTarget{Phase: GateNeedsHuman, WantNeedsHuman: true, WantChecklist: true},
		},
		{
			name: "needs-human already wired without citations",
			ev:   GateEvidence{NeedsHuman: true},
			want: GateTarget{Phase: GateNeedsHuman, WantNeedsHuman: true, WantChecklist: true},
		},
		{
			name: "checklist already rendered without citations",
			ev:   GateEvidence{Checklist: true},
			want: GateTarget{Phase: GateNeedsHuman, WantNeedsHuman: true, WantChecklist: true},
		},
		{
			name: "failed verdict never lands in needs-human",
			ev:   GateEvidence{Blockers: []GateBlocker{landed}, Failed: true, NeedsHuman: true},
			want: GateTarget{Phase: GateBlocked, ReopenWork: []int{44}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveGate(tc.ev)
			if got.Phase != tc.want.Phase {
				t.Errorf("ResolveGate(%+v).Phase = %q, want %q", tc.ev, got.Phase, tc.want.Phase)
			}
			if got.WantNeedsHuman != tc.want.WantNeedsHuman || got.WantChecklist != tc.want.WantChecklist {
				t.Errorf("ResolveGate(%+v) flags = (needs-human %v, checklist %v), want (%v, %v)",
					tc.ev, got.WantNeedsHuman, got.WantChecklist, tc.want.WantNeedsHuman, tc.want.WantChecklist)
			}
			if !reflect.DeepEqual(got.ReopenWork, tc.want.ReopenWork) {
				t.Errorf("ResolveGate(%+v).ReopenWork = %v, want %v", tc.ev, got.ReopenWork, tc.want.ReopenWork)
			}
			if len(tc.ev.Blockers) > 0 && tc.ev.Failed {
				for _, bl := range tc.ev.Blockers {
					if bl.Landed && !bl.Reopenable {
						for _, n := range got.ReopenWork {
							if n == bl.Number {
								t.Errorf("ResolveGate(%+v) reopens merged #%d — merged code is not a reopen target", tc.ev, n)
							}
						}
					}
				}
			}
		})
	}
}

// #1107, drainable-by-construction: the gate machine's vocabulary has
// no agent-ready in it at all — no verdict may mint, keep or demand a
// drainable state label, and the phases it can name are only the two
// the lifecycle owns. The queue-side claim gate is what refuses to
// drain a gate-marked issue; this pin makes sure the machine itself
// never even suggests the label.
func TestResolveGateNeverDrains(t *testing.T) {
	for _, ev := range []GateEvidence{
		{},
		{Blockers: []GateBlocker{{Number: 46, Open: true}}},
		{Blockers: []GateBlocker{{Number: 44, Landed: true, Reopenable: true}}},
		{Blockers: []GateBlocker{{Number: 45, Landed: true}}, Failed: true},
		{NeedsHuman: true, Checklist: true},
	} {
		got := ResolveGate(ev)
		if got.Phase != GateBlocked && got.Phase != GateNeedsHuman {
			t.Errorf("ResolveGate(%+v) left the lifecycle vocabulary: phase %q", ev, got.Phase)
		}
		// The drainable state and the gate marker are never a phase;
		// the needs-human phase legitimately shares the label's name
		// because its verdict wants exactly that label.
		for _, forbidden := range []string{string(LabelAgentReady), string(LabelHumanVerification)} {
			if string(got.Phase) == forbidden {
				t.Errorf("ResolveGate(%+v).Phase is the raw label %q — phases are not labels", ev, forbidden)
			}
		}
		switch {
		case got.Phase == GateBlocked && (got.WantNeedsHuman || got.WantChecklist):
			t.Errorf("ResolveGate(%+v): blocked verdict wants needs-human/checklist wiring it must not have", ev)
		case got.Phase == GateNeedsHuman && (!got.WantNeedsHuman || !got.WantChecklist):
			t.Errorf("ResolveGate(%+v): needs-human verdict must want the label and the checklist", ev)
		}
	}
}

// #1108: an open human-verification gate among a parent's children
// holds the completion mint — agent-done still mints (the agent
// children reaching done is their work), but needs-human rides beside
// it as the #1036 human-verification state until the gate closes. The
// hold returns when a closed gate reopens (AC4), loses to the #1039
// tracker lane the moment a real sub-issue is open alongside it, and
// lifts exactly when the gate row reports closed (AC3). An unlabeled
// object still conjures nothing — evidence alone never mints.
func TestResolveGateHold(t *testing.T) {
	tests := []struct {
		name    string
		state   State
		present Set
		ev      Evidence
		want    Target
	}{
		{
			name:    "an open gate parks the fresh mint as agent-done + needs-human",
			state:   StateOpen,
			present: NewSet(LabelNeedsTriage),
			ev:      Evidence{HasChildren: true, OpenGates: 1},
			want: Target{
				Keep:   NewSet(),
				Add:    NewSet(LabelAgentDone, LabelNeedsHuman),
				Remove: NewSet(LabelNeedsTriage),
			},
		},
		{
			name:    "the parked pair stands while the gate lives",
			state:   StateOpen,
			present: NewSet(LabelAgentDone, LabelNeedsHuman),
			ev:      Evidence{HasChildren: true, OpenGates: 1},
			want: Target{
				Keep: NewSet(LabelAgentDone, LabelNeedsHuman),
			},
		},
		{
			name:    "a reopened gate returns the hold beside the standing mint",
			state:   StateOpen,
			present: NewSet(LabelAgentDone),
			ev:      Evidence{HasChildren: true, OpenGates: 1},
			want: Target{
				Keep: NewSet(LabelAgentDone),
				Add:  NewSet(LabelNeedsHuman),
			},
		},
		{
			name:    "an open sub-issue alongside the gate wins the tracker lane, park state removed",
			state:   StateOpen,
			present: NewSet(LabelAgentDone, LabelNeedsHuman, LabelTracker),
			ev:      Evidence{HasChildren: true, OpenChildren: 1, OpenGates: 1},
			want: Target{
				Keep:   NewSet(LabelTracker),
				Remove: NewSet(LabelAgentDone, LabelNeedsHuman),
			},
		},
		{
			name:    "the gate closed lifts the hold — the mint stands alone (AC3)",
			state:   StateOpen,
			present: NewSet(LabelAgentDone, LabelNeedsHuman, LabelTracker),
			ev:      Evidence{HasChildren: true},
			want: Target{
				Keep:   NewSet(LabelAgentDone),
				Remove: NewSet(LabelNeedsHuman, LabelTracker),
			},
		},
		{
			name:    "an unlabeled object with an open gate conjures nothing",
			state:   StateOpen,
			present: NewSet(),
			ev:      Evidence{HasChildren: true, OpenGates: 1},
			want: Target{
				Keep:   NewSet(),
				Add:    NewSet(),
				Remove: NewSet(),
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Resolve(tc.state, tc.present, tc.ev)
			if !sameTarget(got, tc.want) {
				t.Errorf("Resolve(state=%q, present=%v, ev=%+v):\nwant %s\ngot  %s",
					tc.state, tc.present.Names(), tc.ev, targetNames(tc.want), targetNames(got))
			}
		})
	}
}

// #1107: the machine stays pure — a verdict is derived, never applied
// in place and never disturbed by later mutations of the evidence the
// caller handed over.
func TestResolveGateDoesNotMutateInput(t *testing.T) {
	ev := GateEvidence{
		Blockers:   []GateBlocker{{Number: 44, Landed: true, Reopenable: true}, {Number: 45, Landed: true}},
		NeedsHuman: true,
		Checklist:  true,
		Failed:     true,
	}
	before := GateEvidence{
		Blockers:   append([]GateBlocker(nil), ev.Blockers...),
		NeedsHuman: ev.NeedsHuman,
		Checklist:  ev.Checklist,
		Failed:     ev.Failed,
	}
	_ = ResolveGate(ev)
	// A caller reusing the slice after the verdict must see the facts
	// as they stood at call time.
	if !reflect.DeepEqual(ev.Blockers, before.Blockers) {
		t.Errorf("ResolveGate mutated the evidence's blockers: %+v, want %+v", ev.Blockers, before.Blockers)
	}
	if ev.NeedsHuman != before.NeedsHuman || ev.Checklist != before.Checklist || ev.Failed != before.Failed {
		t.Errorf("ResolveGate mutated the evidence's facts: %+v, want %+v", ev, before)
	}
}

// TestResolveIntegrateLane walks the #1135 integrate lane: on an open
// parent, the team-integrate marker outranks the plain #1039 tracker
// lane — the guard's arm already recorded the crossing, and the
// recompute must preserve exactly that. In-flight, held and done
// state labels stand where observed, the ready claim the guard minted
// re-arms when a stray pass stripped it (including a half-applied arm
// that kept the marker but lost the ready), and a tracker a
// concurrent pass re-minted is stripped, never re-kept on what the
// claim would immediately park on again.
func TestResolveIntegrateLane(t *testing.T) {
	ev := Evidence{HasChildren: true, OpenChildren: 1}
	tests := []struct {
		name    string
		present Set
		want    Target
	}{
		{
			name:    "the armed shape keeps ready and the marker",
			present: setOf("agent-ready", "team-integrate"),
			want:    Target{Keep: setOf("agent-ready", "team-integrate")},
		},
		{
			name:    "a live claim stands where observed",
			present: setOf("agent-working", "team-integrate"),
			want:    Target{Keep: setOf("agent-working", "team-integrate")},
		},
		{
			name:    "a blocked hold stands",
			present: setOf("agent-blocked", "team-integrate"),
			want:    Target{Keep: setOf("agent-blocked", "team-integrate")},
		},
		{
			name:    "a needs-human hold stands",
			present: setOf("needs-human", "team-integrate"),
			want:    Target{Keep: setOf("needs-human", "team-integrate")},
		},
		{
			name:    "a done mark rides the open integration",
			present: setOf("agent-done", "team-integrate"),
			want:    Target{Keep: setOf("agent-done", "team-integrate")},
		},
		{
			name:    "a bare marker re-adds the ready claim",
			present: setOf("team-integrate"),
			want:    Target{Keep: setOf("team-integrate"), Add: setOf("agent-ready")},
		},
		{
			name:    "a half-applied arm self-heals: ready back in, tracker parking off",
			present: setOf("tracker", "team-integrate"),
			want:    Target{Keep: setOf("team-integrate"), Add: setOf("agent-ready"), Remove: setOf("tracker")},
		},
		{
			name:    "a drifted triage beside the marker is healed back to ready",
			present: setOf("needs-triage", "team-integrate"),
			want:    Target{Keep: setOf("team-integrate"), Add: setOf("agent-ready"), Remove: setOf("needs-triage")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Resolve(StateOpen, tt.present, ev)
			if !sameTarget(got, tt.want) {
				t.Fatalf("Resolve(StateOpen, %v, parent evidence)\ngot %s\nwant %s", tt.present.Names(), targetNames(got), targetNames(tt.want))
			}
		})
	}
}
