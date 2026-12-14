package queue

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lintRec builds a state record for fixtures: age is how old the
// CheckedAt stamp should read when the test writes it.
func lintRec(head, verdict, failure string, age time.Duration) lintRecord {
	return lintRecord{
		Head:      head,
		Verdict:   verdict,
		Failure:   failure,
		CheckedAt: time.Now().Add(-age).UTC().Format(time.RFC3339),
	}
}

func writeLintState(t *testing.T, stateFile string, rec lintRecord) {
	t.Helper()
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(stateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readLintState(t *testing.T, stateFile string) lintRecord {
	t.Helper()
	data, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("lint state %s: %v", stateFile, err)
	}
	var rec lintRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("lint state %s is not a record: %s", stateFile, data)
	}
	return rec
}

// lintEnv extends drainEnv with the single knob the sensor needs: the
// state file's path (DefaultBranch still falls back to master).
func lintEnv(t *testing.T, pathDir string) (*Env, string) {
	t.Helper()
	e := drainEnv(t, pathDir)
	stateFile := filepath.Join(filepath.Dir(pathDir), "lint-state.json")
	e.LintStateFile = stateFile
	return e, stateFile
}

// makeLintStubBody stands in for make: rc through MAKE_STUB_LINT_RC,
// invocations logged to MAKE_STUB_LOG, and one canned lint-renames
// failure shape on the red path (firstLintFailure's step parsing is
// unit-tested directly, so the stub needs only one failure signature).
const makeLintStubBody = `if [ -n "${MAKE_STUB_LOG:-}" ]; then echo "make $*" >> "$MAKE_STUB_LOG"; fi
if [ "${MAKE_STUB_LINT_RC:-0}" != 0 ]; then
  echo "lint-renames: 3 stale invocation(s) found; remove them or extend the allowlist in renames.list" >&2
fi
exit "${MAKE_STUB_LINT_RC:-0}"`

func stubMakeLint(t *testing.T, pathDir string) {
	t.Helper()
	stubBin(t, pathDir, "make", makeLintStubBody)
	t.Setenv("MAKE_STUB_LOG", filepath.Join(filepath.Dir(pathDir), "make.log"))
}

func lintMakeCalls(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("MAKE_STUB_LOG"))
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "make lint")
}

const lintTestHead = "ccfdcf5bc00000000000000000000000000000"

func TestLintProbeRecordsGreenVerdict(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, stateFile := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)

	out, _ := lintProbe(e)
	want := "queue: lint sensor: master ccfdcf5 green (make lint, 0s)"
	if !containsWholeLine(out, want) {
		t.Fatalf("probe output missing %q:\n%s", want, out)
	}
	rec := readLintState(t, stateFile)
	if rec.Head != lintTestHead || rec.Verdict != lintGreen || rec.Failure != "" || rec.CheckedAt == "" {
		t.Fatalf("record = %+v", rec)
	}
	if got := lintMakeCalls(t); got != 1 {
		t.Fatalf("make invocations = %d, want 1", got)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "worktree add --detach") || !strings.Contains(gitLog, "worktree remove --force") {
		t.Fatalf("the probe must build and remove its scratch worktree:\n%s", gitLog)
	}
	if !strings.Contains(gitLog, filepath.Join("worktrees", lintScratchDir)) {
		t.Fatalf("the scratch worktree must sit under the queue worktrees dir as %q :\n%s", lintScratchDir, gitLog)
	}
}

func TestLintProbeCachesByHead(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, stateFile := lintEnv(t, pathDir)
	e.Verbose = true
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)

	lintProbe(e)
	out, _ := lintProbe(e)
	want := "queue: run pass: housekeeping — master ccfdcf5 verdict cached (green, 0 min ago)"
	if !containsWholeLine(out, want) {
		t.Fatalf("cache-hit output missing %q:\n%s", want, out)
	}
	if got := lintMakeCalls(t); got != 1 {
		t.Fatalf("make invocations after two passes = %d, want 1", got)
	}

	// A sha bump is the one cache condition a stored verdict can never
	// stand in for.
	bumped := "9ff9ff9abc00000000000000000000000000000"
	t.Setenv("GIT_STUB_UPSTREAM", bumped)
	lintProbe(e)
	if got := lintMakeCalls(t); got != 2 {
		t.Fatalf("make invocations after the sha bump = %d, want 2", got)
	}
	if rec := readLintState(t, stateFile); rec.Head != bumped || rec.Verdict != lintGreen {
		t.Fatalf("record after the bump = %+v", rec)
	}
}

func TestLintProbeReprobesStaleVerdict(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, stateFile := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)
	writeLintState(t, stateFile, lintRec(lintTestHead, lintGreen, "", 25*time.Hour))

	lintProbe(e)
	if got := lintMakeCalls(t); got != 1 {
		t.Fatalf("make invocations on a stale verdict = %d, want 1", got)
	}
	if rec := readLintState(t, stateFile); rec.Verdict != lintGreen || rec.CheckedAt == "" {
		t.Fatalf("record after the reprobe = %+v", rec)
	}
}

func TestLintProbeRedRecordsFirstFailure(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, stateFile := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)
	t.Setenv("MAKE_STUB_LINT_RC", "1")

	out, _ := lintProbe(e)
	want := "queue: lint sensor: master ccfdcf5 RED (make lint, 0s) — first failure: lint-renames; new drain claims frozen until a green verdict"
	if !containsWholeLine(out, want) {
		t.Fatalf("red output missing %q:\n%s", want, out)
	}
	if rec := readLintState(t, stateFile); rec.Verdict != lintRed || rec.Failure != "lint-renames" {
		t.Fatalf("record = %+v, want red with the first failing step", rec)
	}
}

func TestLintProbeUnknownOnMakeUnavailable(t *testing.T) {
	pathDir, _ := drainSetup(t) // PATH holds only the stubs — no make
	e, stateFile := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)

	out, _ := lintProbe(e)
	if !containsFragment(out, "queue: lint sensor: WARNING master ccfdcf5 unproven (make unavailable") {
		t.Fatalf("unknown output missing the unproven warning:\n%s", out)
	}
	if containsFragment(out, "master lint: RED") {
		t.Fatalf("an unrunnable gate must not read as red:\n%s", out)
	}
	if rec, err := os.ReadFile(stateFile); err != nil || !strings.Contains(string(rec), `"verdict": "unknown"`) {
		t.Fatalf("state file = %q, err %v — want the unknown verdict kept for the status surface", rec, err)
	}
	// An unknown verdict is never a cache stand-in: the next pass
	// reprobes.
	out2, _ := lintProbe(e)
	if !containsFragment(out2, "queue: lint sensor: WARNING master ccfdcf5 unproven (make unavailable") {
		t.Fatalf("an unknown verdict must not be cached, second pass:\n%s", out2)
	}
}

func TestLintProbeUnknownOnWorktreeFailure(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, stateFile := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)
	t.Setenv("GIT_STUB_WORKTREE_DETACH_RC", "1")

	out, _ := lintProbe(e)
	want := "queue: lint sensor: WARNING master ccfdcf5 unproven (scratch worktree of origin/master failed (exit status 1)) — claims not frozen"
	if !containsWholeLine(out, want) {
		t.Fatalf("worktree-failure output missing %q:\n%s", want, out)
	}
	rec := readLintState(t, stateFile)
	if rec.Verdict != lintUnknown {
		t.Fatalf("record verdict = %q, want unknown", rec.Verdict)
	}
}

func TestLintProbeUnreadableHeadKeepsVerdict(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, stateFile := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", "") // rev-parse answers an empty head
	seeded := lintRec(lintTestHead, lintGreen, "", time.Hour)
	writeLintState(t, stateFile, seeded)

	out, _ := lintProbe(e)
	want := "queue: lint sensor: WARNING cannot resolve origin/master head (no output) — keeping the last verdict, claims not frozen"
	if !containsWholeLine(out, want) {
		t.Fatalf("unreadable-head output missing %q:\n%s", want, out)
	}
	if got := lintMakeCalls(t); got != 0 {
		t.Fatalf("no lint can be judged without a head, make invocations = %d", got)
	}
	if rec := readLintState(t, stateFile); rec.CheckedAt != seeded.CheckedAt {
		t.Fatalf("record rewritten without a probe: %+v", rec)
	}
}

func TestLintFreezeGate(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e, stateFile := lintEnv(t, pathDir)
	if _, ok := lintFreeze(e, lintTestHead); ok {
		t.Fatal("a missing verdict must not freeze claims")
	}
	if out, _ := lintFreeze(e, lintTestHead); !containsWholeLine(out, "queue: lint sensor: WARNING no readable master verdict — new drain claims proceed, fail-open") {
		t.Fatalf("missing-verdict warning line:\n%s", out)
	}

	green := lintRec(lintTestHead, lintGreen, "", time.Hour)
	writeLintState(t, stateFile, green)
	if line, ok := lintFreeze(e, lintTestHead); ok || line != "" {
		t.Fatalf("a green verdict must not freeze: %q, %v", line, ok)
	}

	unknown := lintRec(lintTestHead, lintUnknown, "make lint", time.Hour)
	writeLintState(t, stateFile, unknown)
	if _, ok := lintFreeze(e, lintTestHead); ok {
		t.Fatal("an unknown verdict must not freeze claims")
	}

	stale := lintRec(lintTestHead, lintRed, "lint-renames", 25*time.Hour)
	writeLintState(t, stateFile, stale)
	line, ok := lintFreeze(e, lintTestHead)
	if ok {
		t.Fatalf("a stale verdict fails open: %q", line)
	}
	want := "queue: lint sensor: WARNING the red verdict is stale (over 24h0m0s old) — new drain claims proceed, fail-open"
	if !containsWholeLine(line, want) {
		t.Fatalf("stale warning line = %q, want %q", line, want)
	}

	fresh := lintRec(lintTestHead, lintRed, "lint-renames", time.Hour)
	writeLintState(t, stateFile, fresh)
	line, ok = lintFreeze(e, lintTestHead)
	if !ok {
		t.Fatalf("a fresh red verdict must freeze the claims, line %q", line)
	}
	want = "queue: master lint: RED since " + fresh.CheckedAt + " (first failure: lint-renames) — claims paused\n"
	if line != want {
		t.Fatalf("freeze line = %q, want %q", line, want)
	}

	t.Setenv("FACTORY_LINT_SENSOR", "off")
	if line, ok := lintFreeze(e, lintTestHead); line != "" || ok {
		t.Fatalf("the off switch must stop the freeze: %q, %v", line, ok)
	}
}

// The freeze is pinned to the head this pass resolved: a record for
// another sha, or a pass that could not resolve a head at all (""), is
// not evidence about what this pass would claim — nothing freezes.
func TestLintFreezeRequiresResolvedHead(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e, stateFile := lintEnv(t, pathDir)
	writeLintState(t, stateFile, lintRec(lintTestHead, lintRed, "lint-renames", time.Hour))

	if line, ok := lintFreeze(e, ""); line != "" || ok {
		t.Fatalf("an unresolvable head must freeze nothing, got %q %v", line, ok)
	}
	if line, ok := lintFreeze(e, "aaaabbbbccccddddeeeeffff0000111122223333"); line != "" || ok {
		t.Fatalf("a verdict for another sha must freeze nothing, got %q %v", line, ok)
	}
	if _, ok := lintFreeze(e, lintTestHead); !ok {
		t.Fatal("the same-sha red verdict still freezes")
	}
}

// The staleness cap boundary: a verdict just inside the cap is still
// fresh, one second past is stale and fails open.
func TestLintStalenessBoundary(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e, stateFile := lintEnv(t, pathDir)

	inside := lintRec(lintTestHead, lintRed, "lint-renames", lintStaleAfter-time.Second)
	writeLintState(t, stateFile, inside)
	if !lintRecordFresh(inside) {
		t.Fatalf("a %s-old verdict must read as fresh", lintStaleAfter-time.Second)
	}
	if _, ok := lintFreeze(e, lintTestHead); !ok {
		t.Fatal("a fresh red verdict at the inside edge of the cap still freezes")
	}

	past := lintRec(lintTestHead, lintRed, "lint-renames", lintStaleAfter+time.Second)
	writeLintState(t, stateFile, past)
	if lintRecordFresh(past) {
		t.Fatalf("a %s-old verdict must read as stale", lintStaleAfter+time.Second)
	}
	if _, ok := lintFreeze(e, lintTestHead); ok {
		t.Fatal("a red verdict one second past the cap must fail open")
	}
}

// A record whose verdict is outside green|red|unknown reads as no
// record at all: the status stays silent and the claim gate warns
// fail-open instead of trusting an unknown shape.
func TestLintRecordRejectsForeignVerdicts(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e, stateFile := lintEnv(t, pathDir)
	writeLintState(t, stateFile, lintRec(lintTestHead, "purple", "", time.Hour))
	if _, ok := readLintRecord(e); ok {
		t.Fatal("a foreign verdict must read as no record")
	}
	var b strings.Builder
	renderLintStatus(&b, e)
	if b.Len() != 0 {
		t.Fatalf("a foreign verdict must silence the status block, got %q", b.String())
	}
	line, ok := lintFreeze(e, lintTestHead)
	if ok {
		t.Fatal("a foreign verdict must freeze nothing")
	}
	if !containsWholeLine(line, "queue: lint sensor: WARNING no readable master verdict — new drain claims proceed, fail-open") {
		t.Fatalf("foreign-verdict freeze warning = %q", line)
	}
}

// A record that cannot land must not vanish silently: writeLintRecord
// surfaces the error and the probe warns one line; the unrecorded
// verdict simply re-probes next pass (the cache only reads a readable
// record).
func TestWriteLintRecordSurfacesError(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, _ := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)
	blocker := filepath.Join(filepath.Dir(pathDir), "blocker")
	if err := os.WriteFile(blocker, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.LintStateFile = filepath.Join(blocker, "lint-state.json")
	if err := writeLintRecord(e, lintRec(lintTestHead, lintGreen, "", time.Hour)); err == nil {
		t.Fatal("a record write over a non-directory parent must fail")
	}
	out, _ := lintProbe(e)
	if !containsFragment(out, "WARNING could not write lint-state.json (") || !containsFragment(out, " — the next pass re-probes\n") {
		t.Fatalf("the probe must warn when the record cannot be written:\n%s", out)
	}
}

// The add-error branch prunes stale scratch metadata and retries the
// add once — a crashed pass that left the worktree registered while
// its directory was swept must not dead-end every later probe — and
// the next probe, with the failure gone, re-probes (unknown verdicts
// are not cached) and records green again.
func TestLintGatePrunesAndRetriesAfterAddFailure(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubMakeLint(t, pathDir)
	e, stateFile := lintEnv(t, pathDir)
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)
	t.Setenv("GIT_STUB_WORKTREE_DETACH_RC", "1")

	out, _ := lintProbe(e)
	want := "queue: lint sensor: WARNING master ccfdcf5 unproven (scratch worktree of origin/master failed (exit status 1)) — claims not frozen"
	if !containsWholeLine(out, want) {
		t.Fatalf("retried add failure output missing %q:\n%s", want, out)
	}
	if rec := readLintState(t, stateFile); rec.Verdict != lintUnknown {
		t.Fatalf("a failed gate records unknown, got %+v", rec)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if adds := strings.Count(gitLog, "worktree add --detach"); adds != 2 {
		t.Fatalf("the failed add must be retried once, git log:\n%s", gitLog)
	}
	if prunes := strings.Count(gitLog, "worktree prune"); prunes != 1 {
		t.Fatalf("the failed add branch must prune stale scratch metadata, git log:\n%s", gitLog)
	}

	os.Unsetenv("GIT_STUB_WORKTREE_DETACH_RC")
	out2, _ := lintProbe(e)
	if !containsFragment(out2, "queue: lint sensor: master ccfdcf5 green (make lint, ") {
		t.Fatalf("the recovered pass must record green, got:\n%s", out2)
	}
	if rec := readLintState(t, stateFile); rec.Verdict != lintGreen {
		t.Fatalf("the recovered pass must record a green verdict, got %+v", rec)
	}
}

func TestRenderLintStatus(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e, stateFile := lintEnv(t, pathDir)

	var b strings.Builder
	renderLintStatus(&b, e)
	if b.Len() != 0 {
		t.Fatalf("no verdict recorded yet — the status block must stay silent, got %q", b.String())
	}

	green := lintRec(lintTestHead, lintGreen, "", 5*time.Minute)
	writeLintState(t, stateFile, green)
	b.Reset()
	renderLintStatus(&b, e)
	want := "queue: master lint: green (ccfdcf5, 5 min ago)\n"
	if b.String() != want {
		t.Fatalf("green status = %q, want %q", b.String(), want)
	}

	red := lintRec(lintTestHead, lintRed, "lint-stubs", time.Hour)
	writeLintState(t, stateFile, red)
	b.Reset()
	renderLintStatus(&b, e)
	want = "queue: master lint: RED since " + red.CheckedAt + " (first failure: lint-stubs) — claims paused\n"
	if b.String() != want {
		t.Fatalf("red status = %q, want %q", b.String(), want)
	}

	stale := lintRec(lintTestHead, lintRed, "lint-stubs", 25*time.Hour)
	writeLintState(t, stateFile, stale)
	b.Reset()
	renderLintStatus(&b, e)
	want = "queue: WARNING master lint: red verdict is stale (over 24h0m0s old) — claims not frozen, fail-open\n"
	if b.String() != want {
		t.Fatalf("stale-red status = %q, want %q", b.String(), want)
	}

	unknown := lintRec(lintTestHead, lintUnknown, "make lint", time.Hour)
	writeLintState(t, stateFile, unknown)
	b.Reset()
	renderLintStatus(&b, e)
	want = "queue: WARNING master lint: verdict unknown — the last probe failed, claims not frozen (fail-open)\n"
	if b.String() != want {
		t.Fatalf("unknown status = %q, want %q", b.String(), want)
	}

	t.Setenv("FACTORY_LINT_SENSOR", "off")
	b.Reset()
	renderLintStatus(&b, e)
	if b.Len() != 0 {
		t.Fatalf("the off switch must silence the status block, got %q", b.String())
	}
}

func TestLintAgePhrase(t *testing.T) {
	cases := []struct {
		age  time.Duration
		want string
	}{
		{30 * time.Second, "0 min ago"},
		{5 * time.Minute, "5 min ago"},
		{59 * time.Minute, "59 min ago"},
		{26 * time.Hour, "26 h ago"},
		{73 * time.Hour, "3 d ago"},
	}
	for _, tc := range cases {
		rec := lintRec(lintTestHead, lintGreen, "", tc.age)
		if got := lintAgePhrase(rec); got != tc.want {
			t.Errorf("age %s: lintAgePhrase = %q, want %q", tc.age, got, tc.want)
		}
	}
	rec := lintRecord{CheckedAt: "not-a-stamp"}
	if got := lintAgePhrase(rec); got != "unknown" {
		t.Errorf("undatable stamp: lintAgePhrase = %q, want %q", got, "unknown")
	}
}

func TestShortSha(t *testing.T) {
	if got := shortSha(lintTestHead); got != "ccfdcf5" {
		t.Fatalf("shortSha = %q, want ccfdcf5", got)
	}
	if got := shortSha("abcdef1"); got != "abcdef1" {
		t.Fatalf("short sha passes through, got %q", got)
	}
}

func TestLintSensorEnabled(t *testing.T) {
	pathDir, _ := drainSetup(t)
	var e Env // zero env: no state file wired — the sensor stays off
	if lintSensorEnabled(&e) {
		t.Fatal("a zero env must not arm the sensor")
	}
	e = *drainEnv(t, pathDir)
	e.LintStateFile = filepath.Join(filepath.Dir(pathDir), "lint-state.json")
	if !lintSensorEnabled(&e) {
		t.Fatal("a wired state file arms the sensor")
	}
	t.Setenv("FACTORY_LINT_SENSOR", "off")
	if lintSensorEnabled(&e) {
		t.Fatal("FACTORY_LINT_SENSOR=off kills the sensor")
	}
	t.Setenv("FACTORY_LINT_SENSOR", " ON ")
	if !lintSensorEnabled(&e) {
		t.Fatal("anything but off keeps the sensor armed")
	}
}

func TestFirstLintFailureParsesSteps(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"step signature", "make: gofmt check\nfoo.go: unformatted: bar\nexit 1", "gofmt"},
		{"earliest signature wins", "vet ok\nlint-stubs: 1 unclaimed marker\n...\ngofmt: unformatted: baz", "lint-stubs"},
		{"vet diagnostic", "foo_test.go:12:3: bar baz qux", "go vet"},
		{"hooks signature", "make: *** [lint-hooks] Error 1\nlint-hooks: prek reported hook findings under .\nexit 1", "lint-hooks"},
		{"nothing recognized", "make: *** [all] Error 1", "make lint"},
	}
	for _, tc := range cases {
		if got := firstLintFailure(tc.out); got != tc.want {
			t.Errorf("%s: firstLintFailure = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The Run-level freeze test: a fresh red master verdict pauses new
// claims. The red record is seeded for the current origin head so the
// probe cache-hits (a real pass on an unchanged red master reads
// state only) — if the probe instead went through the gate it would
// overwrite the verdict with unknown (the PATH here carries no make)
// and the test would fail on the freeze line, never silently pass.
// Review passes are structurally unaffected: reviewPrepare runs above
// the gate in run.go, and the freeze only wraps claimDrainTasks.
func TestRunRedVerdictFreezesClaims(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	stateFile := filepath.Join(filepath.Dir(pathDir), "lint-state.json")
	e.LintStateFile = stateFile
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)
	writeLintState(t, stateFile, lintRec(lintTestHead, lintRed, "lint-renames", time.Hour))

	var progress bytes.Buffer
	e.Progress = &progress
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "(first failure: lint-renames) — claims paused") {
		t.Fatalf("a fresh red verdict must announce the freeze:\n%s", out)
	}
	if containsFragment(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("a frozen pass must not call the queue empty — the freeze line above already explains the pause:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue comment 42") || strings.Contains(ghLog, "issue edit 42") {
		t.Fatalf("issue 42 must stay unclaimed while master is red, gh log:\n%s", ghLog)
	}
}

// The off knob at Run level: no probe output anywhere, no freeze
// verdict consulted, claims proceed exactly as the sensor didn't
// exist — the pre-#666 shape.
func TestRunLintSensorOffClaimsProceed(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	stateFile := filepath.Join(filepath.Dir(pathDir), "lint-state.json")
	e.LintStateFile = stateFile
	t.Setenv("GIT_STUB_UPSTREAM", lintTestHead)
	writeLintState(t, stateFile, lintRec(lintTestHead, lintRed, "lint-renames", time.Hour))
	t.Setenv("FACTORY_LINT_SENSOR", "off")

	var progress bytes.Buffer
	e.Progress = &progress
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if containsFragment(out, "master lint") || containsFragment(out, "lint sensor") {
		t.Fatalf("a disabled sensor must leave no trace in the pass output:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue comment 42") {
		t.Fatalf("issue 42 must be claimed with the sensor off, gh log:\n%s", ghLog)
	}
}
