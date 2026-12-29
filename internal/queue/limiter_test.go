package queue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/queue/config"
)

// The limiter's pure and mint halves moved with the config package
// (#1183/#1218): the record type, the state const and the writer live
// in config now. These aliases keep the drain-side hold tests' names
// — the pass-side contract below — reading exactly as they did when
// the limiter lived in queue.
type limiterRecord = config.LimiterRecord

const limiterStateLimited = config.LimiterStateLimited

func writeLimiter(e *Env, rec limiterRecord) error { return config.WriteLimiter(e, rec) }

// rateResetLayout mirrors config's unexported "quota resets at"
// stamp: the note is produced there, so a drift between the two
// layouts fails the reset-window assertion in the hold tests — the
// pair is pinned, not assumed (the duplicate-per-package model of the
// #1183 move).
const rateResetLayout = "2006-01-02 15:04:05 MST"

// futureResetStamp builds a "quota resets at" wall stamp the moment
// after d: formatted in the machine zone, so parseRateReset's
// ParseInLocation(time.Local) round-trips it exactly — the same
// machine-zone contract the real helper's die keeps.
func futureResetStamp(t *testing.T, d time.Duration) (string, time.Time) {
	t.Helper()
	until := time.Now().Add(d).Truncate(time.Second)
	return until.Format(rateResetLayout), until
}

// limiterTestEnv arms the limiter at the drain env's workspace root.
func limiterTestEnv(t *testing.T, pathDir string) *Env {
	t.Helper()
	e := drainEnv(t, pathDir)
	e.LimiterStateFile = filepath.Join(filepath.Dir(pathDir), "limiter-state.json")
	return e
}

func TestRunHoldsThePassWhileLimiterRed(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := limiterTestEnv(t, pathDir)
	stamp, until := futureResetStamp(t, time.Hour)
	if err := writeLimiter(e, limiterRecord{
		State: limiterStateLimited,
		Until: until.Format(time.RFC3339),
		Repo:  e.Repo,
	}); err != nil {
		t.Fatal(err)
	}

	// The drain stubs only append on an invocation — pre-create the
	// logs so the zero-activity reads below are mechanical, not absent
	// files (the breaker hold test's model).
	for _, name := range []string{"GH_STUB_LOG", "STUB_OPENCODE_LOG", "GIT_STUB_LOG"} {
		if err := os.WriteFile(os.Getenv(name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run during the hold: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: installation rate limited — skipping this pass") {
		t.Fatalf("the pass hold did not announce itself, got:\n%s", out)
	}
	if !containsFragment(out, "quota resets at "+stamp) {
		t.Fatalf("the pass hold lost the reset window, got:\n%s", out)
	}
	if containsFragment(out, "queue: draining") {
		t.Fatalf("the held pass claimed anyway, got:\n%s", out)
	}
	if ghLog, err := envLog(t, "GH_STUB_LOG"); err == nil && ghLog != "" {
		t.Fatalf("the held pass must not call gh, gh log:\n%s", ghLog)
	}
	if gitLog, err := envLog(t, "GIT_STUB_LOG"); err == nil && gitLog != "" {
		t.Fatalf("the held pass must not sync or rebase, git log:\n%s", gitLog)
	}
	if n := sessionCount(t); n != 0 {
		t.Fatalf("the held pass launched %d sessions, want 0", n)
	}
}

func TestRunWithExpiredHoldProceeds(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := limiterTestEnv(t, pathDir)
	if err := writeLimiter(e, limiterRecord{
		State: limiterStateLimited,
		Until: time.Now().Add(-time.Minute).Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}

	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run after expiry: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: draining issue #42") {
		t.Fatalf("an expired hold must not hold the pass, got:\n%s", out)
	}
	if n := sessionCount(t); n == 0 {
		t.Fatalf("an expired hold must let the drain run, sessions: %d", n)
	}
}

func TestRunTargetedHeldWhileLimiterRed(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", ""))
	e := limiterTestEnv(t, pathDir)
	stamp, until := futureResetStamp(t, time.Hour)
	if err := writeLimiter(e, limiterRecord{
		State: limiterStateLimited,
		Until: until.Format(time.RFC3339),
		Repo:  e.Repo,
	}); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"GH_STUB_LOG", "STUB_OPENCODE_LOG"} {
		if err := os.WriteFile(os.Getenv(name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := RunTargeted(e, []string{"42"})
	if err != nil {
		t.Fatalf("RunTargeted during the hold: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: installation rate limited — targeted run held") {
		t.Fatalf("the targeted hold did not announce itself, got:\n%s", out)
	}
	if !containsFragment(out, "quota resets at "+stamp) {
		t.Fatalf("the targeted hold lost the reset window, got:\n%s", out)
	}
	if containsFragment(out, "queue: draining issue #42") {
		t.Fatalf("the held run claimed the issue anyway, got:\n%s", out)
	}
	if ghLog, err := envLog(t, "GH_STUB_LOG"); err == nil && (strings.Contains(ghLog, "issue edit 42") || strings.Contains(ghLog, "issue comment 42")) {
		t.Fatalf("the held run must not claim — no label edits, gh log:\n%s", ghLog)
	}
	if n := sessionCount(t); n != 0 {
		t.Fatalf("the held run launched %d sessions, want 0", n)
	}
}
