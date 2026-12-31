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
	"errors"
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
	parked, _, err := unproductiveGate(e, e.Repo, "42", `{"body":"Do the thing."}`, func(s string) { buf.WriteString(s) })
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

// #1280: a shipped pull request exempts the pass from the breaker's
// trip. The setup here is the exact trip signature of
// TestBreakerRunTripsOnExit3 — exit 3, a near-empty session log, a
// seconds-long pass, the breaker enabled — with one difference: the
// issue's "Closes #N" pull request is open when the pass ends, so the
// pass records done and the record stays untouched. Red here means
// the PR exemption dropped from the trip check: the pass would
// requeue behind an infra failure verdict and the record would flip
// open.
func TestBreakerPRShippedNeverTrips(t *testing.T) {
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("STUB_OPENCODE_RC", "3")
	e := breakerEnv(t, pathDir)

	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	// The delivered verdict wins: done with the PR cited — not the
	// trip's infra failure requeue.
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 3 — see ") {
		t.Fatalf("want the delivered done line, got:\n%s", out)
	}
	if strings.Contains(out, "infra failure") || strings.Contains(out, "queue: infra breaker OPEN") {
		t.Fatalf("a shipped PR never trips the breaker, got:\n%s", out)
	}
	rec := readBreaker(e)
	if rec.State != breakerStateClosed || rec.Reason != "" {
		t.Fatalf("the breaker record must stay untouched, got %+v", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "Queue drainer: requeued") {
		t.Errorf("the pass must not requeue behind an infra failure verdict, gh log:\n%s", ghLog)
	}
	// The done comment still carries the delivered evidence.
	if !strings.Contains(ghLog, pendingReviewNote) {
		t.Errorf("want the delivered evidence in the done comment, gh log:\n%s", ghLog)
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
	// The closed knob keeps the ordinary course — and #1276 routes an
	// rc!=0 exit that already shipped its PR to the delivered verdict;
	// in neither case may the breaker trip or reword (mirror of
	// TestRunAgentFails with the knob on).
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want the delivered done line, got:\n%s", out)
	}
	if containsFragment(out, "infra") {
		t.Fatalf("the closed breaker must not reword the verdict, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, blockCommentPrefix) {
		t.Fatalf("a delivered pass must not block the issue, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Queue drainer: done — "+drainPRURL) {
		t.Fatalf("want the done comment citing the PR, gh log:\n%s", ghLog)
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

// --- the probe half (#1087) ------------------------------------------

// breakerProbeStub installs f as the injection seam and returns a
// pointer counting the seam calls; cleanup restores the live probe.
// The probe half only ever goes through this var in tests — the #1067
// style outage is injected, never a real docker outage.
func breakerProbeStub(t *testing.T, f func() error) *int {
	t.Helper()
	calls := 0
	orig := breakerSubstrateProbe
	breakerSubstrateProbe = func() error {
		calls++
		return f()
	}
	t.Cleanup(func() { breakerSubstrateProbe = orig })
	return &calls
}

// breakerProbeFault is the #1067 shape: the daemon answers, the fence
// network create does not.
const breakerProbeFault = "Error response from daemon: could not find an available, non-overlapping IPv4 address pool among the defaults to assign to the network"

func TestBreakerPreflightFailsClosed(t *testing.T) {
	// capacity exhausted vs unverifiable: both fail closed the same
	// way — zero claims, the breaker opened with the reason — the
	// recorded reason is the only place the two differ.
	cases := []struct {
		name   string
		fault  string
		reason string
	}{
		{"fence network capacity exhausted", breakerProbeFault, "fence-network capacity exhausted: " + breakerProbeFault},
		{"substrate cannot be verified", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock", "substrate cannot be verified: Cannot connect to the Docker daemon at unix:///var/run/docker.sock"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pathDir := stubPath(t)
			e := breakerEnv(t, pathDir)
			e.Sandbox = "docker"
			calls := breakerProbeStub(t, func() error { return errors.New(tc.fault) })
			var buf strings.Builder
			say := func(s string) { buf.WriteString(s) }

			err := breakerPreflight(e, say)
			if err == nil {
				t.Fatalf("a refused substrate must fail the pass closed")
			}
			var de DieError
			if !errors.As(err, &de) || !strings.Contains(err.Error(), "substrate preflight failed: "+tc.reason) {
				t.Fatalf("want the substrate die, got: %v", err)
			}
			if n := *calls; n != 1 {
				t.Fatalf("the preflight asked the substrate %d times, want once", n)
			}
			if !containsFragment(buf.String(), "queue: substrate preflight failed — holding this pass, nothing claimed: "+tc.reason) {
				t.Errorf("the pass log did not announce the hold, got:\n%s", buf.String())
			}

			rec := readBreaker(e)
			if rec.State != breakerStateOpen {
				t.Errorf("record after the preflight = %+v, want open", rec)
			}
			if rec.Reason != tc.reason {
				t.Errorf("record reason = %q, want %q", rec.Reason, tc.reason)
			}
			if _, err := time.Parse(time.RFC3339, rec.Since); err != nil {
				t.Errorf("since = %q, not RFC3339: %v", rec.Since, err)
			}
			if rec.LastProbe != "" || rec.NextProbe != "" {
				t.Errorf("the trip must leave the probe fields to the probe schedule, got %+v", rec)
			}
		})
	}

	t.Run("healthy substrate leaves the record closed", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		e.Sandbox = "docker"
		calls := breakerProbeStub(t, func() error { return nil })
		var buf strings.Builder
		if err := breakerPreflight(e, func(s string) { buf.WriteString(s) }); err != nil {
			t.Fatalf("a healthy substrate must let the pass claim, got: %v", err)
		}
		if n := *calls; n != 1 {
			t.Errorf("the preflight asked %d times, want once", n)
		}
		if got := buf.String(); got != "" {
			t.Errorf("a clean preflight says nothing, got:\n%s", got)
		}
		if open := breakerOpen(e); open {
			t.Errorf("the healthy preflight wrote a record, want none")
		}
	})

	t.Run("host mode is guarded out", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		calls := breakerProbeStub(t, func() error { return errors.New("no substrate here") })
		var buf strings.Builder
		if err := breakerPreflight(e, func(s string) { buf.WriteString(s) }); err != nil {
			t.Fatalf("host mode has no substrate to verify, got: %v", err)
		}
		if n := *calls; n != 0 {
			t.Errorf("host mode consulted the seam %d times, want never", n)
		}
		if got := buf.String(); got != "" {
			t.Errorf("host mode says nothing on the preflight, got:\n%s", got)
		}
	})
}

func TestBreakerProbeDueTable(t *testing.T) {
	now2 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	since := now2.Add(-10 * time.Minute).Format(time.RFC3339)
	cases := []struct {
		name string
		rec  breakerRecord
		want bool
	}{
		{"fresh trip probes only at the base gap", breakerRecord{Since: now2.Add(-time.Minute).Format(time.RFC3339)}, false},
		{"an old trip without a schedule is due", breakerRecord{Since: since}, true},
		{"a booked window holds until it passes", breakerRecord{Since: since, NextProbe: now2.Add(time.Minute).Format(time.RFC3339)}, false},
		{"a passed window is due", breakerRecord{Since: since, NextProbe: now2.Add(-time.Minute).Format(time.RFC3339)}, true},
		{"a corrupt window is due now", breakerRecord{Since: since, NextProbe: "not-a-time"}, true},
		{"a corrupt since is due now", breakerRecord{Since: "garbage"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := breakerProbeDue(tc.rec, now2); got != tc.want {
				t.Errorf("breakerProbeDue(%+v) = %v, want %v", tc.rec, got, tc.want)
			}
		})
	}
}

// probeWindowElapsed translates a booked probe window `d` into the
// past without touching the gap. Production waits out the booked
// NextProbe wall-clock (the pass cadence is a minute, the first probe
// two), and the gap the backoff doubles is exactly next−last as booked
// — so the test replays "the window elapsed" by moving both stamps,
// the same math a restart mid-backoff relies on.
func probeWindowElapsed(t *testing.T, e *Env, d time.Duration) {
	t.Helper()
	rec := readBreaker(e)
	last, err := time.Parse(time.RFC3339, rec.LastProbe)
	if err != nil {
		t.Fatalf("last probe %q is not RFC3339: %v", rec.LastProbe, err)
	}
	next, err := time.Parse(time.RFC3339, rec.NextProbe)
	if err != nil {
		t.Fatalf("next probe %q is not RFC3339: %v", rec.NextProbe, err)
	}
	rec.LastProbe = last.Add(-d).UTC().Format(time.RFC3339)
	rec.NextProbe = next.Add(-d).UTC().Format(time.RFC3339)
	if err := writeBreaker(e, rec); err != nil {
		t.Fatalf("shift booked window: %v", err)
	}
}

func TestBreakerProbeSchedule(t *testing.T) {
	// not-due: the hold pass advances nothing and asks nobody.
	t.Run("a booked future window holds the probe back", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		e.Sandbox = "docker"
		since := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
		next := time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339)
		if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: "recorded trip", Since: since, LastProbe: since, NextProbe: next}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		before, err := os.ReadFile(e.BreakerStateFile)
		if err != nil {
			t.Fatal(err)
		}
		calls := breakerProbeStub(t, func() error { return errors.New("must not fire") })

		breakerProbeTick(e, func(string) {})

		if n := *calls; n != 0 {
			t.Errorf("an undue window probed %d times, want never", n)
		}
		after, err := os.ReadFile(e.BreakerStateFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("an undue tick rewrote the record:\n%s\n%s", before, after)
		}
	})

	// failures double the gap from the record, floored at the base and
	// capped: 4m, 8m, 16m, 32m, then the cap. The record is the
	// schedule — a pass between probes writes none of it.
	t.Run("failed probes book a doubling schedule", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		e.Sandbox = "docker"
		since := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
		if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: "recorded trip", Since: since}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		calls := breakerProbeStub(t, func() error { return errors.New(breakerProbeFault) })

		want := []time.Duration{4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour}
		for i, gap := range want {
			*calls = 0 // one tick probes exactly once; the window shift asks nobody
			last := time.Now().UTC()
			breakerProbeTick(e, func(string) {})

			rec := readBreaker(e)
			if rec.State != breakerStateOpen {
				t.Fatalf("step %d: the record must stay open on a failed probe, got %+v", i, rec)
			}
			if n := *calls; n != 1 {
				t.Errorf("step %d: this tick probed %d times, want once", i, n)
			}
			if d := mustProbeStamp(t, rec.LastProbe).Sub(last); d > time.Second || d < -time.Second {
				t.Errorf("step %d: last probe = %s, want %s (the failing probe stamp, ±1s)", i, rec.LastProbe, last.Format(time.RFC3339))
			}
			booked := mustProbeStamp(t, rec.NextProbe).Sub(mustProbeStamp(t, rec.LastProbe))
			if d := booked - gap; d > time.Second || d < -time.Second {
				t.Errorf("step %d: booked gap %s, want %s (RFC3339 truncation ±1s)", i, booked, gap)
			}
			probeWindowElapsed(t, e, gap)
		}
	})

	// A fresh trip books the base gap on its first failure: no
	// booked window exists yet, so double-the-gap has nothing to
	// double and steps 2m→4m.
	t.Run("corrupt probe fields probe now and fall back to the base", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		e.Sandbox = "docker"
		if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: "recorded trip", Since: "2026-12-01T00:00:00Z", LastProbe: "garbage", NextProbe: "equally-garbage"}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		calls := breakerProbeStub(t, func() error { return errors.New(breakerProbeFault) })

		breakerProbeTick(e, func(string) {})

		if n := *calls; n != 1 {
			t.Fatalf("a corrupt window probed %d times, want once now", n)
		}
		rec := readBreaker(e)
		booked := mustProbeStamp(t, rec.NextProbe).Sub(mustProbeStamp(t, rec.LastProbe))
		if d := booked - 4*time.Minute; d > time.Second || d < -time.Second {
			t.Errorf("booked gap %s, want the base gap 4m", booked)
		}
	})

	t.Run("the substrate answered closes the record", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		e.Sandbox = "docker"
		since := time.Now().UTC().Add(-15 * time.Minute).Format(time.RFC3339)
		last := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
		reason := "sandbox runner exited 3 before starting the session: log absent, pass 6s"
		if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: reason, Since: since, LastProbe: last, NextProbe: last}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		calls := breakerProbeStub(t, func() error { return nil })
		var buf strings.Builder

		breakerProbeTick(e, func(s string) { buf.WriteString(s) })

		if n := *calls; n != 1 {
			t.Fatalf("the due window probed %d times, want once", n)
		}
		rec := readBreaker(e)
		if rec.State != breakerStateClosed {
			t.Errorf("a healthy probe must close the record, got %+v", rec)
		}
		if rec.Reason != reason || !strings.Contains(rec.Since, "T") {
			t.Errorf("the close must keep the recorded evidence, got %q / %q", rec.Reason, rec.Since)
		}
		if probeLast := rec.LastProbe; probeLast == last || !strings.Contains(probeLast, "T") {
			t.Errorf("last probe = %q, want freshened to the close moment (was %q)", probeLast, last)
		}
		if rec.NextProbe != "" {
			t.Errorf("a closed record books no window, got next %q", rec.NextProbe)
		}
		if !containsFragment(buf.String(), "queue: infra breaker probe: substrate answered — breaker closed; the next pass drains") {
			t.Errorf("the close did not announce itself, got:\n%s", buf.String())
		}
		if open, _ := breakerOpenNote(e); open {
			t.Errorf("the closed record still reads open")
		}
	})
}

func TestBreakerProbeSuccessResumesDrain(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := breakerEnv(t, pathDir)
	// An open record due for its first probe: since ten minutes back
	// clears the base gap, host mode has no substrate to call.
	since := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	reason := "sandbox runner exited 3 before starting the session: log absent, pass 4s"
	if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: reason, Since: since}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	var buf strings.Builder
	say := func(s string) { buf.WriteString(s) }

	// Pass one: the hold announces itself, the due tick closes without
	// probing, and the pass still stands held.
	tasks, err := claimDrainTasks(e, e.Repo, say)
	if err != nil {
		t.Fatalf("held pass: %v", err)
	}
	if tasks != nil {
		t.Errorf("the closing pass claimed %d tasks, want none", len(tasks))
	}
	out := buf.String()
	if !containsFragment(out, "queue: infra breaker OPEN — holding all claims") {
		t.Errorf("the held pass did not announce the hold, got:\n%s", out)
	}
	if !containsFragment(out, "queue: infra breaker probe: no sandbox substrate to probe — breaker closed; the next pass drains") {
		t.Errorf("the host-mode close did not announce itself, got:\n%s", out)
	}
	rec := readBreaker(e)
	if rec.State != breakerStateClosed || rec.Reason != reason || rec.NextProbe != "" {
		t.Errorf("record after the closing pass = %+v, want closed with the evidence kept", rec)
	}
	if rec.LastProbe != "" {
		t.Errorf("the host-mode close fabricated a probe stamp (%s) — no probe was asked", rec.LastProbe)
	}

	// Pass two: the record reads closed, the hold is gone, and the
	// queued issue claims with zero manual relabeling.
	buf.Reset()
	tasks, err = claimDrainTasks(e, e.Repo, say)
	if err != nil {
		t.Fatalf("resumed pass: %v\n%s", err, buf.String())
	}
	if len(tasks) != 1 {
		t.Fatalf("the pass after the close must claim, got %d tasks\n%s", len(tasks), buf.String())
	}
	if containsFragment(buf.String(), "infra breaker") {
		t.Errorf("the resumed pass still talks about the breaker, got:\n%s", buf.String())
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue edit 42") {
		t.Errorf("the resumed pass never moved a label, gh log:\n%s", ghLog)
	}
}

func TestBreakerHoldPassProbesDue(t *testing.T) {
	// The hold inside claimDrainTasks advances the probe schedule —
	// here in docker mode the due probe asks the faulted seam, books
	// the failure and every claim stays held.
	t.Run("docker mode books the failed probe", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		e.Sandbox = "docker"
		since := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
		if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: "recorded trip", Since: since}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		calls := breakerProbeStub(t, func() error { return errors.New(breakerProbeFault) })
		var buf strings.Builder

		tasks, err := claimDrainTasks(e, e.Repo, func(s string) { buf.WriteString(s) })
		if err != nil {
			t.Fatalf("claimDrainTasks: %v", err)
		}
		if tasks != nil {
			t.Errorf("the held pass claimed %d tasks, want none", len(tasks))
		}
		if n := *calls; n != 1 {
			t.Fatalf("the held pass probed %d times, want once", n)
		}
		if !containsFragment(buf.String(), "queue: infra breaker probe: substrate still down — holding; next probe by ") {
			t.Errorf("the booked failure did not announce itself, got:\n%s", buf.String())
		}
		rec := readBreaker(e)
		if rec.State != breakerStateOpen {
			t.Errorf("record = %+v, want still open", rec)
		}
		booked := mustProbeStamp(t, rec.NextProbe).Sub(mustProbeStamp(t, rec.LastProbe))
		if d := booked - 4*time.Minute; d > time.Second || d < -time.Second {
			t.Errorf("booked gap %s, want the first window 4m", booked)
		}
	})

	t.Run("an undue window writes nothing through the hold", func(t *testing.T) {
		pathDir := stubPath(t)
		e := breakerEnv(t, pathDir)
		e.Sandbox = "docker"
		since := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
		next := time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339)
		if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: "recorded trip", Since: since, NextProbe: next}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		before, err := os.ReadFile(e.BreakerStateFile)
		if err != nil {
			t.Fatal(err)
		}
		breakerProbeStub(t, func() error { return errors.New("must not fire") })

		tasks, err := claimDrainTasks(e, e.Repo, func(string) {})
		if err != nil {
			t.Fatalf("claimDrainTasks: %v", err)
		}
		if tasks != nil {
			t.Errorf("the held pass claimed %d tasks, want none", len(tasks))
		}
		after, err := os.ReadFile(e.BreakerStateFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("an undue hold pass rewrote the record:\n%s\n%s", before, after)
		}
	})
}

func TestBreakerSubstratePreflightAbortsClaiming(t *testing.T) {
	pathDir, data := drainSetup(t)
	// The full drain fixture with a green #646 sandbox report ahead of
	// the canary row: the pass must reach the substrate preflight and
	// die there, with the breaker opened behind it.
	stubBin(t, pathDir, "docker", sandboxDockerStubBody)
	e := breakerEnv(t, pathDir)
	e.UnitDir = t.TempDir()
	e.Sandbox = "docker"
	for _, key := range sandboxKnobFileKeys {
		t.Setenv(key, "")
	}
	script := sandboxStageScript(t, e, "8.8.8")
	t.Setenv("OPENCODE_VERSION", "8.8.8")
	sandboxStageMarker(t, e, "8.8.8")
	t.Setenv("QUEUE_SANDBOX", "docker")
	t.Setenv("QUEUE_DOCKER_SCRIPT", script)
	// The report resolves python3 beside the stubs (#413).
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+"/usr/bin")
	t.Run("a refused substrate opens the breaker and claims nothing", func(t *testing.T) {
		calls := breakerProbeStub(t, func() error { return errors.New(breakerProbeFault) })
		var buf strings.Builder
		say := func(s string) { buf.WriteString(s) }

		tasks, err := claimDrainTasks(e, e.Repo, say)
		if err == nil || len(tasks) != 0 {
			t.Fatalf("a capacity outage at claim entry must abort the pass, got (%d tasks, %v)", len(tasks), err)
		}
		var de DieError
		if !errors.As(err, &de) || !strings.Contains(err.Error(), "substrate preflight failed: fence-network capacity exhausted: "+breakerProbeFault) {
			t.Fatalf("want the substrate die, got: %v", err)
		}
		if n := *calls; n != 1 {
			t.Errorf("the pass consulted the seam %d times, want once", n)
		}
		out := buf.String()
		if !containsFragment(out, "sandbox preflight (QUEUE_SANDBOX=docker)") {
			t.Errorf("the pass log must carry the #646 report ahead of the canary, got:\n%s", out)
		}
		if !containsFragment(out, "queue: substrate preflight failed — holding this pass, nothing claimed") {
			t.Errorf("the pass log must announce the substrate hold, got:\n%s", out)
		}
		rec := readBreaker(e)
		if rec.State != breakerStateOpen || !strings.Contains(rec.Reason, "fence-network capacity exhausted") || rec.NextProbe != "" {
			t.Errorf("record after the aborted pass = %+v, want open on the capacity reason", rec)
		}
		ghLog, _ := envLog(t, "GH_STUB_LOG") // the pass dies before any gh call; an absent log passes
		if strings.Contains(ghLog, "issue edit") || strings.Contains(ghLog, "issue comment") {
			t.Errorf("the aborted pass moved a label or commented, gh log:\n%s", ghLog)
		}
	})

	t.Run("control: the same fixture claims through a healthy canary", func(t *testing.T) {
		// The fault subtest above left its abort record on the shared
		// env — close it here so this pass sees a healthy substrate.
		if err := writeBreaker(e, breakerRecord{State: breakerStateClosed}); err != nil {
			t.Fatalf("reset record closed: %v", err)
		}
		drainQueue(t, data, drainPRURL)
		stubLogPath := filepath.Join(filepath.Dir(pathDir), "sandbox.log")
		t.Setenv("STUB_SANDBOX_LOG", stubLogPath)
		// No seam stub here: the control proves the live canary
		// (`docker network create --internal` + rm against the stub
		// binary) answers healthy and lets the pass claim.

		var buf strings.Builder
		say := func(s string) { buf.WriteString(s) }
		tasks, err := claimDrainTasks(e, e.Repo, say)
		if err != nil {
			t.Fatalf("claimDrainTasks: %v\n%s", err, buf.String())
		}
		if len(tasks) != 1 {
			t.Fatalf("a healthy canary must let the pass claim, got %d tasks\n%s", len(tasks), buf.String())
		}
		if open := breakerOpen(e); open {
			t.Errorf("the healthy canary opened a record, want none")
		}
		if !containsFragment(buf.String(), "sandbox preflight (QUEUE_SANDBOX=docker)") {
			t.Errorf("the #646 report must have run ahead of the canary, got:\n%s", buf.String())
		}
		log, err := os.ReadFile(stubLogPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(log), "network create --internal factory-preflight-") {
			t.Errorf("the live canary never created a fence network, docker log:\n%s", log)
		}
	})
}

func TestBreakerSubstrateCanaryNetwork(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "docker", sandboxDockerStubBody)
	stubLogPath := filepath.Join(filepath.Dir(pathDir), "canary.log")
	t.Setenv("STUB_SANDBOX_LOG", stubLogPath)

	if err := breakerSubstrateProbeRun(); err != nil {
		t.Fatalf("the canary must pass against a daemon that starts networks, got: %v", err)
	}
	log, err := os.ReadFile(stubLogPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if len(lines) != 2 {
		t.Fatalf("the canary is exactly create + rm, docker log:\n%s", log)
	}
	create, rm := lines[0], lines[1]
	if !strings.Contains(create, "network create --internal factory-preflight-") {
		t.Errorf("the canary create lost its fencing, got %q", create)
	}
	if !strings.HasPrefix(rm, "network rm factory-preflight-") || filepath.Base(filepath.Clean(strings.TrimPrefix(rm, "network rm "))) != filepath.Base(filepath.Clean(strings.TrimPrefix(create, "network create --internal "))) {
		t.Errorf("the canary must rm the network it created, got %q after %q", rm, create)
	}
}

// mustProbeStamp parses an RFC3339 record stamp or fails the test.
func mustProbeStamp(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("%q is not RFC3339: %v", s, err)
	}
	return ts
}

// #1088: the co-victim half of the sibling rule. The tripper #42 and
// the co-victim #43 both die to the launcher within one pass — the
// trip verdict keys on raw evidence, so both enter the trip branch —
// but the co-victim enters it with the record already open. The
// episode stays one comment wide: #42 trips, posts the outage alert
// and requeues; #43 relabels back to Ready silently, no requeue note,
// no alert, no tally.
func TestBreakerRunCoVictimRequeuesSilently(t *testing.T) {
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
i=0
while [ ! -f "$BREAKER_TRIP_FILE" ] && [ "$i" -lt 500 ]; do
	i=$((i + 1))
	sleep 0.01 >/dev/null 2>&1
done
echo boom
exit 3`)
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
		t.Fatalf("want #42's trip line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — issue #43 requeued under the existing hold") {
		t.Fatalf("want #43's silent co-victim requeue, got:\n%s", out)
	}
	if strings.Contains(out, "unproductive tally frozen") {
		t.Fatalf("the co-victim requeues before any tally, got:\n%s", out)
	}
	rec := readBreaker(e)
	if rec.State != breakerStateOpen {
		t.Fatalf("record after the pass = %+v, want open", rec)
	}
	if !containsFragment(rec.Reason, "sandbox runner exited 3") {
		t.Errorf("trip reason lost the evidence: %q", rec.Reason)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, infraOutageAlertFirstLine); n != 1 {
		t.Fatalf("the episode posts %d outage alerts, want exactly 1; gh log:\n%s", n, ghLog)
	}
	if n := strings.Count(ghLog, requeueCommentPrefix); n != 1 {
		t.Fatalf("the episode carries %d requeue comments, want exactly 1 (the tripper's): gh log:\n%s", n, ghLog)
	}
	// The one requeue note is the tripper's; the co-victim's thread
	// carries only its initial claim comment — no requeue note, no
	// alert, no park diagnosis (AC4's absence half).
	for _, line := range strings.Split(ghLog, "\n") {
		if !strings.Contains(line, "issue comment 43") {
			continue
		}
		if !strings.Contains(line, "Queue drainer picked this up") {
			t.Errorf("the co-victim's thread got a non-claim comment: %s", line)
		}
	}
	if strings.Contains(ghLog, unproductiveCommentPrefix) {
		t.Errorf("the co-victim pass parked a sibling, gh log:\n%s", ghLog)
	}

	// The replay while the episode is open: claims hold, no session
	// starts, and the episode's one comment stays one.
	sessions := sessionCount(t)
	out, err = Run(e)
	if err != nil {
		t.Fatalf("held Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — holding all claims") {
		t.Fatalf("want the hold line on the next pass, got:\n%s", out)
	}
	if got := sessionCount(t); got != sessions {
		t.Errorf("the held pass launched %d more sessions, want none", got-sessions)
	}
	ghLog, err = envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, infraOutageAlertFirstLine); n != 1 {
		t.Errorf("a replay while the episode is open re-posted the alert; gh log:\n%s", ghLog)
	}
}

// TestPostInfraOutageAlertDedupsPerEpisode pins the coalesced alert's
// own contract (issue #1088 AC3/AC4): a fresh episode posts once on
// the tripper's thread, a thread that already carries the alert
// re-posts nothing (the first-line read dedups), and a refused post
// stays best-effort — one WARNING, never a failure.
func TestPostInfraOutageAlertDedupsPerEpisode(t *testing.T) {
	e, data := relabelEnv(t)
	e.BreakerStateFile = filepath.Join(t.TempDir(), "breaker.json")
	now := time.Now().UTC()
	if err := writeBreaker(e, breakerRecord{
		State:     breakerStateOpen,
		Reason:    "substrate down",
		Since:     now.Format(time.RFC3339),
		NextProbe: now.Add(30 * time.Minute).Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	var said []string
	say := func(s string) { said = append(said, s) }
	reason := "infra failure: sandbox runner exited 3 before starting the session"
	postInfraOutageAlert(e, "mlhamel/factory", "42", reason, say)
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "issue comment 42"); n != 1 {
		t.Fatalf("fresh episode posted %d comments, want 1; gh log:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, infraOutageAlertFirstLine) {
		t.Fatalf("the posted body lost the alert first line; gh log:\n%s", ghLog)
	}
	if len(said) != 0 {
		t.Fatalf("a posted alert says nothing, got %q", said)
	}
	// The dedup read: the seeded thread — first line matching, detail
	// whatever the episode wrote — re-posts nothing.
	fixture := `{"comments":[{"body":"` + infraOutageAlertFirstLine + `\n\nEpisode opened by issue #42 — ` + reason + `.\n\nNext probe: ` + now.Add(30*time.Minute).Format("2006-01-02 15:04 MST") + `."}]}`
	if err := os.WriteFile(filepath.Join(data, "comments-42"), []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	postInfraOutageAlert(e, "mlhamel/factory", "42", reason, say)
	ghLog, err = envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "issue comment 42"); n != 1 {
		t.Fatalf("the deduped episode re-posted (%d comments); gh log:\n%s", n, ghLog)
	}
	// The unreadable thread fails open — the episode re-comments
	// rather than silently dropping the alert.
	if err := os.Remove(filepath.Join(data, "comments-42")); err != nil {
		t.Fatal(err)
	}
	postInfraOutageAlert(e, "mlhamel/factory", "42", reason, say)
	ghLog, err = envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "issue comment 42"); n != 2 {
		t.Fatalf("a broken dedup read must fail open to one re-post; gh log:\n%s", ghLog)
	}
	// The refused post: best-effort, one WARNING, the episode's
	// status lines carry the outage instead.
	t.Setenv("GH_STUB_COMMENT_RC", "1")
	said = nil
	postInfraOutageAlert(e, "mlhamel/factory", "42", reason, say)
	if len(said) != 1 || !strings.Contains(said[0], "WARNING could not post the outage alert on issue #42") {
		t.Fatalf("refused post must warn once, got %q", said)
	}
}
