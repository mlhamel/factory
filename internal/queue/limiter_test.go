package queue

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// futureResetStamp builds a "quota resets at" wall stamp the moment
// after d: formatted in the machine zone, so parseRateReset's
// ParseInLocation(time.Local) round-trips it exactly — the same
// machine-zone contract the real helper's die keeps.
func futureResetStamp(t *testing.T, d time.Duration) (string, time.Time) {
	t.Helper()
	until := time.Now().Add(d).Truncate(time.Second)
	return until.Format(rateResetLayout), until
}

func TestParseRateResetTable(t *testing.T) {
	stamp, want := futureResetStamp(t, time.Hour)
	cases := []struct {
		name  string
		reset string
		want  time.Time
		ok    bool
	}{
		{"the helper's wall stamp", stamp, want, true},
		{"a past stamp still parses — the hold check judges", "1999-01-01 08:00:00 EST", time.Date(1999, 1, 1, 8, 0, 0, 0, time.Local), true},
		{"empty is not a window", "", time.Time{}, false},
		{"prose is not a window", "soon", time.Time{}, false},
		{"RFC3339 is not this layout", want.Format(time.RFC3339), time.Time{}, false},
	}
	for _, tc := range cases {
		got, ok := parseRateReset(tc.reset)
		if ok != tc.ok {
			t.Errorf("%s: parseRateReset ok = %v, want %v", tc.name, ok, tc.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.Unix() != tc.want.Unix() {
			t.Errorf("%s: parseRateReset = %s, want %s (same instant)", tc.name, got, tc.want)
		}
	}
}

func TestLimiterHoldTable(t *testing.T) {
	now := time.Now()
	stampFuture := now.Add(time.Hour).Format(time.RFC3339)
	stampPast := now.Add(-time.Minute).Format(time.RFC3339)
	cases := []struct {
		name  string
		rec   limiterRecord
		hold  bool
		until time.Time
	}{
		{"a red record holds", limiterRecord{State: limiterStateLimited, Until: stampFuture}, true, now.Add(time.Hour).Truncate(time.Second)},
		{"an expired hold never holds", limiterRecord{State: limiterStateLimited, Until: stampPast}, false, time.Time{}},
		{"no state never holds", limiterRecord{Until: stampFuture}, false, time.Time{}},
		{"a foreign state never holds", limiterRecord{State: "open", Until: stampFuture}, false, time.Time{}},
		{"no until never holds", limiterRecord{State: limiterStateLimited}, false, time.Time{}},
		{"an unparseable until never holds", limiterRecord{State: limiterStateLimited, Until: "garbage"}, false, time.Time{}},
	}
	for _, tc := range cases {
		hold, until := limiterHold(tc.rec, now)
		if hold != tc.hold {
			t.Errorf("%s: limiterHold = %v, want %v", tc.name, hold, tc.hold)
		}
		if tc.hold && until.Unix() != tc.until.Unix() {
			t.Errorf("%s: hold until = %s, want %s", tc.name, until, tc.until)
		}
	}
}

func TestLimiterReadFailOpen(t *testing.T) {
	// The zero Env runs without a limiter file: reads never hold.
	if rec := readLimiter(&Env{}); rec.State != "" || rec.Until != "" {
		t.Fatalf("a zero Env must read as an empty record, got %+v", rec)
	}
	if limiterEnabled(&Env{}) {
		t.Fatal("a zero Env has no limiter file — limiterEnabled must be false")
	}
	// A broken file reads as no hold (#1218's fail-open model).
	dir := t.TempDir()
	path := filepath.Join(dir, "limiter-state.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := readLimiter(&Env{LimiterStateFile: path}); rec.State != "" || rec.Until != "" {
		t.Fatalf("an unparseable file must read as an empty record, got %+v", rec)
	}
}

// limiterTestEnv arms the limiter beside the drain env's breaker file.
func limiterTestEnv(t *testing.T, pathDir string) *Env {
	t.Helper()
	e := drainEnv(t, pathDir)
	e.LimiterStateFile = filepath.Join(filepath.Dir(pathDir), "limiter-state.json")
	return e
}

// mintEnv builds a mint-only env: token stub on PATH, limiter file in
// its own scratch — the note tests never touch gh.
func mintEnv(t *testing.T) *Env {
	t.Helper()
	dir := t.TempDir()
	tokenPath := stubToken(t, dir)
	return &Env{
		Repo:             "mlhamel/factory",
		Slug:             "mlhamel--factory",
		TokenBin:         tokenPath,
		LimiterStateFile: filepath.Join(dir, "limiter-state.json"),
	}
}

func TestLimiterGateHoldsTheMintBeforeTheHelperRuns(t *testing.T) {
	e := mintEnv(t)
	stamp, until := futureResetStamp(t, time.Hour)
	if err := writeLimiter(e, limiterRecord{
		State: limiterStateLimited,
		Until: until.Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	tokenLog := filepath.Join(t.TempDir(), "token.log")
	t.Setenv("GH_STUB_TOKEN_LOG", tokenLog)

	_, err := e.ghMintTokenLocked()
	if err == nil {
		t.Fatal("a red limiter must refuse the mint before the helper runs")
	}
	if !strings.Contains(err.Error(), "rate limit") || !strings.Contains(err.Error(), "quota resets at "+stamp) {
		t.Fatalf("the refusal must keep the die vocabulary with the reset:\n%v", err)
	}
	var mintErr *ghMintError
	if !errors.As(err, &mintErr) {
		t.Fatalf("the gate refusal must be a ghMintError, got %T: %v", err, err)
	}
	if _, statErr := os.Stat(tokenLog); !os.IsNotExist(statErr) {
		t.Fatalf("the held mint must not invoke the helper, token log: %v", statErr)
	}

	// Expired: the same record passes the gate through — a green mint
	// runs the helper and clears the hold file (probe-close).
	if err := writeLimiter(e, limiterRecord{
		State: limiterStateLimited,
		Until: time.Now().Add(-time.Minute).Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	token, err := e.ghMintTokenLocked()
	if err != nil {
		t.Fatalf("an expired hold must not block the mint: %v", err)
	}
	if token != "v1.stub-installation-token" {
		t.Fatalf("token = %q, want the stub's token", token)
	}
	if _, statErr := os.Stat(e.LimiterStateFile); !os.IsNotExist(statErr) {
		t.Fatalf("a successful mint must clear the hold, stat: %v", statErr)
	}
}

func TestMintFailure403RecordsTheHold(t *testing.T) {
	e := mintEnv(t)
	stamp, until := futureResetStamp(t, time.Hour)
	t.Setenv("GH_STUB_TOKEN_RC", "1")
	t.Setenv("GH_STUB_TOKEN_ERR", "installation rate limit exceeded (HTTP 403) — quota resets at "+stamp+"; wait out the window, then retry")

	_, err := e.ghMintTokenLocked()
	if err == nil {
		t.Fatal("the stub exits 1 — the mint must fail")
	}
	rec := readLimiter(e)
	if rec.State != limiterStateLimited {
		t.Fatalf("a 403 die with a reset must record the hold, got %+v", rec)
	}
	if rec.Until != until.Format(time.RFC3339) {
		t.Fatalf("record until = %q, want %q", rec.Until, until.Format(time.RFC3339))
	}
	if hold, recUntil := limiterHold(rec, time.Now()); !hold || recUntil.Unix() != until.Unix() {
		t.Fatalf("the recorded hold must hold until %s, got %v %s", until, hold, recUntil)
	}
}

func TestMintFailureWithoutTheQuotaDieRecordsNothing(t *testing.T) {
	dir := t.TempDir()
	tokenPath := stubToken(t, dir)
	cases := []struct {
		name string
		err  string
	}{
		{"a non-limit die is not a hold", "boom: not accessible"},
		{"a limit die without a parseable reset is not a hold (fail-open)", "installation rate limit exceeded (HTTP 403)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := &Env{
				Repo:             "mlhamel/factory",
				Slug:             "mlhamel--factory",
				TokenBin:         tokenPath,
				LimiterStateFile: filepath.Join(dir, tc.name+".json"),
			}
			t.Setenv("GH_STUB_TOKEN_RC", "1")
			t.Setenv("GH_STUB_TOKEN_ERR", tc.err)
			if _, err := e.ghMintTokenLocked(); err != nil {
				if !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("unrelated die text lost: %v", err)
				}
			} else {
				t.Fatal("the stub exits 1 — the mint must fail")
			}
			if _, statErr := os.Stat(e.LimiterStateFile); !os.IsNotExist(statErr) {
				t.Fatalf("a die without a usable reset must not record a hold, stat: %v", statErr)
			}
		})
	}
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
