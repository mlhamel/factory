package queue

import (
	"encoding/json"
	"strings"
	"testing"
)

// The #907 reconcile tests: the walk's zero-write lanes (a valid
// object costs the pass nothing but the listing), the repair lanes
// through the same RelabelIssue applier the housekeeping relabels ride,
// the blocked evidence (open cited blocker holds, an unresolvable one
// holds fail-closed, closed ones release), and the two error lanes —
// a failed repair skips its object while the pass continues, a
// rate-limited one stops the pass cleanly.

func reconSeed(t *testing.T, key string, rows ...reconObject) {
	t.Helper()
	if len(rows) == 0 {
		t.Setenv(key, "[]")
		return
	}
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(key, string(b))
}

// reconRow builds one state-all listing row: the six-label names as
// observed at list time.
func reconRow(n int, state, body string, names ...string) reconObject {
	row := reconObject{Number: n, State: state, Title: "row", Body: body}
	for _, name := range names {
		row.Labels = append(row.Labels, ghLabel{Name: name})
	}
	return row
}

func reconGh(t *testing.T) (string, string) {
	t.Helper()
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	return gh, ""
}

// Only the two listing calls fired: a repo whose state-labelled rows
// are all already valid writes nothing at all — no labels read, no
// edit.
func assertListingsOnly(t *testing.T, gh string) {
	t.Helper()
	lines := strings.Split(strings.TrimRight(gh, "\n"), "\n")
	issue := "gh issue list --repo mlhamel/factory --state all --limit 1000 --json number,state,title,labels,body"
	pull := "gh pr list --repo mlhamel/factory --state all --limit 200 --json number,state,title,labels,body"
	if len(lines) != 2 || !containsWholeLine(gh, issue) || !containsWholeLine(gh, pull) {
		t.Fatalf("want exactly the two state-all listings:\n%s", gh)
	}
}

func TestReconcileValidObjectsWriteNothing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rows  []reconObject
		alive string // the state labels that must survive
	}{
		{"open on agent-ready", []reconObject{reconRow(42, "OPEN", "", "agent-ready")}, "agent-ready"},
		{"open needs-triage stays", []reconObject{reconRow(42, "OPEN", "", "needs-triage")}, "needs-triage"},
		{"open lone working is the working state", []reconObject{reconRow(42, "OPEN", "", "agent-working")}, "agent-working"},
		{"open working keeps needs-human", []reconObject{reconRow(42, "OPEN", "", "agent-working", "needs-human")}, "needs-human"},
		{"closed keeps agent-done", []reconObject{reconRow(42, "CLOSED", "", "agent-done")}, "agent-done"},
		{"merged pr keeps agent-done", []reconObject{reconRow(42, "MERGED", "", "agent-done")}, "agent-done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, data := relabelEnv(t)
			reconSeed(t, "GH_STUB_RECON_ISSUES", tc.rows...)
			seedLabels(t, data, "42", tc.alive)

			if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
				t.Fatalf("a valid object must stay silent, got:\n%s", out)
			}
			gh, _ := reconGh(t)
			assertListingsOnly(t, gh)
			if strings.Contains(gh, "issue view 42") {
				t.Fatalf("the valid object must not be re-read:\n%s", gh)
			}
		})
	}
}

func TestReconcileSkipsObjectsWithoutStateLabels(t *testing.T) {
	e, _ := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(5, "OPEN", "", "enhancement", "po-review"))

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("non-state rows are not the machine's to judge, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	assertListingsOnly(t, gh)
}

func TestReconcileClosedStripsActivesKeepsDone(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(90, "CLOSED", "", "agent-working", "agent-done", "po-review"))
	seedLabels(t, data, "90", "agent-working", "agent-done", "po-review")

	out := reconcileLabelState(e, "mlhamel/factory")
	want := "queue: label reconcile: mlhamel/factory#90: agent-done, agent-working, po-review -> agent-done, po-review (closed)"
	if !containsWholeLine(out, want) {
		t.Fatalf("want the closed-strip record %q, got:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 90 --repo mlhamel/factory --remove-label agent-working") {
		t.Fatalf("gh log missing the active strip:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label po-review") || strings.Contains(gh, "--remove-label agent-done") {
		t.Fatalf("non-state labels and agent-done must survive closed:\n%s", gh)
	}
}

func TestReconcileOpenAgentDoneReturnsToNeedsTriage(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-done"))
	seedLabels(t, data, "42", "agent-done")

	out := reconcileLabelState(e, "mlhamel/factory")
	want := "queue: label reconcile: mlhamel/factory#42: agent-done -> needs-triage (open)"
	if !containsWholeLine(out, want) {
		t.Fatalf("want the needs-triage return %q, got:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label needs-triage") {
		t.Fatalf("gh log missing the return edit:\n%s", gh)
	}
}

func TestReconcileOpenBlockedKeptWhileCitedBlockerOpen(t *testing.T) {
	e, data := relabelEnv(t)
	writeStubData(t, data, "state-44", "OPEN")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(9, "OPEN", "Blocked by #44", "agent-blocked"))
	seedLabels(t, data, "9", "agent-blocked")

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("an open cited blocker holds the blocked label, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	// The held verdict is computed from the batched graphql evidence
	// read — the only call beyond the two listings; no labels read and
	// no edit fire for a valid blocked row.
	for _, want := range []string{
		"gh issue list --repo mlhamel/factory --state all --limit 1000 --json number,state,title,labels,body",
		"gh pr list --repo mlhamel/factory --state all --limit 200 --json number,state,title,labels,body",
	} {
		if !containsWholeLine(gh, want) {
			t.Fatalf("gh log missing %q:\n%s", want, gh)
		}
	}
	if !strings.Contains(gh, "graphql") {
		t.Fatalf("the cited blocker's state must be read, got:\n%s", gh)
	}
	if strings.Contains(gh, "issue view") || strings.Contains(gh, "issue edit") {
		t.Fatalf("a valid blocked row must not be relabeled:\n%s", gh)
	}
}

func TestReconcileBlockedKeptFailClosedOnUnresolvableBlocker(t *testing.T) {
	e, data := relabelEnv(t)
	// No state-44 fixture: the citation resolves as neither alias — the
	// same fail-closed "" the walk reads as an unfinished blocker.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(9, "OPEN", "Blocked by #44", "agent-blocked"))
	seedLabels(t, data, "9", "agent-blocked")

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("an unresolvable blocker must still hold, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !strings.Contains(gh, "graphql") {
		t.Fatalf("the citation must be consulted, got:\n%s", gh)
	}
	if strings.Contains(gh, "issue edit 9") {
		t.Fatalf("the fail-closed keep must not relabel:\n%s", gh)
	}
}

func TestReconcileBlockersClosedReleasesToReady(t *testing.T) {
	e, data := relabelEnv(t)
	writeStubData(t, data, "state-44", "CLOSED")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(9, "OPEN", "Blocked by #44", "agent-blocked"))
	seedLabels(t, data, "9", "agent-blocked")

	out := reconcileLabelState(e, "mlhamel/factory")
	want := "queue: label reconcile: mlhamel/factory#9: agent-blocked -> agent-ready (open)"
	if !containsWholeLine(out, want) {
		t.Fatalf("want the release record %q, got:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 9 --repo mlhamel/factory --remove-label agent-blocked --add-label agent-ready") {
		t.Fatalf("gh log missing the release edit:\n%s", gh)
	}
}

func TestReconcileBlockerLookupFailureSkipsAndContinues(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_GQL_RC", "1")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(9, "OPEN", "Blocked by #44", "agent-blocked"),
		reconRow(43, "OPEN", "", "agent-done"))
	seedLabels(t, data, "43", "agent-done")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsFragment(out, "queue: label reconcile: mlhamel/factory#9: WARNING blocker lookup failed — labels untouched, the pass continues") {
		t.Fatalf("want the blocker-lookup warning, got:\n%s", out)
	}
	if !strings.Contains(out, "scanned 2, repaired 1") {
		t.Fatalf("the pass must continue past the skipped object:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 43 --repo mlhamel/factory --remove-label agent-done --add-label needs-triage") {
		t.Fatalf("gh log missing the continued repair:\n%s", gh)
	}
	if strings.Contains(gh, "issue view 9") || strings.Contains(gh, "issue edit 9") {
		t.Fatalf("the skipped object must stay untouched:\n%s", gh)
	}
}

func TestReconcileListingRateLimitedStopsClean(t *testing.T) {
	e, _ := relabelEnv(t)
	t.Setenv("GH_STUB_RECON_ISSUES_RC", "403")

	out := reconcileLabelState(e, "mlhamel/factory")
	want := "queue: label reconcile: WARNING issues listing rate limited — stopping the pass, resuming on the next one"
	if !containsWholeLine(out, want) {
		t.Fatalf("want the rate-limit note %q, got:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "gh pr list") {
		t.Fatalf("a rate-limited pass must stop before more listings:\n%s", gh)
	}
}

func TestReconcilePRListingRateLimitedStopsClean(t *testing.T) {
	e, _ := relabelEnv(t)
	t.Setenv("GH_STUB_RECON_PRS_RC", "403")

	out := reconcileLabelState(e, "mlhamel/factory")
	want := "queue: label reconcile: WARNING pull requests listing rate limited — stopping the pass, resuming on the next one"
	if !containsWholeLine(out, want) {
		t.Fatalf("want the rate-limit note %q, got:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue edit") || strings.Contains(gh, "graphql") {
		t.Fatalf("a rate-limited pass must stop before any relabel:\n%s", gh)
	}
}

func TestReconcileStaleListingCorrectedOnFreshRead(t *testing.T) {
	e, data := relabelEnv(t)
	// The listing lags a concurrent pass: it still shows agent-done,
	// the labels live read says agent-ready — the fresh re-Resolve
	// finds the object already valid and no edit runs.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(12, "OPEN", "", "agent-done"))
	seedLabels(t, data, "12", "agent-ready")

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("the fresh read corrects the stale listing, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue edit") {
		t.Fatalf("an already-valid object must not be edited:\n%s", gh)
	}
}

func TestReconcileLabelsUnreadableSkipsAndContinues(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(12, "OPEN", "", "agent-done"),
		reconRow(13, "OPEN", "", "agent-done"))
	// The labels read for #12 fails — no labels-12 fixture, so the view
	// arm's jq branch prints nothing and issueLabels' parse fails —
	// while #13's relabel proceeds.
	seedLabels(t, data, "13", "agent-done")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#12: WARNING labels are unreadable — the pass continues") {
		t.Fatalf("want the unreadable warning, got:\n%s", out)
	}
	if !strings.Contains(out, "scanned 2, repaired 1") {
		t.Fatalf("the pass must continue past the skipped object:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue edit 12") {
		t.Fatalf("the unreadable object must stay untouched:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 13 --repo mlhamel/factory --remove-label agent-done --add-label needs-triage") {
		t.Fatalf("gh log missing the continued repair:\n%s", gh)
	}
}

func TestReconcileRelabelFailureContinues(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_RECON_EDIT_RC", "1")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(41, "OPEN", "", "agent-done"),
		reconRow(43, "OPEN", "", "agent-done"))
	seedLabels(t, data, "41", "agent-done")
	seedLabels(t, data, "43", "agent-done")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsFragment(out, "queue: label reconcile: mlhamel/factory#41: WARNING relabel failed — the pass continues") {
		t.Fatalf("want the relabel warning, got:\n%s", out)
	}
	if !strings.Contains(out, "gh: the label edit for issue 41 failed") {
		t.Fatalf("the warning must carry gh's own stderr, got:\n%s", out)
	}
	// The RC lever is global — every edit fails — so the continuation
	// is proven by #43 still being attempted after #41's failure: both
	// warnings ride, both edits ran, in walk order. The pass's summary
	// line stays quiet (nothing was repaired).
	if !containsFragment(out, "queue: label reconcile: mlhamel/factory#43: WARNING relabel failed — the pass continues") {
		t.Fatalf("the pass must continue past the failed repair, got:\n%s", out)
	}
	if !strings.Contains(out, "gh: the label edit for issue 43 failed") {
		t.Fatalf("the continued object must be attempted, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	first, second := strings.Index(gh, "gh issue edit 41 "), strings.Index(gh, "gh issue edit 43 ")
	if first < 0 || second < 0 || second <= first {
		t.Fatalf("gh log missing the continued attempt in order:\n%s", gh)
	}
}

func TestReconcileRelabelRateLimitedStopsThePass(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_RECON_EDIT_RC", "403")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(41, "OPEN", "", "agent-done"),
		reconRow(42, "OPEN", "", "agent-done"))
	seedLabels(t, data, "41", "agent-done")
	seedLabels(t, data, "42", "agent-done")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#41: WARNING relabel rate limited — stopping the pass, resuming on the next one") {
		t.Fatalf("want the relabel rate-limit note, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue view 42") || strings.Contains(gh, "issue edit 42") {
		t.Fatalf("a rate-limited pass must leave the remaining objects to the next one:\n%s", gh)
	}
}

func TestReconcilePRPathSharesTheApplier(t *testing.T) {
	e, data := relabelEnv(t)
	writeStubData(t, data, "state-44", "OPEN")
	// pr #3 sorts before issue #60 and pr #90 after it: the merged walk
	// is one numbering space; #60 is a valid open blocked row (cited
	// blocker open) and writes nothing.
	reconSeed(t, "GH_STUB_RECON_PRS",
		reconRow(3, "OPEN", "", "agent-done"),
		reconRow(90, "CLOSED", "", "agent-working", "po-review"))
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(60, "OPEN", "Blocked by #44", "agent-blocked"))
	seedLabels(t, data, "3", "agent-done")
	seedLabels(t, data, "90", "agent-working", "po-review")
	seedLabels(t, data, "60", "agent-blocked")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !strings.Contains(out, "scanned 3, repaired 2") {
		t.Fatalf("want the pass summary, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#3: agent-done -> needs-triage (open)") {
		t.Fatalf("want the pr repair record, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	// The PR applier is issue edit — GitHub's issues REST covers PRs —
	// the same one the handoff relabels ride.
	if !containsWholeLine(gh, "gh issue edit 3 --repo mlhamel/factory --remove-label agent-done --add-label needs-triage") {
		t.Fatalf("gh log missing the pr repair:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 90 --repo mlhamel/factory --remove-label agent-working") {
		t.Fatalf("gh log missing the closed pr strip:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label po-review") {
		t.Fatalf("non-state labels must survive the strip:\n%s", gh)
	}
	if got, want := strings.Index(gh, "issue edit 3 "), strings.Index(gh, "issue edit 90 "); got >= want {
		t.Fatalf("the merged walk must edit in number order (3 then 90):\n%s", gh)
	}
	if strings.Contains(gh, "issue view 60") || strings.Contains(gh, "issue edit 60") {
		t.Fatalf("the valid blocked issue must stay untouched:\n%s", gh)
	}
}
