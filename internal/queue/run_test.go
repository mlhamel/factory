package queue

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func drainEnv(t *testing.T, dir string) *Env {
	t.Helper()
	// Every session-launching path pre-creates the opencode startup
	// dirs under the process HOME: pin a throwaway home and the XDG
	// vars here so the tests never touch the dev box's real ~/.config
	// (a stale file or dangling symlink there is a red suite for the
	// wrong reason) nor the CI runner's XDG-redirected state.
	t.Setenv("HOME", t.TempDir())
	pinXdgEmpty(t)
	// dir is the harness PATH dir (<TempDir>/stubs, see stubPath); the
	// env's workspace root is its parent via filepath.Dir — the stubs
	// dir holds only executables, so data/log/worktree layouts can
	// never land under PATH (#413).
	base := filepath.Dir(dir)
	return &Env{
		Repo:        "mlhamel/factory",
		Slug:        "mlhamel--factory",
		RepoDir:     base,
		LogDir:      base,
		WorktreeDir: filepath.Join(base, "worktrees"),
		TokenBin:    stubToken(t, dir),
		LockFile:    filepath.Join(base, "drain.lock"),
		Pgrep:       "pgrep",
		MaxParallel: os.Getenv("QUEUE_MAX_PARALLEL"),
		Labels:      defaultLabels,
	}
}

func drainSetup(t *testing.T) (string, string) {
	t.Helper()
	pathDir := stubPath(t)
	stubGh(t, pathDir)
	stubOpencode(t, pathDir)
	stubPgrep(t, pathDir)
	stubBin(t, pathDir, "git", gitStubBody)
	data := stubGhData(t)
	scratch := filepath.Dir(pathDir)
	t.Setenv("GH_STUB_LOG", filepath.Join(scratch, "gh.log"))
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(scratch, "opencode.log"))
	t.Setenv("GIT_STUB_LOG", filepath.Join(scratch, "git.log"))
	t.Setenv("GIT_STUB_URL", "https://github.com/mlhamel/factory.git")
	return pathDir, data
}

func drainQueue(t *testing.T, data, prURL string) {
	t.Helper()
	t.Setenv("GH_STUB_CLAIMED", filepath.Join(data, "claimed"))
	writeStubData(t, data, "rows-agent-ready", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Do the thing."}`)
	if prURL != "" {
		t.Setenv("GH_STUB_PR_URL", prURL)
	}
}

const drainPRURL = "https://github.com/mlhamel/factory/pull/7"

func TestRunQueueEmpty(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("want the empty-queue line, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining") {
		t.Fatalf("did not want a drain attempt, got:\n%s", out)
	}
}

func TestRunTeesDrainLog(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	e.DrainFile = filepath.Join(filepath.Dir(pathDir), "drain.log")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	drained, err := os.ReadFile(e.DrainFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(drained), "queue: draining issue #42\n") {
		t.Fatalf("drain log wants the drain line, got:\n%s", drained)
	}
	if !strings.Contains(string(drained), "queue: issue #42 done: "+drainPRURL+"\n") {
		t.Fatalf("drain log wants the done line, got:\n%s", drained)
	}
}

func TestRunWarnsWhenModelUnset(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if n := strings.Count(out, "QUEUE_MODEL is unset"); n != 1 {
		t.Fatalf("want the unset-model warning exactly once, got %d:\n%s", n, out)
	}
}

func TestRunQuietWhenModelSet(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	e.Model = "test-model"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if strings.Contains(out, "QUEUE_MODEL is unset") {
		t.Fatalf("a set QUEUE_MODEL must not warn:\n%s", out)
	}
}

func TestRunBodyEmpty(t *testing.T) {
	pathDir, data := drainSetup(t)
	writeStubData(t, data, "rows-agent-ready", "42\n")
	writeStubData(t, data, "body-42", "")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want the drain line, got:\n%s", out)
	}
	if strings.Contains(out, "queue: agent session for #42") {
		t.Fatalf("did not want a session to run, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
}

func TestRunPreCreateFailureDiesBeforeClaim(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)

	// The #254 ordering guarantee: a failing pre-create dies at claim
	// time, before issue #42 is claimed, so no issue sits blocked in the
	// queue with a session log that will never exist.
	blocker := filepath.Join(os.Getenv("HOME"), ".config", "opencode")
	if err := os.MkdirAll(filepath.Dir(blocker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocker, []byte("a file, not a dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Run(e)
	if err == nil {
		t.Fatalf("want a die error, got output:\n%s", out)
	}
	if !strings.Contains(err.Error(), blocker+" is a file, not a directory — move it aside and re-run") {
		t.Errorf("want the error to name the blocking file, got: %v", err)
	}
	ghLog, logErr := envLog(t, "GH_STUB_LOG")
	if logErr != nil {
		t.Fatal(logErr)
	}
	if strings.Contains(ghLog, "issue edit 42") {
		t.Errorf("want no claim of issue #42, gh log:\n%s", ghLog)
	}
}

func TestRunHappy(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	// #1064: the artifact pins below need a non-empty session log.
	// Without ECHO the stub leaves the log empty and the drain attaches
	// a diagnostic bundle instead of the session log itself.
	t.Setenv("STUB_OPENCODE_ECHO", "agent session progress")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}

	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want the drain line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: agent session for #42 — log: ") {
		t.Fatalf("want the session-line fragment %q, got:\n%s", "queue: agent session for #42 — log: ", out)
	}
	if !containsFragment(out, "session log attached as artifact 'session-log-") {
		t.Fatalf("want the artifact-line fragment %q, got:\n%s", "session log attached as artifact 'session-log-", out)
	}
	if !strings.Contains(out, "-pr'") {
		t.Fatalf("want the outcome suffix in the artifact name, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want the done line, got:\n%s", out)
	}
	if strings.Contains(out, "queue: run pass:") {
		t.Fatalf("plain run must stay quiet about pass internals:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue comment 42") || !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want issue #42 claimed, gh log:\n%s", ghLog)
	}
	for _, frag := range []string{
		"Queue drainer picked this up",
		"Claim context:",
		"Queue drainer: done — " + drainPRURL,
		"Claim state at exit",
		"commits since base: none",
	} {
		if !strings.Contains(ghLog, frag) {
			t.Fatalf("gh log missing %q:\n%s", frag, ghLog)
		}
	}
	if !strings.Contains(ghLog, "issue artifact") {
		t.Fatalf("want the session log uploaded, gh log:\n%s", ghLog)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	add, remove := strings.Index(gitLog, "worktree add"), strings.Index(gitLog, "worktree remove")
	if add < 0 || remove < 0 || remove < add {
		t.Fatalf("want git to add the session worktree then remove it, git log:\n%s", gitLog)
	}
	want := "worktree add --detach " + e.SlotWorktreePath(0) + " refs/remotes/origin/master"
	if !strings.Contains(gitLog, want) {
		t.Fatalf("want the session worktree cut from origin/master, git log:\n%s", gitLog)
	}
}

func TestRunRescuesDirtySlotBeforeClaim(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
	}{
		{"untracked", "?? wip-draft.txt"},
		{"staged", "M  wip-draft.txt"},
		{"unstaged", " M wip-draft.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pathDir, data := drainSetup(t)
			drainQueue(t, data, drainPRURL)
			e := drainEnv(t, pathDir)
			e.MaxParallel = "1"
			dir := e.SlotWorktreePath(0)
			marker := filepath.Join(dir, "wip-draft.txt")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(marker, []byte("session WIP"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_STUB_STATUS_SLOT", tc.status)
			var b strings.Builder
			tasks, err := claimDrainTasks(e, e.Repo, func(line string) { b.WriteString(line) })
			if err != nil {
				t.Fatalf("claimDrainTasks: %v\n%s", err, b.String())
			}
			if len(tasks) != 1 {
				t.Fatalf("a rescued slot must still claim the issue, got %d tasks\n%s", len(tasks), b.String())
			}
			out := b.String()
			snaps := wipSnapshots(t, e.LogDir, "issue-42-")
			if len(snaps) != 1 {
				t.Fatalf("the uncommitted work must be snapshotted once, got %d snapshots\n%s", len(snaps), out)
			}
			contents, err := os.ReadFile(snaps[0])
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(contents), tc.status) {
				t.Fatalf("the snapshot must record the dirty status, got:\n%s", contents)
			}
			if !strings.Contains(out, "queue: issue #42: slot 0 dirty worktree rescued before the claim — snapshot "+snaps[0]) {
				t.Fatalf("want the rescued-before-claim line, got:\n%s", out)
			}
			gitLog, err := envLog(t, "GIT_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(gitLog, "stash push --include-untracked -m factory: issue #42 uncommitted work before a slot reseed — snapshot "+snaps[0]) {
				t.Fatalf("the rescue must stash the uncommitted work under an issue-labeled entry, git log:\n%s", gitLog)
			}
			ghLog, err := envLog(t, "GH_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(ghLog, "issue edit 42") || !strings.Contains(ghLog, "--add-label agent-working") {
				t.Fatalf("the rescued issue must be claimed as agent-working, gh log:\n%s", ghLog)
			}
			if strings.Contains(ghLog, "--add-label needs-human") {
				t.Fatalf("a rescued slot must not park the issue, gh log:\n%s", ghLog)
			}
		})
	}
}

func TestRunSkipsIssueWhenRescueFailsBeforeClaim(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	e.MaxParallel = "1"
	dir := e.SlotWorktreePath(0)
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("session WIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_STATUS_SLOT", "?? wip-draft.txt")
	t.Setenv("GIT_STUB_STASH_RC", "1")
	var b strings.Builder
	tasks, err := claimDrainTasks(e, e.Repo, func(line string) { b.WriteString(line) })
	if err != nil {
		t.Fatalf("claimDrainTasks: %v\n%s", err, b.String())
	}
	if len(tasks) != 0 {
		t.Fatalf("a slot that cannot be rescued must launch nothing, got %d tasks\n%s", len(tasks), b.String())
	}
	out := b.String()
	if !strings.Contains(out, "queue: issue #42 skipped: slot 0 worktree "+dir+" is dirty and could not be rescued — the issue stays agent-ready: could not stash the dirty worktree") {
		t.Fatalf("want the skip line, got:\n%s", out)
	}
	snaps := wipSnapshots(t, e.LogDir, "issue-42-")
	if len(snaps) != 1 {
		t.Fatalf("a failed rescue must still keep its snapshot, got %d snapshots\n%s", len(snaps), out)
	}
	if !strings.Contains(out, " — wip snapshot kept at "+snaps[0]) {
		t.Fatalf("the skip line must carry the kept snapshot, got:\n%s", out)
	}
	contents, err := os.ReadFile(snaps[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "?? wip-draft.txt") {
		t.Fatalf("the snapshot must record the dirty status, got:\n%s", contents)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the uncommitted work was wiped: %v", err)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue edit 42") || strings.Contains(ghLog, "issue comment 42") {
		t.Fatalf("an unrescued issue must stay untouched — no claim, no park, gh log:\n%s", ghLog)
	}
}

func TestRunRescuesSlotDirtyAtClaim(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	e.MaxParallel = "1"
	dir := e.SlotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wip-draft.txt"), []byte("session WIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The claim-time probe greps the live gh log for the claim edit, so
	// the tree only goes dirty once the issue has been claimed.
	t.Setenv("GIT_STUB_CLAIM_STATUS", "?? wip-draft.txt")
	t.Setenv("GIT_STUB_CLAIM_ISSUE", "42")
	var b strings.Builder
	tasks, err := claimDrainTasks(e, e.Repo, func(line string) { b.WriteString(line) })
	if err != nil {
		t.Fatalf("claimDrainTasks: %v\n%s", err, b.String())
	}
	if len(tasks) != 1 {
		t.Fatalf("a claim-time rescue must still claim the issue, got %d tasks\n%s", len(tasks), b.String())
	}
	out := b.String()
	snaps := wipSnapshots(t, e.LogDir, "issue-42-")
	if len(snaps) != 1 {
		t.Fatalf("the claim-time dirty tree must be snapshotted once, got %d snapshots\n%s", len(snaps), out)
	}
	contents, err := os.ReadFile(snaps[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "?? wip-draft.txt") {
		t.Fatalf("the snapshot must record the claim-time status, got:\n%s", contents)
	}
	if !strings.Contains(out, "queue: issue #42: slot 0 worktree went dirty during the claim — rescued with a labeled stash and reseeded, snapshot "+snaps[0]) {
		t.Fatalf("want the claim-time rescue line, got:\n%s", out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "stash push --include-untracked -m factory: issue #42 uncommitted work before a slot reseed — snapshot "+snaps[0]) {
		t.Fatalf("the claim-time rescue must stash under an issue-labeled entry, git log:\n%s", gitLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--add-label agent-working") || strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("a rescued claim must not be parked, gh log:\n%s", ghLog)
	}
}

func TestRunBlocksIssueWhenClaimRescueFails(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	e.MaxParallel = "1"
	// Seed the transactional relabel state (#325): the claimed issue
	// carries agent-working, so the block edit must emit the remove
	// of agent-working together with the add of needs-human.
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-working"}]}`)
	dir := e.SlotWorktreePath(0)
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("session WIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_CLAIM_STATUS", "?? wip-draft.txt")
	t.Setenv("GIT_STUB_CLAIM_ISSUE", "42")
	t.Setenv("GIT_STUB_STASH_RC", "1")
	var b strings.Builder
	tasks, err := claimDrainTasks(e, e.Repo, func(line string) { b.WriteString(line) })
	if err != nil {
		t.Fatalf("claimDrainTasks: %v\n%s", err, b.String())
	}
	if len(tasks) != 0 {
		t.Fatalf("a blocked claim must launch nothing, got %d tasks\n%s", len(tasks), b.String())
	}
	out := b.String()
	if !strings.Contains(out, "queue: issue #42 blocked: worktree "+dir+" holds uncommitted work — refusing to wipe it") {
		t.Fatalf("want the dirty-slot blocked line, got:\n%s", out)
	}
	snaps := wipSnapshots(t, e.LogDir, "issue-42-")
	if len(snaps) != 1 {
		t.Fatalf("the uncommitted work must be snapshotted once, got %d snapshots\n%s", len(snaps), out)
	}
	contents, err := os.ReadFile(snaps[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "?? wip-draft.txt") {
		t.Fatalf("the snapshot must record the dirty status, got:\n%s", contents)
	}
	if !strings.Contains(out, " — snapshot "+snaps[0]) {
		t.Fatalf("the blocked line must carry the snapshot path, got:\n%s", out)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the uncommitted work was wiped: %v", err)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") || !strings.Contains(ghLog, "--add-label needs-human") || !strings.Contains(ghLog, "--remove-label agent-working") {
		t.Fatalf("the refused issue must go to a human, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "--add-label agent-ready") {
		t.Fatalf("a dirty slot must not silently requeue the issue, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "issue comment 42") || !strings.Contains(ghLog, "Queue drainer: blocked —") {
		t.Fatalf("the blocked issue must carry a comment, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "wip-draft.txt") || !strings.Contains(ghLog, snaps[0]) {
		t.Fatalf("the comment must carry the dirty-files hint and the snapshot path, gh log:\n%s", ghLog)
	}
}

func TestRunPromptCarriesReflection(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	ocLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ocLog, "opencode run") {
		t.Fatalf("want the agent session invocation, opencode log:\n%s", ocLog)
	}
	want := []string{
		// The session prompt carries the whole reflection contract.
		"self-reflection pass",
		"gh-app-token gh issue create --repo mlhamel/factory --label needs-triage",
		"friction alone does not clear the filing bar",
		"and the session-wide budget still has room",
		"Search the open issues first",
		"a session with nothing to report writes one line saying so",
		"Search the open issues first",
		"a drainer session may file at most one discovery issue and at most one friction issue",
		"a reflection section — the went-well and friction lists",
		"never delays removing agent-working and adding agent-done",
		// ...and the PO review that follows it, in the same wrap-up.
		"Keep a passed-on list while you work",
		"PO review (final wrap-up step, next to the reflection)",
		"never a hardcoded factory goal",
		"at most 2 new issues — discovery + reflection + PO review combined",
		"never blocks the agent-working → agent-done swap or the PR",
		"a PO section — the dropped ideas with their one-line reasons",
		// ...and the claim re-check guardrail (issue #263), at both
		// checkpoints, with the three skip conditions.
		"Claim re-check",
		"re-fetch the issue live at claim and again immediately before your first commit",
		`gh-app-token gh issue view 42 --json state,labels`,
		`gh-app-token gh pr list --repo mlhamel/factory --search "42 in:body"`,
		"the issue is labeled agent-working and the claim is not this session's",
		"an open PR body references the issue",
		"rebase onto the latest master and strip everything that PR already did",
		"the newer claim wins",
	}
	for _, w := range want {
		if !strings.Contains(ocLog, w) {
			t.Errorf("session prompt missing %q — opencode log:\n%s", w, ocLog)
		}
	}
	// Data stays data: no unexpanded placeholder leaks into the session.
	if strings.Contains(ocLog, "{{LABEL") {
		t.Errorf("session prompt leaks an unexpanded label placeholder — opencode log:\n%s", ocLog)
	}
}

func TestRunStreamsProgress(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	var live bytes.Buffer
	e.Progress = &live
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if live.String() != out {
		t.Fatalf("live progress must equal the returned report\nlive:\n%s\nreturned:\n%s", live.String(), out)
	}
	if !containsWholeLine(live.String(), "queue: draining issue #42") {
		t.Fatalf("want the live stream to carry the drain line, got:\n%s", live.String())
	}
}

func TestRunAgentFails(t *testing.T) {
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	// #1276: the exit still shipped its PR — the pass records done
	// with the PR cited and the verdict text intact, the session log
	// cited (not dumped under a done line), not failed.
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1 — see ") {
		t.Fatalf("want the delivered done line citing the session log, got:\n%s", out)
	}
	// #1064: the failure's transcript rides on the issue, named with
	// the error outcome.
	if !containsFragment(out, "session log attached as artifact 'session-log-") {
		t.Fatalf("want the attach line, got:\n%s", out)
	}
	if !strings.Contains(out, "-error'") {
		t.Fatalf("want the error outcome in the artifact name, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--name session-log-") || !strings.Contains(ghLog, "-error") {
		t.Fatalf("want the session log attached under the error outcome, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, blockCommentPrefix) {
		t.Fatalf("the shipped PR must not block issue #42, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Claim state at exit") {
		t.Fatalf("want the exit note posted on the done session, gh log:\n%s", ghLog)
	}
	// #1276: the done comment carries the delivered evidence — review
	// and CI pending — via the salvage note join, not a failure verdict.
	if !strings.Contains(ghLog, "review and CI checks are still pending") {
		t.Fatalf("want the delivered evidence in the done comment, gh log:\n%s", ghLog)
	}
}

// #1280: the delivered rung outranks the park-stop rung even when the
// pass both exits non-zero and finds a deliberate park stop already on
// the issue's GitHub trail. The autopsy probes ParkStop on the
// delivered path too (run.go), so this pins two inversions at once:
// the PR rung moving below the park stop (the done comment would
// carry the parked stop's evidence instead of the review-and-CI
// clause) and the probe dropping delivered passes (the gh thread
// would go unscanned). #1276's contracts hold: done, not blocked.
func TestRunAgentFailsWithParkStopUnderPR(t *testing.T) {
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue(t, data, drainPRURL)
	// The park stop #1092 spells: a clarification-marker comment left
	// by an earlier pass, its first content line the stop's evidence.
	writeStubData(t, data, "comments-42", `{"comments":[{"body":"**Question for the human:**\nthe chosen fix is to pin the retry budget in the drain config\n\n(queue: session 20261223-111235)"}]}`)
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	// The verdict the shipped PR buys: done, with the session log
	// cited — not failed, not blocked, not parked behind the stop.
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1 — see ") {
		t.Fatalf("want the delivered done line, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	// red-if: the delivered pass probes the issue's GitHub trail for
	// the park stop at all.
	if !strings.Contains(ghLog, "--json comments") {
		t.Fatalf("want the delivered path to probe the issue thread for a park stop, gh log:\n%s", ghLog)
	}
	// red-if: the PR rung dropping below the park stop rung — the
	// done comment must carry the delivered evidence, never the
	// parked stop's words, and must name review and CI pending.
	if !strings.Contains(ghLog, pendingReviewNote) {
		t.Fatalf("want the delivered evidence in the done comment despite the park stop, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "the chosen fix is to pin the retry budget in the drain config") {
		t.Fatalf("a shipped PR must not surface the older park stop's evidence, gh log:\n%s", ghLog)
	}
	// #1276: the shipped PR must not block the issue behind it.
	if strings.Contains(ghLog, blockCommentPrefix) {
		t.Fatalf("the shipped PR must not block issue #42, gh log:\n%s", ghLog)
	}
}

func TestRunTimeout(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_SLEEP", "2")
	e := drainEnv(t, pathDir)
	e.TimeoutSeconds = "1"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session timed out after 1s") {
		t.Fatalf("want the delivered done line (%s open despite the timeout), got:\n%s", drainPRURL, out)
	}
	// #1064: the stub session wrote no output — the timeout's evidence
	// is the diagnostic bundle, named with the timeout outcome.
	if !containsFragment(out, "session diagnostic attached as artifact 'session-diag-") {
		t.Fatalf("want the diagnostic attach line, got:\n%s", out)
	}
	if !strings.Contains(out, "-timeout'") {
		t.Fatalf("want the timeout outcome in the artifact name, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--name session-diag-") || !strings.Contains(ghLog, "-timeout") {
		t.Fatalf("want the diagnostic attached under the timeout outcome, gh log:\n%s", ghLog)
	}
	// #1276: a timed-out session that still shipped its PR is done,
	// never parked with a contradictory needs-human label.
	if strings.Contains(ghLog, "needs-human") {
		t.Fatalf("issue #42 must not be blocked when its PR is open, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Queue drainer: done — "+drainPRURL) {
		t.Fatalf("want the done comment citing the PR, gh log:\n%s", ghLog)
	}
}

func TestRunSlotRefillAfterBlock(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n44\n")
	writeStubData(t, data, "body-43", `{"body":"Do the third thing."}`)
	writeStubData(t, data, "body-44", `{"body":"Do the fourth thing."}`)
	// The pool claims 42 and 43 up front; both fail, staggered, so the
	// first freed slot refills with #44 and the second stays silent.
	stubBin(t, pathDir, "opencode", `for last in "$@"; do :; done
n="$(printf '%s\n' "$last" | sed -En '/issue #[0-9]+/{s/.*issue #([0-9]+).*/\1/p;q;}')"
if [ "$n" = "43" ]; then sleep 1 >/dev/null 2>&1; fi
exit 1`)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("the claim phase claims 42 and 43; #44 must wait, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want issue #42's delivered done line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: slot 0 refilled — draining issue #44") {
		t.Fatalf("want the first freed slot refilled with issue #44, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #44 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want the refilled task's delivered done line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #43 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want issue #43's delivered done line, got:\n%s", out)
	}
	if n := strings.Count(out, "refilled — draining issue"); n != 1 {
		t.Fatalf("the refilled task must never earn another refill, got %d:\n%s", n, out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if adds := strings.Count(gitLog, "worktree add"); adds != 3 {
		t.Fatalf("want one worktree per drained issue, git log:\n%s", gitLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n43\n44\n" {
		t.Fatalf("want issues 42, 43 and 44 claimed, got %q", claimed)
	}
}

func TestRunSlotRefillAfterCompletion(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n44\n")
	writeStubData(t, data, "body-43", `{"body":"Do the third thing."}`)
	writeStubData(t, data, "body-44", `{"body":"Do the fourth thing."}`)
	// #42 completes (the Closes #42 PR opened) while #43 is still
	// failing a beat later: #42's freed slot refills with #44.
	stubBin(t, pathDir, "opencode", `for last in "$@"; do :; done
n="$(printf '%s\n' "$last" | sed -En '/issue #[0-9]+/{s/.*issue #([0-9]+).*/\1/p;q;}')"
if [ "$n" = "43" ]; then sleep 1 >/dev/null 2>&1; fi
if [ "$n" = "43" ]; then exit 1; fi
exit 0`)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want issue #42's done line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: slot 0 refilled — draining issue #44") {
		t.Fatalf("want the completed slot refilled with issue #44, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #44 done: "+drainPRURL) {
		t.Fatalf("want the refilled task's done line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #43 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want issue #43 delivered despite the exit (PR open), got:\n%s", out)
	}
	if n := strings.Count(out, "refilled — draining issue"); n != 1 {
		t.Fatalf("the refilled task must never earn another refill, got %d:\n%s", n, out)
	}
	if n := strings.Count(out, "draining issue #42"); n != 1 {
		t.Fatalf("the completed issue must never be re-picked, got %d:\n%s", n, out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if adds := strings.Count(gitLog, "worktree add"); adds != 3 {
		t.Fatalf("want one worktree per drained issue, git log:\n%s", gitLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n43\n44\n" {
		t.Fatalf("want issues 42, 43 and 44 claimed once each, got %q", claimed)
	}
}

func TestRunRefillQuietWhenNothingReady(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want issue #42 delivered despite the exit (PR open), got:\n%s", out)
	}
	if strings.Contains(out, "refilled") || strings.Contains(out, "refill:") {
		t.Fatalf("want a quiet end with no refill candidate, got:\n%s", out)
	}
}

func TestRunRefillQuietAfterCompletion(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want issue #42's done line, got:\n%s", out)
	}
	if strings.Contains(out, "refilled") || strings.Contains(out, "refill:") {
		t.Fatalf("want a quiet end with no refill candidate, got:\n%s", out)
	}
}

func TestRunSessionStartFail(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	if err := os.WriteFile(filepath.Join(pathDir, "opencode"), []byte("#!/nonexistent\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	// #1276: the start failure still ships the pass' PR — done, cited.
	if !strings.Contains(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 127") {
		t.Fatalf("want the delivered exit-127 line (PR open), got:\n%s", out)
	}
	logs, err := filepath.Glob(filepath.Join(filepath.Dir(pathDir), "issue-42-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("want one session log, glob: %v %v", logs, err)
	}
	sessionLog, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sessionLog), `timeout: failed to run command "opencode"`) {
		t.Fatalf("want the exec failure in the session log:\n%s", sessionLog)
	}
}

func TestRunArtifactFails(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	// #1064: keep this test on the log-attachment branch (a non-empty
	// session log) — the diagnostic-branch upload failure has its own
	// test — so the "session log" noun in the warning stays pinned.
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("GH_STUB_ARTIFACT_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "could not attach the session log as an issue artifact") {
		t.Fatalf("want the artifact warning, got:\n%s", out)
	}
	if !containsFragment(out, "the drain continues") {
		t.Fatalf("want the warning-line tail fragment %q, got:\n%s", "the drain continues", out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want the done line, got:\n%s", out)
	}
}

// #1064: an empty session log carries no evidence of its own — the
// pass attaches the bounded diagnostic bundle instead (outcome,
// launcher info, the log's state) and the done comment cites the
// bundle by its artifact number, the local log path riding second.
func TestRunDiagnosticBundleWhenLogEmpty(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	// The stub leaves the session log empty (no STUB_OPENCODE_ECHO) and
	// answers a numbered create so the citation can name #7.
	t.Setenv("GH_STUB_ARTIFACT_OUT", "created\t7\tagent-session-bundle")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "session diagnostic attached as artifact 'session-diag-") {
		t.Fatalf("want the diagnostic attach line, got:\n%s", out)
	}
	if !strings.Contains(out, "-pr'") {
		t.Fatalf("want the pr outcome in the artifact name, got:\n%s", out)
	}
	logs, err := filepath.Glob(filepath.Join(filepath.Dir(pathDir), "issue-42-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("want one session log, glob: %v %v", logs, err)
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(logs[0]), "issue-42-"), ".log")
	diag, err := os.ReadFile(logs[0] + ".diag.md")
	if err != nil {
		t.Fatalf("reading the diagnostic bundle: %v", err)
	}
	if len(diag) == 0 {
		t.Fatal("the diagnostic bundle must never be a blank attachment")
	}
	for _, frag := range []string{
		"# Agent session diagnostic " + stamp + " (pr)",
		"- issue: #42",
		"- outcome: pr — this attachment holds the pass diagnostics because the session log carried no output",
		"- stamp: " + stamp,
		"- session log: " + logs[0] + " — exists but empty (the runner wrote no output)",
		"- launcher outcome: exit 0",
	} {
		if !strings.Contains(string(diag), frag) {
			t.Fatalf("bundle missing %q:\n%s", frag, diag)
		}
	}
	if strings.Contains(string(diag), "- classification:") {
		t.Fatalf("a pass whose session finished carries no autopsy classification:\n%s", diag)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--name session-diag-"+stamp+"-pr") {
		t.Fatalf("want the artifact created under its outcome name, gh log:\n%s", ghLog)
	}
	cite := "Session transcript attached as issue artifact 'session-diag-" + stamp + "-pr' (#7) — download with `gh issue artifact download 42 7 -O transcript.md`"
	if !strings.Contains(ghLog, cite) {
		t.Fatalf("want the done comment to cite the bundle by number, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "; the session's local log file is "+logs[0]) {
		t.Fatalf("want the local log path riding as the secondary note, gh log:\n%s", ghLog)
	}
}

// #1064: a session that never started — the launcher fails before any
// log file exists — still leaves exactly one durable artifact on the
// issue: the bundle names the launcher outcome, the missing log and
// the startup autopsy, and the block comment cites it by number.
func TestRunStartupErrorDiagnostic(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	e.Provider = "bogus"
	t.Setenv("GH_STUB_ARTIFACT_OUT", "created\t9\tagent-session-bundle")
	out, err := Run(e)
	if err == nil {
		t.Fatalf("want the startup failure to surface:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #42 failed: ") {
		t.Fatalf("want the startup failure line, got:\n%s", out)
	}
	logs, err := filepath.Glob(filepath.Join(filepath.Dir(pathDir), "issue-42-*.log"))
	if err != nil || len(logs) != 0 {
		t.Fatalf("the launcher failed before the runner made a log — want no session log, glob: %v %v", logs, err)
	}
	diags, err := filepath.Glob(filepath.Join(filepath.Dir(pathDir), "issue-42-*.diag.md"))
	if err != nil || len(diags) != 1 {
		t.Fatalf("want exactly one diagnostic bundle, glob: %v %v", diags, err)
	}
	diag, err := os.ReadFile(diags[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(diag) == 0 {
		t.Fatal("the diagnostic bundle must never be a blank attachment")
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(diags[0]), "issue-42-"), ".log.diag.md")
	for _, frag := range []string{
		"# Agent session diagnostic " + stamp + " (startup-error)",
		"- issue: #42",
		"- outcome: startup-error — this attachment holds the pass diagnostics because the session log carried no output",
		"- stamp: " + stamp,
		"- session log: " + filepath.Join(filepath.Dir(pathDir), "issue-42-"+stamp+".log") + " — missing (the runner never created it)",
		"unknown provider",
	} {
		if !strings.Contains(string(diag), frag) {
			t.Fatalf("bundle missing %q:\n%s", frag, diag)
		}
	}
	if strings.Contains(string(diag), "- launcher outcome: none — the session finished without a launcher error") {
		t.Fatalf("a startup failure must carry its launcher error, got the none-fallback:\n%s", diag)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "issue artifact create"); n != 1 {
		t.Fatalf("a startup failure attaches exactly one artifact, got %d:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, "--name session-diag-"+stamp+"-startup-error") {
		t.Fatalf("want the artifact named with the startup-error outcome, gh log:\n%s", ghLog)
	}
	cite := "Session transcript attached as issue artifact 'session-diag-" + stamp + "-startup-error' (#9) — download with `gh issue artifact download 42 9 -O transcript.md`"
	if !strings.Contains(ghLog, cite) {
		t.Fatalf("want the block comment to cite the bundle by number, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want issue #42 blocked on needs-human, gh log:\n%s", ghLog)
	}
}

// #1064: a refused artifact upload is visible and non-fatal — the
// diagnostic branch's warning names the bundle noun, the pass keeps
// its decided outcome, no labels move and no citation rides without an
// attached artifact.
func TestRunDiagnosticUploadFailsNonFatal(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	// The stub leaves the session log empty (the diagnostic branch) and
	// the create call fails.
	t.Setenv("GH_STUB_ARTIFACT_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "could not attach the session diagnostic as an issue artifact") {
		t.Fatalf("want the diagnostic upload warning, got:\n%s", out)
	}
	if !containsFragment(out, "the drain continues") {
		t.Fatalf("want the non-fatal tail on the warning, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("the pass keeps its decided done outcome, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "Session transcript attached") {
		t.Fatalf("no citation without an attached artifact, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("the upload failure must not move the labels, gh log:\n%s", ghLog)
	}
}

// #1064: a drain wedge between the session and the outcome record —
// the post-run open-PR scan fails — is still diagnosable: the ran
// session's log attaches under the scan-error outcome, say-only, and
// the scan failure surfaces to the pass.
func TestRunScanErrorAttachesArtifact(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	// The session ran and wrote its log; the scan after it dies.
	t.Setenv("STUB_OPENCODE_ECHO", "session output before the scan wedge")
	t.Setenv("GH_STUB_PR_SCAN_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err == nil {
		t.Fatalf("want the scan failure to surface, got success:\n%s", out)
	}
	if !strings.Contains(err.Error(), "gh: API rate limit exceeded for installation") {
		t.Fatalf("want the scan stderr in the surfaced error, got: %v", err)
	}
	logs, err := filepath.Glob(filepath.Join(filepath.Dir(pathDir), "issue-42-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("the ran session still left its log, glob: %v %v", logs, err)
	}
	sessionLog, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sessionLog), "session output before the scan wedge") {
		t.Fatalf("want the session output the wedge interrupted, got:\n%s", sessionLog)
	}
	if !containsFragment(out, "session log attached as artifact 'session-log-") {
		t.Fatalf("want the attach line, got:\n%s", out)
	}
	if !strings.Contains(out, "-scan-error'") {
		t.Fatalf("want the scan-error outcome in the artifact name, got:\n%s", out)
	}
	diags, err := filepath.Glob(filepath.Join(filepath.Dir(pathDir), "issue-42-*.diag.md"))
	if err != nil || len(diags) != 0 {
		t.Fatalf("the log branch must not also write a bundle, glob: %v %v", diags, err)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "issue artifact create"); n != 1 {
		t.Fatalf("the scan wedge attaches exactly one artifact, got %d:\n%s", n, ghLog)
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(logs[0]), "issue-42-"), ".log")
	if !strings.Contains(ghLog, "--name session-log-"+stamp+"-scan-error") {
		t.Fatalf("want the artifact named with the scan-error outcome, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--body-file "+logs[0]) {
		t.Fatalf("the attached artifact is the session log itself, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "Session transcript attached as issue artifact") {
		t.Fatalf("the scan-error path carries no comment, gh log:\n%s", ghLog)
	}
}

func TestRunNoPR(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, "")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: the agent session finished but no open PR with Closes #42 was found") {
		t.Fatalf("want the no-PR-line fragment %q, got:\n%s", "queue: issue #42: the agent session finished but no open PR with Closes #42 was found", out)
	}
	// #1064: the stub session wrote no output — the needs-human pass's
	// evidence is the diagnostic bundle, named with the outcome.
	if !containsFragment(out, "session diagnostic attached as artifact 'session-diag-") {
		t.Fatalf("want the diagnostic attach line, got:\n%s", out)
	}
	if !strings.Contains(out, "-needs-human'") {
		t.Fatalf("want the needs-human outcome in the artifact name, got:\n%s", out)
	}
	if strings.Contains(out, "queue: issue #42 done") {
		t.Fatalf("did not want a done line, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--name session-diag-") || !strings.Contains(ghLog, "-needs-human") {
		t.Fatalf("want the diagnostic attached under the needs-human outcome, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--json comments") {
		t.Fatalf("want the park probe to scan the thread and fall open when it cannot read it (#1092), gh log:\n%s", ghLog)
	}
}

// #1092: a finished pass that parked the issue deliberately — the
// clarification-marker comment the drain prompt spells — must read as
// a needs-human stop, not the empty-trail provider-stall the worktree
// autopsy would call it. The probe reads the GitHub trail and takes
// the park comment's first content line as its evidence; a comment
// that beats the label fallback shows in that verbatim evidence line.
func TestRunNoPRParkedNeedsHuman(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, "")
	writeStubData(t, data, "comments-42", `{"comments":[{"body":"**Question for the human:**\nthe chosen fix is to pin the retry budget in the drain config\n\n(queue: session 20261223-111235)"}]}`)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "failed as `needs-human stop`: the chosen fix is to pin the retry budget in the drain config") {
		t.Fatalf("want the parked pass classified from the park comment, got:\n%s", out)
	}
	if strings.Contains(out, "provider-stall") {
		t.Fatalf("the park must outrank the empty-trail provider-stall rung, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--json comments") {
		t.Fatalf("want the park probe to scan the thread, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--name session-diag-") || !strings.Contains(ghLog, "-needs-human") {
		t.Fatalf("want the diagnostic attached under the needs-human outcome, gh log:\n%s", ghLog)
	}
}

func TestRunPRClosingAlias(t *testing.T) {
	// #884: the post-run lookup must honor GitHub's close-keyword
	// aliases — case-insensitive close/fix/resolve forms — not just the
	// literal "Closes #N" (PR #883 led with "Resolves #880" and the
	// literal match wrongly parked the issue needs-human). Both rows are
	// alias bodies (the second with trailing punctuation); the done line
	// names the first row's URL, so the drain picked the first matching
	// row rather than passing rows through. Mention-only discrimination
	// lives in TestRunPRMentionOnly below.
	pathDir, data := drainSetup(t)
	drainQueue(t, data, "")
	t.Setenv("GH_STUB_QUEUE_PR_BODYROWS", `{"body":"Fixes #42","url":"https://github.com/mlhamel/factory/pull/9"}
{"body":"Resolves #42.","url":"`+drainPRURL+`"}`)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: https://github.com/mlhamel/factory/pull/9") {
		t.Fatalf("want the alias-PR done line, got:\n%s", out)
	}
	if strings.Contains(out, "the agent session finished but no open PR") {
		t.Fatalf("did not want the needs-human block, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue comment 42") {
		t.Fatalf("want issue #42 marked done, gh log:\n%s", ghLog)
	}
	// The done path comments but never relabels — blockIssue's
	// RelabelIssue would show as an --add-label needs-human edit; the
	// plain "issue edit 42" rows here are the body-file flows.
	if strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("did not want a needs-human relabel, gh log:\n%s", ghLog)
	}
}

func TestRunPRMentionOnly(t *testing.T) {
	// #884's guard: a body that merely mentions the issue number — "see
	// #42" — carries no close keyword, so the widened selector must
	// still select nothing and the no-PR block flow stays intact.
	pathDir, data := drainSetup(t)
	drainQueue(t, data, "")
	t.Setenv("GH_STUB_QUEUE_PR_BODYROWS", `{"body":"see #42 for context","url":"`+drainPRURL+`"}`)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: the agent session finished but no open PR with Closes #42 was found") {
		t.Fatalf("want the no-PR-line fragment, got:\n%s", out)
	}
	if strings.Contains(out, "queue: issue #42 done") {
		t.Fatalf("did not want a done line, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
}

func TestRunSalvageOnFail(t *testing.T) {
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	t.Setenv("GIT_STUB_STATUS_SLOT", " M salvaged.txt")
	// The pushed-branch salvage (#760) is the preferred path and the
	// stub push succeeds by default; these tests pin the patch-artifact
	// fallback, so the push must fail.
	t.Setenv("GIT_STUB_PUSH_RC", "1")
	t.Setenv("GIT_STUB_DIFF", "wip-patch-body")
	t.Setenv("GH_STUB_ARTIFACT_OUT", "created\t3\tWIP snapshot 20261203-120000")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "uncommitted work found in") {
		t.Fatalf("want the salvage-start fragment %q (the worktree dir varies between runs), got:\n%s", "uncommitted work found in", out)
	}
	if !containsFragment(out, "WIP snapshot attached as artifact 'wip-snapshot-") {
		t.Fatalf("want the WIP artifact-line fragment %q, got:\n%s", "WIP snapshot attached as artifact 'wip-snapshot-", out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "add -A") || !strings.Contains(gitLog, "diff --cached --binary --full-index") {
		t.Fatalf("want the salvage add+diff in the slot, git log:\n%s", gitLog)
	}
	if before, after := strings.Index(gitLog, "add -A"), strings.Index(gitLog, "worktree remove"); before < 0 || after < before {
		t.Fatalf("want salvage before the worktree removal, git log:\n%s", gitLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--name wip-snapshot-") {
		t.Fatalf("want the WIP artifact upload, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "gh issue artifact download 42 3 -O wip.patch && git apply --binary wip.patch") {
		t.Fatalf("want the restore command in the failure comment, gh log:\n%s", ghLog)
	}
	wip, err := filepath.Glob(filepath.Join(filepath.Dir(pathDir), "issue-42-*.log.wip.md"))
	if err != nil || len(wip) != 1 {
		t.Fatalf("want one WIP snapshot file outside the slot, got %v (%v)", wip, err)
	}
	body, err := os.ReadFile(wip[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "wip-patch-body") || !strings.Contains(string(body), "Restore with:") {
		t.Fatalf("want the patch and the restore hint in the WIP body:\n%s", body)
	}
}

func TestRunNoSalvageWhenClean(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want the delivered done line (PR open), got:\n%s", out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitLog, " add -A") {
		t.Fatalf("did not want salvage in a clean slot, git log:\n%s", gitLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "WIP snapshot") {
		t.Fatalf("did not want a WIP artifact, gh log:\n%s", ghLog)
	}
}

func TestRunSalvageFails(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	t.Setenv("GIT_STUB_STATUS_SLOT", " M salvaged.txt")
	// The pushed-branch salvage (#760) is the preferred path and the
	// stub push succeeds by default; this test pins the patch-artifact
	// fallback, so the push must fail.
	t.Setenv("GIT_STUB_PUSH_RC", "1")
	t.Setenv("GIT_STUB_DIFF", "wip-patch-body")
	t.Setenv("GH_STUB_ARTIFACT_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "WARNING could not attach the WIP snapshot as an issue artifact") {
		t.Fatalf("want the salvage warning, got:\n%s", out)
	}
	if !containsFragment(out, "the drain continues") {
		t.Fatalf("want the warning-line tail fragment %q, got:\n%s", "the drain continues", out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want the delivered done line (PR open), got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, blockCommentPrefix) {
		t.Fatalf("the shipped PR must not block issue #42, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "uncommitted work was salvaged") {
		t.Fatalf("did not want a salvage note in the comment, gh log:\n%s", ghLog)
	}
}

func TestRunSalvageTooLarge(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	t.Setenv("GIT_STUB_STATUS_SLOT", " M salvaged.txt")
	t.Setenv("GIT_STUB_DIFF_BIG", "4194305")
	// The 4 MiB cap guards the patch-artifact fallback only: the
	// #760 preferred path (a git commit + push) transports any size
	// diff, so force the fallback for the commit to be refused.
	t.Setenv("GIT_STUB_COMMIT_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "the snapshot is 4194") || !strings.Contains(out, "over the 4194304-byte limit") {
		t.Fatalf("want the size warning, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "--name wip-snapshot-") {
		t.Fatalf("did not want a WIP artifact upload, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
}

func TestRunSalvageNoPR(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, "")
	t.Setenv("GIT_STUB_STATUS_SLOT", " M salvaged.txt")
	// The pushed-branch salvage (#760) is the preferred path and the
	// stub push succeeds by default; this test pins the patch-artifact
	// fallback, so the push must fail.
	t.Setenv("GIT_STUB_PUSH_RC", "1")
	t.Setenv("GIT_STUB_DIFF", "wip-patch-body")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "no open PR with Closes #42 was found") {
		t.Fatalf("want the no-PR line, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "uncommitted work was salvaged as issue artifact 'wip-snapshot-") {
		t.Fatalf("want the salvage note in the comment, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "gh issue artifact download 42 -O .") {
		t.Fatalf("want the fallback restore hint in the comment, gh log:\n%s", ghLog)
	}
}

func TestRunSalvagePushesBranch(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	t.Setenv("GIT_STUB_STATUS_SLOT", " M salvaged.txt")
	// The stub push succeeds by default: the #760 salvage prefers a
	// git commit onto a session branch over the patch artifact, and
	// the artifact round-trip must never even start.
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "WIP snapshot pushed as branch 'queue/wip/issue-42-") {
		t.Fatalf("want the pushed-branch line, got:\n%s", out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	// The patch is still captured before the commit: a failed push
	// later in the same salvage must keep its content.
	if !strings.Contains(gitLog, "diff --cached --binary --full-index") || !strings.Contains(gitLog, "commit -m WIP snapshot ") || !strings.Contains(gitLog, "push -u origin queue/wip/issue-42-") {
		t.Fatalf("want the salvage commit+push in the slot (patch captured first), git log:\n%s", gitLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "--name wip-snapshot-") {
		t.Fatalf("a pushed WIP branch must skip the patch-artifact upload, gh log:\n%s", ghLog)
	}
	// For a failed session the salvage note rides in the block comment.
	if !strings.Contains(ghLog, "uncommitted work was salvaged as the pushed branch 'queue/wip/issue-42-") {
		t.Fatalf("want the pushed-branch note in the comment, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "git fetch origin && git checkout queue/wip/issue-42-") {
		t.Fatalf("want the pushed-branch restore hint in the comment, gh log:\n%s", ghLog)
	}
}

func TestRunSalvageCommitFails(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	t.Setenv("GIT_STUB_STATUS_SLOT", " M salvaged.txt")
	// A commit that fails (no git identity, a broken index) falls back
	// to the patch artifact — the work is not dropped.
	t.Setenv("GIT_STUB_COMMIT_RC", "1")
	t.Setenv("GIT_STUB_DIFF", "wip-patch-body")
	t.Setenv("GH_STUB_ARTIFACT_OUT", "created\t3\tWIP snapshot 20261203-120000")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "git commit failed (") {
		t.Fatalf("want the commit-failure warning, got:\n%s", out)
	}
	if !containsFragment(out, "WIP snapshot attached as artifact 'wip-snapshot-") {
		t.Fatalf("want the patch-artifact salvage after the commit failure, got:\n%s", out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "commit -m WIP snapshot ") {
		t.Fatalf("want the salvage commit attempt, git log:\n%s", gitLog)
	}
	if strings.Contains(gitLog, "push -u origin queue/wip/") {
		t.Fatalf("a failed commit must not attempt the salvage push, git log:\n%s", gitLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--name wip-snapshot-") {
		t.Fatalf("want the fallback artifact upload, gh log:\n%s", ghLog)
	}
}

// stallE2EEnv returns a drain env whose stall knobs pin the window low
// (the stub-written chatter line never resets, so the watcher fires
// well inside the fake session's 3s sleep) and whose stall counts ride
// their own state file — the real drain never sets ConflictsStateFile,
// so every stall test must (#760).
func stallE2EEnv(t *testing.T, pathDir string) *Env {
	t.Helper()
	e := drainEnv(t, pathDir)
	e.TimeoutSeconds = "10"
	e.StallSeconds = "1"
	e.ConflictsStateFile = filepath.Join(filepath.Dir(pathDir), "conflicts-state.json")
	return e
}

func readStallState(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("stall state file: %v", err)
	}
	return string(raw)
}

func TestRunStallRequeues(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	// One non-reset chatter line, then silence: the watcher fires while
	// the fake session is still sleeping, and SessionStalledRC — not
	// the 124 deadline — reaches the drain.
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"mystery"}`)
	t.Setenv("STUB_OPENCODE_SLEEP", "3")
	e := stallE2EEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: stalled: no session-log activity for 1s (provider transport suspected) — stall attempt 1") {
		t.Fatalf("want the stall verdict line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #42 stalls under the cap — requeued for a fresh session") {
		t.Fatalf("want the under-cap requeue line, got:\n%s", out)
	}
	// #1064: the stalled pass's transcript rides on the issue, named
	// with the stalled outcome, and the requeue comment cites it.
	if !containsFragment(out, "session log attached as artifact 'session-log-") {
		t.Fatalf("want the attach line, got:\n%s", out)
	}
	if !strings.Contains(out, "-stalled'") {
		t.Fatalf("want the stalled outcome in the artifact name, got:\n%s", out)
	}
	state := readStallState(t, e.ConflictsStateFile)
	if !strings.Contains(state, `"stall:42": "1"`) {
		t.Fatalf("want the stall attempt recorded, state:\n%s", state)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") || !strings.Contains(ghLog, "--add-label agent-ready") {
		t.Fatalf("want issue #42 relabeled back to agent-ready, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Queue drainer: requeued — ") || !strings.Contains(ghLog, "stalled: no session-log activity for 1s (provider transport suspected) (stall attempt 1 of 3) — see ") {
		t.Fatalf("want the requeue comment with the stall named, gh log:\n%s", ghLog)
	}
	// #1064: the requeue comment carries the artifact citation.
	if !strings.Contains(ghLog, "--name session-log-") || !strings.Contains(ghLog, "-stalled") {
		t.Fatalf("want the session log attached under the stalled outcome, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Session transcript attached as issue artifact 'session-log-") {
		t.Fatalf("want the requeue comment to cite the artifact, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "needs-human") {
		t.Fatalf("an under-cap stall must not need a human, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "WIP snapshot") {
		t.Fatalf("a clean slot has no WIP salvage, gh log:\n%s", ghLog)
	}
	// The worktree is gone either way: the stall costs a worktree and
	// the requeue must not skip its removal.
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(gitLog, "worktree remove"); n != 1 {
		t.Fatalf("want the stalled slot's worktree removed, git log:\n%s", gitLog)
	}
}

func TestRunStallBlocksWhenOverCap(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"mystery"}`)
	t.Setenv("STUB_OPENCODE_SLEEP", "3")
	e := stallE2EEnv(t, pathDir)
	e.StallMaxAttempts = "1"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: stalled: no session-log activity for 1s (provider transport suspected) — stall attempt 1") {
		t.Fatalf("want the stall verdict line, got:\n%s", out)
	}
	if strings.Contains(out, "stalls under the cap") {
		t.Fatalf("a maxed-out stall budget must not requeue, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") || !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Queue drainer: blocked — ") || !strings.Contains(ghLog, "stalled: no session-log activity for 1s (provider transport suspected) — see ") {
		t.Fatalf("want the block comment with the stall named, gh log:\n%s", ghLog)
	}
}

// readDrainTranscript reads the run's session transcript for issue
// #42 — the file the stall watcher tailed — so recovery tests assert
// the marker and the turn output where they were written: in the
// JSONL log, not wherever the drain's stream happens to land.
func readDrainTranscript(t *testing.T, e *Env) string {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("want exactly one session transcript under %s, got %v", e.LogDir, logs)
	}
	raw, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A hung native generation gets one in-session recovery turn before
// the requeue ladder starts (#1120): the watcher fires on silence, the
// same session is resumed with the nudge on the argv, and a recovery
// that lands returns a plain 0 — no stall attempt burned, no stall
// line, the pass finishes like any other. The stub branches on
// --session because the env-echo StubOpencode cannot behave
// differently between the original turn and the resume.
func TestRunStallRecoverySaves(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	stubBin(t, pathDir, "opencode", `echo "opencode $*" >> "$STUB_OPENCODE_LOG"
case "$*" in
*--session*)
  echo '{"type":"step_finish"}'
  ;;
*)
  echo '{"type":"step_start","sessionID":"ses_e2e"}'
  sleep 3 >/dev/null 2>&1
  ;;
esac
exit 0`)
	e := stallE2EEnv(t, pathDir)
	// The pinned E2E timeout (10s) would skip the recovery on
	// budget: it must still fit one silent window plus a minute.
	e.TimeoutSeconds = "90"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want the recovered pass finished like any other, got:\n%s", out)
	}
	if strings.Contains(out, "stalled: ") || strings.Contains(out, "stalls under the cap") {
		t.Fatalf("a saved pass must not read as a stall, got:\n%s", out)
	}
	// A saved pass burns no stall attempt — and on this path the drain
	// never touches the state file at all, so absence is that claim in
	// its plainest form (readStallState Fatalfs on a missing file and
	// serves the paths where a stall attempt must have been recorded).
	raw, rerr := os.ReadFile(e.ConflictsStateFile)
	switch {
	case os.IsNotExist(rerr): // file never written: no attempt ever recorded
	case rerr != nil:
		t.Fatalf("stall state file: %v", rerr)
	case strings.Contains(string(raw), `"stall:42"`):
		t.Fatalf("a saved pass burns no stall attempt, state:\n%s", raw)
	}
	ocLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	// The stub echoes the whole argv, and the drain prompt carries
	// embedded newlines — one invocation spans many physical lines,
	// so invocations are counted by their logged `opencode run`
	// prefix (the same shape the Fails and Disabled asserts use).
	if strings.Count(ocLog, "opencode run") != 2 || !strings.Contains(ocLog, "--session ses_e2e") {
		t.Fatalf("want exactly the original turn and one recovery resume, opencode log:\n%s", ocLog)
	}
	if !strings.Contains(ocLog, "queue: the session stopped producing output") {
		t.Fatalf("want the nudge on the recovery argv, opencode log:\n%s", ocLog)
	}
	// The provenance marker rides the transcript — exactly where the
	// watcher tailed and where any parser reads the turns.
	log := readDrainTranscript(t, e)
	if !strings.Contains(log, "session-recovery: resuming session ses_e2e after a stall (transport probed: false)") {
		t.Fatalf("want the recovery marker in the transcript:\n%s", log)
	}
	if !strings.Contains(log, `{"type":"step_finish"}`) {
		t.Fatalf("want the recovery turn's output in the transcript:\n%s", log)
	}
}

// The recovery turn ran and the nudge did not take: the ride marks
// recovered, the verdict carries the shape phrase and the recovery
// clause, and the stall ladder proceeds as before — attempt burned,
// requeue comment, worktree cleaned.
func TestRunStallRecoveryFails(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	stubBin(t, pathDir, "opencode", `echo "opencode $*" >> "$STUB_OPENCODE_LOG"
case "$*" in
*--session*)
  exit 3
  ;;
*)
  echo '{"type":"step_start","sessionID":"ses_e2e"}'
  sleep 3 >/dev/null 2>&1
  ;;
esac
exit 0`)
	e := stallE2EEnv(t, pathDir)
	e.TimeoutSeconds = "90"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: stalled: no session-log activity for 1s (provider transport suspected; generation hung after step-start; recovery turn attempted) — stall attempt 1") {
		t.Fatalf("want the shape-aware verdict with the recovery clause, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #42 stalls under the cap — requeued for a fresh session") {
		t.Fatalf("want the under-cap requeue line, got:\n%s", out)
	}
	state := readStallState(t, e.ConflictsStateFile)
	if !strings.Contains(state, `"stall:42": "1"`) {
		t.Fatalf("want the failed recovery to burn the stall attempt, state:\n%s", state)
	}
	ocLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(ocLog, "opencode run") != 2 || !strings.Contains(ocLog, "--session ses_e2e") {
		t.Fatalf("want exactly the original turn and one recovery resume, opencode log:\n%s", ocLog)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") || !strings.Contains(ghLog, "--add-label agent-ready") {
		t.Fatalf("want issue #42 relabeled back to agent-ready, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Queue drainer: requeued — ") || !strings.Contains(ghLog, "stalled: no session-log activity for 1s (provider transport suspected; generation hung after step-start; recovery turn attempted) (stall attempt 1 of 3) — see ") {
		t.Fatalf("want the requeue comment to say the rescue was tried, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--name session-log-") || !strings.Contains(ghLog, "-stalled") {
		t.Fatalf("want the stalled transcript attached, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "needs-human") {
		t.Fatalf("an under-cap stall with a tried rescue must not need a human, gh log:\n%s", ghLog)
	}
	if log := readDrainTranscript(t, e); !strings.Contains(log, "session-recovery: resuming session ses_e2e after a stall (transport probed: false)") {
		t.Fatalf("want the recovery marker in the stalled transcript:\n%s", log)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(gitLog, "worktree remove"); n != 1 {
		t.Fatalf("want the stalled slot's worktree removed, git log:\n%s", gitLog)
	}
}

// The switch off leaves the ladder untouched: one invocation, the
// ordinary 125 requeue, the shape evidence still on the ride — but no
// recovery clause anywhere and no marker in the transcript.
func TestRunStallRecoveryDisabled(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"step_start","sessionID":"ses_e2e"}`)
	t.Setenv("STUB_OPENCODE_SLEEP", "3")
	e := stallE2EEnv(t, pathDir)
	e.StallRecover = "off"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: stalled: no session-log activity for 1s (provider transport suspected; generation hung after step-start) — stall attempt 1") {
		t.Fatalf("want the shape-aware verdict without a recovery clause, got:\n%s", out)
	}
	if strings.Contains(out, "recovery turn attempted") {
		t.Fatalf("a disabled recovery must not claim it was tried, got:\n%s", out)
	}
	ocLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(ocLog, "opencode run") != 1 || strings.Contains(ocLog, "--session") {
		t.Fatalf("want exactly the original invocation, opencode log:\n%s", ocLog)
	}
	if log := readDrainTranscript(t, e); strings.Contains(log, "session-recovery:") {
		t.Fatalf("a disabled recovery writes no marker:\n%s", log)
	}
	state := readStallState(t, e.ConflictsStateFile)
	if !strings.Contains(state, `"stall:42": "1"`) {
		t.Fatalf("want the stall attempt recorded, state:\n%s", state)
	}
}

func TestRunStallUntrackableBlocks(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"mystery"}`)
	t.Setenv("STUB_OPENCODE_SLEEP", "3")
	e := stallE2EEnv(t, pathDir)
	// The state file cannot be written (its parent is a regular file):
	// fail-closed — an untrackable stall still must not requeue forever.
	base := filepath.Dir(pathDir)
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ConflictsStateFile = filepath.Join(blocker, "conflicts-state.json")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "WARNING could not record the stall attempt — fail-closed to needs-human") {
		t.Fatalf("want the fail-closed warning, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
}

func TestRunStallGraceResets(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"mystery"}`)
	t.Setenv("STUB_OPENCODE_SLEEP", "3")
	e := stallE2EEnv(t, pathDir)
	if _, err := Run(e); err != nil {
		t.Fatalf("stall pass: %v", err)
	}
	if state := readStallState(t, e.ConflictsStateFile); !strings.Contains(state, `"stall:42": "1"`) {
		t.Fatalf("want the stall attempt recorded, state:\n%s", state)
	}
	// The stall requeue returned issue #42 to agent-ready, so a fresh
	// session may claim it again: empty the stub's claimed file to open
	// pass two (nothing else re-arms the dedup between Run calls).
	claimed := filepath.Join(data, "claimed")
	if err := os.WriteFile(claimed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// A non-stall ending — the fake session now completes — must return
	// the issue's full stall grace: the next limp-mode series starts
	// from zero.
	t.Setenv("STUB_OPENCODE_SLEEP", "")
	t.Setenv("STUB_OPENCODE_RC", "0")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("second pass: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want the second pass to finish the issue, got:\n%s", out)
	}
	state := readStallState(t, e.ConflictsStateFile)
	if strings.Contains(state, `"stall:42"`) {
		t.Fatalf("a non-stall ending must drop the stall count, state:\n%s", state)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "Queue drainer: done — "+drainPRURL) {
		t.Fatalf("want the pass-two done comment, gh log:\n%s", ghLog)
	}
}

func TestRunPrereqsTooOld(t *testing.T) {
	pathDir, _ := drainSetup(t)
	t.Setenv("GH_STUB_VERSION", "2.85.0")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err == nil {
		t.Fatalf("want an error, got:\n%s", out)
	}
	want := "gh 2.85.0 is too old — issue artifacts need gh >= 2.103.0; run: factory setup to upgrade gh to the pinned version"
	if err.Error() != want {
		t.Fatalf("want %q, got: %q", want, err.Error())
	}
}

func TestRunRepoUnset(t *testing.T) {
	pathDir, _ := drainSetup(t)
	t.Setenv("GIT_STUB_URL", "")
	e := drainEnv(t, pathDir)
	e.Repo = ""
	_, err := Run(e)
	if err == nil {
		t.Fatal("want a DieError")
	}
	var de DieError
	if !errors.As(err, &de) {
		t.Fatalf("want a DieError, got: %v", err)
	}
	if !strings.Contains(err.Error(), "cannot determine the repo — set QUEUE_REPO=owner/repo") {
		t.Fatalf("want the repo hint, got: %q", err.Error())
	}
}

func TestRunLockHeld(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	lock, err := os.OpenFile(e.LockFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	var live bytes.Buffer
	e.Progress = &live
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: another drain is running — skipping this pass") {
		t.Fatalf("want the lock line, got:\n%s", out)
	}
	if live.String() != out {
		t.Fatalf("live progress must equal the report under lock\nlive:\n%s\nout:\n%s", live.String(), out)
	}
}

func TestRunSyncSkip(t *testing.T) {
	cases := []struct {
		name   string
		setenv []string
		reason string
	}{
		{
			name:   "no remote",
			setenv: []string{"GIT_STUB_URL="},
			reason: "queue: no origin remote in %s — skipping this pass",
		},
		{
			name:   "fetch fails",
			setenv: []string{"GIT_STUB_FETCH_RC=1"},
			reason: "queue: git fetch origin failed — skipping this pass",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pathDir, _ := drainSetup(t)
			for _, kv := range tc.setenv {
				parts := strings.SplitN(kv, "=", 2)
				t.Setenv(parts[0], parts[1])
			}
			e := drainEnv(t, pathDir)
			out, err := Run(e)
			if err != nil {
				t.Fatalf("Run: %v\n%s", err, out)
			}
			if tc.reason != "" {
				want := tc.reason
				if strings.Contains(tc.reason, "%s") {
					want = fmt.Sprintf(tc.reason, filepath.Dir(pathDir))
				}
				if !containsWholeLine(out, want) {
					t.Fatalf("want the reason line %q, got:\n%s", want, out)
				}
			}
			if !containsWholeLine(out, "queue: checkout not ready — skipping this pass") {
				t.Fatalf("want the skip line, got:\n%s", out)
			}
		})
	}
}

func TestRunSyncWarnings(t *testing.T) {
	cases := []struct {
		name    string
		setenv  []string
		warning string
	}{
		{
			name:    "wrong branch",
			setenv:  []string{"GIT_STUB_BRANCH=feature"},
			warning: "queue: WARNING the checkout is on feature, not master — proceeding from origin/master",
		},
		{
			name:    "dirty tree",
			setenv:  []string{"GIT_STUB_STATUS= M file.txt"},
			warning: "queue: WARNING the checkout tree is dirty — skipping the fast-forward pull",
		},
		{
			name:    "pull fails",
			setenv:  []string{"GIT_STUB_HEAD=aaa", "GIT_STUB_UPSTREAM=bbb", "GIT_STUB_PULL_RC=1"},
			warning: "queue: WARNING fast-forward pull failed — proceeding from origin/master",
		},
		{
			name:    "head unknown",
			setenv:  []string{"GIT_STUB_HEAD_RC=128"},
			warning: "queue: WARNING could not read the local HEAD — proceeding from origin/master",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pathDir, _ := drainSetup(t)
			for _, kv := range tc.setenv {
				parts := strings.SplitN(kv, "=", 2)
				t.Setenv(parts[0], parts[1])
			}
			e := drainEnv(t, pathDir)
			out, err := Run(e)
			if err != nil {
				t.Fatalf("Run: %v\n%s", err, out)
			}
			if !containsWholeLine(out, tc.warning) {
				t.Fatalf("want the warning line %q, got:\n%s", tc.warning, out)
			}
			if containsWholeLine(out, "queue: checkout not ready — skipping this pass") {
				t.Fatalf("a parked checkout must not skip the pass, got:\n%s", out)
			}
			if !containsWholeLine(out, "queue: queue empty — nothing to drain") {
				t.Fatalf("the pass must proceed past the parked checkout, got:\n%s", out)
			}
		})
	}
}

func TestRunSyncDirtyHint(t *testing.T) {
	pathDir, _ := drainSetup(t)
	t.Setenv("GIT_STUB_STATUS", " M file.txt\n M other.txt\nR  stale.txt -> new.txt\n M a.txt\n M b.txt\n M c.txt\n M d.txt\n M e.txt\n")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: dirty files in "+filepath.Dir(pathDir)+": file.txt, other.txt, stale.txt -> new.txt, a.txt, b.txt") {
		t.Fatalf("want the dirty files line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: and 3 more dirty files") {
		t.Fatalf("want the more line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: repair with: git -C "+filepath.Dir(pathDir)+" stash push --include-untracked") {
		t.Fatalf("want the repair hint, got:\n%s", out)
	}
	if containsWholeLine(out, "queue: checkout not ready — skipping this pass") {
		t.Fatalf("a dirty tree must only skip the pull, not the pass, got:\n%s", out)
	}
}

func TestEffectiveTimeout(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"unset", "", 3600},
		{"zero", "0", 3600},
		{"negative", "-5", 3600},
		{"garbage", "garbage", 3600},
		{"set", "45", 45},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EffectiveTimeout(&Env{TimeoutSeconds: tc.in})
			if got != tc.want {
				t.Fatalf("want %d, got %d", tc.want, got)
			}
		})
	}
}

func runGit(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func e2eSetup(t *testing.T) (clone, pathDir, data string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(realGit); err != nil {
		t.Fatal(err)
	}
	pathDir = stubPath(t)
	stubGh(t, pathDir)
	stubPgrep(t, pathDir)
	stubTail(t, pathDir)
	data = stubGhData(t)
	t.Setenv("GH_STUB_LOG", filepath.Join(filepath.Dir(pathDir), "gh.log"))
	if err := os.Symlink(realGit, filepath.Join(pathDir, "git")); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(tmp, "origin.git")
	clone = filepath.Join(tmp, "clone")
	runGit(t, "init", "--bare", "--initial-branch=master", bare)
	runGit(t, "clone", bare, clone)
	runGit(t, "-C", clone, "symbolic-ref", "HEAD", "refs/heads/master")
	runGit(t, "-C", clone, "config", "user.email", "agent@example.com")
	runGit(t, "-C", clone, "config", "user.name", "Test Agent")
	runGit(t, "-C", clone, "config", "commit.gpgsign", "false")
	file := filepath.Join(clone, "file.txt")
	if err := os.WriteFile(file, []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, "-C", clone, "add", "file.txt")
	runGit(t, "-C", clone, "commit", "-m", "base")
	runGit(t, "-C", clone, "push", "-u", "origin", "master")
	return clone, pathDir, data
}

func e2eBranchAgent(t *testing.T, clone string, dirty bool) {
	t.Helper()
	runGit(t, "-C", clone, "checkout", "-b", "agent-42")
	content := "agent\n"
	if dirty {
		content = "dirty\n"
	}
	if err := os.WriteFile(filepath.Join(clone, "file.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, "-C", clone, "add", "file.txt")
	runGit(t, "-C", clone, "commit", "-m", "agent work")
	runGit(t, "-C", clone, "push", "origin", "agent-42")
	runGit(t, "-C", clone, "checkout", "master")
	runGit(t, "-C", clone, "fetch", "origin")
}

func e2ePass(t *testing.T, clone, pathDir string) string {
	t.Helper()
	e := drainEnv(t, pathDir)
	e.RepoDir = clone
	e.LogDir = filepath.Dir(clone)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	return out
}

func TestRebaseE2EHappy(t *testing.T) {
	clone, pathDir, data := e2eSetup(t)
	e2eBranchAgent(t, clone, false)
	t.Setenv("GH_STUB_QUEUE_PRS", "7\tagent-42\tCloses #42")
	writeStubData(t, data, "numbers-agent-done", "42\n")
	out := e2ePass(t, clone, pathDir)
	if !strings.Contains(out, "PR #7 rebased onto the latest master and pushed with --force-with-lease") {
		t.Fatalf("want the rebase line, got:\n%s", out)
	}
}

func TestRebaseE2ESkip(t *testing.T) {
	clone, pathDir, _ := e2eSetup(t)
	e2eBranchAgent(t, clone, false)
	t.Setenv("GH_STUB_QUEUE_PRS", "7\tagent-42\tCloses #42")
	out := e2ePass(t, clone, pathDir)
	if !strings.Contains(out, "PR #7 issue #42 is not agent-done — skipping") {
		t.Fatalf("want the skip line, got:\n%s", out)
	}
}

func TestRebaseE2EConflict(t *testing.T) {
	clone, pathDir, data := e2eSetup(t)
	e2eBranchAgent(t, clone, true)
	file := filepath.Join(clone, "file.txt")
	if err := os.WriteFile(file, []byte("master\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, "-C", clone, "add", "file.txt")
	runGit(t, "-C", clone, "commit", "-m", "master advances")
	runGit(t, "-C", clone, "push", "origin", "master")
	runGit(t, "-C", clone, "fetch", "origin")
	t.Setenv("GH_STUB_QUEUE_PRS", "7\tagent-42\tCloses #42")
	writeStubData(t, data, "numbers-agent-done", "42\n")
	out := e2ePass(t, clone, pathDir)
	if !strings.Contains(out, "conflicts rebasing PR #7 (agent-42) — issue #42 stays agent-done") {
		t.Fatalf("want the conflict line, got:\n%s", out)
	}
	log, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(log, "--remove-label") {
		t.Errorf("the sweep must not relabel the issue, gh log:\n%s", log)
	}
	for _, want := range []string{"issue comment 42", "pr comment 7"} {
		if !strings.Contains(log, want) {
			t.Errorf("want %q in the gh log:\n%s", want, log)
		}
	}
	for _, gone := range []string{"rebase the branch by hand", "was relabeled"} {
		if strings.Contains(log, gone) {
			t.Errorf("conflict wording must not say %q, gh log:\n%s", gone, log)
		}
	}
}

func TestRebaseE2EConflictNoticeDedupe(t *testing.T) {
	clone, pathDir, data := e2eSetup(t)
	e2eBranchAgent(t, clone, true)
	file := filepath.Join(clone, "file.txt")
	if err := os.WriteFile(file, []byte("master\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, "-C", clone, "add", "file.txt")
	runGit(t, "-C", clone, "commit", "-m", "master advances")
	runGit(t, "-C", clone, "push", "origin", "master")
	runGit(t, "-C", clone, "fetch", "origin")
	t.Setenv("GH_STUB_QUEUE_PRS", "7\tagent-42\tCloses #42")
	writeStubData(t, data, "numbers-agent-done", "42\n")
	t.Setenv("GH_STUB_PR_LAST_COMMENT",
		"The drainer's rebase onto the latest master hit conflicts in: file.txt. The conflict session will resolve them and push this branch.")
	out := e2ePass(t, clone, pathDir)
	if !strings.Contains(out, "the PR already carries the conflict notice — skipping the repeat") {
		t.Fatalf("want the dedupe line, got:\n%s", out)
	}
	log, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(log, "issue comment 42") || strings.Contains(log, "pr comment 7") {
		t.Errorf("the repeat must not post the conflict notice again, gh log:\n%s", log)
	}
}

const ocStartupDirsAssert = `for d in "$HOME"/.config/opencode "$HOME"/.cache/opencode "$HOME"/.local/share/opencode "$HOME"/.local/state/opencode; do
[ -d "$d" ] || { echo "missing startup dir $d" >&2; exit 9; }
done
exit 0`

func TestSessionRunPreCreatesOpenCodeDirs(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocStartupDirsAssert)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)

	code, _, err := SessionRun(&Env{}, home, filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
}

func TestSessionRunConcurrentStartsShareStartupDirs(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocStartupDirsAssert)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)

	var wg sync.WaitGroup
	results := make(chan string, 2)
	for i := 0; i < 2; i++ {
		logFile := filepath.Join(home, fmt.Sprintf("session-%d.log", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _, err := SessionRun(&Env{}, home, logFile, "", "make it so", 60, nil)
			if err != nil || code != 0 {
				if log, logErr := os.ReadFile(logFile); logErr == nil {
					results <- fmt.Sprintf("SessionRun = (%d, %v), log:\n%s", code, err, log)
				} else {
					results <- fmt.Sprintf("SessionRun = (%d, %v), no log", code, err)
				}
				return
			}
			results <- ""
		}()
	}
	wg.Wait()
	close(results)
	for msg := range results {
		if msg != "" {
			t.Fatal(msg)
		}
	}
}

func TestSessionRunPrecreateFailureDies(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", "exit 0")
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	if err := os.WriteFile(filepath.Join(home, ".config"), []byte("a file, not a dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	logFile := filepath.Join(home, "session.log")
	code, _, err := SessionRun(&Env{}, home, logFile, "", "make it so", 60, nil)
	var die DieError
	if !errors.As(err, &die) {
		t.Fatalf("want DieError from the pre-create failure, got (%d, %v)", code, err)
	}
	if _, statErr := os.Stat(logFile); statErr == nil {
		t.Error("session log created although the pre-create failed before exec")
	}
}

func TestExtractSessionUsage(t *testing.T) {
	ev := func(tokens string) string {
		return `{"type":"step_finish","part":{"tokens":` + tokens + `}}`
	}
	tests := []struct {
		name    string
		content string
		wantIn  *int64
		wantOut *int64
	}{
		{"part shape 2.4.1", ev(`{"input":120,"output":45}`) + "\n", ptr64(120), ptr64(45)},
		{"top-level shape older", `{"type":"step_finish","tokens":{"input":100,"output":50}}`, ptr64(100), ptr64(50)},
		{"part wins over top, never both", `{"type":"step_finish","part":{"tokens":{"input":10,"output":5}},"tokens":{"input":999,"output":999}}`, ptr64(10), ptr64(5)},
		{"total-only counts as input", ev(`{"total":75}`), ptr64(75), nil},
		{"zeros stay unknown", ev(`{"input":0,"output":0}`), nil, nil},
		{"no usage object", `{"type":"step_finish"}`, nil, nil},
		{"other events and junk ignored", "opencode: banner\n" + `{"type":"step_start"}` + "\n" + ev(`{"input":5,"output":2}`) + "\ntruncated {", ptr64(5), ptr64(2)},
		{"sums across steps", ev(`{"input":15,"output":7}`) + "\n" + ev(`{"input":20,"output":30}`) + "\n", ptr64(35), ptr64(37)},
		{"empty file", "", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "transcript.jsonl")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			got := extractSessionUsage(path)
			if (got.tokensIn == nil) != (tt.wantIn == nil) {
				t.Fatalf("tokensIn = %v, want %v", fmtPtr(got.tokensIn), fmtPtr(tt.wantIn))
			}
			if got.tokensIn != nil && *got.tokensIn != *tt.wantIn {
				t.Errorf("tokensIn = %d, want %d", *got.tokensIn, *tt.wantIn)
			}
			if (got.tokensOut == nil) != (tt.wantOut == nil) {
				t.Fatalf("tokensOut = %v, want %v", fmtPtr(got.tokensOut), fmtPtr(tt.wantOut))
			}
			if got.tokensOut != nil && *got.tokensOut != *tt.wantOut {
				t.Errorf("tokensOut = %d, want %d", *got.tokensOut, *tt.wantOut)
			}
		})
	}
}

func TestExtractSessionUsageMissingFile(t *testing.T) {
	if got := extractSessionUsage(filepath.Join(t.TempDir(), "absent.jsonl")); got != (sessionUsage{}) {
		t.Errorf("missing transcript must degrade to zero usage, got %+v", got)
	}
}

// #952: the first unproductive pass quotes the transcript's first
// opencode error event; anything else keeps the plain routing.
func TestSessionLogError(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "full error event",
			content: `{"type":"error","error":{"type":"provider.no-route","message":"Model unavailable: no route to model"}}`,
			want:    "provider.no-route: Model unavailable: no route to model",
		},
		{
			name:    "first error wins over later ones",
			content: `{"type":"step_start"}` + "\nopencode: banner\n" + `{"type":"error","error":{"type":"a","message":"first"}}` + "\n" + `{"type":"error","error":{"type":"b","message":"second"}}`,
			want:    "a: first",
		},
		{
			name:    "typed without message",
			content: `{"type":"error","error":{"type":"provider.no-route"}}`,
			want:    "provider.no-route",
		},
		{
			name:    "message without type",
			content: `{"type":"error","error":{"message":"Model unavailable: no route to model"}}`,
			want:    "Model unavailable: no route to model",
		},
		{
			name:    "typed without error object",
			content: `{"type":"error"}`,
			want:    "",
		},
		{
			name:    "error object with empty fields",
			content: `{"type":"error","error":{"type":"  ","message":""}}`,
			want:    "",
		},
		{
			name:    "non-error event with an error object is not a diagnosis",
			content: `{"type":"step_finish","error":{"type":"provider.no-route","message":"no route"}}`,
			want:    "",
		},
		{
			name:    "junk and empty lines ignored",
			content: "opencode: banner\n\n   \n{\"truncated",
			want:    "",
		},
		{"empty file", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "transcript.jsonl")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := sessionLogError(path); got != tt.want {
				t.Errorf("sessionLogError = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSessionLogErrorMissingFile(t *testing.T) {
	if got := sessionLogError(filepath.Join(t.TempDir(), "absent.jsonl")); got != "" {
		t.Errorf("missing transcript must stay silent, got %q", got)
	}
}

func TestSessionRunCapturesUsageAndRequestsJSON(t *testing.T) {
	pathDir := stubPath(t)
	argsLog := filepath.Join(t.TempDir(), "args.log")
	stubBin(t, pathDir, "opencode",
		`if [ -n "$STUB_OPENCODE_ARGS_LOG" ]; then echo "$@" >> "$STUB_OPENCODE_ARGS_LOG"; fi
echo '{"type":"step_start"}'
echo 'opencode: not a json line'
echo '{"type":"step_finish","part":{"tokens":{"input":15,"output":7}}}'
exit 0`)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)

	logFile := filepath.Join(home, "session.log")
	t.Setenv("STUB_OPENCODE_ARGS_LOG", argsLog)
	code, usage, err := SessionRun(&Env{}, home, logFile, "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)\n%s", code, err, readErrLog(logFile))
	}
	if usage.tokensIn == nil || *usage.tokensIn != 15 || usage.tokensOut == nil || *usage.tokensOut != 7 {
		t.Errorf("usage = in %v out %v, want 15/7", fmtPtr(usage.tokensIn), fmtPtr(usage.tokensOut))
	}
	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("stub args log: %v", err)
	}
	if !strings.Contains(string(args), "run --format json ") {
		t.Errorf("opencode args %q missing --format json", strings.TrimSpace(string(args)))
	}
}

func TestSessionRunTimeoutKeepsPartialUsage(t *testing.T) {
	pathDir := stubPath(t)
	stubOpencode(t, pathDir)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)

	logFile := filepath.Join(home, "session.log")
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"step_finish","part":{"tokens":{"input":9,"output":4}}}`)
	t.Setenv("STUB_OPENCODE_SLEEP", "10")
	code, usage, err := SessionRun(&Env{}, home, logFile, "", "make it so", 1, nil)
	if err != nil {
		t.Fatalf("a timed-out session must not error\n%s", readErrLog(logFile))
	}
	if code != 124 {
		t.Errorf("code = %d, want the timeout 124", code)
	}
	if usage.tokensIn == nil || *usage.tokensIn != 9 || usage.tokensOut == nil || *usage.tokensOut != 4 {
		t.Errorf("partial-transcript usage = in %v out %v, want the 9/4 the steps that finished did report", fmtPtr(usage.tokensIn), fmtPtr(usage.tokensOut))
	}
}

func ptr64(n int64) *int64 { return &n }

func fmtPtr(p *int64) string {
	if p == nil {
		return "<nil>"
	}
	return strconv.FormatInt(*p, 10)
}

func readErrLog(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

const ocCloudCapture = `if [ -n "$OC_RUN_STUB_LOG" ]; then
printf 'ARGS %s\n' "$*" >> "$OC_RUN_STUB_LOG"
if [ -n "$OPENCODE_CONFIG_CONTENT" ]; then
printf 'CONFIG-MODEL %s\n' "$(printf '%s' "$OPENCODE_CONFIG_CONTENT" | jq -r .model)" >> "$OC_RUN_STUB_LOG"
else
printf 'NO-CONFIG\n' >> "$OC_RUN_STUB_LOG"
fi
fi
exit 0`

func assertStubLog(t *testing.T, capture, wantHave, wantMiss string) {
	t.Helper()
	log, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	got := string(log)
	if !strings.Contains(got, wantHave) {
		t.Fatalf("stub log missing %q:\n%s", wantHave, got)
	}
	if wantMiss != "" && strings.Contains(got, wantMiss) {
		t.Fatalf("stub log must not contain %q:\n%s", wantMiss, got)
	}
}

func TestSessionRunCloudModelCarriesGeneratedConfig(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocCloudCapture)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("OLLAMA_API_KEY", "probe")
	capture := filepath.Join(home, "stub.log")
	t.Setenv("OC_RUN_STUB_LOG", capture)

	code, _, err := SessionRun(&Env{Model: "ollama/glm-5.3-flash:cloud"}, home, filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
	assertStubLog(t, capture, "-m ollama/glm-5.3-flash --", ":cloud")
	assertStubLog(t, capture, "CONFIG-MODEL ollama/glm-5.3-flash", "NO-CONFIG")
}

func TestSessionRunCloudModelWithoutKeyPassesThrough(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocCloudCapture)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("OLLAMA_API_KEY", "")
	capture := filepath.Join(home, "stub.log")
	t.Setenv("OC_RUN_STUB_LOG", capture)

	code, _, err := SessionRun(&Env{Model: "ollama/glm-5.3-flash:cloud"}, home, filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
	assertStubLog(t, capture, "-m ollama/glm-5.3-flash:cloud --", "CONFIG-MODEL")
	assertStubLog(t, capture, "NO-CONFIG", "")
}

func TestSessionRunNonOllamaModelIgnoresKey(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocCloudCapture)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("OLLAMA_API_KEY", "probe")
	capture := filepath.Join(home, "stub.log")
	t.Setenv("OC_RUN_STUB_LOG", capture)

	code, _, err := SessionRun(&Env{Model: "anthropic/claude-x"}, home, filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
	assertStubLog(t, capture, "-m anthropic/claude-x --", "CONFIG-MODEL")
	assertStubLog(t, capture, "NO-CONFIG", "")
}

// ocProviderCapture records the argv line plus the provider-key env
// vars the launched opencode actually sees, so a provider test can
// assert the key rides the environment — and only the environment
// (#859). Key values on the ENV lines are throwaway test fakes.
const ocProviderCapture = `if [ -n "$OC_RUN_STUB_LOG" ]; then
printf 'ARGS %s\n' "$*" >> "$OC_RUN_STUB_LOG"
printf 'ENV ANTHROPIC_API_KEY=%s\n' "$ANTHROPIC_API_KEY" >> "$OC_RUN_STUB_LOG"
printf 'ENV OPENAI_API_KEY=%s\n' "$OPENAI_API_KEY" >> "$OC_RUN_STUB_LOG"
printf 'ENV QUEUE_ADVISOR=%s\n' "$QUEUE_ADVISOR" >> "$OC_RUN_STUB_LOG"
printf 'ENV QUEUE_ADVISOR_MODEL=%s\n' "$QUEUE_ADVISOR_MODEL" >> "$OC_RUN_STUB_LOG"
fi
exit 0`

// stubLine returns the exact stub-log line with the given prefix —
// per-line assertions keep env-only content (the fake key) out of
// argv/prompt checks.
func stubLine(t *testing.T, log, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(log, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	t.Fatalf("stub log has no %q line:\n%s", prefix, log)
	return ""
}

func TestSessionRunProviderInjectsKeyViaEnv(t *testing.T) {
	home := pinKeyEnv(t)
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocProviderCapture)
	capture := filepath.Join(home, "stub.log")
	t.Setenv("OC_RUN_STUB_LOG", capture)
	mustStoreKey(t, "anthropic", "sk-ant-stored-1")

	code, _, err := SessionRun(&Env{Provider: "anthropic", Model: "claude-x"}, home,
		filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
	log, err := envLog(t, "OC_RUN_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	args := stubLine(t, log, "ARGS ")
	if !strings.Contains(args, "-m anthropic/claude-x -- make it so") {
		t.Fatalf("the provider-backed launch must run -m anthropic/claude-x, got: %q", args)
	}
	if strings.Contains(args, "sk-ant-stored-1") {
		t.Fatalf("the key must never ride argv: %q", args)
	}
	if got := stubLine(t, log, "ENV ANTHROPIC_API_KEY="); got != "ENV ANTHROPIC_API_KEY=sk-ant-stored-1" {
		t.Fatalf("the store key must reach the session env under its standard var, got: %q", got)
	}
	if got := stubLine(t, log, "ENV OPENAI_API_KEY="); got != "ENV OPENAI_API_KEY=" {
		t.Fatalf("the other provider's env var must stay untouched, got: %q", got)
	}
}

func TestSessionRunProviderEnvOverridesStoredKey(t *testing.T) {
	home := pinKeyEnv(t)
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocProviderCapture)
	capture := filepath.Join(home, "stub.log")
	t.Setenv("OC_RUN_STUB_LOG", capture)
	mustStoreKey(t, "anthropic", "sk-ant-stored-1")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-env-2")

	code, _, err := SessionRun(&Env{Provider: "anthropic", Model: "claude-x"}, home,
		filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
	assertStubLog(t, capture, "ENV ANTHROPIC_API_KEY=sk-ant-env-2", "sk-ant-stored-1")
}

func TestSessionRunAdvisorNameOnlyEnv(t *testing.T) {
	t.Run("advisor name refs ride the launcher env, its stored key never does", func(t *testing.T) {
		home := pinKeyEnv(t)
		pathDir := stubPath(t)
		stubBin(t, pathDir, "opencode", ocProviderCapture)
		capture := filepath.Join(home, "stub.log")
		t.Setenv("OC_RUN_STUB_LOG", capture)
		mustStoreKey(t, "anthropic", "sk-ant-stored-1")
		// The advisor credential is deliberately present in the key
		// store: the launch must not resolve it (#1240 owns key
		// plumbing) — only the name refs cross into the env.
		mustStoreKey(t, "openai", "sk-oai-must-not-ride")

		e := &Env{Provider: "anthropic", Model: "claude-x", Advisor: "OpenAI", AdvisorModel: "  oai/gpt-5  "}
		code, _, err := SessionRun(e, home,
			filepath.Join(home, "session.log"), "", "make it so", 60, nil)
		if err != nil || code != 0 {
			t.Fatalf("SessionRun = (%d, %v)", code, err)
		}
		log, err := envLog(t, "OC_RUN_STUB_LOG")
		if err != nil {
			t.Fatal(err)
		}
		if got := stubLine(t, log, "ENV QUEUE_ADVISOR="); got != "ENV QUEUE_ADVISOR=openai" {
			t.Fatalf("the advisor name must reach the session env normalized, got: %q", got)
		}
		if got := stubLine(t, log, "ENV QUEUE_ADVISOR_MODEL="); got != "ENV QUEUE_ADVISOR_MODEL=oai/gpt-5" {
			t.Fatalf("the advisor model must reach the session env trimmed, got: %q", got)
		}
		if got := stubLine(t, log, "ENV OPENAI_API_KEY="); got != "ENV OPENAI_API_KEY=" {
			t.Fatalf("the advisor key must stay out of the session env until #1240, got: %q", got)
		}
		if strings.Contains(log, "sk-oai-must-not-ride") {
			t.Fatalf("the advisor key value must ride nowhere:\n%s", log)
		}
		if got := stubLine(t, log, "ENV ANTHROPIC_API_KEY="); got != "ENV ANTHROPIC_API_KEY=sk-ant-stored-1" {
			t.Fatalf("the worker key contract is untouched by the advisor, got: %q", got)
		}
	})

	t.Run("an unset advisor keeps the launcher env as today", func(t *testing.T) {
		home := pinKeyEnv(t)
		pathDir := stubPath(t)
		stubBin(t, pathDir, "opencode", ocProviderCapture)
		capture := filepath.Join(home, "stub.log")
		t.Setenv("OC_RUN_STUB_LOG", capture)
		t.Setenv("QUEUE_ADVISOR", "")
		t.Setenv("QUEUE_ADVISOR_MODEL", "")
		mustStoreKey(t, "anthropic", "sk-ant-stored-1")

		e := &Env{Provider: "anthropic", Model: "claude-x"}
		code, _, err := SessionRun(e, home,
			filepath.Join(home, "session.log"), "", "make it so", 60, nil)
		if err != nil || code != 0 {
			t.Fatalf("SessionRun = (%d, %v)", code, err)
		}
		log, err := envLog(t, "OC_RUN_STUB_LOG")
		if err != nil {
			t.Fatal(err)
		}
		if got := stubLine(t, log, "ENV QUEUE_ADVISOR="); got != "ENV QUEUE_ADVISOR=" {
			t.Fatalf("an unset advisor must inject no name, got: %q", got)
		}
		if got := stubLine(t, log, "ENV QUEUE_ADVISOR_MODEL="); got != "ENV QUEUE_ADVISOR_MODEL=" {
			t.Fatalf("an unset advisor must inject no model, got: %q", got)
		}
		if got := stubLine(t, log, "ENV ANTHROPIC_API_KEY="); got != "ENV ANTHROPIC_API_KEY=sk-ant-stored-1" {
			t.Fatalf("the worker env must assemble exactly as before #1239, got: %q", got)
		}
	})
}

func TestSessionRunProviderMissingKeyDiesBeforeFork(t *testing.T) {
	home := pinKeyEnv(t)
	stubPath(t)
	capture := filepath.Join(home, "stub.log")

	code, _, err := SessionRun(&Env{Provider: "anthropic", Model: "claude-x"}, home,
		filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if code != 0 || err == nil {
		t.Fatalf("a missing key must stop the launch, got (%d, %v)", code, err)
	}
	var de DieError
	if !errors.As(err, &de) {
		t.Fatalf("want a DieError, got: %v", err)
	}
	for _, want := range []string{"no anthropic key found", "ANTHROPIC_API_KEY", "factory setup"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q must name the provider and the remedy, missing %q", err.Error(), want)
		}
	}
	if _, statErr := os.Stat(capture); !os.IsNotExist(statErr) {
		t.Fatalf("nothing may fork on a missing key: %v", statErr)
	}
}

func TestSessionRunProviderInvalidKeyDiesBeforeFork(t *testing.T) {
	t.Run("set-but-blank env var", func(t *testing.T) {
		home := pinKeyEnv(t)
		stubPath(t)
		capture := filepath.Join(home, "stub.log")
		t.Setenv("ANTHROPIC_API_KEY", "   ")
		code, _, err := SessionRun(&Env{Provider: "anthropic", Model: "claude-x"}, home,
			filepath.Join(home, "session.log"), "", "make it so", 60, nil)
		if code != 0 || err == nil {
			t.Fatalf("a set-but-blank key must stop the launch, got (%d, %v)", code, err)
		}
		if !strings.Contains(err.Error(), "ANTHROPIC_API_KEY is set but not a usable anthropic key") {
			t.Fatalf("want the provider-naming die, got: %v", err)
		}
		if _, statErr := os.Stat(capture); !os.IsNotExist(statErr) {
			t.Fatalf("nothing may fork on an invalid key: %v", statErr)
		}
	})
	t.Run("malformed stored key", func(t *testing.T) {
		home := pinKeyEnv(t)
		stubPath(t)
		capture := filepath.Join(home, "stub.log")
		if err := os.MkdirAll(keysDir(t), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(keysDir(t), "anthropic"), []byte("sk-one two"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, err := SessionRun(&Env{Provider: "anthropic", Model: "claude-x"}, home,
			filepath.Join(home, "session.log"), "", "make it so", 60, nil)
		if code != 0 || err == nil {
			t.Fatalf("an invalid stored key must stop the launch, got (%d, %v)", code, err)
		}
		errText := err.Error()
		if !strings.Contains(errText, "not usable") || !strings.Contains(errText, "anthropic") {
			t.Fatalf("the die must name the provider, got: %v", err)
		}
		if strings.Contains(errText, "sk-one") {
			t.Fatalf("the die must never quote the key material, got: %v", err)
		}
		if _, statErr := os.Stat(capture); !os.IsNotExist(statErr) {
			t.Fatalf("nothing may fork on an invalid key: %v", statErr)
		}
	})
}

func TestSessionRunProviderModelVariants(t *testing.T) {
	cases := []struct {
		name    string
		model   string
		wantArg string
		wantErr []string
	}{
		{"bare model composes", "claude-x", "-m anthropic/claude-x --", nil},
		{"same prefix rides as-is", "anthropic/claude-x", "-m anthropic/claude-x --", nil},
		{"foreign prefix dies", "ollama/glm-5.3-flash:cloud", "", []string{"ollama/glm-5.3-flash:cloud", "anthropic", "different provider"}},
		{"empty model dies with the setup default suggested", "", "", []string{"anthropic is configured as the provider but no model", "claude-sonnet-4-5"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := pinKeyEnv(t)
			pathDir := stubPath(t)
			stubBin(t, pathDir, "opencode", ocProviderCapture)
			capture := filepath.Join(home, "stub.log")
			t.Setenv("OC_RUN_STUB_LOG", capture)
			mustStoreKey(t, "anthropic", "sk-ant-stored-1")

			code, _, err := SessionRun(&Env{Provider: "anthropic", Model: c.model}, home,
				filepath.Join(home, "session.log"), "", "make it so", 60, nil)
			if c.wantErr == nil {
				if err != nil || code != 0 {
					t.Fatalf("SessionRun = (%d, %v)", code, err)
				}
				assertStubLog(t, capture, c.wantArg, "")
				return
			}
			if code != 0 || err == nil {
				t.Fatalf("model %q must stop the launch, got (%d, %v)", c.model, code, err)
			}
			for _, want := range c.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q must contain %q", err.Error(), want)
				}
			}
			if _, statErr := os.Stat(capture); !os.IsNotExist(statErr) {
				t.Fatalf("nothing may fork on a misaligned model: %v", statErr)
			}
		})
	}
}

func TestSessionRunProviderOpenaiComposesAndInjects(t *testing.T) {
	home := pinKeyEnv(t)
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocProviderCapture)
	capture := filepath.Join(home, "stub.log")
	t.Setenv("OC_RUN_STUB_LOG", capture)
	mustStoreKey(t, "openai", "sk-openai-stored-9")

	code, _, err := SessionRun(&Env{Provider: "openai", Model: "gpt-5"}, home,
		filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
	log, err := envLog(t, "OC_RUN_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if args := stubLine(t, log, "ARGS "); !strings.Contains(args, "-m openai/gpt-5 --") {
		t.Fatalf("want -m openai/gpt-5, got: %q", args)
	}
	if got := stubLine(t, log, "ENV OPENAI_API_KEY="); got != "ENV OPENAI_API_KEY=sk-openai-stored-9" {
		t.Fatalf("the openai key must ride OPENAI_API_KEY, got: %q", got)
	}
	if got := stubLine(t, log, "ENV ANTHROPIC_API_KEY="); got != "ENV ANTHROPIC_API_KEY=" {
		t.Fatalf("the other provider's env var must stay untouched, got: %q", got)
	}
}

func TestSessionRunNoProviderKeepsEnvUntouched(t *testing.T) {
	home := pinKeyEnv(t)
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", ocProviderCapture)
	capture := filepath.Join(home, "stub.log")
	t.Setenv("OC_RUN_STUB_LOG", capture)
	// a key in the parent env must reach opencode only through plain
	// inheritance — the launch itself injects nothing
	t.Setenv("ANTHROPIC_API_KEY", "sk-parent-inherited")

	code, _, err := SessionRun(&Env{Model: "anthropic/claude-x"}, home,
		filepath.Join(home, "session.log"), "", "make it so", 60, nil)
	if err != nil || code != 0 {
		t.Fatalf("SessionRun = (%d, %v)", code, err)
	}
	log, err := envLog(t, "OC_RUN_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if got := stubLine(t, log, "ENV ANTHROPIC_API_KEY="); got != "ENV ANTHROPIC_API_KEY=sk-parent-inherited" {
		t.Fatalf("no-provider launch must leave the env to plain inheritance, got: %q", got)
	}
}

func TestSessionStreamTargets(t *testing.T) {
	var progress bytes.Buffer
	if sessionStream(&Env{}, 1) != nil {
		t.Error("plain run must not stream")
	}
	if sessionStream(&Env{Verbose: true}, 2) != nil {
		t.Error("a pass with more than one session must not stream")
	}
	if sessionStream(&Env{Verbose: true, Progress: &progress}, 1) != &progress {
		t.Error("capture-mode verbose single-session run must stream to the progress writer")
	}
	if sessionStream(&Env{Verbose: true}, 1) != os.Stdout {
		t.Error("live verbose single-session run must stream to stdout")
	}
}

func TestRunVerboseTrace(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	e.Verbose = true
	var progress bytes.Buffer
	e.Progress = &progress
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	for _, frag := range []string{
		"queue: run pass: housekeeping — rebase the open queue PRs",
		"queue: run pass: housekeeping — reap stale claims",
		"queue: run pass: housekeeping — prune orphan worktrees",
		"queue: run pass: housekeeping — prune orphan sandbox fences",
		"queue: run pass: housekeeping — check the open queue PRs for human review input",
	} {
		if !containsWholeLine(out, frag) {
			t.Fatalf("verbose trace missing %q:\n%s", frag, out)
		}
	}
	if !containsFragment(out, "queue: run pass: issue #42 claimed — slot 0 · worktree ") {
		t.Fatalf("verbose trace missing the claim-line fragment %q (the line ends with the run-specific worktree path), got:\n%s", "queue: run pass: issue #42 claimed — slot 0 · worktree ", out)
	}
}

func TestRunVerboseStreamsSingleSession(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	e.Verbose = true
	var progress bytes.Buffer
	e.Progress = &progress
	t.Setenv("STUB_OPENCODE_ECHO", "live: compiling issue 42")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(progress.String(), "live: compiling issue 42") {
		t.Fatalf("the live stream must carry the session echo, progress:\n%s", progress.String())
	}
	if strings.Contains(out, "live: compiling issue 42") {
		t.Fatalf("the streamed echo must not join the pass report:\n%s", out)
	}
	logFile := newestLogInDir(e, "42")
	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "live: compiling issue 42") {
		t.Errorf("the session log must still keep the full transcript (%s):\n%s", logFile, raw)
	}
}

func TestRunVerboseKeepsParallelSessionsUnstreamed(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	t.Setenv("QUEUE_MAX_PARALLEL", "3")
	e := drainEnv(t, pathDir)
	e.Verbose = true
	var progress bytes.Buffer
	e.Progress = &progress
	t.Setenv("STUB_OPENCODE_ECHO", "two sessions, one stream — never")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if strings.Contains(progress.String(), "two sessions, one stream — never") {
		t.Fatalf("parallel sessions must not stream:\n%s", progress.String())
	}
	for _, n := range []string{"42", "43"} {
		want := "queue: run pass: issue #" + n + " claimed — slot "
		if !containsFragment(out, want) {
			t.Fatalf("verbose claim lines must stay in a parallel pass, want fragment %q, got:\n%s", want, out)
		}
	}
}

func TestRunTargetedStreams(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", ""))
	e := drainEnv(t, pathDir)
	var live bytes.Buffer
	e.Progress = &live
	t.Setenv("STUB_OPENCODE_ECHO", "live: compiling issue 42")
	out, err := RunTargeted(e, []string{"42"})
	if err != nil {
		t.Fatalf("RunTargeted: %v\n%s", err, out)
	}
	if !containsWholeLine(live.String(), "queue: draining issue #42") {
		t.Fatalf("want the live stream to carry the drain line, got:\n%s", live.String())
	}
	if !containsFragment(live.String(), "queue: agent session for #42 — log: ") {
		t.Fatalf("want the session-line fragment, got:\n%s", live.String())
	}
	if !containsWholeLine(live.String(), "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want the live stream to carry the done line, got:\n%s", live.String())
	}
	if !strings.Contains(live.String(), "live: compiling issue 42") {
		t.Fatalf("a targeted run must stream the session even without --verbose, got:\n%s", live.String())
	}
	if strings.Contains(out, "live: compiling issue 42") {
		t.Fatalf("the returned report must not buffer the session chatter:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue comment 42") || !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want issue #42 claimed, gh log:\n%s", ghLog)
	}
	for _, frag := range []string{
		"Queue drainer picked this up",
		"Claim context:",
		"Queue drainer: done — " + drainPRURL,
		"Claim state at exit",
		"commits since base: none",
	} {
		if !strings.Contains(ghLog, frag) {
			t.Fatalf("gh log missing %q:\n%s", frag, ghLog)
		}
	}
	if !strings.Contains(ghLog, "issue artifact") {
		t.Fatalf("want the session log uploaded, gh log:\n%s", ghLog)
	}
}

func TestRunTargetedArgErrorsBeforePrereqs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	want := "run: expected one issue number\nusage: factory run [<issue>]"
	for _, args := range [][]string{nil, {"abc"}, {"42", "43"}} {
		out, err := RunTargeted(&Env{}, args)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}

func TestRunTargetedRefusesClosed(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("CLOSED", ""))
	e := drainEnv(t, pathDir)
	out, err := RunTargeted(e, []string{"42"})
	want := "run: issue #42 is CLOSED — only an open issue can be run"
	if err == nil || err.Error() != want {
		t.Fatalf("want die %q, got err %v out:\n%s", want, err, out)
	}
	if strings.Contains(out, "draining issue #42") {
		t.Fatalf("a closed issue must be refused before the pass starts:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue comment 42") || strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("a refused issue must stay untouched, gh log:\n%s", ghLog)
	}
}

func TestRunTargetedRefusesWorkingLabel(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", `{"name":"agent-working"}`))
	e := drainEnv(t, pathDir)
	out, err := RunTargeted(e, []string{"42"})
	want := "run: issue #42 is labeled agent-working — a live child is working it"
	if err == nil || err.Error() != want {
		t.Fatalf("want die %q, got err %v out:\n%s", want, err, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue comment 42") || strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("an issue with a live child must stay untouched, gh log:\n%s", ghLog)
	}
}

func TestRunTargetedBlocksEmptyBody(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", `{"title":"Drain the queue","state":"OPEN","body":"","labels":[]}`)
	e := drainEnv(t, pathDir)
	out, err := RunTargeted(e, []string{"42"})
	want := "run: issue #42 has an empty body — it is blocked for a human"
	if err == nil || err.Error() != want {
		t.Fatalf("want die %q, got err %v out:\n%s", want, err, out)
	}
	if !containsWholeLine(out, "queue: issue #42: body is empty — blocking for a human") {
		t.Fatalf("want the blocking note, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue comment 42") || !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("an empty-body issue must be blocked for a human, gh log:\n%s", ghLog)
	}
}

func TestRunTargetedNoFreeSlotDies(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", ""))
	e := drainEnv(t, pathDir)
	if err := os.MkdirAll(filepath.Dir(e.SlotLockPath(0)), 0o755); err != nil {
		t.Fatal(err)
	}
	// The pool is the whole maxParallel now: the targeted run dies only
	// once every drain slot is held.
	holdSlotLock(t, e, 0)
	holdSlotLock(t, e, 1)
	out, err := RunTargeted(e, []string{"42"})
	want := "run: no free slot — another session holds the pool; retry once it finishes"
	if err == nil || err.Error() != want {
		t.Fatalf("want die %q, got err %v out:\n%s", want, err, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue comment 42") || strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("no session may start without a slot, gh log:\n%s", ghLog)
	}
}

func TestRunTargetedRunsUnderBusyLock(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", ""))
	e := drainEnv(t, pathDir)
	e.Verbose = true
	held, err := acquireDrainLock(e)
	if err != nil || held == nil {
		t.Fatalf("could not take the drain lock for the fixture: %v %v", err, held)
	}
	defer held.Close()
	out, err := RunTargeted(e, []string{"42"})
	if err != nil {
		t.Fatalf("an explicit run proceeds while a drain pass holds the lock: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want the targeted run to proceed under a busy lock, got:\n%s", out)
	}
	if strings.Contains(out, "housekeeping") {
		t.Fatalf("the targeted run must leave the housekeeping to the next pass, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue comment 42") {
		t.Fatalf("want issue #42 claimed, gh log:\n%s", ghLog)
	}
}

// --- docker sandbox mode (QUEUE_SANDBOX=docker, #613) ----------------------
//
// Fork-level contract tests against a recording script stub: identical
// transcript naming, stamp parse, env contract, exit-code relay and
// prompt plumbing as the host path — plus real-script dry-run/real
// runs against a docker stub so the suite never needs Docker.

const dockerStubScriptBody = `{
echo "argv $1"
echo "argv $2"
echo "argv $3"
echo "argv $4"
echo "prompt $(cat "$3")"
echo "env stamp=${QUEUE_DOCKER_STAMP-}"
echo "env logname=${QUEUE_DOCKER_LOG_NAME-}"
echo "env logdir=${QUEUE_LOG_DIR-}"
echo "env worktree=${QUEUE_WORKTREE_DIR-}"
echo "env repo=${QUEUE_REPO-}"
echo "env repodir=${QUEUE_REPO_DIR-}"
echo "env secs=${QUEUE_TIMEOUT_SECONDS-}"
echo "env model=${QUEUE_MODEL-}"
echo "env provider=${QUEUE_PROVIDER-}"
echo "env key=${ANTHROPIC_API_KEY-}/${OPENAI_API_KEY-}"
echo "env advisor=${QUEUE_ADVISOR-}"
echo "env advisor_model=${QUEUE_ADVISOR_MODEL-}"
echo "env runtime=${QUEUE_DOCKER_RUNTIME-}"
} >> "$STUB_DOCKER_SESSION_LOG"
sleep "${STUB_DOCKER_SLEEP:-0}"
exit "${STUB_DOCKER_EXIT:-0}"`

func dockerStubScript(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "stub-session-run.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+dockerStubScriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func dockerEnv(t *testing.T, base string) *Env {
	t.Helper()
	return &Env{
		Sandbox:     "docker",
		Repo:        "mlhamel/factory",
		RepoDir:     base,
		WorktreeDir: filepath.Join(base, "worktrees"),
	}
}

func TestSessionRunDockerRejectsUnstampedLogName(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))

	code, _, err := SessionRun(dockerEnv(t, home), home, filepath.Join(home, "session.log"), "", "hi", 61, nil)
	if code != 0 || err == nil {
		t.Fatalf("session.log must fail the docker naming contract, got (%d, %v)", code, err)
	}
	var de DieError
	if !errors.As(err, &de) {
		t.Fatalf("want a DieError, got: %v", err)
	}
	if !strings.Contains(err.Error(), `requires a transcript named issue-<n>-<dashed-stamp>`) {
		t.Fatalf("want the naming-contract hint, got: %q", err.Error())
	}
	if _, statErr := os.Stat(home + "/stub.log"); !os.IsNotExist(statErr) {
		t.Fatalf("the script must never fork against a non-conformant transcript: %v", statErr)
	}
}

func TestSessionRunDockerPassesContractToScript(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
	t.Setenv("STUB_DOCKER_EXIT", "7")

	e := dockerEnv(t, home)
	// the review kind rides in the log basename; the Go side parses n +
	// stamp from it and hands the full name back to the script
	logFile := filepath.Join(home, "issue-42-20261210-114905-review.log")
	code, usage, err := SessionRun(e, home, logFile, "", "make it so", 61, nil)
	if err != nil || code != 7 {
		t.Fatalf("the script's exit code must relay verbatim, got (%d, %v)", code, err)
	}
	if usage != (sessionUsage{}) {
		t.Fatalf("the stub writes no transcript, want zero usage, got %+v", usage)
	}
	log, logErr := envLog(t, "STUB_DOCKER_SESSION_LOG")
	if logErr != nil {
		t.Fatal(logErr)
	}
	for _, want := range []string{
		"argv 42",
		"argv --prompt-file",
		"env stamp=20261210-114905",
		"env logname=issue-42-20261210-114905-review.log",
		"env logdir=" + home,
		"env worktree=" + home + "/worktrees",
		"env repo=mlhamel/factory",
		"env repodir=" + home,
		"env secs=61",
		"prompt make it so",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %q in the script contract:\n%s", want, log)
		}
	}
	// the stub echoes the whole prompt file: the content must appear
	// exactly once, never concatenated to itself
	if got := strings.Count(log, "make it so"); got != 1 {
		t.Fatalf("the prompt must be written to the temp file exactly once, got %d copies:\n%s", got, log)
	}
	if strings.Contains(log, "argv --dry-run") {
		t.Fatalf("no --dry-run flag may leak into a real run:\n%s", log)
	}
	if !strings.Contains(log, "env model=\n") {
		t.Fatalf("no model may pass while e.Model is empty:\n%s", log)
	}
	// the prompt rides a 0600 temp file that must not outlive the run:
	// pull the path back out of the recorded argv
	lines := strings.Split(strings.TrimSpace(log), "\n")
	promptPath := strings.TrimPrefix(lines[2], "argv ")
	if _, statErr := os.Stat(promptPath); !os.IsNotExist(statErr) {
		t.Fatalf("the prompt temp file must be removed after the run: %v", statErr)
	}
}

func TestSessionRunDockerForwardsDryRunFlag(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
	t.Setenv("QUEUE_DOCKER_DRY_RUN", "1")

	logFile := filepath.Join(home, "issue-42-20261210-114905.log")
	code, _, err := SessionRun(dockerEnv(t, home), home, logFile, "", "make it so", 61, nil)
	if err != nil || code != 0 {
		t.Fatalf("a dry-run stub exits 0, got (%d, %v)", code, err)
	}
	log, logErr := envLog(t, "STUB_DOCKER_SESSION_LOG")
	if logErr != nil {
		t.Fatal(logErr)
	}
	if !strings.Contains(log, "argv --dry-run") {
		t.Fatalf("QUEUE_DOCKER_DRY_RUN must forward --dry-run:\n%s", log)
	}
}

func TestSessionRunDockerModelKnobRawAndResolved(t *testing.T) {
	for _, tc := range []struct {
		name      string
		apiKey    string
		wantModel string
	}{
		{"no-ollama-key-passes-raw", "", "ollama/glm-5.3-flash:cloud"},
		{"ollama-key-resolves-cloud-suffix", "fixture-key", "ollama/glm-5.3-flash"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPath(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			pinXdgEmpty(t)
			t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
			t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
			t.Setenv("OLLAMA_API_KEY", tc.apiKey)
			e := dockerEnv(t, home)
			e.Model = "ollama/glm-5.3-flash:cloud"

			logFile := filepath.Join(home, "issue-42-20261210-114905.log")
			code, _, err := SessionRun(e, home, logFile, "", "make it so", 61, nil)
			if err != nil || code != 0 {
				t.Fatalf("want exit 0, got (%d, %v)", code, err)
			}
			log, logErr := envLog(t, "STUB_DOCKER_SESSION_LOG")
			if logErr != nil {
				t.Fatal(logErr)
			}
			want := fmt.Sprintf("env model=%s\n", tc.wantModel)
			if !strings.Contains(log, want) {
				t.Fatalf("want %q on QUEUE_MODEL, got:\n%s", want, log)
			}
		})
	}
}

func TestSessionRunDockerProviderPassesContractToLauncher(t *testing.T) {
	cases := []struct {
		name     string
		envKey   string
		storeKey string
		wantKey  string
		wantMiss string
	}{
		{"stored key rides the launcher env", "", "sk-ant-launch-1", "sk-ant-launch-1", ""},
		{"env override wins", "sk-ant-launch-env-2", "sk-ant-launch-1", "sk-ant-launch-env-2", "sk-ant-launch-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := pinKeyEnv(t)
			stubPath(t)
			capture := filepath.Join(home, "stub.log")
			t.Setenv("STUB_DOCKER_SESSION_LOG", capture)
			t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
			mustStoreKey(t, "anthropic", c.storeKey)
			if c.envKey != "" {
				t.Setenv("ANTHROPIC_API_KEY", c.envKey)
			}

			e := dockerEnv(t, home)
			e.Provider = "anthropic"
			e.Model = "claude-x"
			code, _, err := SessionRun(e, home,
				filepath.Join(home, "issue-42-20261210-114905.log"), "", "make it so", 61, nil)
			if err != nil || code != 0 {
				t.Fatalf("SessionRun = (%d, %v)", code, err)
			}
			log, err := envLog(t, "STUB_DOCKER_SESSION_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if got := stubLine(t, log, "env model="); got != "env model=anthropic/claude-x" {
				t.Fatalf("the launcher must receive the composed model on QUEUE_MODEL, got: %q", got)
			}
			if got := stubLine(t, log, "env provider="); got != "env provider=anthropic" {
				t.Fatalf("the launcher must receive the provider name, got: %q", got)
			}
			if got := stubLine(t, log, "env key="); got != "env key="+c.wantKey+"/" {
				t.Fatalf("the launcher env must carry the key under its standard var, got: %q", got)
			}
			for _, line := range strings.Split(log, "\n") {
				if (strings.HasPrefix(line, "argv ") || strings.HasPrefix(line, "prompt ")) &&
					strings.Contains(line, "sk-ant-launch") {
					t.Fatalf("the key must ride the launcher env only, never argv or prompt: %q", line)
				}
			}
			if c.wantMiss != "" && strings.Contains(log, c.wantMiss) {
				t.Fatalf("the losing key layer must not leak anywhere:\n%s", log)
			}
		})
	}
}

func TestSessionRunDockerProviderMissingKeyDiesBeforeFork(t *testing.T) {
	home := pinKeyEnv(t)
	stubPath(t)
	capture := filepath.Join(home, "stub.log")
	t.Setenv("STUB_DOCKER_SESSION_LOG", capture)
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))

	e := dockerEnv(t, home)
	e.Provider = "anthropic"
	e.Model = "claude-x"
	code, _, err := SessionRun(e, home,
		filepath.Join(home, "issue-42-20261210-114905.log"), "", "make it so", 61, nil)
	if code != 0 || err == nil {
		t.Fatalf("a missing key must stop the launch, got (%d, %v)", code, err)
	}
	if !strings.Contains(err.Error(), "no anthropic key found") || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("the die must name the provider and the remedy, got: %v", err)
	}
	if _, statErr := os.Stat(capture); !os.IsNotExist(statErr) {
		t.Fatalf("nothing may fork on a missing key: %v", statErr)
	}
}

func TestSessionRunDockerAdvisorNameOnlyEnv(t *testing.T) {
	t.Run("advisor name refs ride the launcher env, its stored key never does", func(t *testing.T) {
		home := pinKeyEnv(t)
		stubPath(t)
		capture := filepath.Join(home, "stub.log")
		t.Setenv("STUB_DOCKER_SESSION_LOG", capture)
		t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
		mustStoreKey(t, "anthropic", "sk-ant-launch-1")
		mustStoreKey(t, "openai", "sk-oai-must-not-ride")

		e := dockerEnv(t, home)
		e.Provider = "anthropic"
		e.Model = "claude-x"
		e.Advisor = "OpenAI"
		e.AdvisorModel = "  oai/gpt-5  "
		code, _, err := SessionRun(e, home,
			filepath.Join(home, "issue-42-20261210-114905.log"), "", "make it so", 61, nil)
		if err != nil || code != 0 {
			t.Fatalf("SessionRun = (%d, %v)", code, err)
		}
		log, err := envLog(t, "STUB_DOCKER_SESSION_LOG")
		if err != nil {
			t.Fatal(err)
		}
		if got := stubLine(t, log, "env advisor="); got != "env advisor=openai" {
			t.Fatalf("the launcher must receive the normalized advisor name, got: %q", got)
		}
		if got := stubLine(t, log, "env advisor_model="); got != "env advisor_model=oai/gpt-5" {
			t.Fatalf("the launcher must receive the trimmed advisor model, got: %q", got)
		}
		if got := stubLine(t, log, "env key="); got != "env key=sk-ant-launch-1/" {
			t.Fatalf("the launcher env must carry only the worker key, got: %q", got)
		}
		if strings.Contains(log, "sk-oai-must-not-ride") {
			t.Fatalf("the advisor key value must ride nowhere until #1240:\n%s", log)
		}
	})

	t.Run("an unset advisor keeps the script env as today", func(t *testing.T) {
		home := pinKeyEnv(t)
		stubPath(t)
		capture := filepath.Join(home, "stub.log")
		t.Setenv("STUB_DOCKER_SESSION_LOG", capture)
		t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
		t.Setenv("QUEUE_ADVISOR", "")
		t.Setenv("QUEUE_ADVISOR_MODEL", "")
		mustStoreKey(t, "anthropic", "sk-ant-launch-1")

		e := dockerEnv(t, home)
		e.Provider = "anthropic"
		e.Model = "claude-x"
		code, _, err := SessionRun(e, home,
			filepath.Join(home, "issue-42-20261210-114905.log"), "", "make it so", 61, nil)
		if err != nil || code != 0 {
			t.Fatalf("SessionRun = (%d, %v)", code, err)
		}
		log, err := envLog(t, "STUB_DOCKER_SESSION_LOG")
		if err != nil {
			t.Fatal(err)
		}
		if got := stubLine(t, log, "env advisor="); got != "env advisor=" {
			t.Fatalf("an unset advisor must inject no name, got: %q", got)
		}
		if got := stubLine(t, log, "env advisor_model="); got != "env advisor_model=" {
			t.Fatalf("an unset advisor must inject no model, got: %q", got)
		}
		if got := stubLine(t, log, "env key="); got != "env key=sk-ant-launch-1/" {
			t.Fatalf("the worker env must assemble exactly as before #1239, got: %q", got)
		}
	})
}

func TestSessionRunDockerDieOnBadScripts(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	e := dockerEnv(t, home)
	logFile := filepath.Join(home, "issue-42-20261210-114905.log")

	t.Setenv("QUEUE_DOCKER_SCRIPT", "/fixtures-613-no-such-dir/session-run.sh")
	_, _, err := SessionRun(e, home, logFile, "", "hi", 61, nil)
	if err == nil || !strings.Contains(err.Error(), "missing or not executable") {
		t.Fatalf("an absent override script must die at entry, got: %v", err)
	}
	if _, statErr := os.Stat(home + "/stub.log"); !os.IsNotExist(statErr) {
		t.Fatalf("nothing may fork on a bad script: %v", statErr)
	}

	nonExec := filepath.Join(home, "non-exec.sh")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUEUE_DOCKER_SCRIPT", nonExec)
	_, _, err = SessionRun(e, home, logFile, "", "hi", 61, nil)
	if err == nil || !strings.Contains(err.Error(), "missing or not executable") {
		t.Fatalf("a non-executable override script must die at entry, got: %v", err)
	}

	// default resolution walks <RepoDir>/docker/session-run.sh: absent
	// there, the die names the default, and nothing forks
	t.Setenv("QUEUE_DOCKER_SCRIPT", "")
	_, _, err = SessionRun(e, home, logFile, "", "hi", 61, nil)
	if err == nil || !strings.Contains(err.Error(),
		"requires an executable "+filepath.Join(home, "docker", "session-run.sh")) {
		t.Fatalf("a missing default script must die naming the default, got: %v", err)
	}
	if _, statErr := os.Stat(home + "/stub.log"); !os.IsNotExist(statErr) {
		t.Fatalf("nothing may fork on a missing default script: %v", statErr)
	}
}

func TestSessionRunDockerInvalidSandboxDiesBeforeFork(t *testing.T) {
	pathDir := stubPath(t)
	stubOpencode(t, pathDir)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(home, "opencode.log"))

	e := dockerEnv(t, home)
	e.Sandbox = "podman"
	code, _, err := SessionRun(e, home, filepath.Join(home, "issue-42-20261210-114905.log"), "", "hi", 61, nil)
	if code != 0 || err == nil {
		t.Fatalf("an unknown sandbox must die at entry, got (%d, %v)", code, err)
	}
	if !strings.Contains(err.Error(), `QUEUE_SANDBOX="podman" is not supported`) {
		t.Fatalf("want the unsupported-knob die, got: %v", err)
	}
	if _, statErr := os.Stat(home + "/stub.log"); !os.IsNotExist(statErr) {
		t.Fatalf("no script may fork on a bad knob: %v", statErr)
	}
	if _, statErr := os.Stat(home + "/opencode.log"); !os.IsNotExist(statErr) {
		t.Fatalf("the host path must never fork on a docker-mode knob, opencode ran: %v", statErr)
	}
}

func TestSessionRunDockerRelaysTimeoutAs124(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
	// the stub sleeps past the drainer ctx — stubPath symlinks the real
	// sleep, STUB_DOCKER_SLEEP drives it
	t.Setenv("STUB_DOCKER_SLEEP", "3")

	code, _, err := SessionRun(dockerEnv(t, home), home,
		filepath.Join(home, "issue-42-20261210-114905.log"), "", "hi", 1, nil)
	if err != nil {
		t.Fatalf("a timeout is an exit code, not an error: %v", err)
	}
	if code != 124 {
		t.Fatalf("the drainer timeout must surface as 124 like the host path, got %d", code)
	}
}

func TestSessionRunDockerAppendsNonExitFailureToTranscript(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	// a script whose interpreter does not exist gives exec a non-exit
	// error: the failure must land on the transcript for the upstream
	// tail -n 20, not vanish
	broken := filepath.Join(home, "broken-session-run.sh")
	if err := os.WriteFile(broken, []byte("#/opencode-no-such-interpreter-613/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", broken)

	code, _, err := SessionRun(dockerEnv(t, home), home,
		filepath.Join(home, "issue-42-20261210-114905.log"), "", "hi", 61, nil)
	if err != nil {
		t.Fatalf("an exec failure relays as an exit code, not an error: %v", err)
	}
	if code != 127 {
		t.Fatalf("want the exec-failure exit code 127, got %d", code)
	}
	data, readErr := os.ReadFile(filepath.Join(home, "issue-42-20261210-114905.log"))
	if readErr != nil || !strings.Contains(string(data), "docker session: failed to run command") {
		t.Fatalf("the transcript must carry the fork failure (read %v):\n%s", readErr, data)
	}
}

// #1074: a launcher that dies before docker run — a failed fence
// network create, rc 3 with an empty transcript — leaves its own
// stdout/stderr as the only evidence. Even with no stream tailing the
// child, the tee sidecar must catch that output next to the log, while
// the transcript .log itself stays absent (pure --format json only, for
// extractSessionUsage).
func TestSessionRunDockerTeesLauncherStreamToSidecar(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	dying := filepath.Join(home, "dying-session-run.sh")
	if err := os.WriteFile(dying, []byte("#!/bin/sh\necho 'network create failed' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dying)

	logFile := filepath.Join(home, "issue-42-20261210-114905.log")
	code, _, err := SessionRun(dockerEnv(t, home), home, logFile, "", "hi", 61, nil)
	if err != nil || code != 3 {
		t.Fatalf("want the launcher's rc 3 to relay verbatim, got (%d, %v)", code, err)
	}
	sidecar, readErr := os.ReadFile(logFile + ".diag.sh")
	if readErr != nil || !strings.Contains(string(sidecar), "network create failed") {
		t.Fatalf("the launcher output must tee to the .diag.sh sidecar (read %v):\n%s", readErr, sidecar)
	}
	if _, statErr := os.Stat(logFile); !os.IsNotExist(statErr) {
		t.Fatalf("a pre-docker-run death must leave the transcript absent — the .log stays pure --format json: %v", statErr)
	}
}

func TestClaimDrainTasksDiesOnUnsupportedSandbox(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	e.Sandbox = "podman"

	tasks, err := claimDrainTasks(e, "mlhamel/factory", func(string) {})
	if err == nil || len(tasks) != 0 {
		t.Fatalf("a claim pass with a bad sandbox must die before claiming, got (%d tasks, %v)", len(tasks), err)
	}
	var de DieError
	if !errors.As(err, &de) || !strings.Contains(err.Error(), `QUEUE_SANDBOX="podman" is not supported`) {
		t.Fatalf("want the unsupported-knob die at claim time, got: %v", err)
	}
}

func TestPrepareLaunchDiesOnUnsupportedSandbox(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	e.Sandbox = "podman"

	_, out, err := prepareLaunch(e, "mlhamel/factory", "42", "review", func(head, closing string) string { return "" }, nil, os.Getenv("HOME"))
	if err == nil {
		t.Fatalf("a signal launch with a bad sandbox must die before the watermark, got out %q", out)
	}
	if len([]rune(out+"")) > 0 && strings.Contains(out, "issue comment") {
		t.Fatalf("no launch side effects may run on a bad knob, got out:\n%s", out)
	}
	var de DieError
	if !errors.As(err, &de) || !strings.Contains(err.Error(), `QUEUE_SANDBOX="podman" is not supported`) {
		t.Fatalf("want the unsupported-knob die at launch time, got: %v", err)
	}
}

// dockerRealSetup stages the REAL docker/session-run.sh (the repo's
// working-tree copy, reachable via the package dir the test binary runs
// in) against a recording docker stub — the fork-level contract without
// a Docker daemon. The fixture repo satisfies the script's prereqs: a
// .git checkout, a 0600 key file passed as GITHUB_APP_KEY_FILE, and an
// executable gh-app-token stub that sits in the checkout only to prove
// the script ignores it (#891 — the container bakes its own helper;
// the run tests assert the stub stays uninvoked). The staged layout
// mirrors production (#644): the script under <base>/docker/,
// versions.env at the fixture repo root, so the script's derived default
// image tag resolves the same relative pin.
func dockerRealSetup(t *testing.T) (*Env, string, string, string) {
	t.Helper()
	pathDir := stubPath(t)
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+"/usr/bin")
	home := t.TempDir()
	t.Setenv("HOME", home)
	runDir := filepath.Join(home, "xdg-run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	base := filepath.Dir(pathDir)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(base, "docker-stub.log"))

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(wd, "..", "..", "docker", "session-run.sh"))
	if err != nil {
		t.Skipf("the repo docker/session-run.sh is not reachable from the test tree: %v", err)
	}
	// Mirrored stage (#644, #1097): the script under <base>/docker/ with
	// versions.env right above it, the same relative layout production
	// runs. Both pins are fixture sentinels, not the repo's values — a run
	// line carrying factory-queue-factory:9.9.9 (image tag) and
	// -e MODEL=ollama/fixture-model:9.9.9 (model default, #1097) proves
	// each was derived from THIS staged file, never by ambient coincidence.
	script := filepath.Join(base, "docker", "real-session-run.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, data, 0o755); err != nil {
		t.Fatal(err)
	}
	pin := `export OPENCODE_VERSION="9.9.9"` + "\n" +
		`export MODEL_DEFAULT="ollama/fixture-model:9.9.9"` + "\n"
	if err := os.WriteFile(filepath.Join(base, "versions.env"), []byte(pin), 0o644); err != nil {
		t.Fatal(err)
	}
	// #945: the real script fails closed (exit 3) when the staged repo
	// vendors no opencode config, so this fixture ships one at the non-dot
	// path — same content as the shell suite's session_run_fix_repo
	// (test/shell/cases/29-docker-session-run-dry-run-mints-no-real-token.sh),
	// ollama localhost:11434 baseURL included, which the bridge derivation
	// must sed-rewrite to host.docker.internal.
	cfgJSON := `{
  "$schema": "https://opencode.ai/config.json",
  "model": "ollama/glm-5.3-flash:cloud",
  "provider": {
    "ollama": {
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "baseURL": "http://localhost:11434/v1"
      }
    }
  }
}` + "\n"
	if err := os.MkdirAll(filepath.Join(base, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "opencode", "opencode.json"), []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUEUE_DOCKER_SCRIPT", script)
	// These cases stage the bridge contract of the real script (--network
	// bridge); the fence default needs a docker stub that answers network
	// inspect with a bindable gateway, which lives in the shell suite
	// (test/shell/run.sh docker-session-run-fence-* cases)
	t.Setenv("QUEUE_DOCKER_NETWORK", "bridge")
	if out, err := exec.Command("/usr/bin/git", "init", base).CombinedOutput(); err != nil {
		t.Fatalf("git init fixture: %v\n%s", err, out)
	}
	bin := filepath.Join(base, "opencode", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stubBin(t, bin, "gh-app-token",
		`echo "ghapp $*" >> "$STUB_DOCKER_SESSION_LOG"`+"\n"+`echo "fixture-gh-app-token-0123456789"`)
	stubBin(t, pathDir, "docker",
		`{ printf 'docker'; for a in "$@"; do printf ' %s' "$a"; done; } >> "$STUB_DOCKER_SESSION_LOG"`+"\n"+`exit "${STUB_DOCKER_EXIT:-0}"`)
	keyFile := filepath.Join(home, "github-app.pem")
	if err := os.WriteFile(keyFile, []byte("fixture key body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", keyFile)
	t.Setenv("QUEUE_GH_APP_ID", "fixture-app-id-613")

	return &Env{
		Sandbox:     "docker",
		Repo:        "mlhamel/factory",
		RepoDir:     base,
		WorktreeDir: filepath.Join(base, "worktrees"),
	}, base, keyFile, runDir
}

func dockerStubLog(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("STUB_DOCKER_SESSION_LOG"))
	if err != nil {
		t.Fatalf("nothing invoked the docker/token stubs: %v", err)
	}
	return string(data)
}

// dockerTokens collects the argv the docker stub recorded — one
// `docker <args>` line per session run, whitespace-split. The raw line
// carries the un-%q'd docker_args, so exact-argument assertions belong
// here on tokens, not on the log string.
func dockerTokens(t *testing.T) []string {
	t.Helper()
	var tokens []string
	for _, rec := range strings.Split(dockerStubLog(t), "\n") {
		if strings.HasPrefix(rec, "docker ") {
			tokens = append(tokens, strings.Fields(rec)...)
		}
	}
	if tokens == nil {
		t.Fatalf("no docker invocation recorded:\n%s", dockerStubLog(t))
	}
	return tokens
}

func checkTokens(t *testing.T, tokens []string, want []string) {
	t.Helper()
	for _, w := range want {
		found := false
		for _, tok := range tokens {
			if tok == w {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing token %q in the docker args:\n%v", w, tokens)
		}
	}
}

func TestSessionRunDockerRealScriptDryRun(t *testing.T) {
	e, base, keyFile, runDir := dockerRealSetup(t)
	t.Setenv("QUEUE_DOCKER_DRY_RUN", "1")

	var out bytes.Buffer
	logFile := filepath.Join(base, "logs", "issue-42-20261210-114905.log")
	code, usage, err := SessionRun(e, base, logFile, "", "the docker dry prompt!!", 61, &out)
	if err != nil || code != 0 {
		t.Fatalf("a dry run against the real script exits 0, got (%d, %v)\n%s", code, err, out.String())
	}
	if usage != (sessionUsage{}) {
		t.Fatalf("a dry-run transcript stays empty, got %+v", usage)
	}
	got := out.String()
	for _, want := range []string{
		// the inner command prints bash %q-quoted in the $'...'
		// ANSI-C form: control characters escape (newline → \n),
		// plain bytes stay raw, so spaced phrases match verbatim
		"bash -c: $'if token=\"$(/usr/local/bin/gh-app-token token --repo \"${REPO_SLUG}\"",
		"then\\n  export GH_TOKEN=\"$token\"",
		"exec timeout \"${SESSION_TIMEOUT}s\" opencode run --standalone --auto --archived --format json",
		"GITHUB_APP_ID=\\<redacted\\>",
		"REPO_SLUG=mlhamel/factory",
		"-e SESSION_TIMEOUT=61",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in dry-run output:\n%s", want, got)
		}
	}
	for _, leak := range []string{"fixture-app-id-613", "the docker dry prompt!!", "fixture-gh-app-token-0123456789"} {
		if strings.Contains(got, leak) {
			t.Fatalf("redaction leak %q in dry-run output:\n%s", leak, got)
		}
	}
	wantPrompt := fmt.Sprintf(`PROMPT=\<redacted\ len=%d\>`, len("the docker dry prompt!!"))
	if !strings.Contains(got, wantPrompt) {
		t.Fatalf("want the redacted prompt length, got:\n%s", got)
	}
	if !strings.Contains(got, keyFile+":/secrets/github-app.pem:ro") {
		t.Fatalf("the key file must mount ro for the container:\n%s", got)
	}
	if !strings.Contains(got, "--name factory-queue-42-20261210-114905") {
		t.Fatalf("the container name must carry the drainer stamp:\n%s", got)
	}
	// docker never ran: the stub log only gets a node when the stub fires
	if _, statErr := os.Stat(os.Getenv("STUB_DOCKER_SESSION_LOG")); !os.IsNotExist(statErr) {
		t.Fatalf("a dry run must not invoke docker: %v", statErr)
	}
	// the transcript is pre-created before the dry-run print, at the
	// exact logFile the Go side hands over
	data, readErr := os.ReadFile(logFile)
	if readErr != nil || len(data) != 0 {
		t.Fatalf("the transcript must be pre-created empty (read: %v): %q", readErr, data)
	}
	// #891: nothing hosts-side mints or stages a token — the runtime
	// dir must stay untouched after the dry-run echo
	ents, _ := os.ReadDir(runDir)
	if len(ents) != 0 {
		t.Fatalf("a dry run must not touch xdg-run, holds %v", ents)
	}
}

func TestSessionRunDockerRealScriptRealRun(t *testing.T) {
	e, base, keyFile, runDir := dockerRealSetup(t)

	var out bytes.Buffer
	logFile := filepath.Join(base, "logs", "issue-42-20261210-114905.log")
	code, usage, err := SessionRun(e, base, logFile, "", "the real prompt", 61, &out)
	if err != nil || code != 0 {
		t.Fatalf("a real run against the docker stub exits 0, got (%d, %v)\n%s", code, err, out.String())
	}
	if usage != (sessionUsage{}) {
		t.Fatalf("the stub writes no transcript, want zero usage, got %+v", usage)
	}
	if !strings.Contains(out.String(), "session exited rc=0") {
		t.Fatalf("the script must report the container exit, got:\n%s", out.String())
	}
	log := dockerStubLog(t)
	// #891: the host never mints — the fixture checkout's gh-app-token
	// stub must stay UNINVOKED even though it is on disk; the mint
	// belongs to the container's baked helper
	if strings.Contains(log, "ghapp ") {
		t.Fatalf("the host gh-app-token stub minted — the container bakes the helper now:\n%s", log)
	}
	for _, want := range []string{
		"--rm",
		"--name factory-queue-42-20261210-114905",
		"--network bridge",
		"--cpus 4",
		"--memory 8g",
		"--cap-drop ALL",
		"--read-only",
		"-v " + base + "/worktrees/docker-42-20261210-114905:/workspace",
		"-v " + keyFile + ":/secrets/github-app.pem:ro",
		"-e GITHUB_APP_ID=fixture-app-id-613",
		"-e GITHUB_APP_KEY_FILE=/secrets/github-app.pem",
		"-e REPO_SLUG=mlhamel/factory",
		"-e TITLE=queue #42 (docker proto)",
		"-e MODEL=ollama/fixture-model:9.9.9",
		"-e SESSION_TIMEOUT=61",
		"-w /workspace",
		"bash",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %q in the docker argv:\n%s", want, log)
		}
	}
	// the mint rides the bash -c element: one raw multi-line argv
	// entry carrying the baked helper (the log keeps its newlines)
	for _, want := range []string{
		"/usr/local/bin/gh-app-token token --repo \"${REPO_SLUG}\"",
		"exec timeout \"${SESSION_TIMEOUT}s\" opencode run --standalone --auto --archived --format json",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %q in the docker argv (the bash -c element):\n%s", want, log)
		}
	}
	tokenList := dockerTokens(t)
	checkTokens(t, tokenList, []string{
		"--security-opt", "no-new-privileges",
		"--add-host", "host.docker.internal:host-gateway",
		"--tmpfs", "/tmp:rw,exec,size=2g,mode=1777",
	})
	if !strings.Contains(log, logFile+":/logs/session.log") {
		t.Fatalf("the transcript must mount at the Go-side logFile:\n%s", log)
	}
	if !strings.Contains(log, "--format json --title") {
		t.Fatalf("the container opencode run parses --format json:\n%s", log)
	}
	if !strings.Contains(log, "factory-queue-factory:9.9.9") {
		t.Fatalf("the default image must derive from the staged versions.env pin (#644):\n%s", log)
	}
	// #891: no host token file ever exists — the runtime dir stays
	// untouched (the container mints into its own env); the session
	// clone stays behind for salvage
	ents, _ := os.ReadDir(runDir)
	if len(ents) != 0 {
		t.Fatalf("the run must not touch xdg-run, holds %v", ents)
	}
	if _, statErr := os.Stat(filepath.Join(base, "worktrees", "docker-42-20261210-114905")); statErr != nil {
		t.Fatalf("the session clone stays behind for salvage: %v", statErr)
	}
	if _, readErr := os.ReadFile(logFile); readErr != nil {
		t.Fatalf("the transcript must exist after the run: %v", readErr)
	}
}

func TestSessionRunDockerRealScriptImageOverrideWins(t *testing.T) {
	e, base, _, _ := dockerRealSetup(t)
	t.Setenv("QUEUE_DOCKER_IMAGE", "registry.example/custom:override")
	// The ride exports the drainer's effective knob, so the override
	// must enter the Env the way FromEnv builds it in production — the
	// env value, trimmed: env beats the versions.env pin before
	// sessionRunDocker ever forks.
	e.DockerImage = strings.TrimSpace(os.Getenv("QUEUE_DOCKER_IMAGE"))

	var out bytes.Buffer
	logFile := filepath.Join(base, "logs", "issue-42-20261210-114905.log")
	code, _, err := SessionRun(e, base, logFile, "", "the real prompt", 61, &out)
	if err != nil || code != 0 {
		t.Fatalf("a real run with QUEUE_DOCKER_IMAGE set exits 0, got (%d, %v)\n%s", code, err, out.String())
	}
	log := dockerStubLog(t)
	if !strings.Contains(log, "registry.example/custom:override") || strings.Contains(log, "factory-queue-factory:9.9.9") {
		t.Fatalf("QUEUE_DOCKER_IMAGE must ride the run instead of the versions.env-derived default:\n%s", log)
	}
}

func TestSessionRunDockerRealScriptRelaysContainerExit(t *testing.T) {
	e, base, _, runDir := dockerRealSetup(t)
	t.Setenv("STUB_DOCKER_EXIT", "7")

	var out bytes.Buffer
	logFile := filepath.Join(base, "logs", "issue-42-20261210-114905.log")
	code, _, err := SessionRun(e, base, logFile, "", "the real prompt", 61, &out)
	if err != nil {
		t.Fatalf("a container failure relays as an exit code, not an error: %v", err)
	}
	if code != 7 {
		t.Fatalf("the container exit code must reach the drainer verbatim (rc 7), got %d", code)
	}
	if !strings.Contains(out.String(), "session exited rc=7") {
		t.Fatalf("the script must report the container exit, got:\n%s", out.String())
	}
	ents, _ := os.ReadDir(runDir)
	if len(ents) != 0 {
		t.Fatalf("the EXIT trap must clear the token file even on failure, xdg-run holds %v", ents)
	}
}

// --- gvisor sandbox mode (QUEUE_SANDBOX=gvisor, #597) ----------------------
//
// gvisor rides the docker fork — same script, same naming/exit contracts —
// and adds a QUEUE_DOCKER_RUNTIME=runsc default: the script relays it to
// docker as --runtime runsc, and an explicit QUEUE_DOCKER_RUNTIME wins.

func TestSessionRunGvisorInjectsRunscRuntimeDefault(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))

	e := dockerEnv(t, home)
	e.Sandbox = "gvisor"
	code, _, err := SessionRun(e, home, filepath.Join(home, "issue-42-20261210-114905.log"), "", "hi", 61, nil)
	if err != nil || code != 0 {
		t.Fatalf("the gvisor sandbox must fork the same docker script, got (%d, %v)", code, err)
	}
	log := dockerStubLog(t)
	if !strings.Contains(log, "env runtime=runsc\n") {
		t.Fatalf("gvisor mode must inject the runsc runtime default, stub log:\n%s", log)
	}
}

func TestSessionRunGvisorHonorsExplicitRuntime(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
	t.Setenv("QUEUE_DOCKER_RUNTIME", "runsc-pinned")

	e := dockerEnv(t, home)
	e.Sandbox = "gvisor"
	code, _, err := SessionRun(e, home, filepath.Join(home, "issue-42-20261210-114905.log"), "", "hi", 61, nil)
	if err != nil || code != 0 {
		t.Fatalf("gvisor keeps every script contract: %v", err)
	}
	log := dockerStubLog(t)
	if !strings.Contains(log, "env runtime=runsc-pinned") || strings.Contains(log, "env runtime=runsc\n") {
		t.Fatalf("an explicit QUEUE_DOCKER_RUNTIME must win over the runsc default, stub log:\n%s", log)
	}
}

func TestSessionRunGvisorHonorsExplicitEmptyRuntime(t *testing.T) {
	stubPath(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("STUB_DOCKER_SESSION_LOG", filepath.Join(home, "stub.log"))
	t.Setenv("QUEUE_DOCKER_SCRIPT", dockerStubScript(t, home))
	t.Setenv("QUEUE_DOCKER_RUNTIME", "")

	e := dockerEnv(t, home)
	e.Sandbox = "gvisor"
	code, _, err := SessionRun(e, home, filepath.Join(home, "issue-42-20261210-114905.log"), "", "hi", 61, nil)
	if err != nil || code != 0 {
		t.Fatalf("gvisor must treat a set-empty runtime as explicit: (%d, %v)", code, err)
	}
	log := dockerStubLog(t)
	if !strings.Contains(log, "env runtime=\n") || strings.Contains(log, "env runtime=runsc\n") {
		t.Fatalf("a set-empty QUEUE_DOCKER_RUNTIME must pass through untouched (not filled with the runsc default), stub log:\n%s", log)
	}
}

func TestSessionRunGvisorRealScriptPassesRunscToDocker(t *testing.T) {
	e, base, _, _ := dockerRealSetup(t)
	e.Sandbox = "gvisor"

	var out bytes.Buffer
	logFile := filepath.Join(base, "logs", "issue-42-20261210-114905.log")
	code, _, err := SessionRun(e, base, logFile, "", "the real prompt", 61, &out)
	if err != nil || code != 0 {
		t.Fatalf("a real gvisor run against the docker stub exits 0, got (%d, %v)\n%s", code, err, out.String())
	}
	checkTokens(t, dockerTokens(t), []string{"--runtime", "runsc"})
	if !strings.Contains(out.String(), "session exited rc=0") {
		t.Fatalf("the script must report the container exit, got:\n%s", out.String())
	}
}

func TestSessionRunGvisorRealScriptRuntimeOverrideWins(t *testing.T) {
	e, base, _, _ := dockerRealSetup(t)
	e.Sandbox = "gvisor"
	t.Setenv("QUEUE_DOCKER_RUNTIME", "runsc-pinned")

	var out bytes.Buffer
	logFile := filepath.Join(base, "logs", "issue-42-20261210-114905.log")
	code, _, err := SessionRun(e, base, logFile, "", "the real prompt", 61, &out)
	if err != nil || code != 0 {
		t.Fatalf("a real gvisor run with an explicit runtime exits 0, got (%d, %v)\n%s", code, err, out.String())
	}
	tokens := dockerTokens(t)
	checkTokens(t, tokens, []string{"--runtime", "runsc-pinned"})
	for _, tok := range tokens {
		if tok == "runsc" {
			t.Fatalf("the injected default must not ride along an explicit runtime:\n%v", tokens)
		}
	}
}

func TestSessionRunDockerRealScriptLeavesRuntimeToDaemonDefault(t *testing.T) {
	e, base, _, _ := dockerRealSetup(t)

	var out bytes.Buffer
	logFile := filepath.Join(base, "logs", "issue-42-20261210-114905.log")
	code, _, err := SessionRun(e, base, logFile, "", "the real prompt", 61, &out)
	if err != nil || code != 0 {
		t.Fatalf("a real docker-mode run against the stub exits 0, got (%d, %v)\n%s", code, err, out.String())
	}
	if log := dockerStubLog(t); strings.Contains(log, "--runtime") {
		t.Fatalf("docker mode must pass no --runtime flag (daemon default runc):\n%s", log)
	}
}
