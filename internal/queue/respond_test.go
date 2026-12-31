package queue

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func respondRunSetup(t *testing.T) (*Env, string) {
	t.Helper()
	e, data := reviewRunSetup(t)
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-done"}]}`)
	base := filepath.Dir(e.ReviewStateFile)
	e.CIStateFile = filepath.Join(base, "ci-state.json")
	e.ConflictsStateFile = filepath.Join(base, "conflicts-state.json")
	t.Setenv("GIT_STUB_URL", "git@github.com:mlhamel/factory.git")
	return e, data
}

func TestRespondOnceLaunchesReviewSession(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: review pass: new human review input on PR #99 — launching a review session") {
		t.Fatalf("the tick does not announce the session, got:\n%s", out)
	}
	if !containsFragment(out, "review session for PR #99 — log: ") {
		t.Fatalf("the tick does not name the session log, want fragment %q, got:\n%s", "review session for PR #99 — log: ", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.ReviewStateFile); !strings.Contains(got, `"99": "2026-12-01T10:00:00Z"`) {
		t.Errorf("the watermark did not advance to ts42:\n%s", got)
	}
	reviewStateAbsent(t, e.CIStateFile)
	reviewStateAbsent(t, e.ConflictsStateFile)
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	add, remove := strings.Index(gitLog, "worktree add"), strings.Index(gitLog, "worktree remove")
	if add < 0 || remove < 0 || remove < add {
		t.Fatalf("want git to add the head worktree then remove it after the session, got:\n%s", gitLog)
	}
	rel, err := acquireDrainLock(e)
	if err != nil {
		t.Fatal(err)
	}
	if rel == nil {
		t.Fatalf("the tick must release the drain lock before the session runs — it is still held:\n%s", gitLog)
	}
	rel.Close()
}

// A settled review session posts the per-session usage report on the
// closing issue (#327), scoped to the session's own title — and the
// merged launch lifecycle keeps the review kind in the launch/restore
// label swap (announce relabels done→working, #406; the settle
// restores working→done), never reaching needs-human on a clean exit.
func TestRespondReviewSessionReportsUsageOnSettle(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	t.Setenv("STUB_OC_TOKENS_OUT", "Total: 1 session | input 12000 | output 900 | cache-read 120000")
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	reviewSessionRan(t, e)
	tokenLog, err := envLog(t, "STUB_OC_TOKENS_LOG")
	if err != nil {
		t.Fatalf("the usage report did not run: %v", err)
	}
	if !strings.Contains(tokenLog, "oc-tokens --title mlhamel--factory #99: review") {
		t.Fatalf("the usage report is not scoped to the session title:\n%s", tokenLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	report := "gh issue comment 42 --repo mlhamel/factory --body Queue drainer: review session for PR #99 finished clean — usage:\n\n```\nTotal: 1 session | input 12000 | output 900 | cache-read 120000\n```"
	if !strings.Contains(ghLog, report) {
		t.Fatalf("the closing issue does not carry the fenced usage report, log:\n%s", ghLog)
	}
	for _, want := range []string{
		"gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label agent-working",
		"gh issue edit 42 --repo mlhamel/factory --remove-label agent-working --add-label agent-done",
	} {
		if !strings.Contains(ghLog, want) {
			t.Fatalf("the review lifecycle is missing %q, log:\n%s", want, ghLog)
		}
	}
	if strings.Contains(ghLog, "needs-human") {
		t.Fatalf("a settled review session must not reach needs-human, log:\n%s", ghLog)
	}
}

func TestRespondOnceSeenSkips(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	// The signal phases rest on the same tick: a green merge state and
	// no failing checks keep the conflicts/CI responders silent, so the
	// seen watermark is the only reason this tick has nothing to say.
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	seed := "{\n  \"99\": \"" + ts42 + "\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(e.ReviewStateFile, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if out != "" {
		t.Fatalf("a tick over already-seen input is silent, got:\n%s", out)
	}
	reviewNoSession(t, e)
	if got := reviewStateOf(t, e.ReviewStateFile); got != seed {
		t.Fatalf("the watermark moved on a seen input:\n got %q\nwant %q", got, seed)
	}
	if gitLog, err := envLog(t, "GIT_STUB_LOG"); err == nil && strings.Contains(gitLog, "worktree") {
		t.Fatalf("no input means no git touch, got:\n%s", gitLog)
	}
}

func TestRespondConflictsLaunchesSession(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 conflicts with master — launching a conflict session") {
		t.Fatalf("the tick does not announce the conflict session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "cafe123@1"`) {
		t.Errorf("the settled conflict does not carry the attempt count:\n%s", got)
	}
	reviewStateAbsent(t, e.CIStateFile)
}

func TestRespondRunsOnTheDedicatedSlot(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "slot-respond") {
		t.Fatalf("the signal session must run on the dedicated respond slot, git log:\n%s", gitLog)
	}
	if strings.Contains(gitLog, "slot-0") || strings.Contains(gitLog, "slot-1") {
		t.Fatalf("the respond pass must stay off the drain pool, git log:\n%s", gitLog)
	}
	reviewSessionRan(t, e)
}

// A busy drain pool must not block the respond pass: the responder
// runs on its own slot, disjoint from the numbered pool (issue #557).
func TestRespondRunsBesideABusyDrainPool(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	e.Verbose = true
	holdSlotLock(t, e, 0)
	holdSlotLock(t, e, 1)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if containsWholeLine(out, "queue: respond: the respond slot is busy — PR #99 retries on the next pass") {
		t.Fatalf("a full drain pool is not a busy respond slot, got:\n%s", out)
	}
	if containsWholeLine(out, "no actionable signal this tick") {
		t.Fatalf("the launch must not be swallowed by the generic line, got:\n%s", out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "slot-respond") {
		t.Fatalf("the signal session must still take the respond slot, git log:\n%s", gitLog)
	}
	reviewSessionRan(t, e)
}

func TestRespondTickNamesTheBusyRespondSlot(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	e.Verbose = true
	holdRespondLock(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: the respond slot is busy — PR #99 retries on the next pass") {
		t.Fatalf("the tick must name the PR it could not launch, got:\n%s", out)
	}
	if containsWholeLine(out, "no actionable signal this tick") {
		t.Fatalf("the shortage line must not be swallowed by the generic one, got:\n%s", out)
	}
	reviewNoSession(t, e)
}

func holdRespondLock(t *testing.T, e *Env) {
	t.Helper()
	lock, err := os.OpenFile(e.RespondLockPath(), os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
}

func TestRespondConflictLaunchIsVisibleAndSettles(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	t.Setenv("STUB_OC_TOKENS_OUT", "Total: 1 session | input 12000 | output 900 | cache-read 120000")
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if strings.Contains(out, "WARNING") {
		t.Fatalf("a clean conflict cycle must not warn, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	announce := "gh pr comment 99 --repo mlhamel/factory --body queue: conflict: drainer is on it — resolving with master and pushing the merge to the branch (session for commit cafe123)."
	if !strings.Contains(ghLog, announce) {
		t.Fatalf("the launch does not comment on the PR, log:\n%s", ghLog)
	}
	if strings.Count(ghLog, "gh pr comment 99 ") != 1 {
		t.Fatalf("the launch comments on the PR more than once, log:\n%s", ghLog)
	}
	swap := "gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label agent-working"
	restore := "gh issue edit 42 --repo mlhamel/factory --remove-label agent-working --add-label agent-done"
	if !strings.Contains(ghLog, swap) || !strings.Contains(ghLog, restore) {
		t.Fatalf("the closing issue is not swapped at launch and restored after, log:\n%s", ghLog)
	}
	if swapIdx, restoreIdx := strings.Index(ghLog, swap), strings.Index(ghLog, restore); restoreIdx < swapIdx {
		t.Fatalf("the restore must follow the launch swap, log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label"); n != 2 {
		t.Fatalf("the closing issue must be relabeled exactly twice per cycle, saw %d, log:\n%s", n, ghLog)
	}
	tokenLog, err := envLog(t, "STUB_OC_TOKENS_LOG")
	if err != nil {
		t.Fatalf("the usage report did not run: %v", err)
	}
	if !strings.Contains(tokenLog, "oc-tokens --title mlhamel--factory #99: conflicts") {
		t.Fatalf("the usage report is not scoped to the session title:\n%s", tokenLog)
	}
	report := "gh issue comment 42 --repo mlhamel/factory --body Queue drainer: conflict session for commit cafe123 finished clean — usage:\n\n```\nTotal: 1 session | input 12000 | output 900 | cache-read 120000\n```"
	if !strings.Contains(ghLog, report) {
		t.Fatalf("the closing issue does not carry the fenced usage report, log:\n%s", ghLog)
	}
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "cafe123@1"`) {
		t.Errorf("the settle does not record one finished attempt:\n%s", got)
	}
	if strings.Contains(ghLog, "needs-human") {
		t.Fatalf("a clean conflict cycle must not flag needs-human, log:\n%s", ghLog)
	}
}

func TestRespondConflictAnnounceIsOncePerSha(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	t.Setenv("STUB_OC_TOKENS_OUT", "Total: 1 session | input 12000 | output 900 | cache-read 120000")
	// The seq feeds one merge-state answer per call, one line per
	// entry: pass 1 launches on the first dirty answer, pass 2 reads
	// the PR head merged clean and stays silent.
	t.Setenv("GH_STUB_MERGE_STATE_SEQ", "DIRTY:cafe123\nCLEAN:cafe123\nCLEAN:cafe123")
	stubOcTokens(t, e)
	for i := 0; i < 2; i++ {
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once pass %d: %v\n%s", i+1, err, out)
		}
		if i == 1 && out != "" {
			t.Fatalf("the pass after a settled conflict is silent, got:\n%s", out)
		}
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{
		"gh pr comment 99 ": 1,
		"--remove-label agent-done --add-label agent-working": 1,
		"--remove-label agent-working --add-label agent-done": 1,
		"gh issue comment 42 ":                                1,
	} {
		if got := strings.Count(ghLog, name); got != want {
			t.Fatalf("want %d occurrence(s) of %q across the two passes, saw %d, log:\n%s", want, name, got, ghLog)
		}
	}
}

func TestRespondConflictFailureKeepsNeedsHumanPath(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	t.Setenv("STUB_OPENCODE_RC", "1")
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "gh pr comment 99 --repo mlhamel/factory --body queue: conflict: drainer is on it") {
		t.Fatalf("a failing session still announced the launch, log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, "--remove-label agent-working --add-label agent-done"); n != 1 {
		t.Fatalf("a failed session must not settle: want exactly the pre-review undo relabel, saw %d, log:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label needs-human") {
		t.Fatalf("the failure does not route to needs-human, log:\n%s", ghLog)
	}
	if needIdx, undoIdx := strings.Index(ghLog, "--add-label needs-human"), strings.Index(ghLog, "--remove-label agent-working"); undoIdx > needIdx && needIdx >= 0 {
		t.Fatalf("the working label must be undone before the needs-human swap, log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "gh issue comment 42 --repo mlhamel/factory --body Queue drainer: conflict session failed — the conflict session exited 1") {
		t.Fatalf("the failure does not comment on the closing issue, log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "finished clean") {
		t.Fatalf("a failed session must not post a settled usage report, log:\n%s", ghLog)
	}
	if tokenLog, err := envLog(t, "STUB_OC_TOKENS_LOG"); err == nil && tokenLog != "" {
		t.Fatalf("a failed session must not run the usage report:\n%s", tokenLog)
	}
}

func TestRespondReviewLaunchAnnouncesOncePerLaunch(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	for i := 0; i < 2; i++ {
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once pass %d: %v\n%s", i+1, err, out)
		}
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	announce := "gh pr comment 99 --repo mlhamel/factory --body queue: review: drainer is on it — addressing the human review feedback on this PR."
	if !strings.Contains(ghLog, announce) {
		t.Fatalf("the review launch does not comment on the PR, log:\n%s", ghLog)
	}
	for name, want := range map[string]int{
		"gh pr comment 99 ": 1,
		"--remove-label agent-done --add-label agent-working": 1,
		"--remove-label agent-working --add-label agent-done": 1,
	} {
		if got := strings.Count(ghLog, name); got != want {
			t.Fatalf("want %d occurrence(s) of %q across the two passes, saw %d, log:\n%s", want, name, got, ghLog)
		}
	}
}

func TestRespondReviewFailureKeepsNeedsHumanPath(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	t.Setenv("STUB_OPENCODE_RC", "1")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "gh pr comment 99 --repo mlhamel/factory --body queue: review: drainer is on it") {
		t.Fatalf("a failing session still announced the launch, log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, "--remove-label agent-working --add-label agent-done"); n != 1 {
		t.Fatalf("a failed session must not settle: want exactly the pre-review undo relabel, saw %d, log:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label needs-human") {
		t.Fatalf("the failure does not route to needs-human, log:\n%s", ghLog)
	}
	if needIdx, undoIdx := strings.Index(ghLog, "--add-label needs-human"), strings.Index(ghLog, "--remove-label agent-working"); undoIdx > needIdx && needIdx >= 0 {
		t.Fatalf("the working label must be undone before the needs-human swap, log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "gh issue comment 42 --repo mlhamel/factory --body Queue drainer: review session failed — the review session exited 1") {
		t.Fatalf("the failure does not comment on the closing issue, log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "finished clean") {
		t.Fatalf("a failed session must not post a settled usage report, log:\n%s", ghLog)
	}
}

func TestRespondBehindLaunchesConflictSession(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "BEHIND")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 is behind master — launching a conflict session") {
		t.Fatalf("the tick does not announce the behind session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "cafe123@1"`) {
		t.Errorf("the conflicts watermark did not advance to the head sha:\n%s", got)
	}
	reviewStateAbsent(t, e.CIStateFile)
}

func TestRespondConflictsSeenSkips(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	seed := "{\n  \"99#:cafe123\": \"cafe123\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(e.ConflictsStateFile, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if out != "" {
		t.Fatalf("a tick over an already-resolved conflict is silent, got:\n%s", out)
	}
	reviewNoSession(t, e)
	if got := reviewStateOf(t, e.ConflictsStateFile); got != seed {
		t.Fatalf("the conflicts watermark moved on a seen pair:\n got %q\nwant %q", got, seed)
	}
}

// UNKNOWN mergeStateStatus is a transient read: the first two passes on
// an unseen head only record the sighting marker, and the pass at the
// threshold claims the PR through the normal conflict flow — session
// runs, settles and the marker is replaced by the in-flight watermark.
func TestRespondUnknownObservesThenLaunchesAtThreshold(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "UNKNOWN")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	for i := 1; i < unknownClaimThreshold; i++ {
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once pass %d: %v\n%s", i, err, out)
		}
		if !containsWholeLine(out, fmt.Sprintf("queue: respond: PR #99 merge state UNKNOWN — pass %d of %d, observing", i, unknownClaimThreshold)) {
			t.Fatalf("pass %d does not record the UNKNOWN sighting, got:\n%s", i, out)
		}
		if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, fmt.Sprintf(`"99#:cafe123": "unknown:%d"`, i)) {
			t.Errorf("pass %d did not advance the UNKNOWN marker:\n%s", i, got)
		}
	}
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once threshold pass: %v\n%s", err, out)
	}
	if !containsWholeLine(out, fmt.Sprintf("queue: respond: PR #99 merge state UNKNOWN on %d passes on the same head — treating it as a conflict candidate, launching a conflict session", unknownClaimThreshold)) {
		t.Fatalf("the threshold pass does not claim the candidate, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "cafe123@1"`) {
		t.Errorf("the claim did not replace the marker with the in-flight sha:\n%s", got)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "--remove-label agent-done --add-label agent-working"); n != 1 {
		t.Fatalf("the threshold launch announces the closing issue exactly once, saw %d, log:\n%s", n, ghLog)
	}
}

// A real watermark keeps full authority while the merge state reads
// UNKNOWN: in-flight, relaunchable and exhausted heads are skipped with
// their values untouched and no marker written over them.
func TestRespondUnknownSkipsRealWatermarks(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "UNKNOWN")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	for name, val := range map[string]string{
		"in-flight":    "cafe123",
		"relaunchable": "cafe123@1",
		"exhausted":    "cafe123@3!",
	} {
		seed := fmt.Sprintf("{\n  \"99#:cafe123\": %q,\n  \"__sentinel__\": null\n}\n", val)
		if err := os.WriteFile(e.ConflictsStateFile, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once over the %s watermark: %v\n%s", name, err, out)
		}
		if out != "" {
			t.Fatalf("an UNKNOWN tick must not act on the %s watermark, got:\n%s", name, out)
		}
		if got := reviewStateOf(t, e.ConflictsStateFile); got != seed {
			t.Fatalf("the UNKNOWN tick must not touch the %s watermark:\n got %q\nwant %q", name, got, seed)
		}
	}
}

// Recovering a former needs-human closing issue (#478): a launch
// relabel drops the stale needs-human next to agent-done in the same
// gh edit, so a new head resumes without a manual relabel.
func TestRespondLaunchRecoversNeedsHumanIssue(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "BEHIND")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-done"},{"name":"needs-human"}]}`)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 is behind master — launching a conflict session") {
		t.Fatalf("the tick does not announce the session, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --remove-label needs-human --add-label agent-working") {
		t.Fatalf("the launch does not clear needs-human in the same relabel, log:\n%s", ghLog)
	}
}

// Once GitHub confirms the conflict (DIRTY), the marker wait ends: the
// launch happens on the first confirmed pass and the claim overwrites
// the marker with the in-flight sha.
func TestRespondDirtyLaunchesOverUnknownMarker(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "UNKNOWN")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	if _, err := Respond(e, []string{"--once"}); err != nil {
		t.Fatal(err)
	}
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "unknown:1"`) {
		t.Fatalf("the first pass did not record the marker:\n%s", got)
	}
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once over the marker: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 conflicts with master — launching a conflict session") {
		t.Fatalf("the confirmed conflict state must launch immediately, got:\n%s", out)
	}
	if strings.Contains(out, "UNKNOWN") {
		t.Fatalf("a confirmed conflict launches without the UNKNOWN wait, got:\n%s", out)
	}
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "cafe123@1"`) {
		t.Errorf("the claim did not overwrite the marker with the in-flight sha:\n%s", got)
	}
}

func TestRespondCILaunchesSession(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\nlint\ttimed_out\n")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 has failing CI checks — launching a CI-fix session") {
		t.Fatalf("the tick does not announce the CI-fix session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	// The settle records the finished attempt: done = parsed attempts
	// (0 for a bare-sha launch) + 1 — the count the relaunch gates read
	// on the next pass (#1017).
	if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "fa11afe@1"`) {
		t.Errorf("the ci watermark did not advance to the head sha:\n%s", got)
	}
	reviewStateAbsent(t, e.ConflictsStateFile)
}

// Since #709 a CI-fix launch rides the same closing-issue lifecycle as
// conflicts and review: the launch relabels the closing issue
// done→working and a settled session restores working→done — while the
// PR itself stays silent (no comment: #406's "CI fixes stay silent"
// lives on for comments) and a clean cycle never reaches needs-human.
// A settled CI-fix session also posts the per-session usage report on
// the closing issue (#327).
func TestRespondCIReworkRelabelsButStaysSilentOnPR(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\nlint\ttimed_out\n")
	t.Setenv("STUB_OC_TOKENS_OUT", "Total: 1 session | input 12000 | output 900 | cache-read 120000")
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 has failing CI checks — launching a CI-fix session") {
		t.Fatalf("the tick does not announce the CI-fix session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "gh pr comment") {
		t.Fatalf("the ci launch must stay silent on the PR, log:\n%s", ghLog)
	}
	for _, want := range []string{
		"gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label agent-working",
		"gh issue edit 42 --repo mlhamel/factory --remove-label agent-working --add-label agent-done",
	} {
		if !strings.Contains(ghLog, want) {
			t.Fatalf("the ci rework lifecycle is missing %q, log:\n%s", want, ghLog)
		}
	}
	if strings.Contains(ghLog, "needs-human") {
		t.Fatalf("a clean ci cycle must not flag needs-human, log:\n%s", ghLog)
	}
	tokenLog, err := envLog(t, "STUB_OC_TOKENS_LOG")
	if err != nil {
		t.Fatalf("the usage report did not run: %v", err)
	}
	if !strings.Contains(tokenLog, "oc-tokens --title mlhamel--factory #99: ci") {
		t.Fatalf("the usage report is not scoped to the session title:\n%s", tokenLog)
	}
	report := "gh issue comment 42 --repo mlhamel/factory --body Queue drainer: CI-fix session for PR #99 finished clean — usage:\n\n```\nTotal: 1 session | input 12000 | output 900 | cache-read 120000\n```"
	if !strings.Contains(ghLog, report) {
		t.Fatalf("the closing issue does not carry the fenced usage report, log:\n%s", ghLog)
	}
}

// A ci signal on an issue that already carries agent-working — a
// conflicts session launched just before, say — must not churn the
// label (#709): the launch relabel is skipped entirely, so no
// --add-label agent-working fires anywhere in the cycle; the only
// relabel is the settle's restore.
func TestRespondCIOnWorkingIssueDoesNotChurn(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\nlint\ttimed_out\n")
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-working"}]}`)
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 has failing CI checks — launching a CI-fix session") {
		t.Fatalf("the tick does not launch the CI-fix session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "--add-label agent-working") {
		t.Fatalf("the launch churned an already-working issue, log:\n%s", ghLog)
	}
	restore := "gh issue edit 42 --repo mlhamel/factory --remove-label agent-working --add-label agent-done"
	if !strings.Contains(ghLog, restore) {
		t.Fatalf("the settle did not restore the done label, log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, "gh issue edit 42"); n != 1 {
		t.Fatalf("exactly one relabel (the settle restore) expected, got %d:\n%s", n, ghLog)
	}
}

// A labels read that fails keeps the #405 degradation on both
// (#709) flips: no removal fires blind, the add still lands — no
// retry, no error, the drain continues.
func TestRespondCIRelabelDegradesToPlainAddOnReadFailure(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\nlint\ttimed_out\n")
	if err := os.Remove(filepath.Join(data, "labels-42")); err != nil {
		t.Fatal(err)
	}
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	reviewSessionRan(t, e)
	if strings.Contains(out, "WARNING could not relabel") {
		t.Fatalf("the degraded relabel must not warn, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"gh issue edit 42 --repo mlhamel/factory --add-label agent-working",
		"gh issue edit 42 --repo mlhamel/factory --add-label agent-done",
	} {
		if !strings.Contains(ghLog, want) {
			t.Fatalf("the degraded relabel must still land the add %q, log:\n%s", want, ghLog)
		}
	}
	for _, line := range strings.Split(ghLog, "\n") {
		if strings.Contains(line, "gh issue edit 42") && strings.Contains(line, "--remove-label") {
			t.Fatalf("no removal may fire on an unreadable labels set, log:\n%s", ghLog)
		}
	}
}

// A closing issue carrying neither agent-done nor agent-working — a
// split parent, say — tolerates the relabel without error: the launch
// adds agent-working on top of the empty set and the settle still
// restores agent-done.
func TestRespondCIRelabelToleratesMissingBaseLabels(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\nlint\ttimed_out\n")
	writeStubData(t, data, "labels-42", `{"labels":[]}`)
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	reviewSessionRan(t, e)
	if strings.Contains(out, "WARNING could not relabel") {
		t.Fatalf("a label-less closing issue must relabel without error, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"gh issue edit 42 --repo mlhamel/factory --add-label agent-working",
		"gh issue edit 42 --repo mlhamel/factory --remove-label agent-working --add-label agent-done",
	} {
		if !strings.Contains(ghLog, want) {
			t.Fatalf("the label-less closing issue did not tolerate %q, log:\n%s", want, ghLog)
		}
	}
}

// A ci session whose scoped usage report is empty (unknown tokens —
// missing DB or no matching rows) settles silently: the report runs
// but the closing issue comments nothing (#323's zero-match design,
// carried over).
func TestRespondCIEmptyUsageStaysSilent(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\nlint\ttimed_out\n")
	stubOcTokens(t, e)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	reviewSessionRan(t, e)
	if _, err := envLog(t, "STUB_OC_TOKENS_LOG"); err != nil {
		t.Fatalf("the usage report did not run: %v", err)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "gh issue comment") {
		t.Fatalf("an empty scoped report must comment nothing, log:\n%s", ghLog)
	}
}

// The #1017 skip matrix for the CI phase: read failures retry and name
// themselves, unsupported conclusions and un-actionable watermarks
// escalate to a human with the reason spelled out, and nothing in the
// skip path launches a session or moves the watermark — every reason a
// PR idles between repair sessions is diagnosable from the tick log
// alone.
func TestRespondCIReadFailuresNameTheSkip(t *testing.T) {
	t.Run("check runs", func(t *testing.T) {
		e, _ := respondRunSetup(t)
		t.Setenv("GH_STUB_PR_NUMBERS", "99")
		t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
		t.Setenv("GH_STUB_PR_SHA", "fa11afe")
		t.Setenv("GH_STUB_CHECK_RUNS_RC", "1")
		seed := "{\n  \"99#:fa11afe\": \"fa11afe@1\",\n  \"__sentinel__\": null\n}\n"
		if err := os.WriteFile(e.CIStateFile, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once: %v\n%s", err, out)
		}
		if !containsFragment(out, "queue: respond: PR #99 could not list the check runs — retrying on the next pass (") {
			t.Fatalf("the failed check-runs read does not name the skip, got:\n%s", out)
		}
		reviewNoSession(t, e)
		if got := reviewStateOf(t, e.CIStateFile); got != seed {
			t.Fatalf("the ci watermark moved on a failed read:\n got %q\nwant %q", got, seed)
		}
	})
	t.Run("merge state", func(t *testing.T) {
		e, _ := respondRunSetup(t)
		t.Setenv("GH_STUB_PR_NUMBERS", "99")
		t.Setenv("GH_STUB_MERGE_STATE_RC", "1")
		seed := "{\n  \"99#:fa11afe\": \"fa11afe@1\",\n  \"__sentinel__\": null\n}\n"
		if err := os.WriteFile(e.CIStateFile, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once: %v\n%s", err, out)
		}
		// Both signal phases hit the same broken read — each must name
		// its own retry instead of dropping the PR silently.
		if got := strings.Count(out, "queue: respond: PR #99 could not read the merge state — retrying on the next pass ("); got != 2 {
			t.Fatalf("both signal phases must name the failed merge-state read, saw %d lines:\n%s", got, out)
		}
		if strings.Contains(out, "check runs") {
			t.Fatalf("a failed merge-state read must stop before the check-runs call, got:\n%s", out)
		}
		reviewNoSession(t, e)
		if got := reviewStateOf(t, e.CIStateFile); got != seed {
			t.Fatalf("the ci watermark moved on a failed read:\n got %q\nwant %q", got, seed)
		}
	})
}

func TestRespondCISkipsNameThemselves(t *testing.T) {
	base := func(t *testing.T, checkRuns string) (*Env, string) {
		t.Helper()
		e, data := respondRunSetup(t)
		t.Setenv("GH_STUB_PR_NUMBERS", "99")
		t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
		t.Setenv("GH_STUB_PR_SHA", "fa11afe")
		if checkRuns != "" {
			t.Setenv("GH_STUB_CHECK_RUNS", checkRuns)
		}
		return e, data
	}
	seedWatermark := func(t *testing.T, e *Env, val string) {
		t.Helper()
		seed := fmt.Sprintf("{\n  \"99#:fa11afe\": %q,\n  \"__sentinel__\": null\n}\n", val)
		if err := os.WriteFile(e.CIStateFile, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runTick := func(t *testing.T, e *Env) string {
		t.Helper()
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once: %v\n%s", err, out)
		}
		return out
	}
	t.Run("unsupported conclusion", func(t *testing.T) {
		e, _ := base(t, "build\tstale\n")
		out := runTick(t, e)
		if !containsWholeLine(out, "queue: respond: PR #99 has no CI-fixable check conclusions — build\tstale — needs a human") {
			t.Fatalf("an unsupported conclusion does not name the skip, got:\n%s", out)
		}
		reviewNoSession(t, e)
		reviewStateAbsent(t, e.CIStateFile)
	})
	t.Run("session in flight", func(t *testing.T) {
		e, data := base(t, "build\tfailure\n")
		// The pgrep stub resolves the ciSessionRunning fingerprint:
		// live-99 flips the probe to "a session is alive for #99".
		stubPgrep(t, filepath.Join(filepath.Dir(e.ReviewStateFile), "stubs"))
		writeStubData(t, data, "live-99", "")
		seedWatermark(t, e, "fa11afe")
		out := runTick(t, e)
		if !containsWholeLine(out, "queue: respond: PR #99 CI-fix session is in flight — the head stays untouched") {
			t.Fatalf("an in-flight CI-fix attempt does not name the skip, got:\n%s", out)
		}
		reviewNoSession(t, e)
		if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "fa11afe"`) {
			t.Fatalf("the head claim moved under a live session:\n%s", got)
		}
	})
	t.Run("unreadable watermark", func(t *testing.T) {
		e, _ := base(t, "build\tfailure\n")
		seedWatermark(t, e, "bad-sha")
		out := runTick(t, e)
		if !containsWholeLine(out, `queue: respond: PR #99 has an unreadable CI watermark "bad-sha" — needs a human`) {
			t.Fatalf("an unreadable watermark does not name the skip, got:\n%s", out)
		}
		reviewNoSession(t, e)
		if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "bad-sha"`) {
			t.Fatalf("the ci watermark moved on an unreadable claim:\n%s", got)
		}
	})
	t.Run("exhausted watermark", func(t *testing.T) {
		e, _ := base(t, "build\tfailure\n")
		seedWatermark(t, e, "fa11afe@2!")
		out := runTick(t, e)
		if !containsWholeLine(out, "queue: respond: PR #99 CI-fix attempts are exhausted for this head — needs a human") {
			t.Fatalf("an exhausted watermark does not name the skip, got:\n%s", out)
		}
		reviewNoSession(t, e)
		if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "fa11afe@2!"`) {
			t.Fatalf("the exhausted pin moved:\n%s", got)
		}
	})
	t.Run("unpinned max pins idempotently", func(t *testing.T) {
		e, _ := base(t, "build\tfailure\n")
		// The max knob is snapped onto the Env at construction
		// (env.go reads QUEUE_CI_MAX_ATTEMPTS), after the test
		// setup — set the field directly, the run_test.go way.
		e.CIMaxAttempts = "1"
		seedWatermark(t, e, "fa11afe@1")
		out := runTick(t, e)
		if !containsWholeLine(out, "queue: respond: PR #99 CI-fix attempts are exhausted for this head — needs a human") {
			t.Fatalf("a count at the max does not name the skip, got:\n%s", out)
		}
		reviewNoSession(t, e)
		if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "fa11afe@1!"`) {
			t.Fatalf("the max count must leave the exhausted pin behind:\n%s", got)
		}
	})
	t.Run("bare sha at the max", func(t *testing.T) {
		e, _ := base(t, "build\tfailure\n")
		e.CIMaxAttempts = "1"
		// No pgrep on PATH: the probe reads dead — at the max this pins
		// the head exhausted instead of relaunching forever.
		seedWatermark(t, e, "fa11afe")
		out := runTick(t, e)
		if !containsWholeLine(out, "queue: respond: PR #99 CI-fix attempts are exhausted for this head — needs a human") {
			t.Fatalf("a dead first attempt at the max does not name the skip, got:\n%s", out)
		}
		reviewNoSession(t, e)
		if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "fa11afe@1!"`) {
			t.Fatalf("the bare first attempt must leave the exhausted pin behind:\n%s", got)
		}
	})
}

// The retry budget (#1017): a failing head gets exactly one CI-fix
// attempt per settled pass, the last settle pins the head exhausted and
// flags a human exactly once, and later ticks skip it by name — bounded
// work, not an endless relaunch. CI launches stay PR-silent (#406):
// visibility rides the tick log and the closing issue (#42), never a
// PR comment.
func TestRespondCIRelaunchIsBounded(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\n")
	t.Setenv("STUB_OC_TOKENS_OUT", "Total: 1 session | input 12000 | output 900 | cache-read 120000")
	stubOcTokens(t, e)
	passes := []struct {
		line string
		wm   string
	}{
		{"queue: respond: PR #99 has failing CI checks — launching a CI-fix session", `"99#:fa11afe": "fa11afe@1"`},
		{"queue: respond: PR #99 still has failing CI checks — relaunching (attempt 2 of 2)", `"99#:fa11afe": "fa11afe@2!"`},
		{"queue: respond: PR #99 CI-fix attempts are exhausted for this head — needs a human", `"99#:fa11afe": "fa11afe@2!"`},
	}
	for i, p := range passes {
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once pass %d: %v\n%s", i+1, err, out)
		}
		if !containsWholeLine(out, p.line) {
			t.Fatalf("pass %d misses its named line, want %q, got:\n%s", i+1, p.line, out)
		}
		if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, p.wm) {
			t.Fatalf("pass %d must settle on %s, watermark:\n%s", i+1, p.wm, got)
		}
	}
	sessionLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(sessionLog, "opencode run"); got != 2 {
		t.Fatalf("the drainer must launch exactly two CI-fix sessions, saw %d, log:\n%s", got, sessionLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	exhausted := "Queue drainer: CI-fix session for commit fa11afe finished without settling the failing checks — 2 attempts exhausted (QUEUE_CI_MAX_ATTEMPTS=2); a human needs to look at the checks."
	if got := strings.Count(ghLog, exhausted); got != 1 {
		t.Fatalf("exhaustion must flag a human exactly once, saw %d, log:\n%s", got, ghLog)
	}
	if got := strings.Count(ghLog, "--add-label needs-human"); got != 1 {
		t.Fatalf("exhaustion must relabel the closing issue exactly once, saw %d, log:\n%s", got, ghLog)
	}
	if got := strings.Count(ghLog, "finished clean"); got != 2 {
		t.Fatalf("the two settled attempts each report clean, saw %d, log:\n%s", got, ghLog)
	}
	if strings.Contains(ghLog, "drainer is on it") {
		t.Fatalf("a CI-fix launch stays PR-silent (#406), log:\n%s", ghLog)
	}
}

// The ci settle advance rides a hoisted gate (#1017): even when the
// closing issue went missing — an empty PR body — the settled attempt
// must leave the watermark truthful, or the head would relaunch
// forever.
func TestRespondCISettleAdvancesWithoutClosingIssue(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\n")
	t.Setenv("GH_STUB_PR_BODY", "")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "fa11afe@1"`) {
		t.Fatalf("a closing-less settle must still record the attempt:\n%s", got)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "gh issue comment") || strings.Contains(ghLog, "--remove-label") || strings.Contains(ghLog, "needs-human") {
		t.Fatalf("a launch with no closing issue must leave no closing-issue artifacts (comments, relabels), log:\n%s", ghLog)
	}
	// #1066: the provenance rim labels the PR the session worked by
	// design (gh issue edit 99 --add-label agent:… on t.n itself) —
	// the lost-closing-issue lane above only bars comments and
	// relabel churn, not the task PR's own label pair.
	if !strings.Contains(ghLog, "gh issue edit 99 --repo mlhamel/factory --add-label agent:opencode") {
		t.Fatalf("the session must still stamp the provenance label on the PR, log:\n%s", ghLog)
	}
}

func TestRespondConflictsWinsOverCI(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\n")
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: respond: PR #99 conflicts with master — launching a conflict session") {
		t.Fatalf("conflicts must win the tick order, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	reviewStateAbsent(t, e.CIStateFile)
}

func TestRespondSignalsFilterPhases(t *testing.T) {
	e, data := respondRunSetup(t)
	e.Signals = "reviews"
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\n")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: review pass: new human review input on PR #99 — launching a review session") {
		t.Fatalf("a gated signal set must skip conflicts and ci, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	reviewStateAbsent(t, e.CIStateFile)
	reviewStateAbsent(t, e.ConflictsStateFile)
}

func TestRespondSignalsUnknownDies(t *testing.T) {
	e, _ := respondRunSetup(t)
	e.Signals = "conflicts,bogus"
	_, err := Respond(e, []string{"--once"})
	if err == nil {
		t.Fatal("want die on an unknown signal, got nil")
	}
	if !strings.Contains(err.Error(), "unknown signal") {
		t.Fatalf("the error must name the unknown signal, got: %v", err)
	}
}

func TestRespondSignalsFlipOptIn(t *testing.T) {
	e := &Env{Signals: "flip"}
	out, err := e.GetSignals()
	if err != nil {
		t.Fatalf("flip must parse as a valid signal: %v", err)
	}
	if len(out) != 1 || out[0] != "flip" {
		t.Fatalf("want [flip], got %v", out)
	}
	e.Signals = "conflicts,flip"
	out, err = e.GetSignals()
	if err != nil {
		t.Fatalf("flip must compose with the default tokens: %v", err)
	}
	if len(out) != 2 || out[1] != "flip" {
		t.Fatalf("want [conflicts flip] in tick order, got %v", out)
	}
}

func TestRespondSignalsDefaultsExcludeFlip(t *testing.T) {
	out, err := (&Env{}).GetSignals()
	if err != nil {
		t.Fatalf("the default signal set must parse: %v", err)
	}
	if len(out) != 3 || out[0] != "conflicts" || out[1] != "ci" || out[2] != "reviews" {
		t.Fatalf("flip must stay out of the default set, got %v", out)
	}
}

func TestRespondSignalsFlipTypoDies(t *testing.T) {
	e := &Env{Signals: "flp"}
	_, err := e.GetSignals()
	if err == nil {
		t.Fatal("want die on the typo, got nil")
	}
	if !strings.Contains(err.Error(), "conflicts, ci, reviews, flip") {
		t.Fatalf("the error must list the opt-in flip token, got: %v", err)
	}
}

func TestRespondSkipsWhenLockHeld(t *testing.T) {
	e, _ := respondRunSetup(t)
	if err := os.MkdirAll(filepath.Dir(e.LockFile), 0o755); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(e.LockFile, os.O_WRONLY|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close() })
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if out != "queue: another drain is running — skipping this respond pass\n" {
		t.Fatalf("output:\nwant: contention skip line\ngot:  %q", out)
	}
	reviewNoSession(t, e)
	if gitLog, readErr := envLog(t, "GIT_STUB_LOG"); readErr == nil && strings.Contains(gitLog, "fetch") {
		t.Fatalf("a tick behind the lock must not sync the checkout, git log:\n%s", gitLog)
	}
}

func TestRespondOnceCheckoutNotReady(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GIT_STUB_FETCH_RC", "1")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: checkout not ready — skipping this respond pass") {
		t.Fatalf("the failed checkout is not reported, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
	reviewStateAbsent(t, e.ConflictsStateFile)
	reviewStateAbsent(t, e.CIStateFile)
	rel, err := acquireDrainLock(e)
	if err != nil {
		t.Fatal(err)
	}
	if rel == nil {
		t.Fatalf("the tick must release the drain lock on the not-ready path")
	}
	rel.Close()
}

func TestRespondUnknownFlagDies(t *testing.T) {
	e, _ := respondRunSetup(t)
	_, err := Respond(e, []string{"--bogus"})
	if err == nil {
		t.Fatal("want die on an unknown flag, got nil")
	}
	if !strings.Contains(err.Error(), "--bogus") || !strings.Contains(err.Error(), "--once") {
		t.Fatalf("the error must name the flag and the valid ones, got: %v", err)
	}
}

func TestRespondInstallGolden(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("QUEUE_WATCH_SECONDS", "30")

	out, hint, err := RespondInstall(e)
	if err != nil {
		t.Fatalf("RespondInstall: %v\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("with linger the hint is empty, got %q", hint)
	}
	if !strings.Contains(out, "queue respond: installed") {
		t.Fatalf("the install does not announce itself, got:\n%s", out)
	}
	respond := instanceRespondServiceName(e)
	if respond != "opencode-queue-respond@mlhamel--factory.service" {
		t.Fatalf("unit name: %q", respond)
	}
	rendered, err := os.ReadFile(filepath.Join(units, respond))
	if err != nil {
		t.Fatal(err)
	}
	golden := goldenUnit(t, root, e.Root, respondServiceTempl, e.GetTimerIntervalMinutes())
	if !bytes.Equal(rendered, golden) {
		t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", respond, golden, rendered)
	}
	data, err := os.ReadFile(filepath.Join(units, instanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "QUEUE_WATCH_SECONDS=30") {
		t.Fatalf("the env file misses the watch knob:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(units, instanceServiceName(e))); err == nil {
		t.Fatalf("installing the responder must not install the drainer units")
	}
	if _, err := os.Stat(filepath.Join(units, instanceTimerName(e))); err == nil {
		t.Fatalf("installing the responder must not install the timer")
	}
	sLog, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon-reload", "enable --now " + respond} {
		if !strings.Contains(sLog, want) {
			t.Errorf("systemctl log misses %q:\n%s", want, sLog)
		}
	}
}

func TestRespondInstallMissingSystemctl(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	_, _, err := RespondInstall(&Env{RepoDir: t.TempDir(), TokenBin: tokenPath, UnitDir: t.TempDir(), LogDir: t.TempDir()})
	if err == nil {
		t.Fatal("want die without systemctl, got nil")
	}
	if !strings.Contains(err.Error(), "systemctl not found") {
		t.Fatalf("error: %v", err)
	}
}

func TestRespondStatusNotInstalled(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, code := RespondStatus(e)
	want := respondNotInstalledLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestRespondStatusRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceRespondServiceName(e)), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := RespondStatus(e)
	want := "queue respond: service active\n" + respondRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// #726: the respond page warns when the shared env file's stamp
// drifted from the binary on disk, and heals with a respond
// re-install.
func TestRespondStatusBinaryDriftWarns(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	fakeBin := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(fakeBin, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	stampedEnvFixture(t, e, fakeBin)
	if err := os.WriteFile(fakeBin, []byte("old binary, upgraded"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceRespondServiceName(e)), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := RespondStatus(e)
	want := "queue respond: service active\n" +
		"queue: binary drift — " + instanceRespondServiceName(e) + " rendered by an older factory binary — heal: factory respond install\n" +
		respondRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestRespondStatusQuietWhenStampMatches(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	// The stamp is taken from the binary as it stands — nothing edits
	// it afterwards, so the check must stay quiet.
	stampedEnvFixture(t, e, formerBinary(t))
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceRespondServiceName(e)), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := RespondStatus(e)
	want := "queue respond: service active\n" + respondRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestRespondUninstallKeepsDrainer(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	logPath := stubSystemctl(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	respond := instanceRespondServiceName(e)
	timer := instanceTimerName(e)
	envName := instanceEnvName(e)
	// Issue #135: stage the pre-rename respond instance to prove
	// respond uninstall clears it too.
	legacyRespond := "opencode-queue-drain-respond@" + e.Slug + ".service"
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{respond, timer, envName, legacyRespond} {
		if err := os.WriteFile(filepath.Join(units, name), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := RespondUninstall(e)
	if err != nil {
		t.Fatalf("RespondUninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(units, respond)); err == nil {
		t.Fatalf("the respond unit file is not removed:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(units, legacyRespond)); !os.IsNotExist(err) {
		t.Fatalf("the pre-rename respond unit file is not removed: %v", err)
	}
	for _, kept := range []string{timer, envName} {
		if _, err := os.Stat(filepath.Join(units, kept)); err != nil {
			t.Fatalf("RespondUninstall must keep %s: %v", kept, err)
		}
	}
	sLog, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sLog, "disable --now "+respond) {
		t.Fatalf("systemctl log misses the respond disable:\n%s", sLog)
	}
	_ = logPath
}

func TestRespondConflictRelaunchIsBounded(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "DIRTY")
	t.Setenv("GH_STUB_PR_SHA", "cafe123")
	t.Setenv("STUB_OC_TOKENS_OUT", "Total: 1 session | input 12000 | output 900 | cache-read 120000")
	stubOcTokens(t, e)
	wantWatermarks := []string{
		`"99#:cafe123": "cafe123@1"`,
		`"99#:cafe123": "cafe123@2"`,
		`"99#:cafe123": "cafe123@3!"`,
		`"99#:cafe123": "cafe123@3!"`,
	}
	for i, want := range wantWatermarks {
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once pass %d: %v\n%s", i+1, err, out)
		}
		if i == 3 && !containsWholeLine(out, "queue: respond: PR #99 conflict attempts are exhausted for this head — needs a human") {
			t.Fatalf("the pass over an exhausted conflict must name the skip, got:\n%s", out)
		}
		if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, want) {
			t.Fatalf("pass %d must settle on %s, watermark:\n%s", i+1, want, got)
		}
	}
	sessionLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(sessionLog, "opencode run"); got != 3 {
		t.Fatalf("the drainer must launch exactly three conflict sessions, saw %d, log:\n%s", got, sessionLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(ghLog, "drainer is on it"); got != 3 {
		t.Fatalf("each launch announces once — three launches, saw %d announces, log:\n%s", got, ghLog)
	}
	if strings.Contains(ghLog, "attempt 1 of") {
		t.Fatalf("the first attempt carries no attempt tag, log:\n%s", ghLog)
	}
	for _, attempt := range []string{"attempt 2 of 3", "attempt 3 of 3"} {
		tag := fmt.Sprintf("(session for commit cafe123, %s).", attempt)
		if !strings.Contains(ghLog, tag) {
			t.Fatalf("the relaunch announce misses %q, log:\n%s", tag, ghLog)
		}
	}
	exhausted := "Queue drainer: conflict session for commit cafe123 finished without resolving the conflict — 3 attempts exhausted (QUEUE_CONFLICT_MAX_ATTEMPTS=3); a human needs to rebase the branch with master."
	if got := strings.Count(ghLog, exhausted); got != 1 {
		t.Fatalf("exhaustion must flag needs-human exactly once, saw %d, log:\n%s", got, ghLog)
	}
	if got := strings.Count(ghLog, "--add-label needs-human"); got != 1 {
		t.Fatalf("exhaustion must relabel the closing issue exactly once, saw %d, log:\n%s", got, ghLog)
	}
	// The usage report posts on every settled attempt — the settle
	// writes it before the exhaustion branch fires, so all three
	// attempts carry "finished clean".
	if got := strings.Count(ghLog, "finished clean"); got != 3 {
		t.Fatalf("the three settled attempts each report clean, saw %d reports, log:\n%s", got, ghLog)
	}
}

func TestRespondConflictExhaustReArmsOnNewHead(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("STUB_OC_TOKENS_OUT", "Total: 1 session | input 12000 | output 900 | cache-read 120000")
	stubOcTokens(t, e)
	t.Setenv("GH_STUB_MERGE_STATE_SEQ", "DIRTY:cafe123\n"+
		"DIRTY:cafe123\n"+
		"DIRTY:cafe123\n"+
		"DIRTY:f00dbad\n"+
		"DIRTY:f00dbad")
	for i := 0; i < 4; i++ {
		out, err := Respond(e, []string{"--once"})
		if err != nil {
			t.Fatalf("Respond --once pass %d: %v\n%s", i+1, err, out)
		}
		if !strings.Contains(out, "conflicts with master") {
			if i == 3 {
				t.Fatalf("a new head sha must re-arm the conflicts phase, got:\n%s", out)
			}
			t.Fatalf("pass %d must launch or relaunch, got:\n%s", i+1, out)
		}
	}
	sessionLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(sessionLog, "opencode run"); got != 4 {
		t.Fatalf("three exhausted attempts plus one fresh head means four sessions, saw %d, log:\n%s", got, sessionLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	rearm := "gh pr comment 99 --repo mlhamel/factory --body queue: conflict: drainer is on it — resolving with master and pushing the merge to the branch (session for commit f00dbad)."
	if !strings.Contains(ghLog, rearm) {
		t.Fatalf("the fresh head launches with the plain announce, log:\n%s", ghLog)
	}
	exhausted := "3 attempts exhausted"
	if got := strings.Count(ghLog, exhausted); got != 1 {
		t.Fatalf("the exhausted head must never flag needs-human again, saw %d flags, log:\n%s", got, ghLog)
	}
	state := reviewStateOf(t, e.ConflictsStateFile)
	if !strings.Contains(state, `"99#:cafe123": "cafe123@3!"`) {
		t.Errorf("the exhausted head must stay exhausted:\n%s", state)
	}
	if !strings.Contains(state, `"99#:f00dbad": "f00dbad@1"`) {
		t.Errorf("the fresh head settles its own first attempt:\n%s", state)
	}
}

// --- flip (#633): the parent AC-box flip phase -----------------------------

// flipSetup stands a lean gh-stub env up for one respondFlip scenario: no
// git/opencode calls, a capture shim on `gh issue edit <parent>` that
// records the body GitHub receives (raw into body-<n>, jq-encoded back
// into view-<n> so a follow-up pass reads the flipped state).
func flipSetup(t *testing.T, parent string) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh",
		`if [ "$1" = "issue" ] && [ "$2" = "edit" ] && [ "$3" = "`+parent+`" ]; then
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--body-file" ]; then
      cat "$a" > "${GH_STUB_DATA:?}/body-`+parent+`"
      jq -Rs '{body: .}' "$a" > "${GH_STUB_DATA:?}/view-`+parent+`"
    fi
    prev="$a"
  done
fi
`+ghStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "gh.log"))
	e := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	return e, data
}

// flipParent writes one discovery row plus the parent's body at both
// layers the flip reads it from: body-<n> raw (the open-issue list) and
// view-<n> as {"body": …} (the fresh pre-edit read).
func flipParent(t *testing.T, data, parent, body string) {
	t.Helper()
	writeStubData(t, data, "rows-flip", parent+" Parent tracking\n")
	writeStubData(t, data, "body-"+parent, body)
	enc, err := json.Marshal(struct {
		Body string `json:"body"`
	}{Body: body})
	if err != nil {
		t.Fatal(err)
	}
	writeStubData(t, data, "view-"+parent, string(enc))
}

func flipSubs(t *testing.T, data, parent, subs string) {
	t.Helper()
	writeStubData(t, data, "subissues-"+parent, subs)
}

// flipBodyReadsBack reads the body GitHub received: the shim's raw
// copy, byte-exact.
func flipBodyReadsBack(t *testing.T, data, parent string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(data, "body-"+parent))
	if err != nil {
		t.Fatalf("the parent was never edited: %v", err)
	}
	return string(raw)
}

func TestRespondFlipFlipsEveryMappedBoxInOneEdit(t *testing.T) {
	e, data := flipSetup(t, "901")
	flipParent(t, data, "901",
		"Track the flip.\n\n- [ ] AC one (#911)\n- [ ] AC two (#912)\n")
	flipSubs(t, data, "901",
		`[{"number":911,"state":"closed"},{"number":912,"state":"closed"}]`)
	out := respondFlip(e, "mlhamel/factory")
	want := "queue: respond: flip: issue #901: flipped 2 AC box(es) — #911, #912 closed\n"
	if out != want {
		t.Fatalf("flip output:\n%q\nwant:\n%q", out, want)
	}
	if got := flipBodyReadsBack(t, data, "901"); got != "Track the flip.\n\n- [x] AC one (#911)\n- [x] AC two (#912)\n" {
		t.Errorf("both boxes must flip in one edit, got:\n%s", got)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(ghLog, "gh issue edit 901"); got != 1 {
		t.Fatalf("want exactly one body edit for the parent, saw %d:\n%s", got, ghLog)
	}
}

func TestRespondFlipWaitsForEveryRefToClose(t *testing.T) {
	e, data := flipSetup(t, "902")
	flipParent(t, data, "902",
		"- [ ] AC one (#921)\n- [ ] AC three (#921, #922)\n")
	flipSubs(t, data, "902",
		`[{"number":921,"state":"closed"},{"number":922,"state":"open"}]`)
	out := respondFlip(e, "mlhamel/factory")
	want := "queue: respond: flip: issue #902: flipped 1 AC box(es) — #921 closed\n"
	if out != want {
		t.Fatalf("only the single-ref box may flip, got:\n%q\nwant:\n%q", out, want)
	}
	if got := flipBodyReadsBack(t, data, "902"); got != "- [x] AC one (#921)\n- [ ] AC three (#921, #922)\n" {
		t.Fatalf("the two-ref box must wait for its last child, got:\n%s", got)
	}
	flipSubs(t, data, "902",
		`[{"number":921,"state":"closed"},{"number":922,"state":"closed"}]`)
	out = respondFlip(e, "mlhamel/factory")
	want = "queue: respond: flip: issue #902: flipped 1 AC box(es) — #921, #922 closed\n"
	if out != want {
		t.Fatalf("flip output after the last close:\n%q\nwant:\n%q", out, want)
	}
	if got := flipBodyReadsBack(t, data, "902"); got != "- [x] AC one (#921)\n- [x] AC three (#921, #922)\n" {
		t.Errorf("every mapped box flips once the last child closes, got:\n%s", got)
	}
}

func TestRespondFlipLeavesUnmappedBoxesAlone(t *testing.T) {
	e, data := flipSetup(t, "903")
	body := `- [ ] AC mapped (#931)
- [ ] AC no group
- [x] AC already done (#932)
Just prose with [brackets] but no box.
- [ ] AC parenthetical (see docs)
`
	flipParent(t, data, "903", body)
	flipSubs(t, data, "903", `[{"number":931,"state":"closed"}]`)
	out := respondFlip(e, "mlhamel/factory")
	want := "queue: respond: flip: issue #903: flipped 1 AC box(es) — #931 closed\n"
	if out != want {
		t.Fatalf("flip output:\n%q\nwant:\n%q", out, want)
	}
	wantBody := `- [x] AC mapped (#931)
- [ ] AC no group
- [x] AC already done (#932)
Just prose with [brackets] but no box.
- [ ] AC parenthetical (see docs)
`
	if got := flipBodyReadsBack(t, data, "903"); got != wantBody {
		t.Errorf("only the mapped box may flip, unmapped lines stay byte-identical, got:\n%s", got)
	}
}

func TestRespondFlipLogsDegradedLinesAndSkipsThem(t *testing.T) {
	e, data := flipSetup(t, "904")
	flipParent(t, data, "904",
		"- [ ] AC mentions #942 in prose\n- [ ] AC degraded tail (references #941 loosely)\n- [ ] Learn C#\n")
	out := respondFlip(e, "mlhamel/factory")
	want := "queue: respond: flip: issue #904: unmapped ref line, skipping: - [ ] AC mentions #942 in prose\n" +
		"queue: respond: flip: issue #904: unmapped ref line, skipping: - [ ] AC degraded tail (references #941 loosely)\n"
	if out != want {
		t.Fatalf("degraded lines are logged and skipped, got:\n%q\nwant:\n%q", out, want)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "sub_issues") || strings.Contains(ghLog, "gh issue view 904") ||
		strings.Contains(ghLog, "gh issue edit 904") {
		t.Fatalf("an unmapped parent is unreachable — no sub-issue read, no edit:\n%s", ghLog)
	}
}

func TestRespondFlipSkipsParentsWithoutMappedBoxes(t *testing.T) {
	e, data := flipSetup(t, "905")
	writeStubData(t, data, "rows-flip", "905 Prose parent\n906 Checked parent\n")
	writeStubData(t, data, "body-905", "Just prose.\nMore prose.\n")
	writeStubData(t, data, "view-905", `{"body": "Just prose.\nMore prose.\n"}`)
	writeStubData(t, data, "body-906", "- [x] AC already checked (#951)\n")
	writeStubData(t, data, "view-906", `{"body": "- [x] AC already checked (#951)\n"}`)
	if out := respondFlip(e, "mlhamel/factory"); out != "" {
		t.Fatalf("parents without a mapped box are invisible to the flip phase, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "sub_issues") || strings.Contains(ghLog, "gh issue edit") {
		t.Fatalf("no box to flip means no parent traffic past the list:\n%s", ghLog)
	}
}

func TestRespondFlipMissingRefCountsAsNotClosed(t *testing.T) {
	e, data := flipSetup(t, "907")
	flipParent(t, data, "907", "- [ ] AC phantom (#952)\n")
	flipSubs(t, data, "907", `[{"number":999,"state":"closed"}]`)
	out := respondFlip(e, "mlhamel/factory")
	want := "queue: respond: flip: issue #907: ref #952 is not a sub-issue of the parent — treated as not closed\n"
	if out != want {
		t.Fatalf("an unresolvable ref is a logged not-closed, got:\n%q\nwant:\n%q", out, want)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "gh issue edit 907") {
		t.Fatalf("a missing ref must never flip its box:\n%s", ghLog)
	}
}

func TestRespondFlipRerunIsIdempotentNoStateFile(t *testing.T) {
	e, data := flipSetup(t, "908")
	flipParent(t, data, "908",
		"Top.\n- [ ] AC one (#961)\n- [ ] AC two mapped (#962, #963)\n")
	flipSubs(t, data, "908",
		`[{"number":961,"state":"closed"},{"number":962,"state":"closed"},{"number":963,"state":"closed"}]`)
	out := respondFlip(e, "mlhamel/factory")
	want := "queue: respond: flip: issue #908: flipped 2 AC box(es) — #961, #962, #963 closed\n"
	if out != want {
		t.Fatalf("flip output:\n%q\nwant:\n%q", out, want)
	}
	if got := flipBodyReadsBack(t, data, "908"); got != "Top.\n- [x] AC one (#961)\n- [x] AC two mapped (#962, #963)\n" {
		t.Fatalf("pass one must flip, got:\n%s", got)
	}
	if out := respondFlip(e, "mlhamel/factory"); out != "" {
		t.Fatalf("a re-run over flipped boxes is a silent no-op, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(ghLog, "gh issue edit 908"); got != 1 {
		t.Fatalf("the re-run must not edit the body again, saw %d edits:\n%s", got, ghLog)
	}
}

func TestRespondClaimFlipStaysInSayMix(t *testing.T) {
	e, data := flipSetup(t, "910")
	flipParent(t, data, "910",
		"Track the flip.\n- [ ] AC one (#971)\n")
	flipSubs(t, data, "910", `[{"number":971,"state":"closed"}]`)
	task, out, err := respondClaim(e, "mlhamel/factory", []string{"flip"})
	if err != nil {
		t.Fatalf("respondClaim with the flip signal: %v", err)
	}
	if task != nil {
		t.Fatalf("flip must never claim a task, got %+v", task)
	}
	want := "queue: respond: flip: issue #910: flipped 1 AC box(es) — #971 closed\n"
	if out != want {
		t.Fatalf("the flip output must stay in the say-mix, got:\n%q\nwant:\n%q", out, want)
	}
}

// flipBoxState's grammar table (issue #1275): the accepted ref group
// rides the line's end (#633) or its start, trailing a compliant
// `(#N)`/`(#N, #M)` group the criterion's own text. Anything else a
// ref is degraded, a box with no ref at all is ignored.
func TestFlipBoxStateGrammarAcceptsHeadRefs(t *testing.T) {
	cases := []struct {
		name  string
		line  string
		state string
		refs  []int
	}{
		{"tail group stays the #633 shape", "- [ ] ship the thing (#401)", "mapped", []int{401}},
		{"head group before the criterion text", "- [ ] (#401) ship the thing", "mapped", []int{401}},
		{"head group with two refs", "- [ ] (#401, #402) ship both halves", "mapped", []int{401, 402}},
		{"tail outranks a compliant head", "- [ ] (#402) mapped twice (#401)", "mapped", []int{401}},
		{"head fallback when the tail group is non-compliant", "- [ ] (#402, #403) head group, noisy tail (#401,402)", "mapped", []int{402, 403}},
		{"bare trailing group is tail-mapped", "- [ ] (#401)", "mapped", []int{401}},
		{"comma without space at the head is degraded", "- [ ] (#401,402) comma shape", "degraded", nil},
		{"a quoted mid-line group is degraded", "- [ ] `(#401)` quoted shape", "degraded", nil},
		{"a bare mid-line ref is degraded", "- [ ] see issue #401 first", "degraded", nil},
		{"no ref at all is ignored", "- [ ] plain criterion", "ignored", nil},
		{"an already flipped line checks out", "- [x] (#401) done shape", "checked", nil},
		{"no box at all is blank", "plain text line", "", nil},
		{"a continuation line is blank", "      still references the path", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, refs := flipBoxState(tc.line)
			if state != tc.state || !slices.Equal(refs, tc.refs) {
				t.Fatalf("flipBoxState(%q) = %q, %v\nwant %q, %v", tc.line, state, refs, tc.state, tc.refs)
			}
		})
	}
}

// The head-mapped shape rides the whole flip path like the tail shape
// does (issue #1275): discovery lists the parent, an unresolvable
// comma-no-space head group degrades to a logged skip, the closed head
// groups flip in one exactly-one-edit call, and the degraded line's
// box stays unchecked.
func TestRespondFlipFlipsHeadMappedBoxes(t *testing.T) {
	e, data := flipSetup(t, "912")
	flipParent(t, data, "912",
		"Track the head flip.\n\n- [ ] (#981) first criterion ships\n- [ ] (#982, #983) second criterion lands\n- [ ] (#984,985) comma shape is degraded\n")
	flipSubs(t, data, "912",
		`[{"number":981,"state":"closed"},{"number":982,"state":"closed"},{"number":983,"state":"closed"}]`)
	out := respondFlip(e, "mlhamel/factory")
	want := "queue: respond: flip: issue #912: unmapped ref line, skipping: - [ ] (#984,985) comma shape is degraded\n" +
		"queue: respond: flip: issue #912: flipped 2 AC box(es) — #981, #982, #983 closed\n"
	if out != want {
		t.Fatalf("flip output:\n%q\nwant:\n%q", out, want)
	}
	wantBody := "Track the head flip.\n\n" +
		"- [x] (#981) first criterion ships\n" +
		"- [x] (#982, #983) second criterion lands\n" +
		"- [ ] (#984,985) comma shape is degraded\n"
	if got := flipBodyReadsBack(t, data, "912"); got != wantBody {
		t.Fatalf("both head-mapped boxes must flip in one edit, got:\n%s", got)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(ghLog, "gh issue edit 912"); got != 1 {
		t.Fatalf("want exactly one body edit for the parent, saw %d:\n%s", got, ghLog)
	}
}
