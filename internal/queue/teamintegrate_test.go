package queue

import (
	"slices"
	"strings"
	"testing"
)

// The #1135 integration tests: a team tracker whose open slice
// sub-issues all carry the landed mark (agent-done — each worker
// session opened its slice pull request) arms for the integrator in
// one relabel, and the next claim routes the branch-assembly session
// instead of a work pass. The stub seam is the same one the
// #1133/#1132 team tests walk:
//
//   - subissues-42 is the reconSubIssue JSON listing the guard reads
//     after the ledger names the row as team machinery — the landed
//     mark rides the listing's labels array, not the issue view;
//   - the relabel is transactional over labels-42, so the arm's
//     remove (tracker) and adds (agent-ready, team-integrate) are
//     asserted by the fixture's final shape as well as by the gh log;
//   - the arm ride is once-only per pass: no claim, no expansion
//     writes, and a failed relabel leaves the next pass the retry.
//
// The integrator's own ACs (one PR, provenance, the test subset) are
// the prompt's contract; the drainer-side routing and arm are these
// tests.

func TestTeamLandedSplit(t *testing.T) {
	subs := []reconSubIssue{
		{Number: 11, State: "open", Labels: []ghLabel{{Name: "agent-done"}}},
		{Number: 12, State: "open"},
		{Number: 13, State: "closed", Labels: []ghLabel{{Name: "agent-done"}}},
		{Number: 14, State: "open", Labels: []ghLabel{{Name: "agent-done"}}},
	}
	landed, notLanded := teamLandedSplit(subs)
	if !slices.Equal(landed, []int{11, 14}) {
		t.Fatalf("want landed [11 14], got %v", landed)
	}
	if !slices.Equal(notLanded, []int{12}) {
		t.Fatalf("want notLanded [12], got %v", notLanded)
	}
}

// The landed arm's counterpart: an open child without the mark is
// still being worked, so the plain open-slices skip stands — nothing
// armed, nothing claimed.
func TestRunGuardSkipsOpenNotLanded(t *testing.T) {
	ledger := teamCommentsLedger(teamExpansionFenceComment(11, 12))
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		writeStubData(t, data, "subissues-42",
			`[{"number":11,"state":"open","labels":[{"name":"agent-done"}]},{"number":12,"state":"open"}]`)
	})

	if !containsWholeLine(out, "queue: issue #42 skipped — team tracker with open slice sub-issue(s): #11, #12") {
		t.Fatalf("want the open-slices skip line naming both unlanded children, got:\n%s", out)
	}
	if strings.Contains(out, "armed for integration") {
		t.Fatalf("a working slice must not arm the parent, got:\n%s", out)
	}
	teamAssertNoExpansion(t, ghLog)
	teamAssertNoClaim(t, data)
	if strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("a working slice relabels nothing, gh log:\n%s", ghLog)
	}
}

// The landed predicate green: every open child carries agent-done (the
// closed one is past the gate), so the guard arms in one relabel —
// tracker off, agent-ready + team-integrate on — and the pass stays
// clean of claims and expansions: the next pass routes the integrator.
func TestRunGuardArmsLandedSlices(t *testing.T) {
	ledger := teamCommentsLedger(teamExpansionFenceComment(11))
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		writeStubData(t, data, "labels-42", `{"labels":[{"name":"tracker"}]}`)
		writeStubData(t, data, "subissues-42",
			`[{"number":11,"state":"open","labels":[{"name":"agent-done"}]},{"number":12,"state":"closed"}]`)
	})

	if !containsWholeLine(out, "queue: issue #42: team tracker armed for integration — open landed slice(s) #11: agent-ready + team-integrate on, tracker off; the next pass routes the integrator") {
		t.Fatalf("want the integration-arm line, got:\n%s", out)
	}
	if !containsWholeLine(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label tracker --add-label agent-ready --add-label team-integrate") {
		t.Fatalf("want the arm's relabel in the gh log:\n%s", ghLog)
	}
	labels := teamReadLabels(t, data)
	for _, want := range []string{"agent-ready", "team-integrate"} {
		if !strings.Contains(labels, `"name":"`+want+`"`) {
			t.Fatalf("the arm must record %q on the fixture, got %s", want, labels)
		}
	}
	if strings.Contains(labels, `"name":"tracker"`) {
		t.Fatalf("the arm must strip the tracker parking, got %s", labels)
	}
	teamAssertNoExpansion(t, ghLog)
	teamAssertNoClaim(t, data)
}

// The arm's failure is a deferred retry: the relabel refused (the
// recon edit lever), so nothing is recorded, nothing is claimed, and
// the say-line names the next pass.
func TestRunGuardArmFailureDefersRetry(t *testing.T) {
	ledger := teamCommentsLedger(teamExpansionFenceComment(11))
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		t.Setenv("GH_STUB_RECON_EDIT_RC", "1")
		writeStubData(t, data, "labels-42", `{"labels":[{"name":"tracker"}]}`)
		writeStubData(t, data, "subissues-42",
			`[{"number":11,"state":"open","labels":[{"name":"agent-done"}]}]`)
	})

	if !containsWholeLine(out, "queue: issue #42: team tracker integration arm failed — exit status 1: gh: the label edit for issue 42 failed (armed state not recorded; the next pass retries)") {
		t.Fatalf("want the arm-failure line, got:\n%s", out)
	}
	teamAssertNoClaim(t, data)
	if got := teamReadLabels(t, data); strings.Contains(got, "team-integrate") {
		t.Fatalf("a failed arm records nothing, got %s", got)
	}
	if n := strings.Count(ghLog, "gh issue edit 42 "); n != 1 {
		t.Fatalf("one arm relabel per pass, got %d edit(s):\n%s", n, ghLog)
	}
}

// The integrator prompt is the branch-assembly contract: exactly one
// PR closing the parent from the plan's integration_order, provenance
// for every contributor with (unrecorded) flags, the documented test
// subset before the PR, and the never-touch list. The branch is the
// environment's default branch; with an empty Env that is master.
func TestBuildIntegratorPrompt(t *testing.T) {
	body := "Assemble the\nwidget slices."
	prompt := buildIntegratorPrompt(&Env{}, "mlhamel/factory", "42", body, "20260102-150405")
	for _, want := range []string{
		"issue #42 in mlhamel/factory",
		body,
		".opencode/STATE-42-20260102-150405.md",
		"integration_order",
		"exactly ONE pull request",
		"Closes #42",
		"make test-go",
		"make lint",
		"(unrecorded)",
		"Never merge",
		"Never relabel, never close, never reopen",
		"gh issue comment 42 --repo mlhamel/factory --body-file",
		"workspace branch to master",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "{{") {
		t.Fatalf("a rendered prompt must carry no placeholder:\n%s", prompt)
	}
}

// The targeted-run arm of the routing: an armed tracker claims like
// any ready issue, but the session it starts is the integrator's —
// the routing line names the assembly, and no scout is ever routed.
func TestRunTargetedIntegratorRouting(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", `{"name":"agent-ready"},{"name":"team-integrate"}`))
	e := drainEnv(t, pathDir)
	out, err := RunTargeted(e, []string{"42"})
	if err != nil {
		t.Fatalf("RunTargeted: %v\n%s", err, out)
	}

	if !containsWholeLine(out, "queue: issue #42: integration armed — routing the team integrator (branch assembly, one PR)") {
		t.Fatalf("want the integrator routing line, got:\n%s", out)
	}
	if strings.Contains(out, "team-mode opt-in — routing") {
		t.Fatalf("an armed parent must not route the scout, got:\n%s", out)
	}
	if got := teamSessionCount(t); got != 1 {
		t.Fatalf("want one integrator session, got %d", got)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue comment 42") {
		t.Fatalf("an armed parent claims like a ready issue, gh log:\n%s", ghLog)
	}
	ocLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ocLog, "team integrator on GitHub issue #42") {
		t.Fatalf("the session must receive the integrator prompt, opencode log:\n%s", ocLog)
	}
}

// The lane's exclusivity: a stray team-mode beside the marker is past
// scouting — the integration lane wins and the scout is never routed.
func TestRunTargetedIntegratorWinsOverScout(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", `{"name":"agent-ready"},{"name":"team-mode"},{"name":"team-integrate"}`))
	e := drainEnv(t, pathDir)
	out, err := RunTargeted(e, []string{"42"})
	if err != nil {
		t.Fatalf("RunTargeted: %v\n%s", err, out)
	}

	if !containsWholeLine(out, "queue: issue #42: integration armed — routing the team integrator (branch assembly, one PR)") {
		t.Fatalf("want the integrator routing line, got:\n%s", out)
	}
	if strings.Contains(out, "team-mode opt-in — routing") {
		t.Fatalf("the integration lane outranks the scout opt-in, got:\n%s", out)
	}
	if got := teamSessionCount(t); got != 1 {
		t.Fatalf("want one integrator session, got %d", got)
	}
}
