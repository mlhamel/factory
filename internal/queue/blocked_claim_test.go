package queue

import (
	"strings"
	"testing"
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
	if !containsFragment(out, "queue: issue #43 failed: the agent session exited 1") {
		t.Fatalf("want the failed session that frees the refill slot, got:\n%s", out)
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
