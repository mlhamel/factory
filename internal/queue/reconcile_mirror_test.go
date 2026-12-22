package queue

import (
	"fmt"
	"strings"
	"testing"
)

// The #975 mirror tests: a linked pull request — one whose body closes
// an open, resolvable issue — adopts the issue's final queue-label set
// instead of riding the pull-request ladder, the issue staying the
// queue's sole authority. The lanes here price the gh traffic exactly:
// a mirror hit costs no evidence reads beyond the labels it moves, an
// already-matching pull request costs nothing at all, and the write
// rides the same guarded RelabelIssue applier every other lane uses.

// mirrorList is the gh call log of the two state-all listings — the
// price every pass pays before anything moves.
func mirrorList() []string {
	return []string{
		"gh issue list --repo mlhamel/factory --state all --limit 1000 --json number,state,title,labels,body",
		"gh pr list --repo mlhamel/factory --state all --limit 200 --json number,state,title,labels,body",
	}
}

// mirrorExact wants the logged gh calls to be exactly the given set:
// every listed line present once or more, no unlisted call at all.
func mirrorExact(t *testing.T, gh string, want []string) {
	t.Helper()
	if lines := strings.Split(strings.TrimRight(gh, "\n"), "\n"); len(lines) != len(want) {
		t.Fatalf("want exactly %d gh calls, got %d:\n%s", len(want), len(lines), gh)
	}
	for _, w := range want {
		if !containsWholeLine(gh, w) {
			t.Fatalf("gh log missing %q:\n%s", w, gh)
		}
	}
}

// mirrorView is one labels read of issue n — issued by the mirror's
// fresh-read guard and again, in the same shape, by RelabelIssue.
func mirrorView(n int) string {
	return fmt.Sprintf("gh issue view %d --repo mlhamel/factory --json labels --jq [.labels[].name]", n)
}

// AC-1: the first observation of a linked pull request stamps the
// issue's set at once. The pass is not silent — it names the move —
// and the mirror costs no comment: a label move mints no completion
// episode and no review session.
func TestReconcileMirrorFirstObservation(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-ready"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42."))
	seedLabels(t, data, "42", "agent-ready")
	seedLabels(t, data, "91")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: (none) -> agent-ready (mirror)") {
		t.Fatalf("want the first-observation mirror edit, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory: scanned 2, repaired 1") {
		t.Fatalf("want the pass summary, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --add-label agent-ready",
	))
	if strings.Contains(gh, "issue comment") {
		t.Fatalf("a mirror edit mints no comments:\n%s", gh)
	}
}

// AC-2: every later transition rides the next pass, both directions —
// a lagging pull request is brought up to its issue, and a pull
// request that moved ahead of a reverted issue is rewound to match.
func TestReconcileMirrorFollowsTheTransitionNextPass(t *testing.T) {
	t.Run("a lagging pull request is brought up", func(t *testing.T) {
		e, data := relabelEnv(t)
		reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-working"))
		reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "bug"))
		seedLabels(t, data, "42", "agent-working")
		seedLabels(t, data, "91", "bug")

		out := reconcileLabelState(e, "mlhamel/factory")
		if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: (none) -> agent-working (mirror)") {
			t.Fatalf("want the transition mirror edit, got:\n%s", out)
		}
		gh, _ := reconGh(t)
		mirrorExact(t, gh, append(mirrorList(),
			"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
			mirrorView(91), mirrorView(91),
			"gh issue edit 91 --repo mlhamel/factory --add-label agent-working",
		))
		if strings.Contains(gh, "--add-label bug") || strings.Contains(gh, "--remove-label bug") {
			t.Fatalf("the mirror is the six queue labels' business only:\n%s", gh)
		}
	})

	t.Run("a pull request ahead of its issue is rewound", func(t *testing.T) {
		e, data := relabelEnv(t)
		reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "needs-triage"))
		reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "agent-working"))
		seedLabels(t, data, "42", "needs-triage")
		seedLabels(t, data, "91", "agent-working")

		out := reconcileLabelState(e, "mlhamel/factory")
		if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: agent-working -> needs-triage (mirror)") {
			t.Fatalf("want the rewind mirror edit, got:\n%s", out)
		}
		gh, _ := reconGh(t)
		mirrorExact(t, gh, append(mirrorList(),
			"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
			mirrorView(91), mirrorView(91),
			"gh issue edit 91 --repo mlhamel/factory --remove-label agent-working --add-label needs-triage",
		))
	})

	t.Run("a pull request's own stale queue label is swapped", func(t *testing.T) {
		e, data := relabelEnv(t)
		reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-working"))
		reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "agent-ready"))
		seedLabels(t, data, "42", "agent-working")
		seedLabels(t, data, "91", "agent-ready")

		out := reconcileLabelState(e, "mlhamel/factory")
		if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: agent-ready -> agent-working (mirror)") {
			t.Fatalf("want the swap mirror edit, got:\n%s", out)
		}
		gh, _ := reconGh(t)
		mirrorExact(t, gh, append(mirrorList(),
			"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
			mirrorView(91), mirrorView(91),
			"gh issue edit 91 --repo mlhamel/factory --remove-label agent-ready --add-label agent-working",
		))
	})
}

// AC-3: the needs-human exception is mirrored exactly — an issue
// standing at agent-working with needs-human beside it copies both onto
// the pull request, each addition riding its own relabel call, so the
// hold is visible on both sides of the claim.
func TestReconcileMirrorNeedsHumanRidesBesideWorking(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-working", "needs-human"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42."))
	seedLabels(t, data, "42", "agent-working", "needs-human")
	seedLabels(t, data, "91")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: (none) -> agent-working, needs-human (mirror)") {
		t.Fatalf("want the pair mirror edit, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		mirrorView(91), mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --add-label agent-working",
		"gh issue edit 91 --repo mlhamel/factory --add-label needs-human",
	))
}

// AC-4 and AC-5: an open issue with no queue label strips its linked
// pull request's stale queue labels — and only those. A non-queue
// label riding alongside is none of the mirror's business.
// AC-25, the blocked lane: an issue parked at agent-blocked behind an
// open blocker records the blocked set, and the mirror lands it on the
// citing pull request — the blocker evidence costs the issue's own
// row, and the pull request just rides the verdict.
func TestReconcileMirrorBlockedIssueHoldsOntoItsPR(t *testing.T) {
	e, data := relabelEnv(t)
	writeStubData(t, data, "state-44", "OPEN")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "Blocked by #44", "agent-blocked"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42."))
	seedLabels(t, data, "42", "agent-blocked")
	seedLabels(t, data, "91")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: (none) -> agent-blocked (mirror)") {
		t.Fatalf("want the blocked mirror edit, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	for _, want := range []string{
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --add-label agent-blocked",
	} {
		if !containsWholeLine(gh, want) {
			t.Fatalf("gh log missing %q:\n%s", want, gh)
		}
	}
	if !strings.Contains(gh, "graphql") {
		t.Fatalf("the blocker's state must be read, got:\n%s", gh)
	}
	if strings.Contains(gh, "issue view 42") || strings.Contains(gh, "issue edit 42") {
		t.Fatalf("a valid blocked issue must not be touched again:\n%s", gh)
	}
}

// AC-25, the unblocked lane: the blocker closes, the ladder walks the
// issue from agent-blocked to agent-ready, and the same pass hands the
// citing pull request the fresh verdict — one walk, both ends of one
// move, no pass-lag between issue and pull request.
func TestReconcileMirrorUnblockedIssueFollowsIntoReady(t *testing.T) {
	e, data := relabelEnv(t)
	writeStubData(t, data, "state-44", "CLOSED")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "Blocked by #44", "agent-blocked"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "agent-blocked"))
	seedLabels(t, data, "42", "agent-blocked")
	seedLabels(t, data, "91", "agent-blocked")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: agent-blocked -> agent-ready (open)") {
		t.Fatalf("want the ladder's release of the issue, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: agent-blocked -> agent-ready (mirror)") {
		t.Fatalf("want the mirror's follow on the pull request, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	for _, want := range []string{
		"gh issue view 42 --repo mlhamel/factory --json labels --jq [.labels[].name]",
		"gh issue edit 42 --repo mlhamel/factory --remove-label agent-blocked --add-label agent-ready",
		mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --remove-label agent-blocked --add-label agent-ready",
	} {
		if !containsWholeLine(gh, want) {
			t.Fatalf("gh log missing %q:\n%s", want, gh)
		}
	}
	if !strings.Contains(gh, "graphql") {
		t.Fatalf("the blocker's state must be read, got:\n%s", gh)
	}
}

// AC-25, the reopened lane: a reopened issue whose open pull request
// already closes it parks at agent-ready (#929), and the mirror carries
// that verdict onto the very pull request that closed it — the stale
// working claim is rewound in the same pass.
func TestReconcileMirrorReopenedIssueParksItsPR(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-ready"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "agent-working"))
	seedLabels(t, data, "42", "agent-ready")
	seedLabels(t, data, "91", "agent-working")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: agent-working -> agent-ready (mirror)") {
		t.Fatalf("want the reopen-park mirror edit, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --remove-label agent-working --add-label agent-ready",
	))
}

func TestReconcileMirrorStripsStaleQueueLabelsOnly(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", ""))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "agent-ready", "bug"))
	seedLabels(t, data, "91", "agent-ready", "bug")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: agent-ready -> (none) (mirror)") {
		t.Fatalf("want the strip mirror edit, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --remove-label agent-ready",
	))
	if strings.Contains(gh, "--remove-label bug") || strings.Contains(gh, "--add-label bug") {
		t.Fatalf("a non-queue label must survive the strip:\n%s", gh)
	}
}

// AC-6: every open pull request linked to the issue is synced — and an
// unlinked pull request is left utterly alone, priced down to its two
// listings.
func TestReconcileMirrorSyncsEveryLinkedPR(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-working"))
	reconSeed(t, "GH_STUB_RECON_PRS",
		reconRow(91, "OPEN", "Closes #42."),
		reconRow(92, "OPEN", "Fixes #42."),
		reconRow(93, "OPEN", "no closing reference here", "needs-triage"))
	seedLabels(t, data, "42", "agent-working")
	seedLabels(t, data, "91")
	seedLabels(t, data, "92")
	seedLabels(t, data, "93", "needs-triage")

	out := reconcileLabelState(e, "mlhamel/factory")
	for _, n := range []int{91, 92} {
		want := fmt.Sprintf("queue: label reconcile: mlhamel/factory#%d: (none) -> agent-working (mirror)", n)
		if !containsWholeLine(out, want) {
			t.Fatalf("want the mirror edit for #%d, got:\n%s", n, out)
		}
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		mirrorView(91), mirrorView(91),
		mirrorView(92), mirrorView(92),
		"gh issue edit 91 --repo mlhamel/factory --add-label agent-working",
		"gh issue edit 92 --repo mlhamel/factory --add-label agent-working",
	))
	if strings.Contains(gh, "issue view 93") || strings.Contains(gh, "issue edit 93") {
		t.Fatalf("an unlinked pull request rides alone:\n%s", gh)
	}
}

// AC-7: provenance is never resurrected — a merged pull request keeps
// the labels it landed with, and a closed issue hands its cited pull
// request back to the ladder instead of the mirror.
func TestReconcileMirrorKeepsProvenance(t *testing.T) {
	t.Run("a merged pull request keeps its labels", func(t *testing.T) {
		e, data := relabelEnv(t)
		reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-ready"))
		reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "MERGED", "Closes #42.", "agent-done"))
		seedLabels(t, data, "42", "agent-ready")
		seedLabels(t, data, "91", "agent-done")

		if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
			t.Fatalf("a merged pull request is none of the mirror's business, got:\n%s", out)
		}
		gh, _ := reconGh(t)
		mirrorExact(t, gh, append(mirrorList(),
			"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		))
	})

	t.Run("a closed issue hands its pull request to the ladder", func(t *testing.T) {
		e, data := relabelEnv(t)
		reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "CLOSED", "", "agent-done"))
		reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42."))
		seedLabels(t, data, "42", "agent-done")

		if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
			t.Fatalf("a closed issue's citation is no mirror input, got:\n%s", out)
		}
		gh, _ := reconGh(t)
		// #1040: the closed agent-done issue still pays exactly one
		// parent-lane call — the reopen gate's sub_issues read — before
		// the empty listing hands it back closed.
		mirrorExact(t, gh, append(mirrorList(),
			"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		))
	})
}

// AC-8: the mirror is loop-safe — a pull request already carrying its
// issue's set is left completely alone: no relabel, not even a labels
// read of the pull request. The pass prices out at the two listings
// plus the open issue's own sub-issue evidence read — the parent lane's
// standing read every state-labeled row pays (#1039 — working rows
// included now too).
func TestReconcileMirrorAlreadyMatchingIsUntouched(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-working"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "agent-working"))
	seedLabels(t, data, "42", "agent-working")

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("an already-matching pull request is a no-op, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
	))
	if strings.Contains(gh, "issue view 91") || strings.Contains(gh, "issue edit 91") {
		t.Fatalf("an already-matching pull request must not be rewritten:\n%s", gh)
	}
}

// The disagreement guard: two issues with different recorded sets are
// an anomaly the robot refuses to paper over — the mirror reports
// not-known and the caller prints a WARNING before the row rides the
// ladder, never churning the labels between two authorities. The
// queue label is what buys the look: a label-free disputed row sits
// below the machine's skip (never stamped from nothing) and goes
// silently to the next row.
func TestReconcileMirrorSkipsDisagreeingIssues(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "", "agent-ready"),
		reconRow(43, "OPEN", "", "agent-working"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42, closes #43.", "agent-working"))
	seedLabels(t, data, "42", "agent-ready")
	seedLabels(t, data, "43", "agent-working")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: WARNING linked issues disagree on the target labels (#42: agent-ready, #43: agent-working) — the mirror is skipped this pass") {
		t.Fatalf("want the disagreement warning, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		"gh api repos/mlhamel/factory/issues/43/sub_issues?per_page=100&page=1",
	))
	if strings.Contains(gh, "issue view 91") || strings.Contains(gh, "issue edit 91") {
		t.Fatalf("a disagreement must not churn the pull request's labels:\n%s", gh)
	}
}

// A listing that lags the live labels is resolved again before the
// write — and when the labels are unreadable the mirror skips with a
// WARNING instead of guessing, the pass continuing after it.
func TestReconcileMirrorUnreadableLabelsSkip(t *testing.T) {
	e, relabelEnvData := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-working"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(91, "OPEN", "Closes #42.", "agent-ready"))
	seedLabels(t, relabelEnvData, "42", "agent-working")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: WARNING labels are unreadable — the pass continues") {
		t.Fatalf("want the unreadable-labels warning, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		mirrorView(91),
	))
	if strings.Contains(gh, "issue edit 91") {
		t.Fatalf("an unreadable labels read must not relabel:\n%s", gh)
	}
}

// A rate-limited mirror edit stops the pass cleanly: the pull requests
// after the one that hit the limit stay for the next pass, exactly as
// the ladder's own rate-limit lane behaves.
func TestReconcileMirrorRateLimitedStopsThePass(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_RECON_EDIT_RC", "403")
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(42, "OPEN", "", "agent-working"))
	reconSeed(t, "GH_STUB_RECON_PRS",
		reconRow(91, "OPEN", "Closes #42."),
		reconRow(92, "OPEN", "Closes #42."))
	seedLabels(t, data, "42", "agent-working")
	seedLabels(t, data, "91")
	seedLabels(t, data, "92")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#91: WARNING relabel rate limited — stopping the pass, resuming on the next one") {
		t.Fatalf("want the mirror rate-limit note, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	// Priced: the open issue's lone sub-issue read, the two labels
	// reads for #91 (the mirror's guard and RelabelIssue's own), the
	// refused write itself — and nothing for #92, left whole to the
	// next pass.
	mirrorExact(t, gh, append(mirrorList(),
		"gh api repos/mlhamel/factory/issues/42/sub_issues?per_page=100&page=1",
		mirrorView(91), mirrorView(91),
		"gh issue edit 91 --repo mlhamel/factory --add-label agent-working",
	))
	if strings.Contains(gh, "issue view 92") || strings.Contains(gh, "issue edit 92") {
		t.Fatalf("a rate-limited pass must leave the remaining pull requests to the next one:\n%s", gh)
	}
}
