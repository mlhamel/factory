package queue

import (
	"encoding/json"
	"fmt"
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
		parentRead bool   // #922: the open issue's lone sub-issue read — every open issue, working rows included (#1039)
	}{
		{"open on agent-ready", []reconObject{reconRow(42, "OPEN", "", "agent-ready")}, "agent-ready", true},
		{"open needs-triage stays", []reconObject{reconRow(42, "OPEN", "", "needs-triage")}, "needs-triage", true},
		{"open lone working is the working state", []reconObject{reconRow(42, "OPEN", "", "agent-working")}, "agent-working", true},
		{"open working keeps needs-human", []reconObject{reconRow(42, "OPEN", "", "agent-working", "needs-human")}, "needs-human", true},
		{"closed keeps agent-done", []reconObject{reconRow(42, "CLOSED", "", "agent-done")}, "agent-done", false},
		{"merged pr keeps agent-done", []reconObject{reconRow(42, "MERGED", "", "agent-done")}, "agent-done", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, data := relabelEnv(t)
			reconSeed(t, "GH_STUB_RECON_ISSUES", tc.rows...)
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

// reconSeedSubs writes the parent's direct sub-issue listing: the
// fixture the stub serves for the REST sub_issues read.
func reconSeedSubs(t *testing.T, data, n string, subs ...string) {
	t.Helper()
	writeStubData(t, data, "subissues-"+n, "["+strings.Join(subs, ",")+"]")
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

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#402: needs-triage -> agent-done (open)") {
		t.Fatalf("want the mint record, got:\n%s", out)
	}
	if !containsFragment(out, "completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the comment record:\n%s", out)
	}
	if !strings.Contains(out, "scanned 1, repaired 1") {
		t.Fatalf("want the pass summary:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh api repos/mlhamel/factory/issues/402/sub_issues?per_page=100&page=1") {
		t.Fatalf("the parent's sub-issues must be read through the real listing:\n%s", gh)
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

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#100: needs-triage -> tracker (open)") {
		t.Fatalf("an open child parent tracks the grandparent, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: tracker: needs-triage removed on mlhamel/factory#100") {
		t.Fatalf("want the grandparent's correction record:\n%s", out)
	}
	if strings.Contains(out, "#210:") {
		t.Fatalf("the standing done parent must stay quiet:\n%s", out)
	}
	gh, _ := reconGh(t)
	// Pricing: the two listings, both open rows' evidence reads
	// (#1039 — the agent-done row pays its sub-issue read too), #210's
	// completed-episode ledger re-read (#922 — quiet, early return),
	// the grandparent's guard and relabel labels reads and its edit.
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/100/sub_issues?per_page=100&page=1",
		"gh api repos/mlhamel/factory/issues/210/sub_issues?per_page=100&page=1",
		"gh api repos/mlhamel/factory/issues/210/comments?per_page=100&page=1 --jq .",
		mirrorView(100), mirrorView(100),
		"gh issue edit 100 --repo mlhamel/factory --remove-label needs-triage --add-label tracker",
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

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#100: needs-triage -> agent-done (open)") {
		t.Fatalf("want the grandparent's mint record, got:\n%s", out)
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
	if !containsFragment(out, "#100: completion comment naming the finished sub-issues posted") {
		t.Fatalf("want the comment record:\n%s", out)
	}
	if strings.Contains(gh, "issues/210/sub_issues") || strings.Contains(gh, "issues/210/comments") {
		t.Fatalf("the closed child parent must skip the parent lanes:\n%s", gh)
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
	}{
		{"tracker beneath a standing done", []string{"tracker", "agent-done"}, "agent-done, tracker", "agent-done", "tracker"},
		{"tracker beside provenance only", []string{"tracker", "po-review"}, "po-review, tracker", "po-review", "tracker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, data := relabelEnv(t)
			// The parent closed: tracking is an open-parent state, so
			// tracker leaves (#1039) and the closed-provenance lane
			// stands. A closed row skips the parent evidence entirely —
			// no sub_issues read, and no correction line, which is the
			// open-parent verdict's record.
			reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(700, "CLOSED", "", tc.labels...))
			seedLabels(t, data, "700", tc.labels...)
			reconSeedSubs(t, data, "700", reconSub(800, "open"))

			out := reconcileLabelState(e, "mlhamel/factory")
			if !containsWholeLine(out, fmt.Sprintf("queue: label reconcile: mlhamel/factory#700: %s -> %s (closed)", tc.before, tc.after)) {
				t.Fatalf("want the closed drop record %q, got:\n%s", tc.before, out)
			}
			if strings.Contains(out, " removed on ") {
				t.Fatalf("the closed drop is no parent verdict, no correction line:\n%s", out)
			}
			gh, _ := reconGh(t)
			if !containsWholeLine(gh, fmt.Sprintf("gh issue edit 700 --repo mlhamel/factory --remove-label %s", tc.editLbl)) {
				t.Fatalf("gh log missing the tracker drop:\n%s", gh)
			}
			if strings.Contains(gh, "issues/700/sub_issues") {
				t.Fatalf("a closed parent skips the parent lanes:\n%s", gh)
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

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#750: tracker -> agent-done (open)") {
		t.Fatalf("want the tracking parent's mint record, got:\n%s", out)
	}
	if strings.Contains(out, " removed on ") {
		t.Fatalf("the mint is no parent verdict, no correction line:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 750 --repo mlhamel/factory --remove-label tracker --add-label agent-done") {
		t.Fatalf("gh log missing the mint edit:\n%s", gh)
	}
	if !strings.Contains(gh, reconSentinel("757")) {
		t.Fatalf("the comment must carry the episode sentinel:\n%s", gh)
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

func TestReconcileAlreadyDoneParentStaysQuiet(t *testing.T) {
	e, data := relabelEnv(t)
	// The mint already landed on an earlier pass: #402 still open, still
	// agent-done, the sentinel comment naming #407 standing. The walk
	// re-reads the episode ledger and recognizes the same set — no
	// re-edit, no re-comment; the idempotence the pass-riding relabels
	// live on.
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(402, "OPEN", "", "agent-done"))
	seedLabels(t, data, "402", "agent-done")
	reconSeedSubs(t, data, "402", reconSub(407, "closed"))
	reconSeedComments(t, data, "402", reconCompletedBody("407"))

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("an already-done parent must write nothing, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	// The quiet pass still re-reads the episode ledger — one comment
	// GET on top of the listings and the sub_issues read, and no write
	// of any kind.
	assertPassCalls(t, gh, []int{402}, []int{402})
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
}
