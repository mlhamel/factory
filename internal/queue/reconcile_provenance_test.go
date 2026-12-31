package queue

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/labelstate"
)

// The #1067 regression: provenance labels (`agent:<runner>` and
// `model:<canonical>`, #1065) ride every relabel path as passengers.
// The machine's vocabulary is the six state labels (plus tracker), so a
// relabel diff may never name a provenance label — the guard has two
// halves per lane:
//
//   - the argv half: the gh call log must never mention a provenance
//     name. Any write that enumerated the full label set would put them
//     in `gh issue edit ...` argv, and any misclassification would put
//     them in a --remove-label flag;
//   - the persistence half: the testgh stub applies relabels
//     transactionally to its labels fixture, and the pass's own read
//     and the read-back ride that fixture — so the labels an issue
//     carries after the pass are the real post-write state. A wrong
//     remove would have deleted the label from the persisted set.
//
// The names come from the engine's own mint (provenanceLabels), never a
// hand copy: if the canonicalization or the spellings drift, these
// tests follow.

func provNames(t *testing.T, runner, model string) []string {
	t.Helper()
	var names []string
	for _, l := range provenanceLabels(runner, model) {
		names = append(names, l.name)
	}
	if len(names) == 0 {
		t.Fatalf("no provenance labels minted for %q/%q", runner, model)
	}
	return names
}

// advisorProvNames is provNames for the advisor extension (#1242):
// the advisor model labels a trail implies, minted from the engine
// and never a hand copy.
func advisorProvNames(t *testing.T, trails []consultTrail, workerModel string) []string {
	t.Helper()
	var names []string
	for _, l := range advisorProvenanceLabels(trails, workerModel) {
		names = append(names, l.name)
	}
	if len(names) == 0 {
		t.Fatalf("no advisor labels minted for trail %+v with worker %q", trails, workerModel)
	}
	return names
}

// subIssueRead is the parent-lane REST read every state-labeled open
// row pays (#1039, working rows included) and the closed-lane reopen
// gate pays for done-marked rows (#1040).
func subIssueRead(n int) string {
	return fmt.Sprintf("gh api repos/mlhamel/factory/issues/%d/sub_issues?per_page=100&page=1", n)
}

// assertLabelSet wants the live labels to carry exactly want — the
// read-back through the stub's persisted fixture is the post-write
// state of record.
func assertLabelSet(t *testing.T, got map[string]bool, ok bool, want ...string) {
	t.Helper()
	if !ok {
		t.Fatal("the labels read failed — nothing to assert")
	}
	if len(got) != len(want) {
		t.Fatalf("label set = %v, want exactly %v", got, want)
	}
	for _, w := range want {
		if !got[w] {
			t.Fatalf("label set = %v, want exactly %v (missing %q)", got, want, w)
		}
	}
}

// assertNoProvenanceCall wants the gh log to never name a provenance
// label: no listing, read or edit may enumerate them.
func assertNoProvenanceCall(t *testing.T, gh string, names []string) {
	t.Helper()
	for _, name := range names {
		if strings.Count(gh, name) != 0 {
			t.Fatalf("provenance label %q named in a gh call:\n%s", name, gh)
		}
	}
}

// assertProvenancePersisted is the survival half: after the pass, the
// issue's labels still carry the provenance pair — the seed names the
// machine never wrote.
func assertProvenancePersisted(t *testing.T, e *Env, repo, n string, names []string) {
	t.Helper()
	present, ok := issueLabels(e, repo, n)
	if !ok {
		t.Fatal("the read-back failed — nothing to assert")
	}
	for _, name := range names {
		if !present[name] {
			t.Fatalf("provenance label %q did not survive the relabel: label set = %v", name, present)
		}
	}
}

// sortedLabels is the engine's own speech order: every name joined
// after sort.Strings, the order the repair record prints.
func sortedLabels(groups ...[]string) []string {
	var all []string
	for _, group := range groups {
		all = append(all, group...)
	}
	sort.Strings(all)
	return all
}

// TestReconcileLadderKeepsProvenance walks the ladder's write lanes and
// its rest lanes with a provenance pair seeded beside every queue-state
// combination under test. The exact traffic per row is priced: listings
// (every pass), the parent or reopen read (per row), the pair of labels
// reads a repair pays (the fresh-read guard, then RelabelIssueAdds' own
// consult, #325), and the edit itself.
func TestReconcileLadderKeepsProvenance(t *testing.T) {
	prov := provNames(t, "factory", "ollama/glm-5.3-flash:cloud")
	edit := func(flags string) string {
		return "gh issue edit 42 --repo mlhamel/factory " + flags
	}
	view42 := mirrorView(42)
	tests := []struct {
		name   string
		state  string
		states []string // queue-state labels seeded beside the provenance pair
		calls  []string // exact gh calls beyond the two listings
		edit   string   // the exact relabel argv, "" for a zero-write lane
		after  []string // the full persisted label set after the pass
	}{
		{
			name:   "a landed hold releases to agent-ready",
			state:  "OPEN",
			states: []string{"agent-blocked"},
			calls:  []string{subIssueRead(42), view42, view42},
			edit:   edit("--remove-label agent-blocked --add-label agent-ready"),
			after:  []string{"agent-ready", prov[0], prov[1]},
		},
		{
			name:   "reopen residue returns to needs-triage",
			state:  "OPEN",
			states: []string{"agent-done"},
			calls:  []string{subIssueRead(42), view42, view42},
			edit:   edit("--remove-label agent-done --add-label needs-triage"),
			after:  []string{"needs-triage", prov[0], prov[1]},
		},
		{
			name:   "a ready flag outranks the triage reset (#989)",
			state:  "OPEN",
			states: []string{"needs-triage", "agent-ready"},
			calls:  []string{subIssueRead(42), view42, view42},
			edit:   edit("--remove-label needs-triage"),
			after:  []string{"agent-ready", prov[0], prov[1]},
		},
		{
			name:   "a live claim and its escalation rest untouched",
			state:  "OPEN",
			states: []string{"agent-working", "needs-human"},
			calls:  []string{subIssueRead(42)},
			edit:   "",
			after:  []string{"agent-working", "needs-human", prov[0], prov[1]},
		},
		{
			name:   "a closed row evicts the actives, provenance included in nothing",
			state:  "CLOSED",
			states: []string{"needs-triage", "agent-ready"},
			calls:  []string{view42, view42},
			edit:   edit("--remove-label agent-ready --remove-label needs-triage"),
			after:  []string{prov[0], prov[1]},
		},
		{
			name:   "a closed row strips the actives keeping agent-done and provenance",
			state:  "CLOSED",
			states: []string{"agent-done", "needs-triage"},
			calls:  []string{subIssueRead(42), view42, view42},
			edit:   edit("--remove-label needs-triage"),
			after:  []string{"agent-done", prov[0], prov[1]},
		},
		{
			name:   "a closed done mark stands with provenance",
			state:  "CLOSED",
			states: []string{"agent-done"},
			calls:  []string{subIssueRead(42)},
			edit:   "",
			after:  []string{"agent-done", prov[0], prov[1]},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, data := relabelEnv(t)
			seed := append(append([]string(nil), tt.states...), prov...)
			reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, tt.state, "", seed...))
			reconSeed(t, "GH_STUB_RECON_PRS")
			seedLabels(t, data, "42", seed...)

			out := reconcileLabelState(e, "mlhamel/factory")
			if tt.edit == "" {
				// A rest lane is silent: no move, no speech.
				if out != "" {
					t.Fatalf("a rest lane stays silent, got:\n%s", out)
				}
			} else {
				// The record prices the full label set before and
				// after: the provenance pair is on both sides — the
				// machine reports the whole set it observed and
				// leaves the passengers intact.
				want := fmt.Sprintf("queue: label reconcile: mlhamel/factory#42: %s -> %s (%s)",
					strings.Join(sortedLabels(tt.states, prov), ", "),
					strings.Join(sortedLabels(tt.after), ", "),
					strings.ToLower(tt.state))
				if !containsWholeLine(out, want) {
					t.Fatalf("want the repair record %q, got:\n%s", want, out)
				}
				if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory: scanned 1, repaired 1") {
					t.Fatalf("want the one-repair summary, got:\n%s", out)
				}
			}

			gh, _ := reconGh(t)
			want := append(mirrorList(), tt.calls...)
			if tt.edit != "" {
				want = append(want, tt.edit)
			}
			mirrorExact(t, gh, want)
			assertNoProvenanceCall(t, gh, prov)
			if tt.edit == "" {
				if strings.Contains(gh, "issue edit 42") {
					t.Fatalf("a rest lane must not edit:\n%s", gh)
				}
			} else {
				if !containsWholeLine(gh, tt.edit) {
					t.Fatalf("gh log missing the exact edit %q:\n%s", tt.edit, gh)
				}
			}

			present, ok := issueLabels(e, "mlhamel/factory", "42")
			assertLabelSet(t, present, ok, tt.after...)
		})
	}
}

// TestReconcileMirrorKeepsProvenanceOnBothSides: the #975 mirror copies
// only the issue's state set onto its linked pull request — the
// issue-borne provenance never leaves the issue, and the PR-borne
// provenance survives the mirror's own write. The two pairs are minted
// from different runner/model refs, so a copied label would be
// unmistakable.
func TestReconcileMirrorKeepsProvenanceOnBothSides(t *testing.T) {
	e, data := relabelEnv(t)
	issueProv := provNames(t, "issue-runner", "github-copilot/gpt-5.1")
	prProv := provNames(t, "pr-runner", "zai-coding-plan/glm-4.6:480b-cloud")
	// #1242: the PR's provenance carries an advisor label too — the
	// session that consulted is part of what ran there. The name is
	// minted from a trail on a model distinct from both pairs, so a
	// copied or a dropped label would be unmistakable.
	advisorProv := advisorProvNames(t,
		[]consultTrail{{trigger: "plan", model: "ollama/glm-5.3-flash:cloud"}},
		"zai-coding-plan/glm-4.6:480b-cloud")
	prProv = append(prProv, advisorProv...)

	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "", append(append([]string(nil), "agent-ready"), issueProv...)...))
	reconSeed(t, "GH_STUB_RECON_PRS",
		reconRow(91, "OPEN", "Closes #42.", append(append([]string(nil), "needs-triage"), prProv...)...))
	seedLabels(t, data, "42", append(append([]string(nil), "agent-ready"), issueProv...)...)
	seedLabels(t, data, "91", append(append([]string(nil), "needs-triage"), prProv...)...)

	out := reconcileLabelState(e, "mlhamel/factory")
	// The mirror record prices state only — fresh state set -> target
	// state set. The provenance pairs are invisible to it: the mirror
	// never names a passenger, let alone drops one.
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: needs-triage -> agent-ready (mirror)") {
		t.Fatalf("want the mirror record, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory: scanned 2, repaired 1") {
		t.Fatalf("want the one-repair summary, got:\n%s", out)
	}
	for _, name := range sortedLabels(issueProv, prProv) {
		if strings.Contains(out, name) {
			t.Fatalf("the record names provenance label %q:\n%s", name, out)
		}
	}
	gh, _ := reconGh(t)
	// The issue's zero-write lane pays the listings plus its own
	// parent read; the mirror write re-reads the pull request twice
	// (the fresh-read guard, then RelabelIssue's consult) and edits it.
	mirrorExact(t, gh, append(mirrorList(),
		subIssueRead(42),
		mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --remove-label needs-triage --add-label agent-ready",
	))
	assertNoProvenanceCall(t, gh, append(append([]string(nil), issueProv...), prProv...))

	// The pull request lands on the issue's state set and keeps its
	// own provenance; the issue's labels are untouched by the pass.
	prPresent, okPR := issueLabels(e, "mlhamel/factory", "91")
	assertLabelSet(t, prPresent, okPR, append(append([]string(nil), "agent-ready"), prProv...)...)
	issuePresent, okIssue := issueLabels(e, "mlhamel/factory", "42")
	assertLabelSet(t, issuePresent, okIssue, append(append([]string(nil), "agent-ready"), issueProv...)...)
	assertProvenancePersisted(t, e, "mlhamel/factory", "42", issueProv)
	assertProvenancePersisted(t, e, "mlhamel/factory", "91", prProv)
}

// TestProvenanceNamesAreNotQueueState pins the classification seam from
// the queue side: the minted provenance names must never classify as
// queue state labels, a Resolve verdict computed over a set carrying
// them must keep them out of every keep/add/remove arm, and the full-set
// apply must pass them through untouched.
func TestProvenanceNamesAreNotQueueState(t *testing.T) {
	prov := provNames(t, "factory", "ollama/glm-5.3-flash:cloud")
	for _, name := range prov {
		if labelstate.IsStateLabel(labelstate.Label(name)) {
			t.Errorf("IsStateLabel(%q) = true, want false — provenance is not queue state", name)
		}
	}
	if got := labelstate.SetOf(append(append([]string(nil), prov...), "bug")); len(got.Names()) != 0 {
		t.Errorf("SetOf over provenance and non-state names = %v, want empty", got.Names())
	}

	// The engine's seam, exactly as production builds it: the verdict
	// sees only SetOf-narrowed labels (the state set), while the apply
	// folds that verdict into the FULL fresh read — whatever the move
	// touches, every other label, provenance included, survives the
	// write-back.
	raw := append(append([]string(nil), prov...), "agent-working", "bug")
	present := labelstate.SetOf(raw)
	target := labelstate.Resolve(labelstate.StateOpen, present, labelstate.Evidence{})
	arms := map[string][]string{
		"keep":   target.Keep.Names(),
		"add":    target.Add.Names(),
		"remove": target.Remove.Names(),
	}
	for arm, names := range arms {
		for _, name := range names {
			for _, p := range prov {
				if name == p {
					t.Errorf("Resolve's %s arm carries provenance label %q", arm, p)
				}
			}
		}
	}

	labels := make([]labelstate.Label, len(raw))
	for i, name := range raw {
		labels[i] = labelstate.Label(name)
	}
	after := labelstate.Apply(labelstate.NewSet(labels...), target)
	for _, p := range prov {
		if !after.Has(labelstate.Label(p)) {
			t.Errorf("Apply dropped provenance label %q: %v", p, after.Names())
		}
	}
}
