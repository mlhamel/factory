package queue

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewManualLaunchesSession(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GIT_STUB_URL", "git@github.com:mlhamel/factory.git")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := Review(e, []string{"99"})
	if err != nil {
		t.Fatalf("Review: %v\n%s", err, out)
	}
	if strings.Contains(out, "warning: PR #99 is not an open queue PR") {
		t.Fatalf("an in-queue manual review must not warn, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: manual review of PR #99 — reprocessing every human input") {
		t.Fatalf("the manual review does not announce itself:\n%s", out)
	}
	if !containsFragment(out, "queue: review session for PR #99 — log: ") {
		t.Fatalf("the manual review does not start a session, want fragment %q, got:\n%s", "queue: review session for PR #99 — log: ", out)
	}
	sessionLog := reviewSessionRan(t, e)
	if !strings.Contains(sessionLog, "[2026-12-01T10:00:00Z] review thread comment id=111 by alice (file src/a.sh:12)") {
		t.Fatalf("the prompt misses the rendered entry header:\n%s", sessionLog)
	}
	if !strings.Contains(sessionLog, "Rename the variable") {
		t.Fatalf("the prompt misses the unescaped entry body:\n%s", sessionLog)
	}
	if got := reviewStateOf(t, e.ReviewStateFile); !strings.Contains(got, `"99": "2026-12-01T10:00:00Z"`) {
		t.Fatalf("the watermark did not advance:\n%s", got)
	}
	logs, err := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*-review.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("want exactly one review session log named after the closing issue, got %v", logs)
	}
}

func TestReviewWarnsAboutNonQueuePR(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "42")
	t.Setenv("GIT_STUB_URL", "git@github.com:mlhamel/factory.git")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := Review(e, []string{"99"})
	if err != nil {
		t.Fatalf("Review: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: warning: PR #99 is not an open queue PR right now — processing anyway") {
		t.Fatalf("the manual review does not warn about a non-queue PR:\n%s", out)
	}
	sessionLog := reviewSessionRan(t, e)
	if !strings.Contains(sessionLog, "[2026-12-01T10:00:00Z] review thread comment id=111 by alice (file src/a.sh:12)") {
		t.Fatalf("the manual review still runs on a non-queue PR, prompt:\n%s", sessionLog)
	}
	if !strings.Contains(sessionLog, "Rename the variable") {
		t.Fatalf("the non-queue review prompt misses the entry body:\n%s", sessionLog)
	}
	if got := reviewStateOf(t, e.ReviewStateFile); !strings.Contains(got, `"99": "2026-12-01T10:00:00Z"`) {
		t.Fatalf("the watermark did not advance:\n%s", got)
	}
}

func TestReviewNothingToDoWithoutInput(t *testing.T) {
	t.Setenv("GIT_STUB_URL", "git@github.com:mlhamel/factory.git")
	e, _ := reviewRunSetup(t)
	out, err := Review(e, []string{"99"})
	if err != nil {
		t.Fatalf("Review: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: no human review input on PR #99 — nothing to do") {
		t.Fatalf("empty input is a clean nothing-to-do, got:\n%s", out)
	}
	if strings.Contains(out, "warning: PR #99 is not an open queue PR") {
		t.Fatalf("an empty queue list must not trigger the non-queue warning, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
}

func TestReviewWarnsWhenModelUnset(t *testing.T) {
	t.Setenv("GIT_STUB_URL", "git@github.com:mlhamel/factory.git")
	e, _ := reviewRunSetup(t)
	out, err := Review(e, []string{"99"})
	if err != nil {
		t.Fatalf("Review: %v\n%s", err, out)
	}
	if n := strings.Count(out, "QUEUE_MODEL is unset"); n != 1 {
		t.Fatalf("want the unset-model warning exactly once, got %d:\n%s", n, out)
	}
}

func TestReviewQuietWhenModelSet(t *testing.T) {
	t.Setenv("GIT_STUB_URL", "git@github.com:mlhamel/factory.git")
	e, _ := reviewRunSetup(t)
	e.Model = "test-model"
	out, err := Review(e, []string{"99"})
	if err != nil {
		t.Fatalf("Review: %v\n%s", err, out)
	}
	if strings.Contains(out, "QUEUE_MODEL is unset") {
		t.Fatalf("a set QUEUE_MODEL must not warn:\n%s", out)
	}
}

func TestReviewDiesOnNonNumericArg(t *testing.T) {
	for _, arg := range []string{"9x", ""} {
		args := []string{}
		if arg != "" {
			args = []string{arg}
		}
		out, err := Review(&Env{}, args)
		if err == nil {
			t.Fatalf("a non-numeric review target %q must die, got %q", arg, out)
		}
		if !strings.Contains(err.Error(), "expected a PR number") {
			t.Fatalf("the failure does not explain itself: %v", err)
		}
	}
}

func TestReviewSkipsWhenDrainLocked(t *testing.T) {
	e, data := reviewRunSetup(t)
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	lock, err := acquireDrainLock(e)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	out, err := Review(e, []string{"99"})
	if err != nil {
		t.Fatalf("Review: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: another drain is running — skipping this review") {
		t.Fatalf("a locked review must skip, got:\n%s", out)
	}
	if strings.Contains(out, "manual review") {
		t.Fatalf("a locked review must not reach the session, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
}

func TestReviewSkipsWhenCheckoutNotSynced(t *testing.T) {
	e, data := reviewRunSetup(t)
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := Review(e, []string{"99"})
	if err != nil {
		t.Fatalf("Review: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: checkout not ready — skipping this review") {
		t.Fatalf("an unsynced checkout must skip the review, got:\n%s", out)
	}
	if strings.Contains(out, "manual review") {
		t.Fatalf("an unsynced checkout must not reach the session, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
}
