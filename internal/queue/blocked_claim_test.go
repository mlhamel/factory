package queue

import (
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/testgh"
)

// The #815 dependency-aware pickup tests: the claim walk holds back
// agent-ready candidates whose "Blocked by #N" target is open, claims
// the first candidate whose blockers all landed, and ends quietly in
// the nothing-left lane when every candidate is held. The stub layout:
// rows-agent-ready lists the candidates in creation order, body-<n>
// carries each candidate's body, and state-<n> fixes the state of a
// cited blocker (OPEN/CLOSED/MERGED — a missing fixture leaves both
// alias states null, which is the fail-closed shape below).

func TestRunSkipsBlockedCandidateClaimsNext(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "OPEN")
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — blocked by open #44") {
		t.Fatalf("want #42 held back with the open-blocker skip line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want the first unblocked candidate claimed, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("the blocked candidate must never claim, got:\n%s", out)
	}
	if strings.Contains(out, "queue: no free slot") {
		t.Fatalf("the only candidate left behind is blocked — nothing is ready and waiting, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want only #43 claimed, got %q", claimed)
	}
}

func TestRunClaimsCandidateWhoseBlockerLanded(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "CLOSED")
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want the oldest candidate claimed once its blocker landed, got:\n%s", out)
	}
	if strings.Contains(out, "skipped —") {
		t.Fatalf("a landed blocker must not hold the candidate, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("want #43 to wait behind the pool, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	// #42 on the pickup walk; after its session ends the freed slot's
	// refill inherits the dependency-aware walk and claims the next
	// unblocked candidate, #43 (the case-6 refill contract).
	if claimed != "42\n43\n" {
		t.Fatalf("want 42 then the refill's 43 claimed, got %q", claimed)
	}
}

func TestRunClaimsCandidateWhoseBlockerPRMerged(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (the PR must land first)."}`)
	writeStubData(t, data, "state-44", "MERGED")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("a merged blocker PR is landed code — the candidate must claim, got:\n%s", out)
	}
	if strings.Contains(out, "skipped —") {
		t.Fatalf("a merged blocker must not hold the candidate, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n" {
		t.Fatalf("want #42 claimed, got %q", claimed)
	}
}

func TestRunAllCandidatesBlockedEndsQuietly(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44."}`)
	writeStubData(t, data, "body-43", `{"body":"blocked by #44 also (needs the reader)"}`)
	writeStubData(t, data, "state-44", "OPEN")
	writeStubData(t, data, "claimed", "")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	for _, want := range []string{
		"queue: issue #42 skipped — blocked by open #44",
		"queue: issue #43 skipped — blocked by open #44",
	} {
		if n := strings.Count(out, want); n != 1 {
			t.Fatalf("want the held candidate announced exactly once, got %d:\n%s", n, out)
		}
	}
	if !containsWholeLine(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("want the pass to end in the nothing-left lane, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue") {
		t.Fatalf("an all-blocked pass must not claim anything, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "" {
		t.Fatalf("want zero claims, got %q", claimed)
	}
}

func TestRunUnknownBlockerStateFailsClosed(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	// No state-44 fixture: the number resolves as neither an issue nor a
	// pull request (both alias states come back null) — the walk must
	// treat it as an open blocker, not claim past it.
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — blocker #44 state unknown — treated as open") {
		t.Fatalf("want the fail-closed skip line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want the unblocked candidate claimed, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("an unresolved blocker state must never claim, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want only #43 claimed, got %q", claimed)
	}
}

func TestRunRefillSkipsBlockedCandidate(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n44\n45\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #50 (must land first — the view consumes its reader)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the third thing."}`)
	writeStubData(t, data, "body-44", `{"body":"Do the fourth thing."}`)
	writeStubData(t, data, "body-45", `{"body":"Do the fifth thing."}`)
	writeStubData(t, data, "state-50", "OPEN")
	stubBin(t, pathDir, "opencode", `for last in "$@"; do :; done
n="$(printf '%s\n' "$last" | sed -En '/issue #[0-9]+/{s/.*issue #([0-9]+).*/\1/p;q;}')"
if [ "$n" = "43" ]; then exit 1; fi
exit 0`)
	t.Setenv("QUEUE_MAX_PARALLEL", "2")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — blocked by open #50") {
		t.Fatalf("want #42 held back in the pickup walk, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("the blocked candidate must never claim, not even on a refill, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #43 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want delivered #43 to free the refill slot, got:\n%s", out)
	}
	if !containsFragment(out, "refilled — draining issue #45") {
		t.Fatalf("want the freed slot to claim past the held #42, got:\n%s", out)
	}
	if n := strings.Count(out, "refilled — draining issue"); n != 1 {
		t.Fatalf("want exactly one refill, got %d:\n%s", n, out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n44\n45\n" {
		t.Fatalf("want issues 43, 44 and 45 claimed, got %q", claimed)
	}
}

func TestRunNoFreeSlotPeeksPastBlockedCandidates(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n44\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #50."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "body-44", `{"body":"Do the third thing."}`)
	writeStubData(t, data, "state-50", "OPEN")
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — blocked by open #50") {
		t.Fatalf("want the pickup walk's skip line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("want the peek to find #44 waiting behind the held #42, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("the blocked candidate must never claim, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	// #43 on the pickup walk; the freed slot's refill inherits the
	// dependency-aware walk and claims the next unblocked candidate,
	// #44 — #42 stays held both times (the case-6 refill contract).
	if claimed != "43\n44\n" {
		t.Fatalf("want 43 then the refill's 44 claimed, got %q", claimed)
	}
}

func TestBlockerIssueStatesSparesPartialDocumentOnGhExit(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := drainEnv(t, pathDir)
	writeStubData(t, data, "state-44", "CLOSED")
	states, err := blockerIssueStates(e, "mlhamel/factory", []int{44, 45})
	if err != nil {
		t.Fatalf("blockerIssueStates: %v", err)
	}
	if states[44] != "CLOSED" {
		t.Fatalf("want #44 resolved from the partial document, got %q", states[44])
	}
	if states[45] != "" {
		t.Fatalf("want #45 fail-closed empty, got %q", states[45])
	}
}

func TestBlockerIssueStatesFailsLoudWithoutPartialDocument(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := drainEnv(t, pathDir)
	writeStubData(t, data, "state-44", "CLOSED")
	t.Setenv("GH_STUB_GQL_RC", "1")
	states, err := blockerIssueStates(e, "mlhamel/factory", []int{44})
	if err == nil {
		t.Fatalf("gh exit with no readable document must fail the scan, got %v", states)
	}
}

// The #862 walk-transition tests: the drainer itself manages the
// blocked wait state. A held candidate still on agent-ready parks on
// the blocked label, one already on it skips relabel-free, a parked
// candidate whose blockers all landed arms back to ready and claims
// the same pass, and a failed relabel warns without derailing the
// scan. Fixture extras: rows-agent-blocked feeds the second label
// collection, labels-<n> seeds the transactional relabel — the stub's
// issue edit exits 1 when the file lacks the remove-target label,
// which is the sanctioned relabel-failure (WARNING) knob here.

// A held candidate still labeled agent-ready is parked onto
// agent-blocked by the walk itself — pick up where the #815 skip left
// the issue: not just skipped, moved to the hold shelf, transactional
// (agent-ready comes off in the same edit).
func TestRunParksHeldReadyCandidateOnBlockedLabel(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "OPEN")
	writeStubData(t, data, "labels-42",
		`{"labels":[{"name":"agent-ready"},{"name":"priority:high"}]}`)
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — blocked by open #44") {
		t.Fatalf("want #42 held back with the open-blocker skip line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42 held — relabeled agent-blocked") {
		t.Fatalf("want the hold shelf relabel line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want the walk to continue past the hold onto #43, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-ready --add-label agent-blocked") {
		t.Fatalf("want the park edit to add agent-blocked and drop agent-ready in one transaction:\n%s", ghLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want the held #42 left unclaimed, only #43 claimed, got %q", claimed)
	}
}

// A candidate already parked on agent-blocked still held: the skip is
// relabel-free — no edit at all, so back-to-back passes leave no label
// churn — and the pass proceeds to the claimable candidate.
func TestRunHeldBlockedCandidateSkipsRelabelFree(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "43\n")
	writeStubData(t, data, "rows-agent-blocked", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "OPEN")
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-blocked"}]}`)
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — blocked by open #44") {
		t.Fatalf("want the held #42 skipped again, got:\n%s", out)
	}
	if containsWholeLine(out, "queue: issue #42 held — relabeled agent-blocked") {
		t.Fatalf("a held issue already parked must not relabel again, got:\n%s", out)
	}
	if strings.Contains(out, "WARNING could not relabel") {
		t.Fatalf("the relabel-free skip must not warn, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want the pass to proceed onto the claimable #43, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue edit 42 ") || strings.Contains(ghLog, "issue view 42 ") {
		t.Fatalf("the parked candidate must be skipped without touching it:\n%s", ghLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want only #43 claimed, got %q", claimed)
	}
}

// The parked candidate's only blocker (a PR here) lands: the walk arms
// it back to agent-ready — the claim winner is always ready-labeled —
// and claims it in the same pass, before any fresh candidate behind it.
func TestRunArmsBackParkedCandidateAndClaimsSamePass(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "")
	writeStubData(t, data, "rows-agent-blocked", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (the PR must land first)."}`)
	writeStubData(t, data, "state-44", "MERGED")
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-blocked"}]}`)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 unblocked — relabeled agent-ready") {
		t.Fatalf("want the arm-back relabel line once the blocker landed, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want the armed-back candidate claimed the same pass, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-blocked --add-label agent-ready") {
		t.Fatalf("want the arm-back edit to add agent-ready and drop agent-blocked in one transaction:\n%s", ghLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n" {
		t.Fatalf("want #42 the only claim, got %q", claimed)
	}
}

// The two label collections merge into one oldest-first walk: a parked
// #42 whose blockers all cleared is claimable ahead of a ready #44
// filed later, even though it came from the blocked collection.
func TestRunOldestFirstAcrossBothCollections(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "44\n")
	writeStubData(t, data, "rows-agent-blocked", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Do the parked thing."}`)
	writeStubData(t, data, "body-44", `{"body":"Do the newer thing."}`)
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 unblocked — relabeled agent-ready") {
		t.Fatalf("want the parked #42 (no blockers cited) armed back, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want the parked #42 to claim ahead of ready #44, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	// #42 on the pickup walk; the freed slot's refill then claims the
	// remaining ready candidate, #44 (the case-6 refill contract).
	if claimed != "42\n44\n" {
		t.Fatalf("want 42 then the refill's 44 claimed, got %q", claimed)
	}
}

// A blocker that resolves to nothing counts as open (fail closed):
// the candidate skips with the pre-#862 unknown line and parks on the
// blocked label exactly like the verified-open case — the hold never
// depends on being able to verify the blocker.
func TestRunParksCandidateWithUnresolvableBlocker(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (landing status unreadable)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — blocker #44 state unknown — treated as open") {
		t.Fatalf("want the fail-closed unknown-blocker skip line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42 held — relabeled agent-blocked") {
		t.Fatalf("want the unknown blocker to park the candidate too, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want the walk to continue onto #43, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want the held #42 left unclaimed, only #43 claimed, got %q", claimed)
	}
}

// A park relabel that fails (the stub's issue edit exits 1 off a
// malformed labels-42 fixture) never fails the scan: one WARNING, the
// candidate stays unclaimed, and the walk continues onto #43.
func TestRunParkRelabelFailureKeepsScanning(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "OPEN")
	// The WARNING knob: a bespoke gh stub whose `issue edit` on #42
	// exits 1 — the clean_test.go reap stubs follow the same override —
	// so the park relabel fails while everything around it behaves.
	// Scoping to #42 keeps the claim's add agent-working edits alive.
	stubBin(t, pathDir, "gh",
		"if [ \"$1 $2 $3\" = \"issue edit 42\" ]; then\n\texit 1\nfi\n"+testgh.GhStubBody)
	writeStubData(t, data, "labels-42",
		`{"labels":[{"name":"agent-ready"},{"name":"priority:high"}]}`)
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: WARNING could not relabel issue #42 to agent-blocked — the scan continues") {
		t.Fatalf("want the park-failure warning, got:\n%s", out)
	}
	if strings.Contains(out, "queue: issue #42 held") {
		t.Fatalf("a failed park must not claim the relabel happened, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want the scan to continue onto #43, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want the failed park #42 left unclaimed, only #43 claimed, got %q", claimed)
	}
}

// An arm-back relabel that fails skips exactly that claim for the pass
// — no ready winner onto a both-souped issue — and the walk goes on to
// the next candidate, which claims normally.
func TestRunArmBackRelabelFailureSkipsOneClaim(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "43\n")
	writeStubData(t, data, "rows-agent-blocked", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (the PR must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "CLOSED")
	// The WARNING knob, arm-back side: the same bespoke gh stub as the
	// park-failure test — `issue edit 42` exits 1 — so the arm-back
	// relabel fails and the claim skips for the pass.
	stubBin(t, pathDir, "gh",
		"if [ \"$1 $2 $3\" = \"issue edit 42\" ]; then\n\texit 1\nfi\n"+testgh.GhStubBody)
	writeStubData(t, data, "labels-42",
		`{"labels":[{"name":"agent-blocked"}]}`)
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: WARNING could not relabel issue #42 to agent-ready — skipping it") {
		t.Fatalf("want the arm-back-failure warning, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("a failed arm-back must not claim onto a still-blocked-labeled issue, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want the walk to continue onto the fresh candidate #43, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want the failed arm-back #42 left unclaimed, only #43 claimed, got %q", claimed)
	}
}
