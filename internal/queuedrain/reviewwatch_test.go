package queuedrain

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func watchRunSetup(t *testing.T) (*Env, string) {
	t.Helper()
	e, data := reviewRunSetup(t)
	t.Setenv("GIT_STUB_URL", "git@github.com:mlhamel/factory.git")
	return e, data
}

func TestWatchReviewsOnceLaunchesSession(t *testing.T) {
	e, data := watchRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := WatchReviews(e, []string{"--once"})
	if err != nil {
		t.Fatalf("WatchReviews --once: %v\n%s", err, out)
	}
	if !containsLine(out, "queue-drain: review pass: new human review input on PR #99 — launching a review session") {
		t.Fatalf("the tick does not announce the session, got:\n%s", out)
	}
	if !strings.Contains(out, "review session for PR #99 — log: ") {
		t.Fatalf("the tick does not name the session log, got:\n%s", out)
	}
	reviewSessionRan(t, e)
	if got := reviewStateOf(t, e.ReviewStateFile); !strings.Contains(got, `"99": "2026-12-01T10:00:00Z"`) {
		t.Errorf("the watermark did not advance to ts42:\n%s", got)
	}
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

func TestWatchReviewsOnceSeenSkips(t *testing.T) {
	e, data := watchRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	seed := "{\n  \"99\": \"" + ts42 + "\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(e.ReviewStateFile, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := WatchReviews(e, []string{"--once"})
	if err != nil {
		t.Fatalf("WatchReviews --once: %v\n%s", err, out)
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

func TestWatchReviewsOnceSkipsWhenLockHeld(t *testing.T) {
	e, _ := watchRunSetup(t)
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
	out, err := WatchReviews(e, []string{"--once"})
	if err != nil {
		t.Fatalf("WatchReviews --once: %v\n%s", err, out)
	}
	if out != "queue-drain: another drain is running — skipping this review\n" {
		t.Fatalf("output:\nwant: contention skip line\ngot:  %q", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
	if gitLog, readErr := envLog(t, "GIT_STUB_LOG"); readErr == nil && strings.Contains(gitLog, "fetch") {
		t.Fatalf("a tick behind the lock must not sync the checkout, git log:\n%s", gitLog)
	}
}

func TestWatchReviewsOnceCheckoutNotReady(t *testing.T) {
	e, data := watchRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GIT_STUB_FETCH_RC", "1")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, err := WatchReviews(e, []string{"--once"})
	if err != nil {
		t.Fatalf("WatchReviews --once: %v\n%s", err, out)
	}
	if !containsLine(out, "queue-drain: checkout not ready — skipping this review") {
		t.Fatalf("the failed checkout is not reported, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
	rel, err := acquireDrainLock(e)
	if err != nil {
		t.Fatal(err)
	}
	if rel == nil {
		t.Fatalf("the tick must release the drain lock on the not-ready path")
	}
	rel.Close()
}

func TestWatchReviewsUnknownFlagDies(t *testing.T) {
	e, _ := watchRunSetup(t)
	_, err := WatchReviews(e, []string{"--bogus"})
	if err == nil {
		t.Fatal("want die on an unknown flag, got nil")
	}
	if !strings.Contains(err.Error(), "--once") {
		t.Fatalf("the error must point at --once, got: %v", err)
	}
}

func TestWatchInstallGolden(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	root := t.TempDir()
	e, units, logs := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("QUEUE_DRAIN_REVIEW_WATCH_SECONDS", "30")

	out, hint, err := WatchInstall(e)
	if err != nil {
		t.Fatalf("WatchInstall: %v\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("with linger the hint is empty, got %q", hint)
	}
	if !strings.Contains(out, "review watcher: installed") {
		t.Fatalf("the install does not announce itself, got:\n%s", out)
	}
	watch := instanceWatchServiceName(e)
	if watch != "opencode-queue-drain-review-watch@mlhamel--factory.service" {
		t.Fatalf("unit name: %q", watch)
	}
	checkGolden(t, string(goldenUnit(t, root, reviewWatchServiceTempl)), filepath.Join(units, watch))
	data, err := os.ReadFile(filepath.Join(units, instanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "QUEUE_DRAIN_REVIEW_WATCH_SECONDS=30") {
		t.Fatalf("the env file misses the watch knob:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(units, instanceServiceName(e))); err == nil {
		t.Fatalf("installing the watcher must not install the drainer units")
	}
	if _, err := os.Stat(filepath.Join(units, instanceTimerName(e))); err == nil {
		t.Fatalf("installing the watcher must not install the timer")
	}
	sLog, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon-reload", "enable --now " + watch} {
		if !strings.Contains(sLog, want) {
			t.Errorf("systemctl log misses %q:\n%s", want, sLog)
		}
	}
	_ = logs
}

func TestWatchInstallMissingSystemctl(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	_, _, err := WatchInstall(&Env{RepoDir: t.TempDir(), TokenBin: tokenPath, UnitDir: t.TempDir(), LogDir: t.TempDir()})
	if err == nil {
		t.Fatal("want die without systemctl, got nil")
	}
	if !strings.Contains(err.Error(), "systemctl not found") {
		t.Fatalf("error: %v", err)
	}
}

func TestWatchStatusNotInstalled(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, code := WatchStatus(e)
	want := watchNotInstalledLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestWatchStatusRunning(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceWatchServiceName(e)), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := WatchStatus(e)
	want := "review watcher: service active\n" + watchRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestWatchUninstallKeepsDrainer(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	logPath := stubSystemctl(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	watch := instanceWatchServiceName(e)
	timer := instanceTimerName(e)
	envName := instanceEnvName(e)
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{watch, timer, envName} {
		if err := os.WriteFile(filepath.Join(units, name), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := WatchUninstall(e)
	if err != nil {
		t.Fatalf("WatchUninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(units, watch)); err == nil {
		t.Fatalf("the watch unit file is not removed:\n%s", out)
	}
	for _, kept := range []string{timer, envName} {
		if _, err := os.Stat(filepath.Join(units, kept)); err != nil {
			t.Fatalf("WatchUninstall must keep %s: %v", kept, err)
		}
	}
	sLog, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sLog, "disable --now "+watch) {
		t.Fatalf("systemctl log misses the watch disable:\n%s", sLog)
	}
	_ = logPath
}
