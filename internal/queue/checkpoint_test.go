package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubCheckpointEnv mirrors the worktrees-test stub shape: a PATH-only
// stub dir for git, the git stub log beside it, and an env whose
// default branch is pinned so the base-branch guard never reaches the
// network. extra answers extra git stub knobs by name; ok values
// override the empty default.
func stubCheckpointEnv(t *testing.T, extra map[string]string) (*Env, string) {
	t.Helper()
	// stubPath owns PATH: the returned dir hosts only stub
	// executables, so git resolves to the fixture, never the real
	// binary; its parent carries the stub log.
	base := stubPath(t)
	stubBin(t, base, "git", gitStubBody)
	t.Setenv("GIT_STUB_LOG", filepath.Join(base, "git.log"))
	t.Setenv("GIT_STUB_BRANCH", "feat/checkpoint")
	for k, v := range extra {
		t.Setenv(k, v)
	}
	return &Env{
		Repo:          "mlhamel/factory",
		LogDir:        base,
		DefaultBranch: "master",
	}, base
}

func TestSlotCheckpointPresent(t *testing.T) {
	fresh := time.Now().Add(-4 * time.Minute).Format(time.RFC3339)
	e, _ := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_ORIGIN_REF": "abc123def456",
		"GIT_STUB_SHOW_DATE":  fresh,
		"GIT_STUB_REVLIST":    "2",
	})
	cp, ok := slotCheckpoint(e, "/tmp/any-slot")
	if !ok {
		t.Fatal("expected ok=true for a repo the stub answers for")
	}
	if cp.Branch != "feat/checkpoint" {
		t.Fatalf("branch = %q, want feat/checkpoint", cp.Branch)
	}
	if cp.PushedAt.IsZero() {
		t.Fatal("expected the pushed tip date to parse")
	}
	if got := nowForTest().Sub(cp.PushedAt); int(got.Minutes()) != 4 {
		t.Fatalf("pushed tip age = %v, want ~4m", got)
	}
	if cp.Unpushed != 2 {
		t.Fatalf("unpushed = %d, want 2", cp.Unpushed)
	}
}

func TestSlotCheckpointNeverPushed(t *testing.T) {
	e, _ := stubCheckpointEnv(t, nil)
	cp, ok := slotCheckpoint(e, "/tmp/any-slot")
	if !ok {
		t.Fatal("expected ok=true: the branch exists, only the push is missing")
	}
	if !cp.PushedAt.IsZero() {
		t.Fatal("expected a zero pushed tip when the remote ref is unknown")
	}
	if cp.Unpushed != 0 {
		t.Fatalf("unpushed = %d, want 0 (no commits past the base either)", cp.Unpushed)
	}
}

// A first-push failure is exactly this shape: commits on the branch,
// no pushed tip, so the un-pushed count reads against the claim's
// base branch instead — the work must stay visible (#1031).
func TestSlotCheckpointNeverPushedCountsBase(t *testing.T) {
	e, _ := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_REVLIST": "3",
	})
	cp, ok := slotCheckpoint(e, "/tmp/any-slot")
	if !ok {
		t.Fatal("expected ok=true for a repo the stub answers for")
	}
	if !cp.PushedAt.IsZero() {
		t.Fatal("expected a zero pushed tip when the remote ref is unknown")
	}
	if cp.Unpushed != 3 {
		t.Fatalf("unpushed = %d, want 3 (base-branch count when never pushed)", cp.Unpushed)
	}
}

// DefaultBranch unset must resolve the base from the slot's own
// origin/HEAD — a local read; EffectiveDefaultBranch's ls-remote
// probe would hang a network call on every render path (#1031).
func TestSlotCheckpointBaseFromOriginHead(t *testing.T) {
	e, base := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_BRANCH": "main",
		"GIT_STUB_SYMREF": "origin/main",
	})
	e.DefaultBranch = "" // no operator pin: the slot's origin/HEAD decides
	cp, ok := slotCheckpoint(e, "/tmp/any-slot")
	if !ok || !cp.PushedAt.IsZero() || cp.Branch != "" {
		t.Fatalf("expected the seeded-on-base short circuit, got %+v ok=%v", cp, ok)
	}
	log, err := os.ReadFile(filepath.Join(base, "git.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), "ls-remote") {
		t.Fatalf("base resolution must stay a local read, log shows:\n%s", log)
	}
}

// With no pin and no origin/HEAD to resolve, both defaults guard: a
// main-based repo whose symbolic ref is gone still seeds cleanly.
func TestSlotCheckpointBaseDefaults(t *testing.T) {
	e, _ := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_BRANCH": "main",
		// GIT_STUB_SYMREF unset: the symbolic-ref read exits 1.
	})
	e.DefaultBranch = ""
	cp, ok := slotCheckpoint(e, "/tmp/any-slot")
	if !ok || !cp.PushedAt.IsZero() || cp.Branch != "" {
		t.Fatalf("expected the master/main fallback guard, got %+v ok=%v", cp, ok)
	}
}

func TestSlotCheckpointBaseBranchShortCircuit(t *testing.T) {
	e, base := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_BRANCH": "master",
	})
	cp, ok := slotCheckpoint(e, "/tmp/any-slot")
	if !ok || !cp.PushedAt.IsZero() {
		t.Fatal("expected a plain ok with no pushed state on the base branch")
	}
	log, err := os.ReadFile(filepath.Join(base, "git.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), "rev-parse") || strings.Contains(string(log), "rev-list") {
		t.Fatalf("base branch must skip the pushed-tip probes, log shows:\n%s", log)
	}
}

func TestSlotCheckpointUnreadable(t *testing.T) {
	e, _ := stubCheckpointEnv(t, nil)
	if _, ok := slotCheckpoint(e, ""); ok {
		t.Fatal("expected ok=false for an empty dir")
	}
}

// nowForTest pins the wall clock the checkpoint ages are measured
// against to the real now — the stub's GIT_STUB_SHOW_DATE is composed
// from the same clock in the tests that set it.
func nowForTest() time.Time { return time.Now() }

func TestCheckpointSegment(t *testing.T) {
	claimed := nowForTest().Add(-20 * time.Minute)
	now := claimed.Add(20 * time.Minute)
	e := &Env{DefaultBranch: "master"}
	healthy := "checkpoint 4m ago · feat/checkpoint"
	if got := checkpointSegment(e, checkpointInfo{
		Branch:   "feat/checkpoint",
		PushedAt: now.Add(-4 * time.Minute),
	}, claimed, now); got != healthy {
		t.Fatalf("healthy segment = %q, want %q", got, healthy)
	}
	unpushed := "checkpoint none — 20m (grace 15m) — past grace, unhealthy"
	if got := checkpointSegment(e, checkpointInfo{
		Branch: "feat/checkpoint",
	}, claimed, now); got != unpushed {
		t.Fatalf("never-pushed segment = %q, want %q", got, unpushed)
	}
	// Within grace, committed-but-unpushed work is named on the row.
	young := "checkpoint none — 10m, 3 unpushed (grace 15m)"
	if got := checkpointSegment(e, checkpointInfo{
		Branch:   "feat/checkpoint",
		Unpushed: 3,
	}, claimed, now.Add(-10*time.Minute)); got != young {
		t.Fatalf("young unpushed segment = %q, want %q", got, young)
	}
	nobranch := "checkpoint none — branch unknown, 20m since claim (grace 15m) — past grace, unhealthy"
	if got := checkpointSegment(e, checkpointInfo{}, claimed, now); got != nobranch {
		t.Fatalf("not-branched segment = %q, want %q", got, nobranch)
	}
	stale := "checkpoint 40m ago · feat/checkpoint — past grace, unhealthy"
	if got := checkpointSegment(e, checkpointInfo{
		Branch:   "feat/checkpoint",
		PushedAt: now.Add(-40 * time.Minute),
	}, claimed, now); got != stale {
		t.Fatalf("stale segment = %q, want %q", got, stale)
	}
	// Push-failed: the committed work the tip does not reach is named.
	failed := "checkpoint 4m ago · feat/checkpoint, 7 unpushed"
	if got := checkpointSegment(e, checkpointInfo{
		Branch:   "feat/checkpoint",
		PushedAt: now.Add(-4 * time.Minute),
		Unpushed: 7,
	}, claimed, now); got != failed {
		t.Fatalf("push-failed segment = %q, want %q", got, failed)
	}
}

func TestCheckpointGraceOverride(t *testing.T) {
	claimed := time.Now().Add(-8 * time.Minute)
	now := claimed.Add(8 * time.Minute)
	e := &Env{CheckpointGrace: "5"}
	want := "checkpoint none — 8m (grace 5m) — past grace, unhealthy"
	cp := checkpointInfo{Branch: "none-yet"}
	if got := checkpointSegment(e, cp, claimed, now); got != want {
		t.Fatalf("override segment = %q, want %q", got, want)
	}
	// Within the tightened grace: healthy, no suffix.
	cp.Branch = "feat/checkpoint"
	cp.PushedAt = now.Add(-2 * time.Minute)
	want = "checkpoint 2m ago · feat/checkpoint"
	if got := checkpointSegment(e, cp, claimed, now); got != want {
		t.Fatalf("override healthy segment = %q, want %q", got, want)
	}
	// Garbage and <1 fall back to the 15-minute default.
	for _, bad := range []string{"", "0", "-3", "soon"} {
		if got := (&Env{CheckpointGrace: bad}).GetCheckpointGrace(); got != 15 {
			t.Fatalf("grace for %q = %d, want the 15 default", bad, got)
		}
	}
	if got := (&Env{CheckpointGrace: "7"}).GetCheckpointGrace(); got != 7 {
		t.Fatalf("grace for 7 = %d, want 7", got)
	}
}

func TestFmtPastGraceBoundary(t *testing.T) {
	if got := fmtPastGrace(15*time.Minute, 15); got != "" {
		t.Fatalf("at the grace budget = %q, want no suffix", got)
	}
	if got := fmtPastGrace(15*time.Minute+time.Second, 15); got != " — past grace, unhealthy" {
		t.Fatalf("past the grace budget = %q, want the unhealthy suffix", got)
	}
}

func TestCheckpointUnpushedSegment(t *testing.T) {
	age := 30 * time.Minute
	want := "checkpoint none — 30m, 2 unpushed (grace 15m) — past grace, unhealthy"
	if got := checkpointUnpushedSegment(age, 2, 15); got != want {
		t.Fatalf("unpushed segment = %q, want %q", got, want)
	}
}

func TestClaimedAtFromStamp(t *testing.T) {
	orig := stampZone
	t.Cleanup(func() { stampZone = orig })
	stampZone = time.UTC
	at, ok := claimedAtFromStamp("20261221-191518")
	if !ok {
		t.Fatal("expected a valid session stamp to parse")
	}
	want := time.Date(2026, 12, 21, 19, 15, 18, 0, time.UTC)
	if !at.Equal(want) {
		t.Fatalf("claimedAt = %v, want %v", at, want)
	}
	if _, ok := claimedAtFromStamp("garbage"); ok {
		t.Fatal("expected an unknown stamp to fail the parse")
	}
}

func TestClaimedAtFromLogPath(t *testing.T) {
	orig := stampZone
	t.Cleanup(func() { stampZone = orig })
	stampZone = time.UTC
	at, ok := claimedAtFromLogPath("/tmp/opencode/logs/issue-1031-20261221-191518.log")
	if !ok || !strings.HasPrefix(at.Format("20060102-150405"), "20261221") {
		t.Fatalf("expected the embedded stamp, got %v ok=%v", at, ok)
	}
	if _, ok := claimedAtFromLogPath("/tmp/issue-1031-20261221-191518-review.log"); ok {
		t.Fatal("review-pass variants carry no claim clock")
	}
	if _, ok := claimedAtFromLogPath("/tmp/other.log"); ok {
		t.Fatal("expected an unmatched path to fail")
	}
}

func TestNewestCapturedClaim(t *testing.T) {
	dir := t.TempDir()
	e := &Env{LogDir: dir}
	sidecar := func(stamp string, st claimState) {
		t.Helper()
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "issue-41-"+stamp+".claim.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Done sidecar: loses.
	stamp := "20261221-090000"
	sidecar(stamp, claimState{CommentID: "d", Done: true})
	// Older live sidecar, then the newest live one: newest stamp wins.
	sidecar("20261222-090000", claimState{CommentID: "old", Dir: "/slot-0"})
	want := claimState{CommentID: "new", Dir: "/slot-1"}
	sidecar("20261222-100000", want)
	// A review-pass variant is not a claim sidecar: ignored.
	if err := os.WriteFile(filepath.Join(dir, "issue-41-20261222-110000-review.claim.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, gotStamp, ok := newestCapturedClaim(e, "41")
	if !ok || st != want || gotStamp != "20261222-100000" {
		t.Fatalf("newestCapturedClaim = %+v %q ok=%v, want %+v", st, gotStamp, ok, want)
	}
	if _, _, ok := newestCapturedClaim(e, "999"); ok {
		t.Fatal("expected no sidecar for an unclaimed issue")
	}
	// No log dir at all: nothing to glob, nothing wins.
	if _, _, ok := newestCapturedClaim(&Env{}, "41"); ok {
		t.Fatal("expected the no-LogDir env to lose")
	}
}

func TestWorkingCheckpointTail(t *testing.T) {
	orig := stampZone
	t.Cleanup(func() { stampZone = orig })
	stampZone = time.UTC
	fresh := time.Now().Add(-4 * time.Minute).Format(time.RFC3339)
	e, base := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_ORIGIN_REF": "abc123def456",
		"GIT_STUB_SHOW_DATE":  fresh,
	})
	st := claimState{CommentID: "c1", Dir: "/tmp/any-slot"}
	raw, _ := json.Marshal(st)
	stamp := "20261222-090000"
	name := "issue-42-" + stamp + ".claim.json"
	if err := os.WriteFile(filepath.Join(base, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	tail := workingCheckpointTail(e, "42", time.Now())
	wantAt := "checkpoint 4m · feat/checkpoint"
	if !strings.HasPrefix(tail, wantAt) {
		t.Fatalf("tail = %q, want prefix %q", tail, wantAt)
	}
	if _, _, ok := newestCapturedClaim(e, "43"); ok {
		t.Fatal("expected no tail source for an unclaimed issue")
	}
	// Nothing pushed yet: the row says how long and how long is
	// allowed. A fresh stub env answers never-pushed — the phase-1
	// t.Setenv knobs must be blanked explicitly, they persist to test
	// end.
	e2, base2 := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_ORIGIN_REF": "",
		"GIT_STUB_SHOW_DATE":  "",
	})
	unpushed := claimState{CommentID: "c2", Dir: "/tmp/any-slot"}
	raw, _ = json.Marshal(unpushed)
	name2 := "issue-44-20261222-103000.claim.json"
	if err := os.WriteFile(filepath.Join(base2, name2), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	tail2 := workingCheckpointTail(e2, "44", time.Now())
	if !strings.Contains(tail2, "checkpoint none") || !strings.Contains(tail2, "(grace 15m)") {
		t.Fatalf("unpushed tail = %q, want the unpushed phrasing", tail2)
	}
	if !strings.Contains(tail, "· phase: none in logbook") || !strings.Contains(tail2, "· phase: none in logbook") {
		t.Fatalf("tails %q / %q, want the named-absence phase line for a slot with no logbook", tail, tail2)
	}
	// A logbook that names the phase surfaces it verbatim on the
	// status tail (#1032) — the host reports the declared value,
	// never infers one.
	dir3 := t.TempDir()
	e3, base3 := stubCheckpointEnv(t, map[string]string{
		"GIT_STUB_ORIGIN_REF": "abc123def456",
		"GIT_STUB_SHOW_DATE":  fresh,
	})
	phased := claimState{CommentID: "c3", Dir: dir3}
	raw, _ = json.Marshal(phased)
	stamp3 := "20261222-110000"
	name3 := "issue-46-" + stamp3 + ".claim.json"
	if err := os.WriteFile(filepath.Join(base3, name3), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(logbookPathFor(dir3, "46", stamp3)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logbookPathFor(dir3, "46", stamp3),
		[]byte("phase: verify (30/40m)\n\n## Current Progress\n- mid-verify\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tail3 := workingCheckpointTail(e3, "46", time.Now())
	if !strings.Contains(tail3, "· phase: verify (30/40m)") {
		t.Fatalf("tail = %q, want the logbook's phase line verbatim", tail3)
	}
	if !strings.Contains(tail3, "checkpoint 4m · feat/checkpoint") {
		t.Fatalf("tail = %q, want the checkpoint segment to survive the phase append", tail3)
	}
}

func claimedAtFor(stamp string) time.Time {
	t, _ := claimedAtFromStamp(stamp)
	return t
}

func TestCheckpointExitNoteLine(t *testing.T) {
	claimed := time.Now().Add(-50 * time.Minute)
	now := time.Now()
	e := &Env{DefaultBranch: "master"}
	if got := checkpointExitNoteLine(e, checkpointInfo{
		Branch:   "feat/checkpoint",
		PushedAt: now.Add(-4 * time.Minute),
		Unpushed: 2,
	}, claimed, now); got != "feat/checkpoint — origin tip 4m ago, 2 unpushed" {
		t.Fatalf("exit line = %q", got)
	}
	if got := checkpointExitNoteLine(e, checkpointInfo{}, claimed, now); got != "none — branch unknown, 50m since claim (grace 15m) — past grace, unhealthy" {
		t.Fatalf("not-branched exit line = %q", got)
	}
	if got := checkpointExitNoteLine(e, checkpointInfo{Branch: "feat/checkpoint"}, claimed, now); got != "nothing pushed — 50m since claim (grace 15m) — past grace, unhealthy" {
		t.Fatalf("nothing-pushed exit line = %q", got)
	}
}

func TestSlotLogbookAt(t *testing.T) {
	dir := t.TempDir()
	at := slotLogbookAt(dir, "41", "20261222-090000")
	if !at.IsZero() {
		t.Fatal("expected zero for a never-written logbook")
	}
	path := logbookPathFor(dir, "41", "20261222-090000")
	// logbookPathFor only joins; the worktree setup owns the .opencode
	// mkdir, so the temp dir needs it by hand before the write.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# goal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if at := slotLogbookAt(dir, "41", "20261222-090000"); at.IsZero() {
		t.Fatal("expected the written logbook's mtime")
	}
}

func TestSlotPhase(t *testing.T) {
	dir := t.TempDir()
	stamp := "20261222-090000"
	if _, ok := slotPhase(dir, "42", stamp); ok {
		t.Fatal("no logbook: phase must read absent")
	}
	path := logbookPathFor(dir, "42", stamp)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# Session logbook\n\n## Current Progress\n- x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := slotPhase(dir, "42", stamp); ok {
		t.Fatal("logbook without a phase line: phase must read absent")
	}
	if err := os.WriteFile(path, []byte("phase: explore (7/15m)\n\n## Current Progress\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if v, ok := slotPhase(dir, "42", stamp); !ok || v != "explore (7/15m)" {
		t.Fatalf("slotPhase = %q, ok %v — want the value as written", v, ok)
	}
	// The last non-empty line wins, so an appended newer phase
	// shadows an older one; a bare "phase:" prefix never clobbers.
	if err := os.WriteFile(path, []byte("phase: explore (7/15m)\nphase:\nphase: implement (10/20m)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if v, _ := slotPhase(dir, "42", stamp); v != "implement (10/20m)" {
		t.Fatalf("slotPhase = %q — want the last non-empty line", v)
	}
}
