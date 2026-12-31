package queue

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// relabelEnv wires the gh stub and returns the env plus the stub data
// dir, for seeding labels-<n> files — the jq-input shape the view stub
// feeds to `[.labels[].name]`.
func relabelEnv(t *testing.T) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	return &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}, data
}

func seedLabels(t *testing.T, data, n string, names ...string) {
	t.Helper()
	items := make([]string, len(names))
	for i, name := range names {
		items[i] = fmt.Sprintf(`{"name":%q}`, name)
	}
	writeStubData(t, data, "labels-"+n, `{"labels":[`+strings.Join(items, ",")+`]}`)
}

// #325: real gh aborts the whole `issue edit` when a --remove-label
// names a label the issue does not carry, so a blind combined edit
// loses its --add-label. RelabelIssue reads the labels first and emits
// removals only for what is present.

func TestRelabelIssueEmitsOnlyPresentRemovals(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42", "agent-done", "wontfix")

	if err := RelabelIssue(e, "mlhamel/factory", "42", "agent-working", "agent-done", "needs-human"); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label agent-working"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
	if strings.Contains(gh, "--remove-label needs-human") {
		t.Fatalf("the absent removal target is still emitted:\n%s", gh)
	}
	if !strings.Contains(gh, "gh issue view 42 --repo mlhamel/factory --json labels") {
		t.Fatalf("gh log missing the labels read:\n%s", gh)
	}
}

func TestRelabelIssueSkipsSelfRemovalAndAbsent(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42", "agent-working")

	if err := RelabelIssue(e, "mlhamel/factory", "42", "agent-working", "agent-working", "agent-done"); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --add-label agent-working"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
	for _, banned := range []string{"--remove-label agent-working", "--remove-label agent-done"} {
		if strings.Contains(gh, banned) {
			t.Fatalf("label self-removal fired: %q:\n%s", banned, gh)
		}
	}
}

func TestRelabelIssueNoOpWhenNothingToEmit(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42", "agent-ready")

	if err := RelabelIssue(e, "mlhamel/factory", "42", "", "agent-done"); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gh, "gh issue edit") {
		t.Fatalf("nothing to emit but the edit ran:\n%s", gh)
	}
}

// The labels read failed — the removals are skipped rather than fired
// blind, and the add still lands. Pinned per the #405 decision: the
// degradation is one read and one edit — no retry loop (the edit rides
// the same transport as the read, so retrying adds latency without a
// recovery path), no abort, and no needs-human fallback write.
func TestRelabelIssueAddsWhenLabelsUnreadable(t *testing.T) {
	e, _ := relabelEnv(t)

	if err := RelabelIssue(e, "mlhamel/factory", "42", "agent-working", "agent-ready", "agent-done"); err != nil {
		t.Fatalf("relabel failed on the read-failure path: %v", err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --add-label agent-working"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
	if strings.Contains(gh, "--remove-label") {
		t.Fatalf("unreadable labels still produced removals:\n%s", gh)
	}
	if n := strings.Count(gh, "gh issue edit 42"); n != 1 {
		t.Fatalf("retry loop: %d edits on the read-failure path:\n%s", n, gh)
	}
	if n := strings.Count(gh, "gh issue view 42"); n != 1 {
		t.Fatalf("retry loop: %d label reads on the read-failure path:\n%s", n, gh)
	}
	if strings.Contains(gh, "issue comment") {
		t.Fatalf("read failure emitted a fallback comment instead of the degradation:\n%s", gh)
	}
}

// The crux through the prod helpers: the claim's relabel fires even
// though agent-ready is off the issue — the add is the invariant, the
// removal was best effort.
func TestClaimIssueLandsWorkingWithoutReady(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42")
	claimed := filepath.Join(t.TempDir(), "claimed")
	t.Setenv("GH_STUB_CLAIMED", claimed)

	ctx := claimContext("42", 3, "/tmp/slot-3",
		"master", "abc123", "origin/master",
		"- egress: full — control and artifact hosts all reachable (claim-context test line)",
		"/tmp/slot-3/.opencode/STATE-42-stamp.md")
	if err := claimIssue(e, "mlhamel/factory", "42", "20261211-035900", ctx, 3, "/tmp/slot-3"); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --add-label agent-working"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
	if strings.Contains(gh, "--remove-label") {
		t.Fatalf("the absent ready removal fired:\n%s", gh)
	}
	for _, frag := range []string{
		"Queue drainer picked this up",
		"Claim context:",
		"slot: 3 — worktree /tmp/slot-3",
		"base: abc123 (origin/master)",
		"- egress: full — control and artifact hosts all reachable (claim-context test line)",
		"logbook: /tmp/slot-3/.opencode/STATE-42-stamp.md",
	} {
		if !strings.Contains(gh, frag) {
			t.Fatalf("claim comment missing %q:\n%s", frag, gh)
		}
	}
	raw, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(raw, "42") {
		t.Fatalf("the claim was not detected:\n%s", raw)
	}
}

// #952: the claim's one edit mops up the residual state labels a hand
// agent-ready relabel can ride in with — issue #952 claimed with
// needs-triage still on it (owner added agent-ready in the UI without
// removing it) and the residue survived until a later reconcile pass.
// needs-human is not part of the mop: it legitimately persists beside
// agent-working. The whole want line pins the call-site order too —
// removals fire in the passed order (ready, triage, done, blocked)
// ahead of the add — so an argument reorder surfaces here.
func TestClaimIssueMopsResidualStateLabels(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42", "agent-ready", "needs-triage",
		"agent-done", "agent-blocked", "needs-human")
	claimed := filepath.Join(t.TempDir(), "claimed")
	t.Setenv("GH_STUB_CLAIMED", claimed)

	ctx := claimContext("42", 3, "/tmp/slot-3",
		"master", "abc123", "origin/master",
		"- egress: full — control and artifact hosts all reachable (claim-context test line)",
		"/tmp/slot-3/.opencode/STATE-42-stamp.md")
	if err := claimIssue(e, "mlhamel/factory", "42", "20261220-120000", ctx, 3, "/tmp/slot-3"); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --remove-label agent-ready --remove-label needs-triage --remove-label agent-done --remove-label agent-blocked --add-label agent-working"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
	if strings.Contains(gh, "--remove-label needs-human") {
		t.Fatalf("needs-human sits beside agent-working by design, gh log:\n%s", gh)
	}
}

// Same crux on the block path: agent-working is gone and needs-human,
// the lifecycle invariant, still lands — in one emitted edit, with the
// best-effort removal dropped instead of aborting the whole edit.
func TestBlockIssueLandsNeedsHumanWithoutWorking(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42")

	if err := blockIssue(e, "mlhamel/factory", "42", "ci failed", ""); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --add-label needs-human"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
	if strings.Contains(gh, "--remove-label") {
		t.Fatalf("the absent working removal fired:\n%s", gh)
	}
	if !strings.Contains(gh, "gh issue comment 42") {
		t.Fatalf("gh log missing the blocker comment:\n%s", gh)
	}
}

// The happy path stays a single combined edit, removals before the add.
func TestBlockIssueKeepsExactCombinedEdit(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42", "agent-working")

	if err := blockIssue(e, "mlhamel/factory", "42", "ci failed", ""); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --remove-label agent-working --add-label needs-human"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
}

// #721 spam crux: a pre-claim block on a parked issue must strip
// agent-ready too — firstReadyIssue picks open agent-ready issues, so a
// blocked-but-still-ready issue re-picks and re-blocks every drain pass.
func TestBlockIssueStripsAgentReadyOffAParkedIssue(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42", "agent-ready", "agent-working")

	if err := blockIssue(e, "mlhamel/factory", "42", "ci failed", ""); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "gh issue edit 42 --repo mlhamel/factory --remove-label agent-working --remove-label agent-ready --add-label needs-human"
	if !containsWholeLine(gh, want) {
		t.Fatalf("gh log missing %q:\n%s", want, gh)
	}
}

// #721: a parked block re-fires every drain pass with the same reason —
// the comment dedupes on the first line, so the note (a stamp-varying
// snapshot path) must not defeat the match. The relabel still runs.
func TestBlockIssueSkipsCommentForARepeatedReason(t *testing.T) {
	e, data := relabelEnv(t)
	writeStubData(t, data, "comments-42", `{"comments":[{"body":"Queue drainer: blocked — ci failed\n\nqueue: WIP snapshot 20261212-010203"}]}`)

	if err := blockIssue(e, "mlhamel/factory", "42", "ci failed", "queue: WIP snapshot 20261214-085412"); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gh, "gh issue comment 42") {
		t.Fatalf("a repeated block reason must not re-comment:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label") {
		t.Fatalf("the degradation emitted a removal:\n%s", gh)
	}
	if !containsWholeLine(gh, "gh issue edit 42 --repo mlhamel/factory --add-label needs-human") {
		t.Fatalf("the relabel still runs on a deduped comment:\n%s", gh)
	}
}

// The dedupe is per reason, not per issue: a genuinely new block lands
// a fresh comment the human can see.
func TestBlockIssueCommentsADifferentReason(t *testing.T) {
	e, data := relabelEnv(t)
	writeStubData(t, data, "comments-42", `{"comments":[{"body":"Queue drainer: blocked — empty body"}]}`)

	if err := blockIssue(e, "mlhamel/factory", "42", "worktree setup failed", ""); err != nil {
		t.Fatal(err)
	}
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gh, "gh issue comment 42") || !strings.Contains(gh, "worktree setup failed") {
		t.Fatalf("a block with a new reason must still comment, gh log:\n%s", gh)
	}
}
