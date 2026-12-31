package queue

import (
	"encoding/json"
	"fmt"
	"os"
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

// assertListingsOnly wants exactly the two state-all listings plus, for
// every named parent, its lone sub-issue read (#922) and nothing else.
// The comment parents ride assertPassCalls.
func assertListingsOnly(t *testing.T, gh string, parents ...int) {
	t.Helper()
	assertPassCalls(t, gh, parents, nil)
}

// assertPassCalls prices the gh traffic of a quiet pass exactly: the
// two state-all listings, one sub_issues GET per sub-parent, and one
// episode-comment read per comment parent (#922 — an already-complete
// parent standing at sole agent-done re-reads its comments every pass
// to tell a same-set rest from a new completion episode). Nothing
// else: no labels read, no edit, no comment POST.
func assertPassCalls(t *testing.T, gh string, subParents, commentParents []int) {
	t.Helper()
	want := []string{
		"gh issue list --repo mlhamel/factory --state all --limit 1000 --json number,state,title,labels,body",
		"gh pr list --repo mlhamel/factory --state all --limit 200 --json number,state,title,labels,body",
	}
	for _, n := range subParents {
		want = append(want, fmt.Sprintf("gh api repos/mlhamel/factory/issues/%d/sub_issues?per_page=100&page=1", n))
	}
	for _, n := range commentParents {
		want = append(want, fmt.Sprintf("gh api repos/mlhamel/factory/issues/%d/comments?per_page=100&page=1 --jq .", n))
	}
	if lines := strings.Split(strings.TrimRight(gh, "\n"), "\n"); len(lines) != len(want) {
		t.Fatalf("want exactly %d gh calls:\n%s", len(want), gh)
	}
	for _, w := range want {
		if !containsWholeLine(gh, w) {
			t.Fatalf("gh log missing %q:\n%s", w, gh)
		}
	}
}

func TestReconcileValidObjectsWriteNothing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rows       []reconObject
		alive      string // the state labels that must survive
		parentRead bool   // the lone sub_issues GET: #922 for open rows, #1040's reopen gate for a closed agent-done issue
		prs        bool   // a pull request rides the pr listing — never an issue, never the parent lanes
	}{
		{"open on agent-ready", []reconObject{reconRow(42, "OPEN", "", "agent-ready")}, "agent-ready", true, false},
		{"open needs-triage stays", []reconObject{reconRow(42, "OPEN", "", "needs-triage")}, "needs-triage", true, false},
		{"open lone working is the working state", []reconObject{reconRow(42, "OPEN", "", "agent-working")}, "agent-working", true, false},
		{"open working keeps needs-human", []reconObject{reconRow(42, "OPEN", "", "agent-working", "needs-human")}, "needs-human", true, false},
		{"closed keeps agent-done", []reconObject{reconRow(42, "CLOSED", "", "agent-done")}, "agent-done", true, false},
		{"merged pr keeps agent-done", []reconObject{reconRow(42, "MERGED", "", "agent-done")}, "agent-done", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, data := relabelEnv(t)
			if tc.prs {
				reconSeed(t, "GH_STUB_RECON_PRS", tc.rows...)
			} else {
				reconSeed(t, "GH_STUB_RECON_ISSUES", tc.rows...)
			}
			seedLabels(t, data, "42", tc.alive)

			if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
				t.Fatalf("a valid object must stay silent, got:\n%s", out)
			}
			gh, _ := reconGh(t)
			if tc.parentRead {
				assertListingsOnly(t, gh, 42)
			} else {
				assertListingsOnly(t, gh)
			}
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

// The #929 parked-review lane: an open issue labeled agent-done whose
// closing PR is open in state stays parked — the pass reads it valid,
// costs the two listings plus each parked issue's own sub-issue read,
// and never rewinds the issues. The linked pull request itself, #975,
// mirrors the parked set the issues record: it takes the agent-done
// stamp its target issues already stand at, and nothing else moves.
// A body closing several issues parks every one of them; only a
// genuinely open PR parks.
func TestReconcileOpenAgentDoneParkedByOpenClosingPR(t *testing.T) {
	e, data := relabelEnv(t)
	// Both issues the PR closes ride the same open PR; both stay parked.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-done"), reconRow(43, "OPEN", "", "agent-done"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(7, "OPEN", "Closes #42, closes #43."))
	seedLabels(t, data, "42", "agent-done")
	seedLabels(t, data, "43", "agent-done")
	seedLabels(t, data, "7")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#7: (none) -> agent-done (mirror)") {
		t.Fatalf("the linked pull request must mirror the parked set, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	for _, n := range []int{42, 43} {
		want := fmt.Sprintf("gh issue edit %d --repo mlhamel/factory --remove-label agent-done --add-label needs-triage", n)
		if containsWholeLine(gh, want) {
			t.Fatalf("a parked issue must not be rewound (%d):\n%s", n, gh)
		}
	}
	// Pricing: the two listings, one sub-issue read per parked issue,
	// the mirror's two guarded labels reads of the PR and one edit.
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		"gh api repos/mlhamel/factory/issues/43/sub_issues?per_page=100&page=1",
		mirrorView(7), mirrorView(7),
		"gh issue edit 7 --repo mlhamel/factory --add-label agent-done",
	))
}

func TestReconcileOpenAgentDoneNeedsTrulyOpenBackingPR(t *testing.T) {
	cases := []struct {
		name    string
		prState string
		prBody  string
	}{
		{"an open PR closing another issue does not park #42", "OPEN", "Closes #43."},
		{"a closed PR closing #42 stopped backing", "CLOSED", "Closes #42."},
		{"a merged PR closing #42 stopped backing", "MERGED", "Fixes #42."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, data := relabelEnv(t)
			reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-done"))
			reconSeed(t, "GH_STUB_RECON_PRS", reconRow(7, tc.prState, tc.prBody))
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
		})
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

// The #922 parent lanes: the walk reads a scanned open issue's real
// sub-issue links (one REST sub_issues GET — body mentions are not
// links) and hands the evidence to the machine. A parent whose only
// children are closed mints agent-done and tells the story once; an
// open child anywhere hands the label back; and a chain completes
// bottom-up, a grandparent waiting for its child parent to close in
// state, not merely to carry the label.

// reconSub is one row of a parent's sub_issues listing fixture.
func reconSub(n int, state string) string {
	return fmt.Sprintf(`{"number":%d,"state":%q}`, n, state)
}

// reconSubLabeled is one labeled row of a parent's sub_issues listing
// fixture: the REST listing serves each child's labels along, the
// names the parent reads a #1108 gate through.
func reconSubLabeled(n int, state string, names ...string) string {
	labels := make([]string, 0, len(names))
	for _, name := range names {
		labels = append(labels, fmt.Sprintf(`{"name":%q}`, name))
	}
	return fmt.Sprintf(`{"number":%d,"state":%q,"labels":[%s]}`, n, state, strings.Join(labels, ","))
}

// reconSeedSubs writes the parent's direct sub-issue listing: the
// fixture the stub serves for the REST sub_issues read.
func reconSeedSubs(t *testing.T, data, n string, subs ...string) {
	t.Helper()
	writeStubData(t, data, "subissues-"+n, "["+strings.Join(subs, ",")+"]")
}

// reconSeedView writes the parent's body as the `gh issue view --json
// body` read sees it: the raw JSON object the #1040 acceptance gate
// unmarshals.
func reconSeedView(t *testing.T, data, n, body string) {
	t.Helper()
	writeStubData(t, data, "view-"+n, fmt.Sprintf(`{"body":%q}`, body))
}

// reconSeedComments writes the issue-comment listing the completed-
// comment check reads: raw {"body":…} objects.
func reconSeedComments(t *testing.T, data, n string, bodies ...string) {
	t.Helper()
	items := make([]string, 0, len(bodies))
	for _, b := range bodies {
		items = append(items, fmt.Sprintf(`{"body":%q}`, b))
	}
	writeStubData(t, data, "issuecomments-"+n, "["+strings.Join(items, ",")+"]")
}

// reconSentinel is the completion-comment signature for a closed set —
// the exact string the read-back matches on, numbers ascending,
// comma-joined.
func reconSentinel(nums string) string {
	return fmt.Sprintf("<!-- queue-drainer:subissues-done %s -->", nums)
}

// reconCompletedBody is the completion comment: the opener sentence
// plus the sentinel, the exact shape the pass posts and matches on the
// next pass.
func reconCompletedBody(nums string) string {
	names := make([]string, 0, strings.Count(nums, ",")+1)
	for _, n := range strings.Split(nums, ",") {
		names = append(names, "#"+n)
	}
	return fmt.Sprintf("Queue drainer: this parent's sub-issues %s are closed, so the parent is marked agent-done. Reopening or adding a child hands it back.\n\n%s",
		strings.Join(names, ", "), reconSentinel(nums))
}

func TestReconcileLastSubIssueClosedMintsAgentDone(t *testing.T) {
	e, data := relabelEnv(t)
	// Parent #402 rests on needs-triage and its only direct sub-issue
	// #407 is closed: the mint — agent-done as the sole state label,
	// the parent still open, and one comment naming the finished child.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(407, "closed"))
	reconSeedComments(t, data, "402")
	// #1040: the acceptance gate rides the mint — a boxless body
	// carries no criteria and nothing to park on, so the completion
	// comment closes the parent behind it.
	reconSeedView(t, data, "402", "Done when every child is closed.")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done (open)") {
		t.Fatalf("want the mint record, got:\n%s", out)
	}
	if !containsFragment(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the comment record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the close record:\n%s", out)
	}
	if !strings.Contains(out, "scanned 1, repaired 1") {
		t.Fatalf("want the pass summary:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1") {
		t.Fatalf("the parent's sub-issues must be read through the real listing:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue view 402 --repo mlhamel/factory --json body") {
		t.Fatalf("gh log missing the body read:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 402 --repo mlhamel/factory --remove-label needs-triage --add-label agent-done") {
		t.Fatalf("gh log missing the mint edit:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/comments?per_page=100&page=1 --jq .") {
		t.Fatalf("gh log missing the comment check:\n%s", gh)
	}
	if !containsFragment(gh, "gh issue comment 402 --repo mlhamel/factory --body Queue drainer: this parent's sub-issues #407 are closed, so the parent is marked agent-done. Reopening or adding a child hands it back.") {
		t.Fatalf("gh log missing the completion comment:\n%s", gh)
	}
	if !strings.Contains(gh, reconSentinel("407")) {
		t.Fatalf("the comment must carry the episode sentinel:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue close 402 --repo mlhamel/factory --reason completed") {
		t.Fatalf("gh log missing the completed close:\n%s", gh)
	}
}

func TestReconcileOpenGateHoldsTheParentClose(t *testing.T) {
	e, data := relabelEnv(t)
	// #1108: #407 is closed but #408 stands open as a human-verification
	// gate — the gate is the human's work, so the tracker lane stays
	// asleep while the mint parks the pair (the agents' part is done)
	// and the close withholds: one hold line, no comment, no close.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(407, "closed"),
		reconSubLabeled(408, "open", "human-verification"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "Done when every child is closed.")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done, needs-human (open)") {
		t.Fatalf("want the parked parent's mint, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: 1 open human-verification gate(s) hold the close — the parent stays open until the gate closes") {
		t.Fatalf("want the gate's hold line:\n%s", out)
	}
	if containsFragment(out, "parent closed as completed") {
		t.Fatalf("an open gate never closes the parent, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if containsFragment(gh, "gh issue close") || containsFragment(gh, "issues/402/comments") {
		t.Fatalf("a held close speaks its hold alone:\n%s", gh)
	}
}

func TestReconcileGateClosedFinishesTheParent(t *testing.T) {
	e, data := relabelEnv(t)
	// #1108: the gate row #407 reports closed — it folds into the
	// closed set and the episode runs as ever: the mint, the comment
	// and the completed close, with the park pair nowhere in sight.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSubLabeled(407, "closed", "human-verification"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "Done when every child is closed.")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done (open)") {
		t.Fatalf("want the plain mint, got:\n%s", out)
	}
	if !containsFragment(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the comment record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the close record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue close 402 --repo mlhamel/factory --reason completed") {
		t.Fatalf("the closed gate releases the close:\n%s", gh)
	}
	if containsFragment(gh, "needs-human") {
		t.Fatalf("a closed gate never parks the pair:\n%s", gh)
	}
}

func TestReconcileOpenChildMakesTheParentATracker(t *testing.T) {
	e, data := relabelEnv(t)
	// #407 closed but sibling #408 still open — the parent is not
	// complete, and the open child makes the parent a tracker (#1039):
	// needs-triage is a conflict beside tracker, so it leaves, and no
	// mint, no comment, no drift beyond that single verdict. #1039:
	// the former hold-the-label reading is gone — tracker is the sole
	// state of an open parent with open children.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(407, "closed"), reconSub(408, "open"))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> tracker (open)") {
		t.Fatalf("an open child makes the parent a tracker, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: tracker: needs-triage removed on mlhamel/factory#402") {
		t.Fatalf("want the correction record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 402 --repo mlhamel/factory --remove-label needs-triage --add-label tracker") {
		t.Fatalf("gh log missing the tracking verdict:\n%s", gh)
	}
	if strings.Contains(gh, "issues/402/comments") || strings.Contains(gh, "issue comment") {
		t.Fatalf("the tracking verdict tells no story of its own:\n%s", gh)
	}
}

func TestReconcileParentWithoutSubIssuesNeverMints(t *testing.T) {
	e, data := relabelEnv(t)
	// No sub-issue links at all: #402 is not a parent by the API's
	// lights, so the empty listing is no evidence and the label rests.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402")

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("a childless parent is never minted, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	assertListingsOnly(t, gh, 402)
}

func TestReconcileGrandparentTracksWhileTheChildParentIsOpen(t *testing.T) {
	e, data := relabelEnv(t)
	// #210 is done-labeled from its own completed episode — but the
	// issue is still open. The grandparent #100's only direct sub-issue
	// is that open #210: an open child makes #100 a tracker (#1039),
	// needs-triage a conflict beside it; #210's own mint (its #407
	// closed) is already standing and the pass re-reads that episode
	// ledger silently. The chain's completion still waits for #210 to
	// close in state — the mint test below — tracking holds the line
	// meanwhile.
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(100, "OPEN", "", "needs-triage"),
		reconRow(210, "OPEN", "", "agent-done"))
	seedLabels(t, data, "100", "needs-triage")
	seedLabels(t, data, "210", "agent-done")
	reconSeedSubs(t, data, "100", reconSub(210, "open"))
	reconSeedSubs(t, data, "210", reconSub(407, "closed"))
	reconSeedComments(t, data, "210", reconCompletedBody("407"))
	// #1040: #210's own episode settles — the standing agent-done
	// parent is still open with every child closed, so the pass
	// closes it bottom-up, and #100's tracker verdict (from the
	// listing) stands in the same pass.
	reconSeedView(t, data, "210", "")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#100: needs-triage -> tracker (open)") {
		t.Fatalf("an open child parent tracks the grandparent, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: tracker: needs-triage removed on mlhamel/factory#100") {
		t.Fatalf("want the grandparent's correction record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#210: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("the standing done parent settles closed this pass:\n%s", out)
	}
	gh, _ := reconGh(t)
	// Pricing: the two listings, both open rows' evidence reads
	// (#1039 — the agent-done row pays its sub-issue read too), #210's
	// completed-episode ledger re-read (#922 — spoken, so no POST of
	// its own) with the #1040 acceptance read and completed close, the
	// grandparent's guard and relabel labels reads and its edit. The
	// standing done lane pays no labels read at all: its verdict is
	// already standing and the listing carries the names.
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/100/sub_issues?per_page=100&page=1",
		"gh api repos/mlhamel/factory/issues/210/sub_issues?per_page=100&page=1",
		"gh api repos/mlhamel/factory/issues/210/comments?per_page=100&page=1 --jq .",
		"gh issue view 210 --repo mlhamel/factory --json body",
		mirrorView(100), mirrorView(100),
		"gh issue edit 100 --repo mlhamel/factory --remove-label needs-triage --add-label tracker",
		"gh issue close 210 --repo mlhamel/factory --reason completed",
	))
}

func TestReconcileGrandparentMintsAfterChildParentCloses(t *testing.T) {
	e, data := relabelEnv(t)
	// #210 is now closed — state closed, the label it carried home from
	// its own episode — so the grandparent #100 completes bottom-up and
	// names #210 in its comment. The closed #210 gets no second read:
	// closed objects skip the parent lanes entirely.
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(100, "OPEN", "", "needs-triage"),
		reconRow(210, "CLOSED", "", "agent-done"))
	seedLabels(t, data, "100", "needs-triage")
	seedLabels(t, data, "210", "agent-done")
	reconSeedSubs(t, data, "100", reconSub(210, "closed"))
	reconSeedComments(t, data, "100")
	// #1040: the grandparent's own acceptance read rides the mint,
	// and its completion comment closes it.
	reconSeedView(t, data, "100", "")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#100: needs-triage -> agent-done (open)") {
		t.Fatalf("want the grandparent's mint record, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#100: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the grandparent's close record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/100/sub_issues?per_page=100&page=1") {
		t.Fatalf("gh log missing the grandparent's read:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 100 --repo mlhamel/factory --remove-label needs-triage --add-label agent-done") {
		t.Fatalf("gh log missing the grandparent's mint:\n%s", gh)
	}
	if !containsFragment(gh, "gh issue comment 100 --repo mlhamel/factory --body Queue drainer: this parent's sub-issues #210 are closed, so the parent is marked agent-done. Reopening or adding a child hands it back.") {
		t.Fatalf("gh log missing the completion comment:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue close 100 --repo mlhamel/factory --reason completed") {
		t.Fatalf("gh log missing the grandparent's completed close:\n%s", gh)
	}
	if !containsFragment(out, "#100: completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the comment record:\n%s", out)
	}
	// #1040: a closed agent-done issue pays exactly one parent-lane
	// call — the reopen gate's sub_issues read — and with no child
	// returned, nothing else touches it: no comments walk, no edit.
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/210/sub_issues?per_page=100&page=1") {
		t.Fatalf("gh log missing the closed child's reopen-gate read:\n%s", gh)
	}
	if strings.Contains(gh, "issues/210/comments") {
		t.Fatalf("the closed child parent must stay out of the comment lanes:\n%s", gh)
	}
	if containsWholeLine(gh, "gh issue reopen 210 --repo mlhamel/factory") {
		t.Fatalf("no child came back, the closed parent stays closed:\n%s", gh)
	}
	if strings.Contains(gh, "issue edit 210") {
		t.Fatalf("the closed child parent's done label must stand:\n%s", gh)
	}
}

// The #1039 tracker lanes at the caller's level: the verdict rides the
// same Target vocabulary as the six, a live claim is one of the
// conflicts it displaces, a valid tracker costs nothing but its
// standing evidence read, and the completion ladder still flows out of
// a tracker.

func TestReconcileWorkingParentIsTracked(t *testing.T) {
	e, data := relabelEnv(t)
	// #500 is mid-drain on a live claim, #507 open beside it: the
	// parent verdict outranks the working lane (#1039) — the claim is
	// a conflict, not a shield, so tracking takes the label set over.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(500, "OPEN", "", "agent-working"))
	seedLabels(t, data, "500", "agent-working")
	reconSeedSubs(t, data, "500", reconSub(507, "open"))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#500: agent-working -> tracker (open)") {
		t.Fatalf("a claimed parent is tracked, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: tracker: agent-working removed on mlhamel/factory#500") {
		t.Fatalf("want the correction record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/500/sub_issues?per_page=100&page=1") {
		t.Fatalf("working rows must still reach the parent evidence:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 500 --repo mlhamel/factory --remove-label agent-working --add-label tracker") {
		t.Fatalf("gh log missing the tracking verdict:\n%s", gh)
	}
	if strings.Contains(gh, "issues/500/comments") {
		t.Fatalf("the tracking verdict tells no story of its own:\n%s", gh)
	}
}

func TestReconcileTrackerStripsEveryConflict(t *testing.T) {
	e, data := relabelEnv(t)
	// #607 reopened under done-labeled #600 left needs-human standing
	// from an older demotion: two conflicts at once, one verdict.
	// The edit names both removals and the correction line names the
	// full set — whatever combination arrived, tracker is the sole
	// state.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(600, "OPEN", "", "agent-done", "needs-human"))
	seedLabels(t, data, "600", "agent-done", "needs-human")
	reconSeedSubs(t, data, "600", reconSub(607, "open"))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#600: agent-done, needs-human -> tracker (open)") {
		t.Fatalf("want the multi-conflict repair record, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: tracker: agent-done, needs-human removed on mlhamel/factory#600") {
		t.Fatalf("want the full-set correction record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 600 --repo mlhamel/factory --remove-label agent-done --remove-label needs-human --add-label tracker") {
		t.Fatalf("gh log missing the multi-removal edit:\n%s", gh)
	}
	if strings.Contains(gh, "issues/600/comments") {
		t.Fatalf("the standing episode ledger is bypassed on reopen:\n%s", gh)
	}
}

func TestReconcileValidTrackerParentCostsNoVerdictCalls(t *testing.T) {
	e, data := relabelEnv(t)
	// #650 already stands at sole tracker with #657 open: the verdict
	// is a pure keep, the walk's early return fires, and the pass pays
	// nothing beyond the standing reads — no fresh label view, no
	// write, no comment (AC 3; the sub_issues read is the evidence
	// every open issue pays).
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(650, "OPEN", "", "tracker"))
	seedLabels(t, data, "650", "tracker")
	reconSeedSubs(t, data, "650", reconSub(657, "open"))

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("a valid tracker parent must stay silent, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	assertListingsOnly(t, gh, 650)
	if strings.Contains(gh, "issue view 650") || strings.Contains(gh, "issue edit 650") {
		t.Fatalf("the valid tracker must not be re-read or re-written:\n%s", gh)
	}
}

func TestReconcileClosedParentDropsTracker(t *testing.T) {
	for _, tc := range []struct {
		name    string
		labels  []string
		before  string
		after   string
		editLbl string
		// gateRead: the #1040 reopen gate rides a closed parent that
		// carries agent-done — its sub_issues read is part of the
		// price; any other closed provenance skips the parent lanes.
		gateRead bool
	}{
		{"tracker beneath a standing done", []string{"tracker", "agent-done"}, "agent-done, tracker", "agent-done", "tracker", true},
		{"tracker beside provenance only", []string{"tracker", "po-review"}, "po-review, tracker", "po-review", "tracker", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, data := relabelEnv(t)
			// The parent closed: tracking is an open-parent state, so
			// tracker leaves (#1039) and the closed-provenance lane
			// stands. #1040 adds one closed-parent exception: an
			// agent-done issue pays a sub_issues read — the reopen
			// gate — but a closed child list keeps the row closed,
			// no reopen, no correction line.
			reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(700, "CLOSED", "", tc.labels...))
			seedLabels(t, data, "700", tc.labels...)
			reconSeedSubs(t, data, "700", reconSub(800, "closed"))

			out := reconcileLabelState(e, "mlhamel/factory")
			if !containsWholeLine(out, fmt.Sprintf("queue: label reconcile: mlhamel/factory#700: %s -> %s (closed)", tc.before, tc.after)) {
				t.Fatalf("want the closed drop record %q, got:\n%s", tc.before, out)
			}
			if strings.Contains(out, " reopened ") || strings.Contains(out, " removed on ") {
				t.Fatalf("the closed drop is no parent verdict, no reopen, no correction line:\n%s", out)
			}
			gh, _ := reconGh(t)
			if !containsWholeLine(gh, fmt.Sprintf("gh issue edit 700 --repo mlhamel/factory --remove-label %s", tc.editLbl)) {
				t.Fatalf("gh log missing the tracker drop:\n%s", gh)
			}
			if containsWholeLine(gh, "gh issue reopen 700 --repo mlhamel/factory") {
				t.Fatalf("every child is closed, the parent stays closed:\n%s", gh)
			}
			// The reopen gate rides the agent-done strip: the
			// standing-done case pays the read, the po-review one does
			// not (its closed provenance is not agent-done).
			if got := strings.Contains(gh, "issues/700/sub_issues?per_page=100&page=1"); got != tc.gateRead {
				t.Fatalf("reopen-gate sub_issues read = %v, want %v:\n%s", got, tc.gateRead, gh)
			}
		})
	}
}

func TestReconcileTrackerParentCompletesWhenChildrenClose(t *testing.T) {
	e, data := relabelEnv(t)
	// #757 closed under tracked #750: the completion ladder flows out
	// of a tracker too — the last child closing mints agent-done and
	// tells the story, and the tracker label it displaces is not a
	// parent-lane correction (no open child any more).
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(750, "OPEN", "", "tracker"))
	seedLabels(t, data, "750", "tracker")
	reconSeedSubs(t, data, "750", reconSub(757, "closed"))
	reconSeedComments(t, data, "750")
	// #1040: the acceptance read rides the mint — a boxless body
	// carries no criteria, so the completion story closes #750.
	reconSeedView(t, data, "750", "Done when every child is closed.")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#750: tracker -> agent-done (open)") {
		t.Fatalf("want the tracking parent's mint record, got:\n%s", out)
	}
	if strings.Contains(out, " removed on ") {
		t.Fatalf("the mint is no parent verdict, no correction line:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#750: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the parent's close record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue view 750 --repo mlhamel/factory --json body") {
		t.Fatalf("gh log missing the body read:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 750 --repo mlhamel/factory --remove-label tracker --add-label agent-done") {
		t.Fatalf("gh log missing the mint edit:\n%s", gh)
	}
	if !strings.Contains(gh, reconSentinel("757")) {
		t.Fatalf("the comment must carry the episode sentinel:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue close 750 --repo mlhamel/factory --reason completed") {
		t.Fatalf("gh log missing the completed close:\n%s", gh)
	}
}

func TestReconcileUnlabeledParentStaysOnTheSkipLane(t *testing.T) {
	e, data := relabelEnv(t)
	// #760 has open children but no labels at all: the label-free skip
	// lane predates #1039 and it still holds — the pass pays no
	// sub-issue read for a row it has no state to judge, and the
	// machine-level tracker add is not claimed from here.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(760, "OPEN", ""))
	reconSeedSubs(t, data, "760", reconSub(761, "open"))

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("a label-free row is not the machine's to judge, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	assertListingsOnly(t, gh)
}

func TestReconcileChildReopenRestoresTracker(t *testing.T) {
	e, data := relabelEnv(t)
	// #407 came back open after #402's completion episode — the comment
	// naming it already stands, but the label must leave: tracking is
	// restored, agent-done is a conflict to remove, and the restore
	// posts nothing (#1039 — the #922 needs-human demotion made way
	// for the parent lane). #409 is a brand-new open submission on
	// done-labeled #403: the same verdict.
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(402, "OPEN", "", "agent-done"),
		reconRow(403, "OPEN", "", "agent-done"))
	seedLabels(t, data, "402", "agent-done")
	seedLabels(t, data, "403", "agent-done")
	reconSeedSubs(t, data, "402", reconSub(407, "open"))
	reconSeedSubs(t, data, "403", reconSub(409, "open"))
	reconSeedComments(t, data, "402", reconCompletedBody("407"))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: agent-done -> tracker (open)") {
		t.Fatalf("want the reopened parent's tracking restore, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: tracker: agent-done removed on mlhamel/factory#402") {
		t.Fatalf("want the reopened parent's correction record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#403: agent-done -> tracker (open)") {
		t.Fatalf("want the new child's tracking restore:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: tracker: agent-done removed on mlhamel/factory#403") {
		t.Fatalf("want the new child's correction record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 402 --repo mlhamel/factory --remove-label agent-done --add-label tracker") {
		t.Fatalf("gh log missing the reopened parent's restore:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 403 --repo mlhamel/factory --remove-label agent-done --add-label tracker") {
		t.Fatalf("gh log missing the new child's restore:\n%s", gh)
	}
	if strings.Contains(gh, "issue comment") || strings.Contains(gh, "issues/402/comments") {
		t.Fatalf("a restore tells no story of its own and bypasses the standing ledger:\n%s", gh)
	}
}

func TestReconcileAlreadyDoneParentClosesBehindItsStory(t *testing.T) {
	e, data := relabelEnv(t)
	// The mint already landed on an earlier pass: #402 still open, still
	// agent-done, the sentinel comment naming #407 standing. The walk
	// re-reads the episode ledger, recognizes the same set — no re-edit,
	// no re-comment — and #1040 lets the close ride behind the standing
	// story: a boxless body carries no criteria to park on.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "agent-done"))
	seedLabels(t, data, "402", "agent-done")
	reconSeedSubs(t, data, "402", reconSub(407, "closed"))
	reconSeedComments(t, data, "402", reconCompletedBody("407"))
	reconSeedView(t, data, "402", "")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the standing parent's close record, got:\n%s", out)
	}
	if strings.Contains(out, " -> ") || strings.Contains(out, "comment naming") {
		t.Fatalf("no re-edit, no re-comment — only the close rides, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1",
		"gh api repos/mlhamel/factory/issues/402/comments?per_page=100&page=1 --jq .",
		"gh issue view 402 --repo mlhamel/factory --json body",
		"gh issue close 402 --repo mlhamel/factory --reason completed",
	))
}

func TestReconcileChangedClosedSetBeginsNewEpisode(t *testing.T) {
	e, data := relabelEnv(t)
	// #402 stands at sole agent-done from its earlier episode on #407;
	// #409 arrives already closed under the still-open parent. The
	// closed set changed without a demotion in between, so a new
	// episode opens — a fresh comment naming both — while the standing
	// label needs no touching. The ledger seeds only the old set: the
	// new post is the check's own decision, not a stub artifact.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "agent-done"))
	seedLabels(t, data, "402", "agent-done")
	reconSeedSubs(t, data, "402", reconSub(407, "closed"), reconSub(409, "closed"))
	reconSeedComments(t, data, "402", reconCompletedBody("407"))
	reconSeedView(t, data, "402", "")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: completion comment naming the finished sub-issues posted") {
		t.Fatalf("the changed set must open a new episode, got:\n%s", out)
	}
	if strings.Contains(out, " -> ") {
		t.Fatalf("the standing label needs no touching, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1") {
		t.Fatalf("the parent's sub-issues must be read through the real listing:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/comments?per_page=100&page=1 --jq .") {
		t.Fatalf("the episode ledger must be read before posting:\n%s", gh)
	}
	if !containsFragment(gh, "gh issue comment 402 --repo mlhamel/factory --body Queue drainer: this parent's sub-issues #407, #409 are closed, so the parent is marked agent-done. Reopening or adding a child hands it back.") {
		t.Fatalf("gh log missing the new-episode comment:\n%s", gh)
	}
	if !strings.Contains(gh, reconSentinel("407,409")) {
		t.Fatalf("the new comment must name the new set:\n%s", gh)
	}
	if strings.Contains(gh, "issue edit 402") {
		t.Fatalf("a comment-only episode must not touch the standing label:\n%s", gh)
	}
	// #1040: the fresh comment is the story the completed close rides.
	if !containsWholeLine(gh, "gh issue close 402 --repo mlhamel/factory --reason completed") {
		t.Fatalf("gh log missing the completed close:\n%s", gh)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the completed close record:\n%s", out)
	}
}

func TestReconcileSubIssueLookupFailureSkipsAndContinues(t *testing.T) {
	e, data := relabelEnv(t)
	// #402's sub_issues read returns garbage: the parent's evidence is
	// simply not computed — no mint, no demotion, no label drift — and
	// the pass moves on to #403, whose completed children mint normally.
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(402, "OPEN", "", "needs-triage"),
		reconRow(403, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	seedLabels(t, data, "403", "needs-triage")
	writeStubData(t, data, "subissues-402", "not-json")
	reconSeedSubs(t, data, "403", reconSub(409, "closed"))
	reconSeedComments(t, data, "403")
	reconSeedView(t, data, "403", "")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsFragment(out, "queue: label reconcile: mlhamel/factory#402: WARNING sub-issue lookup failed — labels untouched, the pass continues") {
		t.Fatalf("want the sub-issue warning, got:\n%s", out)
	}
	if !strings.Contains(out, "scanned 2, repaired 1") {
		t.Fatalf("the pass must continue past the skipped parent:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue edit 402") || strings.Contains(gh, "issues/402/comments") {
		t.Fatalf("the failed read must leave the parent untouched:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 403 --repo mlhamel/factory --remove-label needs-triage --add-label agent-done") {
		t.Fatalf("gh log missing the continued mint:\n%s", gh)
	}
	if !strings.Contains(gh, "gh issue comment 403 ") {
		t.Fatalf("the continued parent's comment must be told:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue close 403 --repo mlhamel/factory --reason completed") {
		t.Fatalf("gh log missing the continued parent's completed close:\n%s", gh)
	}
}

func TestReconcileSubIssueListingRateLimitedStopsThePass(t *testing.T) {
	e, data := relabelEnv(t)
	// #402's sub_issues read is the pass's first — a throttle stops the
	// pass right there, and #403's repair waits for the next one.
	t.Setenv("GH_STUB_SUBISSUES_RC", "403")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(402, "OPEN", "", "needs-triage"),
		reconRow(403, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	seedLabels(t, data, "403", "needs-triage")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: WARNING sub-issue listing rate limited — stopping the pass, resuming on the next one") {
		t.Fatalf("want the rate-limit note, got:\n%s", out)
	}
	if strings.Contains(out, "403:") {
		t.Fatalf("a throttled pass must stop before the remaining objects:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1") {
		t.Fatalf("gh log must show the read that hit the wall:\n%s", gh)
	}
	if strings.Contains(gh, "issues/403") || strings.Contains(gh, "issue edit") {
		t.Fatalf("a throttled pass must leave the remaining objects to the next one:\n%s", gh)
	}
}

func TestReconcileSubIssueListingPaginatesBeforeTheMint(t *testing.T) {
	e, data := relabelEnv(t)
	// 120 direct children close in two hundred-row listings: page 1 is
	// full, page 2 carries the rest. A single-page read stops mid-
	// listing — the walk must land on the short second page before the
	// mint counts the set, and the comment must name the later children.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	page1 := make([]string, 0, 100)
	page2 := make([]string, 0, 20)
	for n := 1; n <= 120; n++ {
		if n <= 100 {
			page1 = append(page1, reconSub(n, "closed"))
		} else {
			page2 = append(page2, reconSub(n, "closed"))
		}
	}
	writeStubData(t, data, "subissues-402", "["+strings.Join(page1, ",")+"]")
	writeStubData(t, data, "subissues-402-page2", "["+strings.Join(page2, ",")+"]")
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsFragment(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the completion-comment record, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1") {
		t.Fatalf("gh log missing the full first-page read:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=2") {
		t.Fatalf("a full hundred-child page is mid-listing, the read must continue:\n%s", gh)
	}
	if strings.Contains(gh, "page=3") {
		t.Fatalf("a short page closes the walk, no page 3:\n%s", gh)
	}
	if !containsFragment(gh, "#99, #100") {
		t.Fatalf("the posted comment must name the page-1 children across the boundary:\n%s", gh)
	}
	if !containsFragment(gh, "#119, #120") {
		t.Fatalf("the posted comment must name the page-2 children:\n%s", gh)
	}
}

func TestReconcileCommentCheckReadsPastTheHundredthComment(t *testing.T) {
	e, data := relabelEnv(t)
	// A full hundred older comments push the standing sentinel onto the
	// second page: the single-page read saw none and re-posted the
	// completion comment on every pass. The paginated check walks to
	// page 2, finds the episode's own comment, and keeps the pass
	// silent — the mint stands, nothing is said again.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	page1 := make([]string, 0, 100)
	for n := 0; n < 100; n++ {
		page1 = append(page1, fmt.Sprintf(`{"body":"pass chatter %d"}`, n))
	}
	writeStubData(t, data, "issuecomments-402", "["+strings.Join(page1, ",")+"]")
	reconSeedComments(t, data, "402-page2", reconCompletedBody("407"))
	reconSeedSubs(t, data, "402", reconSub(407, "closed"))
	reconSeedView(t, data, "402", "")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsFragment(out, "needs-triage -> agent-done (open)") {
		t.Fatalf("want the mint, got:\n%s", out)
	}
	if strings.Contains(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("the standing sentinel must keep the pass silent, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/comments?per_page=100&page=2 --jq .") {
		t.Fatalf("a full hundred-comment page is mid-listing, the check must continue:\n%s", gh)
	}
	if strings.Contains(gh, "gh issue comment 402 ") {
		t.Fatalf("no episode comment may be re-posted:\n%s", gh)
	}
	// #1040: the standing sentinel is the story, and the boxless body
	// carries nothing to park on — the completed close rides it.
	if !containsWholeLine(gh, "gh issue close 402 --repo mlhamel/factory --reason completed") {
		t.Fatalf("gh log missing the completed close:\n%s", gh)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the completed close record:\n%s", out)
	}
}

// reconGhCalls prices a pass exactly: the stub logs each gh call as a
// "gh …" line and a comment's body as continuation lines beneath its
// POST — only the "gh " prefixes are calls, so the count ignores the
// bodies. The acceptance lanes price every call: an extra read is a
// regression.
func reconGhCalls(t *testing.T, gh string, want int) {
	t.Helper()
	n := 0
	for _, line := range strings.Split(gh, "\n") {
		if strings.HasPrefix(line, "gh ") {
			n++
		}
	}
	if n != want {
		t.Fatalf("want exactly %d gh calls, got %d:\n%s", want, n, gh)
	}
}

// The #1040 acceptance tests: the completion lane's gate. A parent with
// every checkbox confirmed done closes behind its one completion
// comment (AC1); a mapped box whose sub-issue the listing does not
// close holds the close and parks the parent (AC2); an unmapped
// criterion is quoted verbatim, never guessed at (AC3); a box that
// demands human verification is the human's alone (AC4); and a close
// that fails mid-lane leaves no partial state — the episode stands,
// the next pass closes quietly (AC8).

func TestReconcileParentClosesWhenEveryMappedBoxConfirms(t *testing.T) {
	e, data := relabelEnv(t)
	// AC1: both mapped boxes' sub-issues report closed — the pass flips
	// the boxes in one body edit, posts the ONE completion comment and
	// closes the parent as completed behind it. Nothing parks.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(507, "closed"), reconSub(508, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "## Acceptance criteria\n\n- [ ] criterion A (#507)\n- [ ] criterion B (#508)\n")
	// The flip must persist the body like the real gh, so the pass
	// after this one reads the boxes checked and never re-flips.
	t.Setenv("GH_STUB_BODY_PERSIST", "1")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: flipped 2 mapped AC box(es) — #507, #508 confirmed done by closed sub-issues") {
		t.Fatalf("want the box-flip record, got:\n%s", out)
	}
	if !containsFragment(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the comment record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the close record:\n%s", out)
	}
	if strings.Contains(out, "acceptance criteria are not confirmed done") {
		t.Fatalf("no criterion blocks a fully confirmed parent, got:\n%s", out)
	}
	// The flip landed: the persisted body reads both boxes checked.
	persisted, err := os.ReadFile(data + "/view-402")
	if err != nil {
		t.Fatalf("read back the persisted body: %v", err)
	}
	if !strings.Contains(string(persisted), "[x] criterion A (#507)") ||
		!strings.Contains(string(persisted), "[x] criterion B (#508)") {
		t.Fatalf("want both boxes flipped in the persisted body:\n%s", string(persisted))
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 11)
	for _, want := range []string{
		"gh issue list --repo mlhamel/factory --state all --limit 1000 --json number,state,title,labels,body",
		"gh pr list --repo mlhamel/factory --state all --limit 200 --json number,state,title,labels,body",
		"gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1",
		"gh issue view 402 --repo mlhamel/factory --json body",
		"gh issue view 402 --repo mlhamel/factory --json labels --jq [.labels[].name]",
		"gh issue edit 402 --repo mlhamel/factory --remove-label needs-triage --add-label agent-done",
		"gh api repos/mlhamel/factory/issues/402/comments?per_page=100&page=1 --jq .",
		"gh issue close 402 --repo mlhamel/factory --reason completed",
	} {
		if !containsWholeLine(gh, want) {
			t.Fatalf("gh log missing %q:\n%s", want, gh)
		}
	}
	if !containsFragment(gh, "gh issue edit 402 --repo mlhamel/factory --body-file") {
		t.Fatalf("gh log missing the box-flip edit:\n%s", gh)
	}
	if !containsFragment(gh, "gh issue comment 402 --repo mlhamel/factory --body Queue drainer: this parent's sub-issues #507, #508 are closed, so the parent is marked agent-done. Reopening or adding a child hands it back.") {
		t.Fatalf("gh log missing the completion comment:\n%s", gh)
	}
	if !strings.Contains(gh, reconSentinel("507,508")) {
		t.Fatalf("the completion comment must carry the episode sentinel:\n%s", gh)
	}
	if strings.Contains(gh, "agent-blocked") {
		t.Fatalf("no park comment rides a fully confirmed parent:\n%s", gh)
	}
}

func TestReconcileMappedBoxWithUnclosedChildHoldsTheClose(t *testing.T) {
	e, data := relabelEnv(t)
	// AC2: criterion A's sub-issue #507 is closed and its box flips;
	// criterion B maps to #509, a number the sub-issue listing never
	// names — the listing is the whole truth — so that box is NOT
	// flipped and the close holds: the parent parks open, the blocking
	// line quoted verbatim, agent-done and needs-human minted in the
	// same single edit, and no close call at all.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(507, "closed"), reconSub(508, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "## Acceptance criteria\n\n- [ ] criterion A (#507)\n- [ ] criterion B (#509)\n")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: flipped 1 mapped AC box(es) — #507 confirmed done by closed sub-issues") {
		t.Fatalf("want the confirmed box's flip record, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done, needs-human (open)") {
		t.Fatalf("want the parked parent's mint:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: blocked-criteria comment naming the unconfirmed criteria posted") {
		t.Fatalf("want the park record:\n%s", out)
	}
	if strings.Contains(out, "parent closed as completed") || strings.Contains(out, "flipped 2") {
		t.Fatalf("an unclosed mapped criterion must hold the close, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 10)
	if !containsWholeLine(gh, "gh issue edit 402 --repo mlhamel/factory --remove-label needs-triage --add-label agent-done --add-label needs-human") {
		t.Fatalf("the park mints both labels in one edit:\n%s", gh)
	}
	if !containsFragment(gh, "gh issue comment 402 --repo mlhamel/factory --body Queue drainer: this parent stays open — 1 acceptance criteria are not confirmed done:") {
		t.Fatalf("gh log missing the park comment:\n%s", gh)
	}
	if !containsFragment(gh, "- the criterion's sub-issues are not all closed yet: #509 — quoted:\n\n  ```\n  - [ ] criterion B (#509)\n  ```") {
		t.Fatalf("the park must quote the blocking criterion verbatim:\n%s", gh)
	}
	if !strings.Contains(gh, "queue-drainer:agent-blocked") {
		t.Fatalf("the park comment must carry its sentinel:\n%s", gh)
	}
	if strings.Contains(gh, "gh issue close") {
		t.Fatalf("a parked parent may not close:\n%s", gh)
	}
}

func TestReconcileUnmappedCriterionIsQuotedVerbatim(t *testing.T) {
	e, data := relabelEnv(t)
	// AC3: a criterion with no (#N) mapping — and a degraded one whose
	// #508 rides mid-line instead of trailing — are blockers the pass
	// names by quoting their lines verbatim: a mapping is never guessed
	// at. One mapped, closed box's flip goes through; the parked parent
	// opens with both quotes and stays open.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(507, "closed"), reconSub(508, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "## Acceptance criteria\n\n- [x] criterion A (#507)\n- [ ] criterion C without any issue reference\n- [ ] verify #508 end to end\n")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: blocked-criteria comment naming the unconfirmed criteria posted") {
		t.Fatalf("want the park record, got:\n%s", out)
	}
	if strings.Contains(out, "flipped") || strings.Contains(out, "parent closed as completed") {
		t.Fatalf("unmapped criteria are not machine's to flip or close, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 9)
	for _, want := range []string{
		"gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1",
		"gh issue view 402 --repo mlhamel/factory --json body",
		"gh issue view 402 --repo mlhamel/factory --json labels --jq [.labels[].name]",
		"gh issue edit 402 --repo mlhamel/factory --remove-label needs-triage --add-label agent-done --add-label needs-human",
	} {
		if !containsWholeLine(gh, want) {
			t.Fatalf("gh log missing %q:\n%s", want, gh)
		}
	}
	for _, want := range []string{
		"- no compliant `(#N)` sub-issue mapping — the criterion is never guessed at — quoted:\n\n  ```\n  - [ ] criterion C without any issue reference\n  ```",
		"- no compliant `(#N)` sub-issue mapping — the criterion is never guessed at — quoted:\n\n  ```\n  - [ ] verify #508 end to end\n  ```",
	} {
		if !containsFragment(gh, want) {
			t.Fatalf("the park must quote the unmapped criterion verbatim:\n%s", gh)
		}
	}
	if strings.Contains(gh, "--body-file") || strings.Contains(gh, "gh issue close") {
		t.Fatalf("an unmapped criterion neither flips a box nor closes the parent:\n%s", gh)
	}
}

func TestReconcileHumanVerificationCriterionStaysWithTheHuman(t *testing.T) {
	e, data := relabelEnv(t)
	// AC4: the criterion is perfectly mapped to a closed sub-issue —
	// still it demands human verification, the box never flips and the
	// close holds: the parent parks open and the machine's note says
	// the box flips only when a human checks it.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(508, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "## Acceptance criteria\n\n- [ ] human verification needed: criterion D (#508)\n")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done, needs-human (open)") {
		t.Fatalf("want the parked parent's mint, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: blocked-criteria comment naming the unconfirmed criteria posted") {
		t.Fatalf("want the park record:\n%s", out)
	}
	if strings.Contains(out, "flipped") || strings.Contains(out, "parent closed as completed") {
		t.Fatalf("a human-verification box is never flipped by the machine, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 9)
	if !containsFragment(gh, "- human verification is required — the box flips only when a human checks it — quoted:\n\n  ```\n  - [ ] human verification needed: criterion D (#508)\n  ```") {
		t.Fatalf("the park must quote the human-verification line verbatim:\n%s", gh)
	}
	if strings.Contains(gh, "--body-file") || strings.Contains(gh, "gh issue close") {
		t.Fatalf("a human-verification box neither flips nor closes:\n%s", gh)
	}
}

func TestReconcileParentCloseFailureRetriesOnTheNextPass(t *testing.T) {
	e, data := relabelEnv(t)
	// AC8: a close that fails mid-lane fakes nothing — the mint and the
	// ONE completion comment stand, the failure records its warning and
	// the marker stays unwritten; the next pass recognizes the standing
	// sentinel, re-speaks nothing and closes quietly.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(407, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", "Done when the children close.")
	t.Setenv("GH_STUB_ISSUE_CLOSE_RC", "1")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done (open)") {
		t.Fatalf("want the standing mint, got:\n%s", out)
	}
	if !containsFragment(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("the episode speaks before the close rides:\n%s", out)
	}
	if !containsFragment(out, "WARNING parent close failed — it retries on the next pass") {
		t.Fatalf("want the close-failure warning:\n%s", out)
	}
	if strings.Contains(out, "parent closed as completed") {
		t.Fatalf("a failed close must not claim the parent closed, got:\n%s", out)
	}
	gh1, _ := reconGh(t)
	reconGhCalls(t, gh1, 10)
	if !containsWholeLine(gh1, "gh issue close 402 --repo mlhamel/factory --reason completed") {
		t.Fatalf("the failed close must still name its call:\n%s", gh1)
	}
	if marker, err := os.ReadFile(data + "/issue-closes"); err == nil && strings.TrimSpace(string(marker)) != "" {
		t.Fatalf("a failed close must not mark the parent closed, got marker:\n%s", string(marker))
	}

	// Second pass: the mint stands, the sentinel tells the story, the
	// close rides behind it and marks the parent.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "agent-done"))
	seedLabels(t, data, "402", "agent-done")
	reconSeedComments(t, data, "402", reconCompletedBody("407"))
	t.Setenv("GH_STUB_ISSUE_CLOSE_RC", "")

	out2 := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out2, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the retry's close record, got:\n%s", out2)
	}
	if strings.Contains(out2, " -> ") || strings.Contains(out2, "comment naming") || strings.Contains(out2, "WARNING") {
		t.Fatalf("the retry re-speaks nothing, got:\n%s", out2)
	}
	gh2, _ := reconGh(t)
	reconGhCalls(t, gh2, 16)
	if n := strings.Count(gh2, "gh issue comment 402 --repo mlhamel/factory --body"); n != 1 {
		t.Fatalf("the retry must not re-speak the episode, %d comment posts:\n%s", n, gh2)
	}
	if marker, err := os.ReadFile(data + "/issue-closes"); err != nil {
		t.Fatalf("read back the close marker: %v", err)
	} else if !strings.Contains(string(marker), "402") {
		t.Fatalf("want the completed close marked, got:\n%s", string(marker))
	}
}

// The #1275 tests: the head-mapped `(#N) text` grammar rides the flip
// and the park like the tail shape does, a wrapped criterion folds into
// ONE whole line before any gate or quote sees it, the park quote is a
// code fence the criterion's own backticks cannot close, and the park
// sentinel is a short, reproducible hash of the blocker set.

func TestReconCriterionTextFoldsTheWrap(t *testing.T) {
	// fold: continuations join, a blank line and a flush-left line stop.
	lines := []string{
		"- [ ] (#509) head line starts the criterion",
		"      first continuation folds in",
		"      second continuation folds in",
		"",
		"- [ ] (#510) next criterion after a blank line",
		"prose flush-left is the next item, never a wrap",
		"- [ ] (#511) criterion before a flush-left stop",
	}
	wants := map[int]string{
		0: "- [ ] (#509) head line starts the criterion first continuation folds in second continuation folds in",
		4: "- [ ] (#510) next criterion after a blank line",
		6: "- [ ] (#511) criterion before a flush-left stop",
	}
	for i, want := range wants {
		if got := reconCriterionText(lines, i); got != want {
			t.Errorf("reconCriterionText(%d):\n%q\nwant:\n%q", i, got, want)
		}
	}
	// an indented checkbox is its own criterion, never this one's wrap.
	nested := []string{
		"- [ ] (#509) parent criterion",
		"      - [ ] (#510) indented child box does not fold",
		"      and this line never joins",
	}
	if got := reconCriterionText(nested, 0); got != "- [ ] (#509) parent criterion" {
		t.Errorf("an indented child box must start its own criterion, got:\n%q", got)
	}
}

func TestReconParkItemFenceGrowsPastBackticks(t *testing.T) {
	// no backticks and single-backtick runs ride the plain triple fence;
	// a longer run grows the fence one past it, so the quote never
	// closes early.
	note := reconACNote{Why: "why text", Line: "- [ ] criterion with `inline` spans"}
	want := "- why text — quoted:\n\n  ```\n  - [ ] criterion with `inline` spans\n  ```"
	if got := reconParkItem(note); got != want {
		t.Fatalf("reconParkItem single-backtick:\n%q\nwant:\n%q", got, want)
	}
	triple := reconACNote{Why: "why text", Line: "- [ ] criterion with ```triple``` spans"}
	wantTriple := "- why text — quoted:\n\n  ````\n  - [ ] criterion with ```triple``` spans\n  ````"
	if got := reconParkItem(triple); got != wantTriple {
		t.Fatalf("reconParkItem triple-backtick:\n%q\nwant:\n%q", got, wantTriple)
	}
}

func TestReconSentinelKeyIsShortStableAndDistinct(t *testing.T) {
	a := reconSentinelKey([]string{"why one - [ ] line one", "why two - [ ] line two"})
	b := reconSentinelKey([]string{"why one - [ ] line one", "why two - [ ] line two"})
	c := reconSentinelKey([]string{"why one - [ ] line one", "why two - [ ] line two changed"})
	if a != b {
		t.Fatalf("the same blocker set must reproduce its key byte-identically:\n%q\n%q", a, b)
	}
	if a == c {
		t.Fatalf("a changed blocker set must mint a new key, got %q twice", a)
	}
	if len(a) != 16 {
		t.Fatalf("the key must stay 16 hex chars, got %d: %q", len(a), a)
	}
	for _, r := range a {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("the key must stay lowercase hex, got %q", a)
		}
	}
}

func TestReconcileHeadMappedBoxesCloseTheParent(t *testing.T) {
	e, data := relabelEnv(t)
	// AC1: the head-mapped shape flips and completes like the tail shape
	// does — both boxes' refs report closed, the pass flips them in one
	// body edit, posts the ONE completion comment and closes the parent.
	body := strings.Join([]string{
		"## Acceptance criteria",
		"",
		"- [ ] (#507) criterion A ships",
		"- [ ] criterion B (#508)",
		"",
	}, "\n")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(507, "closed"), reconSub(508, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", body)
	t.Setenv("GH_STUB_BODY_PERSIST", "1")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: flipped 2 mapped AC box(es) — #507, #508 confirmed done by closed sub-issues") {
		t.Fatalf("want the box-flip record, got:\n%s", out)
	}
	if !containsFragment(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the comment record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: parent closed as completed — every sub-issue and every acceptance criterion confirmed done") {
		t.Fatalf("want the close record:\n%s", out)
	}
	if strings.Contains(out, "acceptance criteria are not confirmed done") {
		t.Fatalf("no criterion blocks a fully confirmed parent, got:\n%s", out)
	}
	persisted, err := os.ReadFile(data + "/view-402")
	if err != nil {
		t.Fatalf("read back the persisted body: %v", err)
	}
	if !strings.Contains(string(persisted), "[x] (#507) criterion A ships") ||
		!strings.Contains(string(persisted), "[x] criterion B (#508)") {
		t.Fatalf("want both boxes flipped in the persisted body:\n%s", string(persisted))
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 11)
	if !containsFragment(gh, "gh issue edit 402 --repo mlhamel/factory --body-file") {
		t.Fatalf("gh log missing the box-flip edit:\n%s", gh)
	}
	if strings.Contains(gh, "agent-blocked") {
		t.Fatalf("no park comment rides a fully confirmed parent:\n%s", gh)
	}
}

func TestReconcileWrappedCriterionIsQuotedWhole(t *testing.T) {
	e, data := relabelEnv(t)
	// AC2: a head-mapped criterion wraps across four lines; the park
	// quotes it WHOLE — the box line joined with its continuations —
	// inside a fence its own backticks cannot close. The closed sibling
	// still flips in the same pass.
	body := strings.Join([]string{
		"## Acceptance criteria",
		"",
		"- [ ] criterion E (#508)",
		"",
		"- [ ] (#509) `opencode/bin/gh-app-token` exists and is executable; no tracked file",
		"      still references the path `openhands/bin/gh-app-token` (historical",
		"      records excepted); the base image COPY names the new",
		"      location.",
	}, "\n")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(508, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", body)

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: flipped 1 mapped AC box(es) — #508 confirmed done by closed sub-issues") {
		t.Fatalf("want the closed sibling's flip record, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done, needs-human (open)") {
		t.Fatalf("want the parked parent's mint:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: blocked-criteria comment naming the unconfirmed criteria posted") {
		t.Fatalf("want the park record:\n%s", out)
	}
	if strings.Contains(out, "parent closed as completed") || strings.Contains(out, "flipped 2") {
		t.Fatalf("a wrapped unclosed criterion must hold the close, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 10)
	wantQuote := "- the criterion's sub-issues are not all closed yet: #509 — quoted:\n\n  ```\n" +
		"  - [ ] (#509) `opencode/bin/gh-app-token` exists and is executable; no tracked file" +
		" still references the path `openhands/bin/gh-app-token` (historical records excepted);" +
		" the base image COPY names the new location.\n  ```"
	if !containsFragment(gh, wantQuote) {
		t.Fatalf("the park must quote the wrapped criterion whole inside a plain fence:\n%s", gh)
	}
	if !containsFragment(gh, "gh issue edit 402 --repo mlhamel/factory --body-file") {
		t.Fatalf("gh log missing the closed sibling's flip edit:\n%s", gh)
	}
	if strings.Contains(gh, "gh issue close") {
		t.Fatalf("a parked parent may not close:\n%s", gh)
	}
}

func TestReconcileWrappedHumanVerificationLineStaysWithTheHuman(t *testing.T) {
	e, data := relabelEnv(t)
	// AC4: "human verification" wraps across the fold — the gate reads
	// the whole criterion, so the box never flips and the park quotes it
	// whole; a box-line-only read would have flipped it.
	body := strings.Join([]string{
		"## Acceptance criteria",
		"",
		"- [ ] (#508) this criterion demands",
		"      human verification before the",
		"      close lands.",
	}, "\n")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(508, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", body)

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done, needs-human (open)") {
		t.Fatalf("want the parked parent's mint, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: blocked-criteria comment naming the unconfirmed criteria posted") {
		t.Fatalf("want the park record:\n%s", out)
	}
	if strings.Contains(out, "flipped") || strings.Contains(out, "parent closed as completed") {
		t.Fatalf("a wrapped human-verification box is never flipped by the machine, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 9)
	wantQuote := "- human verification is required — the box flips only when a human checks it — quoted:\n\n  ```\n" +
		"  - [ ] (#508) this criterion demands human verification before the close lands.\n  ```"
	if !containsFragment(gh, wantQuote) {
		t.Fatalf("the park must quote the wrapped human-verification line whole:\n%s", gh)
	}
	if strings.Contains(gh, "--body-file") || strings.Contains(gh, "gh issue close") {
		t.Fatalf("a human-verification box neither flips nor closes:\n%s", gh)
	}
}

func TestReconcileParkedCommentRerunIsIdempotent(t *testing.T) {
	e, data := relabelEnv(t)
	// AC3: the park's sentinel is a short hash of the blocker set — the
	// same set stays silent on the next pass, and the short key rides
	// the posted comment verbatim.
	body := strings.Join([]string{
		"## Acceptance criteria",
		"",
		"- [x] criterion A (#507)",
		"- [ ] criterion C without any issue reference",
		"- [ ] verify #508 end to end",
	}, "\n")
	seed := func() {
		reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
		seedLabels(t, data, "402", "needs-triage")
		reconSeedSubs(t, data, "402", reconSub(507, "closed"), reconSub(508, "closed"))
		reconSeedComments(t, data, "402")
		reconSeedView(t, data, "402", body)
	}
	seed()

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: blocked-criteria comment naming the unconfirmed criteria posted") {
		t.Fatalf("want pass one's park record, got:\n%s", out)
	}
	// The expected body, assembled exactly the way the pass builds it —
	// the notes come from reconACNotes, the items from reconParkItem,
	// the sentinel from reconSentinelKey.
	notes := reconACNotes(strings.Split(body, "\n"), map[int]bool{507: true, 508: true}, nil)
	key := make([]string, 0, len(notes))
	items := make([]string, 0, len(notes))
	for _, n := range notes {
		key = append(key, n.Why+" "+n.Line)
		items = append(items, reconParkItem(n))
	}
	wantBody := fmt.Sprintf("Queue drainer: this parent stays open — %d acceptance criteria are not confirmed done:\n\n%s\n\nWhen the remaining criteria are done the next reconcile pass closes the parent.\n\n%s",
		len(notes), strings.Join(items, "\n"),
		fmt.Sprintf("<!-- queue-drainer:agent-blocked %s -->", reconSentinelKey(key)))
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 9)
	if !containsFragment(gh, wantBody) {
		t.Fatalf("pass one must post the exact parked body:\n%s", gh)
	}
	if len(reconSentinelKey(key)) != 16 {
		t.Fatalf("the park sentinel key must stay 16 hex chars")
	}

	// Pass two: the same blocker set, the posted comment now on the
	// listing — the short sentinel suppresses the re-speech.
	seed()
	reconSeedComments(t, data, "402", wantBody)

	out2 := reconcileLabelState(e, "mlhamel/factory")
	if strings.Contains(out2, "blocked-criteria comment naming") || strings.Contains(out2, "WARNING") {
		t.Fatalf("an unchanged blocker set must stay silent, got:\n%s", out2)
	}
	gh2, _ := reconGh(t)
	// gh2 is the cumulative stub log — pass one's nine posting calls
	// plus pass two's eight quiet ones (same read set, the standing
	// comment suppresses the second POST) — the same accounting the
	// close-retry test pins.
	reconGhCalls(t, gh2, 17)
	if n := strings.Count(gh2, "gh issue comment 402 --repo mlhamel/factory --body"); n != 1 {
		t.Fatalf("the re-run must not re-speak the park, %d comment posts:\n%s", n, gh2)
	}
	if strings.Contains(gh2, "gh issue close") {
		t.Fatalf("a parked parent may not close:\n%s", gh2)
	}
}

func TestReconcileIssue1205ShapedParentFlipsAndParksByShape(t *testing.T) {
	e, data := relabelEnv(t)
	// AC1: the real mlhamel/factory#1205 body shape — head-mapped
	// criteria with 6-space continuations, one comma-no-space degraded
	// line, backticks throughout. Every closed-refs head-mapped box
	// flips in one edit; the degraded criterion parks quoted whole.
	body := strings.Join([]string{
		"# Drop openhands residue",
		"",
		"## Acceptance criteria",
		"",
		"- [ ] (#1234) `git ls-files openhands/` is empty.",
		"- [ ] (#1231) `opencode/bin/gh-app-token` exists and is executable; no tracked file",
		"      still references the path `openhands/bin/gh-app-token` (historical",
		"      records — CHANGELOG, eval/results, specs — excepted); the base image",
		"      COPY, `docker/session-run.sh` and the e2e helper lookup name the new",
		"      location.",
		"- [ ] (#1231) The `~/.config/openhands/` host fallback path is unchanged wherever it",
		"      appeared before (diff must not rename it).",
		"- [ ] (#1233) `renovate.json` has no `@openhands/agent-canvas` custom manager;",
		"      `versions.env` carries no `AGENT_CANVAS_VERSION`; `versions.yml`",
		"      no longer queries agent-canvas, and neither does `status.sh`.",
		"- [ ] (#1232,1233) The shell suite carries no openhands/canvas/oh-fix cases, no orphan",
		"      `run_case` registrations, and no orphan stub fixtures, and stays green:",
		"      `make test-shell` (including the sync/status cases 15-17, 19, 20, 26,",
		"      27 asserting the retired rows/hints are gone).",
		"",
	}, "\n")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "needs-triage"))
	seedLabels(t, data, "402", "needs-triage")
	reconSeedSubs(t, data, "402", reconSub(1231, "closed"), reconSub(1233, "closed"), reconSub(1234, "closed"))
	reconSeedComments(t, data, "402")
	reconSeedView(t, data, "402", body)
	t.Setenv("GH_STUB_BODY_PERSIST", "1")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: flipped 3 mapped AC box(es) — #1231, #1233, #1234 confirmed done by closed sub-issues") {
		t.Fatalf("want every closed-refs head-mapped box's flip record, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done, needs-human (open)") {
		t.Fatalf("the degraded criterion must hold the close and park the parent:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: blocked-criteria comment naming the unconfirmed criteria posted") {
		t.Fatalf("want the park record:\n%s", out)
	}
	if strings.Contains(out, "parent closed as completed") || strings.Contains(out, "flipped 4") {
		t.Fatalf("a comma-no-space head group never flips nor closes, got:\n%s", out)
	}
	persisted, err := os.ReadFile(data + "/view-402")
	if err != nil {
		t.Fatalf("read back the persisted body: %v", err)
	}
	// The banner counts distinct refs (the pre-existing #633 naming) —
	// four boxes over three refs flipped; the body pins the box truth.
	if got := strings.Count(string(persisted), "- [x] ("); got != 4 {
		t.Fatalf("want all 4 closed-refs head-mapped boxes flipped, saw %d:\n%s", got, string(persisted))
	}
	if got := strings.Count(string(persisted), "- [ ] ("); got != 1 {
		t.Fatalf("the degraded comma-no-space box must stay unchecked, saw %d unchecked:\n%s", got, string(persisted))
	}
	gh, _ := reconGh(t)
	reconGhCalls(t, gh, 10)
	wantQuote := "- no compliant `(#N)` sub-issue mapping — the criterion is never guessed at — quoted:\n\n  ```\n" +
		"  - [ ] (#1232,1233) The shell suite carries no openhands/canvas/oh-fix cases, no orphan" +
		" `run_case` registrations, and no orphan stub fixtures, and stays green:" +
		" `make test-shell` (including the sync/status cases 15-17, 19, 20, 26," +
		" 27 asserting the retired rows/hints are gone).\n  ```"
	if !containsFragment(gh, wantQuote) {
		t.Fatalf("the park must quote the degraded #1205 criterion whole:\n%s", gh)
	}
	if strings.Contains(gh, "gh issue close") {
		t.Fatalf("a parked parent may not close:\n%s", gh)
	}
}
