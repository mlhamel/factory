package queue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/labelstate"
)

// The #1106 gate-identity tests: `human-verification` is a gate, never
// queue work — the claim path refuses it outright even when a triage
// slip parked a state label beside it (a gate is not parked, not armed
// back, not claimed), the ready/resume verbs die on it the same way,
// and the label reconcile holds both ends: the verdict strips the
// machine's own labels off a gate and never touches the gate itself,
// while the gate's parent edge is materialized as a real sub-issue of
// the tracker-labeled parent its body cites.

func TestRunSkipsGateLabeledCandidate(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "rows-gated", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "OPEN")
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — verification gate, not queue work") {
		t.Fatalf("want #42 skipped as a verification gate, got:\n%s", out)
	}
	if strings.Contains(out, "blocked by open #44") {
		t.Fatalf("the gate skip must precede blocker evaluation, got:\n%s", out)
	}
	if strings.Contains(out, "held — relabeled") || strings.Contains(out, "unblocked — relabeled") {
		t.Fatalf("a gate row is not work and must never park or arm back, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("the gate-labeled candidate must never claim, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want only #43 claimed, got %q", claimed)
	}
}

// The gate surface surfacing through the blocked collection skips the
// same way — no hold line, no arm-back relabel, nothing claims, and
// the blocker citation stays unevaluated.
func TestRunSkipsGateLabeledBlockedRow(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "")
	writeStubData(t, data, "rows-agent-blocked", "42\n")
	writeStubData(t, data, "rows-gated", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "state-44", "OPEN")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — verification gate, not queue work") {
		t.Fatalf("want #42 skipped as a verification gate, got:\n%s", out)
	}
	if strings.Contains(out, "blocked by open #44") {
		t.Fatalf("the gate skip must precede blocker evaluation, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue") {
		t.Fatalf("nothing here is work — nothing may claim, got:\n%s", out)
	}
}

// A gate row alone is not a candidate at all: without a claimable
// collection row the scan returns nothing, the skip line never fires
// and the pass ends as an empty queue.
func TestRunGateRowsDoNotMakeTheQueueClaimable(t *testing.T) {
	pathDir, data := drainSetup(t)
	writeStubData(t, data, "rows-gated", "42\n43\n")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("gate rows are not claimable work, got:\n%s", out)
	}
	if strings.Contains(out, "skipped — verification gate") {
		t.Fatalf("gate-only rows never enter the walk, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue") {
		t.Fatalf("nothing may claim, got:\n%s", out)
	}
}

// The reconcile verdict on a gate the listing shows beside a machine
// label: every machine label leaves, the gate stays exactly as
// observed, and the correction stands beside the #1041 tracker one.
func TestReconcileGateSlipStripsTheMachineLabels(t *testing.T) {
	e, data := relabelEnv(t)
	// A gate parked beside agent-ready: the listing shows the slip.
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "Human verification gate.", "agent-ready", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", "agent-ready", string(labelstate.LabelHumanVerification))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: agent-ready, human-verification -> human-verification (gate)") {
		t.Fatalf("want the gate strip verdict:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: gate: agent-ready removed on mlhamel/factory#42") {
		t.Fatalf("want the gate correction record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-ready") {
		t.Fatalf("gh log missing the strip edit:\n%s", gh)
	}
	if strings.Contains(gh, "add-label") {
		t.Fatalf("the machine never relabels a gate, got:\n%s", gh)
	}
	if strings.Contains(gh, "issues/42/sub_issues") {
		t.Fatalf("a gate citing no parent is no subject for attach, got:\n%s", gh)
	}
	raw, err := os.ReadFile(filepath.Join(data, "labels-42"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "agent-ready") || !strings.Contains(string(raw), "human-verification") {
		t.Fatalf("the gate stays, the slip leaves; fixture:\n%s", raw)
	}
}

// The tracker is a machine label in the SetOf view: one riding beside
// a gate is the same slip, and the strip removes it with the six —
// the gate keeps being the only triage mark on the row.
func TestReconcileGateSlipStripsTheTrackerToo(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "Human verification gate.", string(labelstate.LabelTracker), string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", string(labelstate.LabelTracker), string(labelstate.LabelHumanVerification))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: human-verification, tracker -> human-verification (gate)") {
		t.Fatalf("want the gate strip verdict:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: gate: tracker removed on mlhamel/factory#42") {
		t.Fatalf("want the gate correction record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 42 --repo mlhamel/factory --remove-label tracker") {
		t.Fatalf("gh log missing the strip edit:\n%s", gh)
	}
}

// The listing lagged on a slip another pass already fixed: the fresh
// read shows a gate alone, no write fires and the pass stays silent —
// the same idempotency every other repair lane honors.
func TestReconcileGateSlipListingLaggedIsIdempotent(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "Human verification gate.", "agent-ready", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("an already-stripped gate costs nothing and says nothing, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue edit 42") {
		t.Fatalf("the idempotent strip must not write, got:\n%s", gh)
	}
	if !strings.Contains(gh, "issue view 42 --repo mlhamel/factory --json labels") {
		t.Fatalf("the strip rides a fresh label read (the listing can lag):\n%s", gh)
	}
}

// A gate-only row is not queue state at all: the walk's SetOf skip
// hides it from the machine entirely — no fresh read, no verdict, no
// write — and the pass prices it at the two listings.
func TestReconcileGateOnlyRowCostsNothing(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "Human verification gate — waiting on the human. (see #44)", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))

	out := reconcileLabelState(e, "mlhamel/factory")
	if out != "" {
		t.Fatalf("a gate-only row is invisible to the machine, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	assertListingsOnly(t, gh)
	if strings.Contains(gh, "issue edit 42") || strings.Contains(gh, "issue view 42") {
		t.Fatalf("a gate-only row pays no write and no fresh read, got:\n%s", gh)
	}
}

// The gate's parent edge: the first tracker-labeled parent among the
// body's `(#N)` citations becomes the gate's real sub-issue, riding
// the triage split's exact two REST calls. The machine's own ladder
// never fires for the row — no relabel at all.
func TestReconcileGateAttachMaterializesTheLink(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(44, "OPEN", "The verification parent (must land first).", string(labelstate.LabelTracker)),
		reconRow(42, "OPEN", "Verify the e2e by hand: the acceptance pass (#44).", string(labelstate.LabelHumanVerification)))
	reconSeedSubs(t, data, "44")
	writeStubData(t, data, "id-42", `{"id": 77001}`)
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: gate: #42 attached to #44 (verification gate)") {
		t.Fatalf("want the attach record:\n%s", out)
	}
	gh, _ := reconGh(t)
	for _, want := range []string{
		"api repos/mlhamel/factory/issues/44/sub_issues?per_page=100&page=1",
		"api repos/mlhamel/factory/issues/42 --jq .id",
		"api repos/mlhamel/factory/issues/44/sub_issues -F sub_issue_id=77001",
	} {
		if !strings.Contains(gh, want) {
			t.Fatalf("gh log missing %q:\n%s", want, gh)
		}
	}
	if strings.Contains(gh, "issue edit 42") {
		t.Fatalf("the attach never relabels, got:\n%s", gh)
	}
	// With the gate alone on the row the machine's own lane never
	// fires: no fresh label read, no verdict.
	if strings.Contains(out, "-> ") {
		t.Fatalf("the gate's own row stays label-quiet, got:\n%s", out)
	}
}

// An existing link is silent: the parent's listing already names the
// gate, no id read, no POST, no line — the pass re-runs every drain.
func TestReconcileGateAttachSkipsAnExistingLink(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(44, "OPEN", "The verification parent (must land first).", string(labelstate.LabelTracker)),
		reconRow(42, "OPEN", "Verify the e2e by hand: the acceptance pass (#44).", string(labelstate.LabelHumanVerification)))
	reconSeedSubs(t, data, "44", reconSub(42, "open"))
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))

	if out := reconcileLabelState(e, "mlhamel/factory"); strings.Contains(out, "attach") {
		t.Fatalf("an existing link stays silent, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !strings.Contains(gh, "api repos/mlhamel/factory/issues/44/sub_issues?per_page=100&page=1") {
		t.Fatalf("gh log missing the listing check:\n%s", gh)
	}
	if strings.Contains(gh, "issues/42 --jq .id") || strings.Contains(gh, "-F sub_issue_id") {
		t.Fatalf("an attached gate is never re-attached, got:\n%s", gh)
	}
}

// A gate's paren citations name no tracker: not a tracker-labeled
// listing row — means no parent is minted from prose, and the row
// costs nothing beyond the listings (the fresh read only fires when a
// machine label rides beside the gate).
func TestReconcileGateCitationsThatAreNotTrackersAreIgnored(t *testing.T) {
	e, data := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(44, "OPEN", "A plain issue, no tracker mark.", "needs-triage"),
		reconRow(42, "OPEN", "Verify the e2e — see #44 (see below).", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))

	if out := reconcileLabelState(e, "mlhamel/factory"); out != "" {
		t.Fatalf("a gate citing no tracker parent attaches to nobody, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	// #44's own open-issue evidence read is paid traffic; the gate's
	// attach lane must contribute nothing.
	if strings.Contains(gh, "issues/42/sub_issues") || strings.Contains(gh, "--jq .id") {
		t.Fatalf("prose is never minted into a parent edge, got:\n%s", gh)
	}
}

// A throttled parent listing stops the pass at the attach: the gate's
// id is never read, the POST never fires, and the next gate row waits
// for the next pass.
func TestReconcileGateAttachListingRateLimitedStopsThePass(t *testing.T) {
	e, _ := relabelEnv(t)
	t.Setenv("GH_STUB_SUBISSUES_RC", "403")
	// The gate rows walk first so the row-44 machine lane never pays a
	// read of its own — with the listing throttled the stop must land
	// in the attach lane, and the pass halts on the first gate.
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "Verify the e2e by hand: the acceptance pass (#44).", string(labelstate.LabelHumanVerification)),
		reconRow(45, "OPEN", "Verify the docs by hand: the review pass (#44).", string(labelstate.LabelHumanVerification)),
		reconRow(44, "OPEN", "The verification parent (must land first).", string(labelstate.LabelTracker)))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#44: WARNING sub-issue listing rate limited — stopping the pass, resuming on the next one") {
		t.Fatalf("want the rate-limit note, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "--jq .id") || strings.Contains(gh, "-F sub_issue_id") {
		t.Fatalf("a throttled pass must stop before any attach, got:\n%s", gh)
	}
	if strings.Contains(gh, "issues/45") {
		t.Fatalf("the pass must stop before the remaining gate, got:\n%s", gh)
	}
	// Exactly one listing of #44 — the attach lane's own; the machine's
	// evidence read on row 44 would be a second call, proving the walk
	// never reached it.
	if n := strings.Count(gh, "issues/44/sub_issues?per_page=100&page=1"); n != 1 {
		t.Fatalf("want the stop at the attach lane's lone listing, counted %d:\n%s", n, gh)
	}
}

// Unreadable labels on a gate with a slip: the verdict is not made on
// a guess — the strip warns and the pass continues, writing nothing.
func TestReconcileGateSlipUnreadableLabelsWarnsAndContinues(t *testing.T) {
	e, _ := relabelEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", "Human verification gate.", "agent-ready", string(labelstate.LabelHumanVerification)))

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: WARNING labels are unreadable — the pass continues") {
		t.Fatalf("want the unreadable-labels warning:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue edit 42") {
		t.Fatalf("nothing is removed on an unreadable read, got:\n%s", gh)
	}
}

// The #1107 gate lifecycle: the marker's second half. A cited blocker
// still open only claim-skips the gate (AC1 — TestRunSkipsGateLabeled-
// Candidate holds it); the tests here walk the marker through the
// states that follow. When the cited work closes, the gate becomes the
// walk's single needs-human item and renders the verification checklist
// once (AC2); a recorded, unspent FAILED verdict sends the closed work
// back — reopened, reset to triage — and spends the Outcome slot so the
// same failure never reopens twice, the checklist and its evidence
// riding intact (AC3); and through every transition the gate never
// holds a drainable label (AC4).

// gateLandedBody is the probe citation body for the lifecycle tests: a
// plain `blocked by` phrase the dependency scan reads, and deliberately
// no parent cite — the parent edge is the literal `(#N)` shape, and the
// attach lane must stay out of these transitions.
const gateLandedBody = "Blocked by #44 (must land first)."

// The blocker the cite named has landed: the gate moves to needs-human
// in one edit and renders the checklist once, spliced onto the body as
// it stands — prose first, the fenced section after.
func TestReconcileGateWorkClosesGateNeedsHumanAndChecklist(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_BODY_PERSIST", "1")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", gateLandedBody, string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))
	reconSeedView(t, data, "42", gateLandedBody)
	writeStubData(t, data, "state-44", "CLOSED")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: human-verification -> human-verification, needs-human (gate)") {
		t.Fatalf("want the needs-human verdict line:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: gate: verification checklist rendered on mlhamel/factory#42") {
		t.Fatalf("want the render record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 42 --repo mlhamel/factory --add-label needs-human") {
		t.Fatalf("gh log missing the needs-human edit:\n%s", gh)
	}
	if n := strings.Count(gh, "--add-label needs-human"); n != 1 {
		t.Fatalf("want exactly one needs-human edit, counted %d:\n%s", n, gh)
	}
	if n := strings.Count(gh, "issue(number: 44)"); n != 1 {
		t.Fatalf("want exactly one blocker scan, counted %d:\n%s", n, gh)
	}
	if strings.Contains(gh, "--remove-label") {
		t.Fatalf("the gate strip adds nothing and removes nothing here, got:\n%s", gh)
	}
	if strings.Contains(gh, "issue reopen") {
		t.Fatalf("landed work is never a reopen target, got:\n%s", gh)
	}
	if !strings.Contains(gh, "gh issue edit 42 --repo mlhamel/factory --body-file") {
		t.Fatalf("gh log missing the checklist render edit:\n%s", gh)
	}
	raw, err := os.ReadFile(filepath.Join(data, "body-42"))
	if err != nil {
		t.Fatal(err)
	}
	checklist := gateChecklistRender([]gateCheckItem{{Number: 44}})
	if string(raw) != gateLandedBody+"\n\n"+checklist {
		t.Fatalf("the render splices the section onto the prose as it stands, got:\n%s", raw)
	}
	if strings.Contains(string(raw), "`") {
		t.Fatalf("the section joins raw string literals and carries no backtick, got:\n%s", raw)
	}
}

// A recorded, unspent FAILED verification sends the cited closed work
// back — reopened and reset to triage — and spends the Outcome slot in
// the same body edit; the checklist and the human's recorded evidence
// ride intact, the Outcome line only gains the token. The gate strips
// back to the bare marker. On the next pass the spent failure with the
// work back in flight holds silently: one blocker scan, zero writes,
// zero speech.
func TestReconcileGateFailedVerificationReopensWorkAndSpendsTheSlot(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_BODY_PERSIST", "1")
	rendered := gateChecklistRender([]gateCheckItem{{Number: 44}})
	note := "- #44 landed through a completed issue. Confirm the work is really done. Observed: it ran green locally."
	gateBody := strings.Replace(rendered, "- #44 landed through a completed issue. Confirm the work is really done. Observed:", note, 1)
	gateBody = strings.Replace(gateBody, "Outcome: PENDING", "Outcome: FAILED", 1)
	gateBody = "Sign off on the e2e before anyone moves on.\n\nBlocked by #44.\n\n" + gateBody
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", gateBody, "needs-human", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", "needs-human", string(labelstate.LabelHumanVerification))
	seedLabels(t, data, "44")
	reconSeedView(t, data, "42", gateBody)
	writeStubData(t, data, "state-44", "CLOSED")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: gate: verification failed on mlhamel/factory#42 — reopened #44 and reset to needs-triage") {
		t.Fatalf("want the reopen record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: gate: mlhamel/factory#42: failure consumed — sent #44 back, the Outcome slot is marked spent") {
		t.Fatalf("want the consumption record:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: human-verification, needs-human -> human-verification (gate)") {
		t.Fatalf("want the gate strip verdict:\n%s", out)
	}
	if containsWholeLine(out, "queue: label reconcile: gate: verification checklist rendered on mlhamel/factory#42") {
		t.Fatalf("a live checklist is never rewritten, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue reopen 44 --repo mlhamel/factory") {
		t.Fatalf("gh log missing the reopen:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 44 --repo mlhamel/factory --add-label needs-triage") {
		t.Fatalf("gh log missing the triage reset:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 42 --repo mlhamel/factory --remove-label needs-human") {
		t.Fatalf("gh log missing the gate strip:\n%s", gh)
	}
	raw, err := os.ReadFile(filepath.Join(data, "body-42"))
	if err != nil {
		t.Fatal(err)
	}
	spent := strings.Replace(gateBody, "Outcome: FAILED", "Outcome: FAILED (queue sent back: reopened #44)", 1)
	if string(raw) != spent {
		t.Fatalf("the only body change is the spent Outcome line, got:\n%s", raw)
	}
	labels44, err := os.ReadFile(filepath.Join(data, "labels-44"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(labels44), "needs-triage") {
		t.Fatalf("the sent-back work reset to triage, fixture:\n%s", labels44)
	}

	// Pass two: the reopen landed out there — #44 stands OPEN — and the
	// listing carries the spent, consumed body. The failure reads as
	// spent, the blocker is in flight again: the gate holds silently.
	writeStubData(t, data, "state-44", "OPEN")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", string(raw), string(labelstate.LabelHumanVerification)))
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations-pass2.log"))
	out2 := reconcileLabelState(e, "mlhamel/factory")
	if out2 != "" {
		t.Fatalf("a spent failure and the work back in flight hold silently, got:\n%s", out2)
	}
	gh2, _ := reconGh(t)
	if n := strings.Count(gh2, "issue(number: 44)"); n != 1 {
		t.Fatalf("the citation prose survives consumption — want exactly one blocker scan, counted %d:\n%s", n, gh2)
	}
	if strings.Contains(gh2, "issue edit 42") || strings.Contains(gh2, "edit 44") || strings.Contains(gh2, "issue reopen") {
		t.Fatalf("the spent slot parks every lane, got:\n%s", gh2)
	}
}

// Through the needs-human transition a drainable label the machine
// never meant for a gate leaves in the very edit that moves the gate:
// one combined relabel, never re-added — and the checklist still
// renders, so the gate stands at marker + needs-human exactly.
func TestReconcileGateNeverHoldsAgentReadyDuringTransitions(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_BODY_PERSIST", "1")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", gateLandedBody, "agent-ready", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", "agent-ready", string(labelstate.LabelHumanVerification))
	reconSeedView(t, data, "42", gateLandedBody)
	writeStubData(t, data, "state-44", "CLOSED")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: agent-ready, human-verification -> human-verification, needs-human (gate)") {
		t.Fatalf("want the needs-human verdict line:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: gate: agent-ready removed on mlhamel/factory#42") {
		t.Fatalf("want the correction record:\n%s", out)
	}
	gh, _ := reconGh(t)
	if !containsWholeLine(gh, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-ready --add-label needs-human") {
		t.Fatalf("the drainable label must leave in the very transition edit:\n%s", gh)
	}
	if strings.Count(gh, "gh issue edit 42") != 2 {
		t.Fatalf("want exactly the relabel and the render edit, log:\n%s", gh)
	}
	if strings.Contains(gh, "--add-label agent-ready") {
		t.Fatalf("the gate never takes a drainable label back, got:\n%s", gh)
	}
	raw, err := os.ReadFile(filepath.Join(data, "labels-42"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "agent-ready") || !strings.Contains(string(raw), "needs-human") {
		t.Fatalf("the transition lands at marker + needs-human, fixture:\n%s", raw)
	}
	body, err := os.ReadFile(filepath.Join(data, "body-42"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "Outcome: PENDING") {
		t.Fatalf("the checklist still renders after the strip, body:\n%s", body)
	}
}

// A rate-limited relabel stops the pass: the gate's own body edit
// never fires and the remaining gate row pays nothing until the next
// pass — the walk resumes on the one after.
func TestReconcileGateRelabelRateLimitedStopsThePass(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_RECON_EDIT_RC", "403")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", gateLandedBody, string(labelstate.LabelHumanVerification)),
		reconRow(45, "OPEN", "Another gate, still mine to verify.", "agent-ready", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))
	seedLabels(t, data, "45", "agent-ready", string(labelstate.LabelHumanVerification))
	writeStubData(t, data, "state-44", "CLOSED")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#42: WARNING relabel rate limited — stopping the pass, resuming on the next one") {
		t.Fatalf("want the rate-limit note:\n%s", out)
	}
	if strings.Contains(out, "#45") {
		t.Fatalf("a stopped pass does not reach the remaining gate, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue view 45") || strings.Contains(gh, "issue edit 45") {
		t.Fatalf("the walk must stop before the remaining gate, got:\n%s", gh)
	}
	if strings.Contains(gh, "--body-file") {
		t.Fatalf("a stopped pass edits no body, got:\n%s", gh)
	}
	if n := strings.Count(gh, "issue(number: 44)"); n != 1 {
		t.Fatalf("want exactly one blocker scan before the stop, counted %d:\n%s", n, gh)
	}
}

// Unreadable blocker states park the gate's actions — no verdict is
// made on a guess — while the pass continues with the next object.
func TestReconcileGateBlockerStatesUnreadableParksTheRow(t *testing.T) {
	e, data := relabelEnv(t)
	t.Setenv("GH_STUB_GQL_RC", "1")
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(42, "OPEN", gateLandedBody, string(labelstate.LabelHumanVerification)),
		reconRow(45, "OPEN", "Another gate, nothing cited.", "agent-ready", string(labelstate.LabelHumanVerification)))
	seedLabels(t, data, "42", string(labelstate.LabelHumanVerification))
	seedLabels(t, data, "45", "agent-ready", string(labelstate.LabelHumanVerification))
	writeStubData(t, data, "state-44", "CLOSED")

	out := reconcileLabelState(e, "mlhamel/factory")
	if !strings.Contains(out, "queue: label reconcile: mlhamel/factory#42: WARNING blocker states unreadable — the gate's actions are parked this pass (") {
		t.Fatalf("want the parked-gate warning:\n%s", out)
	}
	if !containsWholeLine(out, "queue: label reconcile: mlhamel/factory#45: agent-ready, human-verification -> human-verification (gate)") {
		t.Fatalf("the pass continues with the next gate, got:\n%s", out)
	}
	gh, _ := reconGh(t)
	if strings.Contains(gh, "issue view 42") || strings.Contains(gh, "issue edit 42") {
		t.Fatalf("a parked gate reads and writes nothing, got:\n%s", gh)
	}
}
