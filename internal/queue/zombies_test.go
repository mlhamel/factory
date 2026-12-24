package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// #1043: zombies is the operator-facing report of the reconciler's
// pending verdicts — the machine's own scan run in the report's voice,
// mutations only behind --apply under the drain lock. The assertions
// hold the emitted strings byte-exact: the report is operator output.

// The gh argv the stub logs, pinned once. The two listings ride
// assertPassCalls' pins; the zombies scan uses the same reconList
// plumbing.
const (
	zGhIssueList = "gh issue list --repo mlhamel/factory --state all --limit 1000 --json number,state,title,labels,body"
	zGhPRList    = "gh pr list --repo mlhamel/factory --state all --limit 200 --json number,state,title,labels,body"
)

func zGhSubIssues(n int) string {
	return fmt.Sprintf("gh api repos/mlhamel/factory/issues/%d/sub_issues?per_page=100&page=1", n)
}

func zGhViewBody(n int) string {
	return fmt.Sprintf("gh issue view %d --repo mlhamel/factory --json body", n)
}

func zGhViewLabels(n int) string {
	return fmt.Sprintf("gh issue view %d --repo mlhamel/factory --json labels --jq [.labels[].name]", n)
}

// assertGhArgv wants exactly want, one line per gh invocation, in
// order. assertPassCalls prices the quiet pass's traffic; the zombies
// cases hand-roll their wants (body and label reads interleave with
// the sub-issue GETs per row).
func assertGhArgv(t *testing.T, gh string, want []string) {
	t.Helper()
	lines := strings.Split(strings.TrimRight(gh, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("want exactly %d gh calls, got %d:\n%s", len(want), len(lines), gh)
	}
	for i, w := range want {
		if lines[i] != w {
			t.Fatalf("gh call %d:\nwant: %s\ngot:  %s\nlog:\n%s", i+1, w, lines[i], gh)
		}
	}
}

// zombiesEnv wires the gh/token stub trio and returns the env plus the
// stub data dir — relabelEnv's shape, with the drain lock in place.
func zombiesEnv(t *testing.T) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	return &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		Labels:   defaultLabels,
		LockFile: filepath.Join(t.TempDir(), "lock", "queue.lock"),
	}, data
}

func TestZombiesUnknownArgBeforePrereqs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"--apply", "--force"}, {"--extra"}} {
		out, err := Zombies(&Env{}, args)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		want := fmt.Sprintf("zombies: unknown argument '%s'\nusage: factory zombies [--apply]", args[len(args)-1])
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}

func TestZombiesPrereqDies(t *testing.T) {
	bin := stubPath(t)
	_, err := Zombies(&Env{Repo: "mlhamel/factory"}, nil)
	if err == nil || err.Error() != "gh not installed — run: factory setup to install the pinned gh" {
		t.Fatalf("gh: want die, got err %v", err)
	}
	stubGh(t, bin)
	_, err = Zombies(&Env{Repo: "mlhamel/factory"}, nil)
	if err == nil || err.Error() != "GitHub App helper not found () — run: factory setup to install the gh-app-token helper" {
		t.Fatalf("token: want die, got err %v", err)
	}
	tokenPath := stubToken(t, bin)
	_, err = Zombies(&Env{TokenBin: tokenPath, Labels: defaultLabels}, nil)
	if err == nil || err.Error() != "cannot determine the repo — set QUEUE_REPO=owner/repo" {
		t.Fatalf("repo: want die, got err %v", err)
	}
}

// TestZombiesQuietVerbatim prices the quiet pass: two listings, one
// sub-issue read per labelled row, and no verdicts — a parent lane
// riding its tracker, a claimed agent-working parent, and the
// explicit none line. #1043: a quiet pass is the report's normal
// outcome, spoken once.
func TestZombiesQuietVerbatim(t *testing.T) {
	e, data := zombiesEnv(t)
	e.Verbose = true
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(46, "OPEN", "", "tracker"),
		reconRow(47, "OPEN", "", "agent-working"))
	reconSeed(t, "GH_STUB_RECON_PRS")
	reconSeedSubs(t, data, "46", reconSub(51, "open"))
	// 47's sub_issues file is unseeded — the stub serves [] and the
	// parent lane never wakes without children.

	out, err := Zombies(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"queue: zombies: list mode — the reconciler's pending verdicts for the open, state-labelled issues",
		"queue: zombies: none among 2 open, state-labelled issue(s) — nothing to change",
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("output:\nwant:\n%s\ngot:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	assertPassCalls(t, gh, []int{46, 47}, nil)
}

// TestZombiesReportRows reports four zombies among five scanned rows:
// the parent lane relabel (#41), a clean completion close (#42), a
// claimed parent that stays quiet (#43), a parked-review relabel
// (#44) and an acceptance-blocked park whose criterion is quoted
// verbatim (#45). Read-only — the log carries no edits.
func TestZombiesReportRows(t *testing.T) {
	e, data := zombiesEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(41, "OPEN", "", "agent-ready"),
		reconRow(42, "OPEN", "", "agent-ready"),
		reconRow(43, "OPEN", "", "agent-working"),
		reconRow(44, "OPEN", "", "agent-ready"),
		reconRow(45, "OPEN", "- [ ] do stuff\n- [ ] wrap the docs (#55)", "agent-ready"))
	reconSeed(t, "GH_STUB_RECON_PRS", reconRow(244, "OPEN", "Closes #44"))
	reconSeedSubs(t, data, "41", reconSub(51, "open"))
	reconSeedSubs(t, data, "42", reconSub(52, "closed"))
	reconSeedSubs(t, data, "44", reconSub(54, "closed"))
	reconSeedSubs(t, data, "45", reconSub(55, "closed"))
	reconSeedView(t, data, "42", "")
	reconSeedView(t, data, "44", "")
	reconSeedView(t, data, "45", "- [ ] do stuff\n- [ ] wrap the docs (#55)")

	out, err := Zombies(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"queue: zombies: 4 of 5 open, state-labelled issue(s) carry a pending machine verdict",
		"#41 — row",
		"  labels: `agent-ready`",
		"  action: restore `tracker`; drop conflicts: `agent-ready`",
		"  reason: 1 of 1 direct sub-issue(s) still open — the parent lane outranks every state label, the six fold into `tracker`",
		"#42 — row",
		"  labels: `agent-ready`",
		"  action: close as `completed` after relabeling to `agent-done`",
		"  reason: every direct sub-issue is closed and the acceptance gate reads clean — the completion close is pending",
		"#44 — row",
		"  labels: `agent-ready`",
		"  action: relabel to `agent-done` — the close rides the open pull request's review",
		"  reason: every sub-issue is closed and an open pull request already closes this issue — the relabel lands now, the close rides the review",
		"#45 — row",
		"  labels: `agent-ready`",
		"  action: park as `agent-done` +`needs-human`",
		"  reason: every sub-issue is closed, but the acceptance gate is blocked — the completion mints the park pair until a human verifies the criteria; blocked criterion `- [ ] do stuff` — no compliant `(#N)` sub-issue mapping — the criterion is never guessed at; 1 mapped checkbox(es) flip when apply runs",
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("output:\nwant:\n%s\ngot:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	wantCalls := []string{zGhIssueList, zGhPRList}
	// Row order is the listing's — a row's body view rides right
	// behind its sub-issue GET, and #43 goes quiet after its own.
	for _, n := range []int{41, 42, 43, 44, 45} {
		wantCalls = append(wantCalls, zGhSubIssues(n))
		if n == 42 || n == 44 || n == 45 {
			wantCalls = append(wantCalls, zGhViewBody(n))
		}
	}
	if strings.Contains(gh, "issue edit") {
		t.Fatalf("the report must not mutate; log:\n%s", gh)
	}
	assertGhArgv(t, gh, wantCalls)
}

// TestZombiesIssueListingRateLimited: a rate-limited issue listing
// skips the whole report — one note line, one listing in the log,
// nothing else.
func TestZombiesIssueListingRateLimited(t *testing.T) {
	e, _ := zombiesEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(41, "OPEN", "", "agent-ready"))
	reconSeed(t, "GH_STUB_RECON_PRS")
	t.Setenv("GH_STUB_RECON_ISSUES_RC", "403")

	out, err := Zombies(e, nil)
	if err != nil {
		t.Fatalf("a skipped report is not a failed command: %v", err)
	}
	want := "queue: zombies: WARNING issue listing rate limited — the report is skipped this run, resuming on the next one\n"
	if out != want {
		t.Fatalf("output:\nwant:\n%s\ngot:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	assertGhArgv(t, gh, []string{zGhIssueList})
}

// TestZombiesGateHoldsTheClose reports the #1108 gate among two
// scanned issues: the gate-hold row (#41) rides the shared park
// phrase with its own reason sentence, and the parked-pair parent
// (#42) whose gate stands open goes quiet — a held close is no
// verdict of its own.
func TestZombiesGateHoldsTheClose(t *testing.T) {
	e, data := zombiesEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES",
		reconRow(41, "OPEN", "", "agent-ready"),
		reconRow(42, "OPEN", "", "agent-done", "needs-human"))
	reconSeed(t, "GH_STUB_RECON_PRS")
	reconSeedSubs(t, data, "41", reconSub(52, "closed"), reconSubLabeled(53, "open", "human-verification"))
	reconSeedSubs(t, data, "42", reconSubLabeled(54, "open", "human-verification"))
	reconSeedView(t, data, "41", "")
	reconSeedView(t, data, "42", "")

	out, err := Zombies(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"queue: zombies: 1 of 2 open, state-labelled issue(s) carry a pending machine verdict",
		"#41 — row",
		"  labels: `agent-ready`",
		"  action: park as `agent-done` +`needs-human`",
		"  reason: 1 open human-verification gate(s) hold the close — every agent sub-issue is closed, but the gate is human work: the completion mints the park pair until the gate closes",
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("output:\nwant:\n%s\ngot:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	wantCalls := []string{zGhIssueList, zGhPRList}
	for _, n := range []int{41, 42} {
		wantCalls = append(wantCalls, zGhSubIssues(n), zGhViewBody(n))
	}
	assertGhArgv(t, gh, wantCalls)
	if strings.Contains(gh, "issue edit") {
		t.Fatalf("the report must not mutate; log:\n%s", gh)
	}
}

// TestZombiesPRListingRateLimited: the parked map's own listing rate
// limits one step later — both listings stand in the log, the report
// is still skipped.
func TestZombiesPRListingRateLimited(t *testing.T) {
	e, _ := zombiesEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(41, "OPEN", "", "agent-ready"))
	reconSeed(t, "GH_STUB_RECON_PRS")
	t.Setenv("GH_STUB_RECON_PRS_RC", "403")

	out, err := Zombies(e, nil)
	if err != nil {
		t.Fatalf("a skipped report is not a failed command: %v", err)
	}
	want := "queue: zombies: WARNING pull request listing rate limited — the report is skipped this run, resuming on the next one\n"
	if out != want {
		t.Fatalf("output:\nwant:\n%s\ngot:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	assertGhArgv(t, gh, []string{zGhIssueList, zGhPRList})
}

// TestZombiesSubIssueRLSkipsApply: the scan dies mid-walk under
// --apply — the row's stop line names it, the incomplete-report
// warning stands, no apply line is printed and no edit runs.
func TestZombiesSubIssueRLSkipsApply(t *testing.T) {
	e, _ := zombiesEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(41, "OPEN", "", "agent-ready"))
	reconSeed(t, "GH_STUB_RECON_PRS")
	t.Setenv("GH_STUB_SUBISSUES_RC", "403")

	out, err := Zombies(e, []string{"--apply"})
	if err != nil {
		t.Fatalf("a stopped scan is not a failed command: %v", err)
	}
	want := strings.Join([]string{
		"queue: zombies: mlhamel/factory#41: WARNING sub-issue listing rate limited — stopping the scan, resuming on the next run",
		"queue: zombies: WARNING the scan stopped on a rate limit — the report above is incomplete and the apply is skipped this run",
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("output:\nwant:\n%s\ngot:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	assertGhArgv(t, gh, []string{zGhIssueList, zGhPRList, zGhSubIssues(41)})
	if strings.Contains(gh, "issue edit") {
		t.Fatalf("a stopped scan must never reach the apply; log:\n%s", gh)
	}
}

// TestZombiesApplyRepairsRow: under --apply the reported row rides
// reconRepair verbatim — the labels move to tracker on #41, the
// change and tracker-correction lines speak, the finish line counts
// one of one, and the labels-41 fixture carries the transactional
// persist into a tracker-only set.
func TestZombiesApplyRepairsRow(t *testing.T) {
	e, data := zombiesEnv(t)
	reconSeed(t, "GH_STUB_RECON_ISSUES", reconRow(41, "OPEN", "", "agent-ready"))
	reconSeed(t, "GH_STUB_RECON_PRS")
	reconSeedSubs(t, data, "41", reconSub(51, "open"))
	seedLabels(t, data, "41", "agent-ready")

	out, err := Zombies(e, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"queue: zombies: 1 of 1 open, state-labelled issue(s) carry a pending machine verdict",
		"#41 — row",
		"  labels: `agent-ready`",
		"  action: restore `tracker`; drop conflicts: `agent-ready`",
		"  reason: 1 of 1 direct sub-issue(s) still open — the parent lane outranks every state label, the six fold into `tracker`",
		"queue: zombies: apply — re-running the machine on the reported rows (evidence is re-read fresh)",
		"queue: label reconcile: mlhamel/factory#41: agent-ready -> tracker (open)",
		"queue: label reconcile: tracker: agent-ready removed on mlhamel/factory#41",
		"queue: zombies: apply finished — 1 of 1 reported row(s) changed",
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("output:\nwant:\n%s\ngot:\n%s", want, out)
	}
	gh, _ := reconGh(t)
	// Scan and repair each read the evidence fresh; the repair's
	// label read runs twice (verdict's fresh re-read, then
	// RelabelIssueAdds' own), the edit once, and nothing else.
	assertGhArgv(t, gh, []string{
		zGhIssueList,
		zGhPRList,
		zGhSubIssues(41),
		zGhSubIssues(41),
		zGhViewLabels(41),
		zGhViewLabels(41),
		"gh issue edit 41 --repo mlhamel/factory --remove-label agent-ready --add-label tracker",
	})
	b, err := os.ReadFile(filepath.Join(data, "labels-41"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != `{"labels":[{"name":"tracker"}]}` {
		t.Fatalf("labels-41 after apply:\nwant: {\"labels\":[{\"name\":\"tracker\"}]}\ngot:  %s", got)
	}
	if _, statErr := os.Stat(e.LockFile); statErr != nil {
		t.Fatalf("the lock file outlives the reap: %v", statErr)
	}
}

// TestZombiesApplyLockContention: the drain lock gates the apply — a
// contended lock skips the reap silently, the scan never runs.
func TestZombiesApplyLockContention(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubPgrep(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	lockPath := filepath.Join(t.TempDir(), "lock", "queue.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	out, err := Zombies(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels, LockFile: lockPath}, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if out != "queue: another drain is running — skipping this reap\n" {
		t.Fatalf("output:\nwant: contention skip line\ngot:  %q", out)
	}
	if ghLog, readErr := envLog(t, "GH_STUB_LOG"); readErr == nil && strings.Contains(ghLog, "issue list") {
		t.Fatalf("the scan must not run while another drain holds the lock; log:\n%s", ghLog)
	}
}
