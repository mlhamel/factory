package queue

// The infra circuit breaker's tests (#1086): the trip predicate on the
// pre-container exit-3 evidence, the persisted open record, the
// repo-wide claim hold while open, and the unproductive guards riding
// the same hold — plus the Run-level trip: the pass that trips
// requeues to Ready (never needs-human, never tallied) and the next
// Run holds claims instead of claiming. The closed path keeps
// today's behavior exactly.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// breakerEnv mirrors unprodE2EEnv for the breaker: the shared drain
// fixture env plus the breaker's state file beside unproductive-
// state.json (the TempDir root, never the PATH stubs dir per #413).
func breakerEnv(t *testing.T, pathDir string) *Env {
	t.Helper()
	e := drainEnv(t, pathDir)
	e.BreakerStateFile = filepath.Join(filepath.Dir(pathDir), "breaker-state.json")
	return e
}

// breakerOpenEnv seeds an open record through the production writer
// — the hold tests exercise the state exactly as the trip leaves it.
func breakerOpenEnv(t *testing.T, pathDir, reason string) *Env {
	t.Helper()
	e := breakerEnv(t, pathDir)
	if err := writeBreaker(e, breakerRecord{
		State:  breakerStateOpen,
		Reason: reason,
		Since:  time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed open record: %v", err)
	}
	return e
}

func TestBreakerTripVerdictPredicate(t *testing.T) {
	// One canonical case pins the full reason shape; the table only
	// flips the evidence on and off.
	canonical := breakerTripVerdict(&Env{BreakerStateFile: "/x.json"}, breakerRC, "/nope/none.log", 2*time.Second, false)
	want := "sandbox runner exited 3 before starting the session: log absent, pass 2s"
	if canonical == "" {
		t.Fatalf("canonical case lost: %q", canonical)
	}
	if !containsFragment(canonical, want) {
		t.Fatalf("canonical reason malformed: %q", canonical)
	}
	big := filepath.Join(t.TempDir(), "session.log")
	long := strings.Repeat("x", breakerMaxLogBytes+1)
	if err := os.WriteFile(big, []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}
	capful := filepath.Join(t.TempDir(), "session.log")
	if err := os.WriteFile(capful, []byte(strings.Repeat("x", breakerMaxLogBytes)), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "session.log")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	longPass := breakerMaxSeconds*time.Second + time.Second
	capPass := breakerMaxSeconds * time.Second

	tests := []struct {
		name    string
		e       *Env
		rc      int
		logFile string
		elapsed time.Duration
		prOpen  bool
		trip    bool
	}{
		{"enabled trip on an absent log", &Env{BreakerStateFile: "/x.json"}, breakerRC, "/nope/none.log", 1 * time.Second, false, true},
		{"breaker off keeps the old verdicts", &Env{}, breakerRC, "/nope/none.log", 1 * time.Second, false, false},
		{"nil env off", nil, breakerRC, "/nope/none.log", 1 * time.Second, false, false},
		{"other exit codes are agent failures", &Env{BreakerStateFile: "/x.json"}, 1, "/nope/none.log", 1 * time.Second, false, false},
		{"a pass with an open PR is production", &Env{BreakerStateFile: "/x.json"}, breakerRC, "/nope/none.log", 1 * time.Second, true, false},
		{"minutes-long pass lost its session later", &Env{BreakerStateFile: "/x.json"}, breakerRC, "/nope/none.log", longPass, false, false},
		{"seconds cap is inclusive", &Env{BreakerStateFile: "/x.json"}, breakerRC, "/nope/none.log", capPass, false, true},
		{"a log above the cap is a real session", &Env{BreakerStateFile: "/x.json"}, breakerRC, big, 1 * time.Second, false, false},
		{"a log at the cap still trips", &Env{BreakerStateFile: "/x.json"}, breakerRC, capful, 1 * time.Second, false, true},
		{"an empty log file trips", &Env{BreakerStateFile: "/x.json"}, breakerRC, empty, 1 * time.Second, false, true},
	}
	for _, tt := range tests {
		got := breakerTripVerdict(tt.e, tt.rc, tt.logFile, tt.elapsed, tt.prOpen)
		if (got != "") != tt.trip {
			t.Errorf("%s: got %q, want trip %v", tt.name, got, tt.trip)
		}
	}
}

func TestBreakerTripPersistsOpenRecord(t *testing.T) {
	pathDir := stubPath(t)
	e := breakerEnv(t, pathDir)

	// The record carries exactly the reserved field set: state,
	// reason, since — last_probe/next_probe stay unwritten until the
	// probe sibling exists.
	if err := breakerTrip(e, "sandbox runner exited 3"); err != nil {
		t.Fatalf("breakerTrip: %v", err)
	}
	data, err := os.ReadFile(e.BreakerStateFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var keys struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatalf("record unparseable: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("record unparseable: %v", err)
	}
	if keys.State != breakerStateOpen {
		t.Errorf("record state = %q, want open", keys.State)
	}
	if _, ok := raw["last_probe"]; ok {
		t.Errorf("last_probe written by the core, want reserved: %s", data)
	}
	if _, ok := raw["next_probe"]; ok {
		t.Errorf("next_probe written by the core, want reserved: %s", data)
	}
	if !containsFragment(string(data), `"reason": "sandbox runner exited 3"`) {
		t.Errorf("record lost the trip reason: %s", data)
	}
	var rec breakerRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("record unparseable: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, rec.Since); err != nil {
		t.Errorf("since = %q, not RFC3339: %v", rec.Since, err)
	}
	if open, reason := breakerOpenNote(e); !open || reason != "sandbox runner exited 3" {
		t.Errorf("breakerOpenNote = %v, %q, want opened with the trip reason", open, reason)
	}

	// A trip against an open record stands as-is: the first tripping
	// pass owns State, Reason and Since.
	if err := breakerTrip(e, "a second reason"); err != nil {
		t.Fatalf("breakerTrip again: %v", err)
	}
	data2, err := os.ReadFile(e.BreakerStateFile)
	if err != nil {
		t.Fatalf("re-read record: %v", err)
	}
	var rec2 breakerRecord
	if err := json.Unmarshal(data2, &rec2); err != nil {
		t.Fatalf("record unparseable: %v", err)
	}
	if rec2.Reason != rec.Reason || rec2.Since != rec.Since {
		t.Errorf("second trip rewound the record: first %s, now %s", data, data2)
	}
}

func TestBreakerReadFailOpen(t *testing.T) {
	pathDir := stubPath(t)
	e := breakerEnv(t, pathDir)

	if open := breakerOpen(e); open {
		t.Error("a missing record reads open, want closed")
	}
	bad := filepath.Join(filepath.Dir(pathDir), "garbage")
	if err := os.WriteFile(e.BreakerStateFile, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if open := breakerOpen(e); open {
		t.Error("an unparseable record reads open, want closed")
	}
	if err := os.WriteFile(bad, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.BreakerStateFile, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if open := breakerOpen(e); open {
		t.Error("a blank record reads open, want closed")
	}
	if err := os.WriteFile(e.BreakerStateFile, []byte(`{"state":"open"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if open := breakerOpen(e); !open {
		t.Error("a record in state open reads closed, want open")
	}
	if open, reason := breakerOpenNote(e); !open || reason != "recorded infra failure" {
		t.Errorf("breakerOpenNote = %v, %q, want the generic fallback for a bare record", open, reason)
	}
}

func TestBreakerHoldClaims(t *testing.T) {
	pathDir := stubPath(t)
	reason := "sandbox runner exited 3 before starting the session: log absent, pass 1s"
	e := breakerOpenEnv(t, pathDir, reason)

	var buf strings.Builder
	say := func(s string) { buf.WriteString(s) }

	tasks, err := claimDrainTasks(e, e.Repo, say)
	if err != nil {
		t.Fatalf("claimDrainTasks: %v", err)
	}
	if tasks != nil {
		t.Errorf("claimDrainTasks held %d tasks, want none", len(tasks))
	}
	if !containsFragment(buf.String(), "queue: infra breaker OPEN — holding all claims") {
		t.Errorf("the drain hold did not announce itself, got:\n%s", buf.String())
	}
	if !containsFragment(buf.String(), reason) {
		t.Errorf("the hold line lost the recorded reason, got:\n%s", buf.String())
	}

	buf.Reset()
	if task, blocked, err := claimNextTask(e, e.Repo, say, nil, 0); task != nil || blocked || err != nil {
		t.Errorf("claimNextTask during the hold = %v, %v, %v, want nil, false, nil", task, blocked, err)
	}
	if !containsFragment(buf.String(), "queue: slot refill held — infra breaker OPEN") {
		t.Errorf("the refill hold did not announce itself, got:\n%s", buf.String())
	}

	buf.Reset()
	if task, err := claimRefillTask(e, e.Repo, say, nil, 0); task != nil || err != nil {
		t.Errorf("claimRefillTask during the hold = %v, %v, want nil, nil", task, err)
	}
	if strings.Contains(buf.String(), "drain") || strings.Contains(buf.String(), "opencode") {
		t.Errorf("the refill claim leaked a session path during the hold, got:\n%s", buf.String())
	}
}

func TestBreakerTargetedHeld(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "state-42", resumeState("OPEN", ""))
	reason := "sandbox runner exited 3 before starting the session: log absent, pass 1s"
	e := breakerOpenEnv(t, pathDir, reason)

	// The stubs only append on an invocation — pre-create the logs so
	// the zero-activity reads below are mechanical, not absent files.
	for _, name := range []string{"GH_STUB_LOG", "STUB_OPENCODE_LOG"} {
		if err := os.WriteFile(os.Getenv(name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := RunTargeted(e, []string{"42"})
	if err != nil {
		t.Fatalf("RunTargeted during the hold: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — targeted run held") {
		t.Fatalf("the targeted hold did not announce itself, got:\n%s", out)
	}
	if !containsFragment(out, reason) {
		t.Fatalf("the hold line lost the recorded reason, got:\n%s", out)
	}
	if containsFragment(out, "queue: draining issue #42") {
		t.Fatalf("the held run claimed the issue anyway, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue edit 42") || strings.Contains(ghLog, "issue comment 42") {
		t.Fatalf("the held run must not claim — no label edits, gh log:\n%s", ghLog)
	}
	if n := sessionCount(t); n != 0 {
		t.Fatalf("the held run launched %d sessions, want 0", n)
	}
}

func TestBreakerGuardsUnproductive(t *testing.T) {
	pathDir := stubPath(t)
	e := breakerOpenEnv(t, pathDir, "recorded for the guard test")

	tallyFile := filepath.Join(filepath.Dir(pathDir), "unproductive-state.json")
	if err := os.WriteFile(tallyFile, []byte(`{"42":{"count":2}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(tallyFile)
	if err != nil {
		t.Fatal(err)
	}
	pass := unproductivePass{Stamp: "20261201-000000", Verdict: "infra failure"}

	unproductiveObserve(e, "42", pass)
	after, err := os.ReadFile(tallyFile)
	if err != nil {
		t.Fatalf("observe during the hold: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("unproductiveObserve ran while the breaker held: %s -> %s", before, after)
	}

	count, ok := unproductiveAdvance(e, "42", pass)
	if count != 0 || ok {
		t.Errorf("unproductiveAdvance during the hold = %d, %v, want 0, false", count, ok)
	}
	after, err = os.ReadFile(tallyFile)
	if err != nil {
		t.Fatalf("advance during the hold: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("unproductiveAdvance ran while the breaker held: %s -> %s", before, after)
	}

	var buf strings.Builder
	parked, err := unproductiveGate(e, e.Repo, "42", `{"body":"Do the thing."}`, func(s string) { buf.WriteString(s) })
	if parked || err != nil {
		t.Errorf("unproductiveGate during the hold = %v, %v, want false, nil", parked, err)
	}
	if buf.String() != "" {
		t.Errorf("the gate said during the hold: %s", buf.String())
	}
}

func TestBreakerRunTripsOnExit3(t *testing.T) {
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue(t, data, "")
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("STUB_OPENCODE_RC", "3")
	e := breakerEnv(t, pathDir)

	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: infra failure: sandbox runner exited 3") {
		t.Fatalf("want the infra failure line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — tripped by issue #42") {
		t.Fatalf("want the trip line, got:\n%s", out)
	}
	if strings.Contains(out, "parking it for a human") || strings.Contains(out, "unproductive") {
		t.Fatalf("a pre-container death must park nothing and tally nothing, got:\n%s", out)
	}

	rec := readBreaker(e)
	if rec.State != breakerStateOpen {
		t.Fatalf("record after the pass = %+v, want open", rec)
	}
	if !containsFragment(rec.Reason, "sandbox runner exited 3 before starting the session") {
		t.Errorf("trip reason lost the evidence: %q", rec.Reason)
	}
	if _, err := time.Parse(time.RFC3339, rec.Since); err != nil {
		t.Errorf("since = %q, not RFC3339: %v", rec.Since, err)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsFragment(ghLog, "Queue drainer: requeued — infra failure: sandbox runner exited 3") {
		t.Errorf("want the Ready requeue comment, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, unproductiveCommentPrefix) {
		t.Errorf("the tripping pass parked the issue, gh log:\n%s", ghLog)
	}

	// The next Run holds: no claiming, no refill, no new session —
	// the press is paused while the record reads open.
	sessionsBefore := sessionCount(t)
	out, err = Run(e)
	if err != nil {
		t.Fatalf("held Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — holding all claims") {
		t.Fatalf("want the hold line on the next pass, got:\n%s", out)
	}
	if !containsFragment(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("want the empty-queue contract on the held claim, got:\n%s", out)
	}
	if got := sessionCount(t); got != sessionsBefore {
		t.Errorf("the held pass launched %d more sessions, want none", got-sessionsBefore)
	}
	if rec2 := readBreaker(e); rec2.Reason != rec.Reason || rec2.Since != rec.Since {
		t.Errorf("the held pass rewrote the record: %+v -> %+v", rec, rec2)
	}
}

// #1086: the sibling rule on a mixed pass. Issue #42 dies to the
// launcher (exit 3, near-empty log: the trip signature) while its
// claimed sibling #43 fails the ordinary way (exit 1, a fat log)
// after the open lands. The breaker hold inside unproductiveAdvance
// freezes the sibling's tally, and the drain tail requeues it for a
// fresh session instead of parking needs-human on the misattributed
// WARNING. Deterministic by a double handshake of bounded polls, no
// fixed sleeps: the sibling's stub spins on the breaker state file,
// and the tripping stub spins on the sibling's start line — so the
// claim lands while the breaker is closed and the hold while it is
// open, both observed, never raced.
func TestBreakerHoldsSiblingTally(t *testing.T) {
	t.Setenv("QUEUE_MAX_PARALLEL", "2")
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue2(t, data, "")
	t.Setenv("STUB_MARKERS", filepath.Join(filepath.Dir(pathDir), "markers.log"))
	stubBin(t, pathDir, "opencode", `for last in "$@"; do :; done
n="$(printf '%s\n' "$last" | sed -En '/issue #[0-9]+/{s/.*issue #([0-9]+).*/\1/p;q;}')"
echo "opencode run $n" >> "$STUB_OPENCODE_LOG"
if [ "$n" = "42" ]; then
	i=0
	while { [ ! -f "$STUB_OPENCODE_LOG" ] || ! grep -q "run 43" "$STUB_OPENCODE_LOG"; } && [ "$i" -lt 500 ]; do
		i=$((i + 1))
		sleep 0.01 >/dev/null 2>&1
	done
	echo boom
	exit 3
fi
echo "$n rides the hold" >> "$STUB_MARKERS"
i=0
while [ ! -f "$BREAKER_TRIP_FILE" ] && [ "$i" -lt 500 ]; do
	i=$((i + 1))
	sleep 0.01 >/dev/null 2>&1
done
echo "$n saw the breaker open after $i polls" >> "$STUB_MARKERS"
i=0
while [ "$i" -lt 31 ]; do
	echo "fat session log: an ordinary failure past the trip's near-empty gate"
	i=$((i + 1))
done
exit 1`)
	e := breakerEnv(t, pathDir)
	e.UnproductiveStateFile = filepath.Join(filepath.Dir(pathDir), "unproductive-state.json")
	t.Setenv("BREAKER_TRIP_FILE", e.BreakerStateFile)

	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: infra failure: sandbox runner exited 3") {
		t.Fatalf("want #42's infra failure line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — tripped by issue #42") {
		t.Fatalf("want the trip line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #43: unproductive tally frozen — infra breaker open; requeued for a fresh session") {
		t.Fatalf("want #43's frozen-tally requeue, got:\n%s", out)
	}
	if !containsFragment(out, "queue: slot refill held — infra breaker OPEN") {
		t.Fatalf("want the refill hold while open, got:\n%s", out)
	}
	if strings.Contains(out, "WARNING could not record the unproductive pass") || strings.Contains(out, "parks it for a human") {
		t.Fatalf("the breaker hold must not park the sibling, got:\n%s", out)
	}
	rec := readBreaker(e)
	if rec.State != breakerStateOpen {
		t.Fatalf("record after the pass = %+v, want open", rec)
	}
	if !containsFragment(rec.Reason, "sandbox runner exited 3 before starting the session") {
		t.Errorf("trip reason lost the evidence: %q", rec.Reason)
	}
	if _, err := os.Stat(e.UnproductiveStateFile); !os.IsNotExist(err) {
		t.Errorf("the sibling's tally must stand frozen (no state file), stat: %v", err)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, unproductiveCommentPrefix) {
		t.Errorf("the breaker hold parked a sibling, gh log:\n%s", ghLog)
	}
	if !containsFragment(ghLog, "unproductive tally frozen — infra breaker open") {
		t.Errorf("#43's requeue comment lost the frozen-tally note, gh log:\n%s", ghLog)
	}
	if !containsFragment(ghLog, "requeued — infra failure: sandbox runner exited 3") {
		t.Errorf("#42's Ready requeue comment missing, gh log:\n%s", ghLog)
	}

	// The next Run holds: no claim, no refill, no new session —
	// neither requeue is claimable while the record reads open.
	sessionsBefore := sessionCount(t)
	out, err = Run(e)
	if err != nil {
		t.Fatalf("held Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — holding all claims") {
		t.Fatalf("want the hold line on the next pass, got:\n%s", out)
	}
	if !containsFragment(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("want the empty-queue contract on the held claim, got:\n%s", out)
	}
	if got := sessionCount(t); got != sessionsBefore {
		t.Errorf("the held pass launched %d more sessions, want none", got-sessionsBefore)
	}
}

// sessionCount reads the opencode stub's launch log: one "opencode
// run" line per session the drain actually launched.
func sessionCount(t *testing.T) int {
	t.Helper()
	op, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(op, "opencode run")
}

func TestBreakerClosedKnobKeepsOrdinaryVerdict(t *testing.T) {
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := breakerEnv(t, pathDir)
	if err := writeBreaker(e, breakerRecord{State: breakerStateClosed}); err != nil {
		t.Fatalf("seed closed record: %v", err)
	}
	before, err := os.ReadFile(e.BreakerStateFile)
	if err != nil {
		t.Fatal(err)
	}

	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	// Exactly the ordinary rc!=0 verdicts — the breaker closed keeps
	// today's behavior (mirror of TestRunAgentFails with the knob on).
	if !containsFragment(out, "queue: issue #42 failed: the agent session exited 1") {
		t.Fatalf("want the ordinary failure line, got:\n%s", out)
	}
	if containsFragment(out, "infra") {
		t.Fatalf("the closed breaker must not reword the verdict, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("want the ordinary block, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Claim state at exit") {
		t.Fatalf("want the ordinary exit note, gh log:\n%s", ghLog)
	}
	after, err := os.ReadFile(e.BreakerStateFile)
	if err != nil {
		t.Fatalf("re-read record: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("the closed record moved: %s -> %s", before, after)
	}
}

func TestBreakerStateFileFromEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	t.Setenv("QUEUE_UNPRODUCTIVE_STATE_FILE", "")
	t.Setenv("QUEUE_BREAKER_STATE_FILE", "")

	e := FromEnv()
	wantRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if e.BreakerStateFile != filepath.Join(wantRoot, "breaker-state.json") {
		t.Errorf("BreakerStateFile = %q, want <root>/breaker-state.json", e.BreakerStateFile)
	}

	home2 := t.TempDir()
	t.Setenv("HOME", home2)
	t.Setenv("QUEUE_BREAKER_STATE_FILE", "~/bstate.json")
	e = FromEnv()
	if e.BreakerStateFile != filepath.Join(home2, "bstate.json") {
		t.Errorf("BreakerStateFile = %q, want ~ expanded to %q", e.BreakerStateFile, filepath.Join(home2, "bstate.json"))
	}
}
