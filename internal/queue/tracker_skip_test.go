package queue

import (
	"strings"
	"testing"
)

// The #1041 tracker-exclusion tests: an open issue carrying the #1039
// tracker label is not queue work, but one can surface in a claimable
// collection while its label churn settles. The tests reuse the #815
// pickup stub shape (rows-agent-ready, rows-agent-blocked, body-<n>,
// state-<n>) plus the tracked collection, synthesized from
// rows-tracker. The walk must skip such a candidate before any blocker
// evaluation — no park relabel, no arm-back, no claim — and its cited
// blockers must never reach the state scan.

func TestRunSkipsTrackerLabeledCandidate(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "rows-tracker", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
	writeStubData(t, data, "state-44", "OPEN")
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — tracker-labeled, not queue work") {
		t.Fatalf("want #42 skipped as tracker-labeled, got:\n%s", out)
	}
	if strings.Contains(out, "blocked by open #44") {
		t.Fatalf("the tracker skip must precede blocker evaluation, got:\n%s", out)
	}
	if strings.Contains(out, "held — relabeled") {
		t.Fatalf("a tracker row is not work and must never park, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("the tracker-labeled candidate must never claim, got:\n%s", out)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "43\n" {
		t.Fatalf("want only #43 claimed, got %q", claimed)
	}
}

// The parked variant: the same exclusion when the tracker row surfaces
// through the blocked collection — no hold line, no arm-back relabel,
// nothing claims, and the blocker citation stays unevaluated.
func TestRunSkipsTrackerLabeledBlockedRow(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "")
	writeStubData(t, data, "rows-agent-blocked", "42\n")
	writeStubData(t, data, "rows-tracker", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Blocked by #44 (must land first)."}`)
	writeStubData(t, data, "state-44", "OPEN")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 skipped — tracker-labeled, not queue work") {
		t.Fatalf("want #42 skipped as tracker-labeled, got:\n%s", out)
	}
	if strings.Contains(out, "blocked by open #44") {
		t.Fatalf("the tracker skip must precede blocker evaluation, got:\n%s", out)
	}
	if strings.Contains(out, "unblocked — relabeled") {
		t.Fatalf("a tracker row must never arm back, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue") {
		t.Fatalf("nothing here is work — nothing may claim, got:\n%s", out)
	}
}

// A tracker row alone is not a candidate at all: without a claimable
// collection row the scan returns nothing, the skip line never fires
// (nothing entered the walk) and the pass ends as an empty queue.
func TestRunTrackerRowsDoNotMakeTheQueueClaimable(t *testing.T) {
	pathDir, data := drainSetup(t)
	writeStubData(t, data, "rows-tracker", "42\n43\n")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("tracker rows are not claimable work, got:\n%s", out)
	}
	if strings.Contains(out, "skipped — tracker-labeled") {
		t.Fatalf("tracker-only rows never enter the walk, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue") {
		t.Fatalf("nothing may claim, got:\n%s", out)
	}
}
