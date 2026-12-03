package queue

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func respondRunSetup(t *testing.T) (*Env, string) {
	t.Helper()
	e, data := reviewRunSetup(t)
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
	if !containsLine(out, "queue: review pass: new human review input on PR #99 — launching a review session") {
		t.Fatalf("the tick does not announce the session, got:\n%s", out)
	}
	if !strings.Contains(out, "review session for PR #99 — log: ") {
		t.Fatalf("the tick does not name the session log, got:\n%s", out)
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

func TestRespondOnceSeenSkips(t *testing.T) {
	e, data := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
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
	if !containsLine(out, "queue: respond: PR #99 conflicts with master — launching a conflict session") {
		t.Fatalf("the tick does not announce the conflict session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "cafe123"`) {
		t.Errorf("the conflicts watermark did not advance to the head sha:\n%s", got)
	}
	reviewStateAbsent(t, e.CIStateFile)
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
	if !containsLine(out, "queue: respond: PR #99 is behind master — launching a conflict session") {
		t.Fatalf("the tick does not announce the behind session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.ConflictsStateFile); !strings.Contains(got, `"99#:cafe123": "cafe123"`) {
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
	if !containsLine(out, "queue: respond: PR #99 has failing CI checks — launching a CI-fix session") {
		t.Fatalf("the tick does not announce the CI-fix session, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.CIStateFile); !strings.Contains(got, `"99#:fa11afe": "fa11afe"`) {
		t.Errorf("the ci watermark did not advance to the head sha:\n%s", got)
	}
	reviewStateAbsent(t, e.ConflictsStateFile)
}

func TestRespondCISeenSkips(t *testing.T) {
	e, _ := respondRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_MERGE_STATE", "CLEAN")
	t.Setenv("GH_STUB_PR_SHA", "fa11afe")
	t.Setenv("GH_STUB_CHECK_RUNS", "build\tfailure\n")
	seed := "{\n  \"99#:fa11afe\": \"fa11afe\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(e.CIStateFile, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Respond(e, []string{"--once"})
	if err != nil {
		t.Fatalf("Respond --once: %v\n%s", err, out)
	}
	if out != "" {
		t.Fatalf("a tick over an already-fixed CI run is silent, got:\n%s", out)
	}
	reviewNoSession(t, e)
	if got := reviewStateOf(t, e.CIStateFile); got != seed {
		t.Fatalf("the ci watermark moved on a seen pair:\n got %q\nwant %q", got, seed)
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
	if !containsLine(out, "queue: respond: PR #99 conflicts with master — launching a conflict session") {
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
	if !containsLine(out, "queue: review pass: new human review input on PR #99 — launching a review session") {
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
	if !containsLine(out, "queue: checkout not ready — skipping this respond pass") {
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
	golden := goldenUnit(t, root, respondServiceTempl)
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
	// respond-uninstall clears it too.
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
