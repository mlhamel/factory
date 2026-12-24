package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClaimFilePairsWithSessionLog(t *testing.T) {
	logFile := filepath.Join("logs", "issue-9-20261210-120000.log")
	want := filepath.Join("logs", "issue-9-20261210-120000.claim.json")
	if got := claimFile(logFile); got != want {
		t.Errorf("claimFile = %q, want %q", got, want)
	}
}

func TestClaimPathForInjectsLogDir(t *testing.T) {
	want := filepath.Join("qlogs", "issue-7-20260102-031204.claim.json")
	if got := claimPathFor(&Env{LogDir: "qlogs"}, "7", "20260102-031204"); got != want {
		t.Errorf("with LogDir: got %q, want %q", got, want)
	}
	want = "issue-7-20260102-031204.claim.json"
	if got := claimPathFor(&Env{}, "7", "20260102-031204"); got != want {
		t.Errorf("without LogDir: got %q, want %q", got, want)
	}
}

func TestCaptureClaimCommentIDWritesSidecar(t *testing.T) {
	dir := t.TempDir()
	e := &Env{LogDir: dir}
	captureClaimCommentID(e, "42", "20261211-035900",
		"https://github.com/mlhamel/factory/issues/42#issuecomment-3632834860", 1, "/tmp/slot-1")
	st, ok := loadClaimState(claimPathFor(e, "42", "20261211-035900"))
	if !ok {
		t.Fatalf("sidecar not captured")
	}
	if st.CommentID != "3632834860" {
		t.Errorf("CommentID = %q, want 3632834860", st.CommentID)
	}
	if st.LastPercent != -1 {
		t.Errorf("LastPercent = %d, want -1 (never edited)", st.LastPercent)
	}
	if st.Slot != 1 || st.Dir != "/tmp/slot-1" {
		t.Errorf("slot/dir = %d %q, want 1 /tmp/slot-1 (the checkpoint pointer, #1031)", st.Slot, st.Dir)
	}
}

func TestCaptureClaimCommentIDSkipsNonCommentURL(t *testing.T) {
	dir := t.TempDir()
	e := &Env{LogDir: dir}
	captureClaimCommentID(e, "42", "20261211-035900",
		"https://github.com/mlhamel/factory/pull/17", 1, "/tmp/slot-1")
	for _, f := range []string{"issue-42-20261211-035900.claim.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Errorf("claim capture leaked %s for a non-comment URL", f)
		}
	}
}

func TestLoadClaimStateRejectsMissingAndEmptyIDs(t *testing.T) {
	if _, ok := loadClaimState(filepath.Join(t.TempDir(), "absent.json")); ok {
		t.Errorf("missing file must not load")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "issue-1-20261211-035900.claim.json")
	if err := os.WriteFile(p, []byte(`{"comment_id":""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadClaimState(p); ok {
		t.Errorf("empty comment_id must not load — never guess a comment")
	}
	if err := os.WriteFile(p, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadClaimState(p); ok {
		t.Errorf("corrupt file must not load")
	}
}

func TestSpliceClaimProgressReplacesAndAppends(t *testing.T) {
	body := "Claim context:\n- slot: 1\n\nLive progress: ~30% (estimate) · setup"
	want := "Claim context:\n- slot: 1\n\nLive progress: ~55% (estimate) · implement"
	if got := spliceClaimProgress(body, "~55% (estimate) · implement"); got != want {
		t.Errorf("replace: got %q, want %q", got, want)
	}
	appended := spliceClaimProgress("no marker here", "~55%")
	if !strings.HasSuffix(appended, "\n\nLive progress: ~55%") {
		t.Errorf("append: got %q", appended)
	}
	if got := spliceClaimProgress("Live progress: old", "new"); got != "Live progress: new" {
		t.Errorf("bare marker: got %q", got)
	}
}

func TestClaimProgressChanged(t *testing.T) {
	never := claimState{LastPercent: -1}
	if !claimProgressChanged(never, stepEstimate{Percent: 30}) {
		t.Errorf("first update must always pass")
	}
	st := claimState{LastPercent: 30, LastStep: "implement"}
	if !claimProgressChanged(st, stepEstimate{Percent: 40, Step: "implement"}) {
		t.Errorf("jump >= 5 must pass")
	}
	if !claimProgressChanged(st, stepEstimate{Percent: 20, Step: "implement"}) {
		t.Errorf("backwards jump >= 5 must pass")
	}
	if claimProgressChanged(st, stepEstimate{Percent: 33, Step: "implement"}) {
		t.Errorf("3-point drift below the threshold must stay quiet")
	}
	if !claimProgressChanged(st, stepEstimate{Percent: 33, Step: "verify"}) {
		t.Errorf("a step change is material at any drift")
	}
}

func TestClaimEditDue(t *testing.T) {
	now := time.Date(2026, 12, 11, 4, 0, 0, 0, time.UTC)
	if !claimEditDue(claimState{LastEditAt: ""}, now) {
		t.Errorf("never-edited state is due")
	}
	if claimEditDue(claimState{LastEditAt: now.Add(-2 * time.Minute).Format(time.RFC3339)}, now) {
		t.Errorf("2-minute-old edit must stay inside the gap")
	}
	if !claimEditDue(claimState{LastEditAt: now.Add(-3 * time.Minute).Format(time.RFC3339)}, now) {
		t.Errorf("3-minute-old edit is due again")
	}
	if !claimEditDue(claimState{LastEditAt: "garbage"}, now) {
		t.Errorf("unparseable stamp must not wedge the updater")
	}
}

// The claim-comment updater end to end against the gh stub: a captured
// comment state plus tracker milestones in the session log edits the
// claim comment in place (GET body, splice, PATCH), the rate guard
// keeps the second identical tick quiet, and a session never captured
// stays silent.
func TestUpdateClaimProgressEditsAndRateGuards(t *testing.T) {
	dir := t.TempDir()
	e, _ := relabelEnv(t)
	e.LogDir = dir
	data := t.TempDir()
	t.Setenv("GH_STUB_DATA", data)
	logFile := filepath.Join(dir, "issue-42-20261211-040000.log")
	if err := os.WriteFile(logFile, []byte("session log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := claimFile(logFile)
	saveClaimState(sidecar, claimState{CommentID: "90142", LastPercent: -1})
	body := `{"body":"Queue drainer picked this up — an agent session is working it now."}`
	if err := os.WriteFile(filepath.Join(data, "claimcomment-90142"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// 6 done + 1 of 20 started: half-credit for the fresh start →
	// ~33% in the neutral ±10 window → ~23–43%, confidence 0.82 →
	// high; the estimate carries no comparable history, so the ETA
	// read says so outright.
	appendTodowriteAt(t, logFile, now, plan(6, 1, "implement", 20))
	saveClaimState(sidecar, claimState{CommentID: "90142", LastPercent: -1})
	out := updateClaimProgress(e, "mlhamel/factory", now)
	if !strings.Contains(out, "live progress for #42") {
		t.Fatalf("first tick: got %q, want an edit note", out)
	}
	var patched map[string]string
	raw, err := os.ReadFile(filepath.Join(data, "claimcomment-90142"))
	if err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &patched) != nil {
		t.Fatalf("PATCH did not persist the JSON body: %s", raw)
	}
	want := "Queue drainer picked this up — an agent session is working it now.\n\nLive progress: ~23–43% · ETA — (no comparable history) · confidence high · 6/20 — implement · updated 0m ago"
	if patched["body"] != want {
		t.Errorf("edited body = %q, want %q", patched["body"], want)
	}
	st, ok := loadClaimState(sidecar)
	if !ok || st.LastPercent != 33 || st.LastStep != "6/20 — implement" || st.LastEditAt == "" {
		t.Fatalf("sidecar not advanced: %+v ok=%v", st, ok)
	}
	// The rate guard: a fresh estimate below 5 points of drift inside
	// the gap, and the same step label, stays quiet. 6 done + 2 of 20
	// started: ~35%, same 6/20 — implement label — drift is 2.
	appendTodowriteAt(t, logFile, now, plan(6, 2, "implement", 20))
	if out := updateClaimProgress(e, "mlhamel/factory", now); out != "" {
		t.Errorf("rate guard: got %q, want silence", out)
	}
	// Done flag: after the freeze the updater retires the session.
	st.Done = true
	st.DoneNote = "finished"
	saveClaimState(sidecar, st)
	appendTodowriteAt(t, logFile, now, plan(9, 0, "", 10))
	if out := updateClaimProgress(e, "mlhamel/factory", now); out != "" {
		t.Errorf("done flag: got %q, want silence", out)
	}
}

func TestUpdateClaimProgressSkipsUncapturedAndVariantLogs(t *testing.T) {
	dir := t.TempDir()
	e, _ := relabelEnv(t)
	e.LogDir = dir
	now := time.Now()
	for _, name := range []string{
		"issue-43-20261211-040000.log",
		"issue-44-20261211-040000-review.log", // review-pass variant
		"issue-45.log",                        // non-stamped shape
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("log\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		appendTodowrite(t, filepath.Join(dir, name), plan(4, 0, "", 10))
	}
	if out := updateClaimProgress(e, "mlhamel/factory", now); out != "" {
		t.Errorf("uncaptured sessions must stay silent, got %q", out)
	}
	// The base-shaped log has no sidecar yet — exactly the never-captured
	// path; a review variant on the same stamp must never claim a base
	// session's comment even with one captured.
	sidecar := claimPathFor(e, "44", "20261211-040000")
	saveClaimState(sidecar, claimState{CommentID: "90144", LastPercent: -1})
	if out := updateClaimProgress(e, "mlhamel/factory", now); out != "" {
		t.Errorf("review-variant log must not claim, got %q", out)
	}
}

// A freeze persists the done flag and the final line on the claim
// comment in one pass, and a second freeze retires as a no-op — no
// further gh traffic on the comment.
func TestFreezeClaimProgressFinalLineAndNoReFreeze(t *testing.T) {
	dir := t.TempDir()
	e, _ := relabelEnv(t)
	e.LogDir = dir
	data := t.TempDir()
	t.Setenv("GH_STUB_DATA", data)
	logFile := filepath.Join(dir, "issue-46-20261211-040000.log")
	if err := os.WriteFile(logFile, []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := claimFile(logFile)
	saveClaimState(sidecar, claimState{CommentID: "90146", LastPercent: 55})
	body := `{"body":"Queue drainer picked this up — an agent session is working it now.\n\nLive progress: ~55% (estimate)"}`
	if err := os.WriteFile(filepath.Join(data, "claimcomment-90146"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	note := "finished — https://github.com/mlhamel/factory/pull/7"
	freezeClaimProgress(e, "mlhamel/factory", sidecar, note)
	st, ok := loadClaimState(sidecar)
	if !ok || !st.Done || st.DoneNote != note {
		t.Fatalf("sidecar not frozen: %+v ok=%v", st, ok)
	}
	raw, err := os.ReadFile(filepath.Join(data, "claimcomment-90146"))
	if err != nil {
		t.Fatal(err)
	}
	want := "Queue drainer picked this up — an agent session is working it now.\n\nLive progress: " + note
	var patched map[string]string
	if err := json.Unmarshal(raw, &patched); err != nil {
		t.Fatalf("frozen body is not JSON: %v (%s)", err, raw)
	}
	if patched["body"] != want {
		t.Errorf("frozen body = %s, want %q", raw, want)
	}
	gh, _ := envLog(t, "GH_STUB_LOG")
	freezeClaimProgress(e, "mlhamel/factory", sidecar, note)
	after, _ := envLog(t, "GH_STUB_LOG")
	if strings.Count(after, "\n") != strings.Count(gh, "\n") {
		t.Errorf("re-freeze must be a no-op; gh log grew:\n%s", after)
	}
}

func TestClaimIssueCapturesCommentID(t *testing.T) {
	e, data := relabelEnv(t)
	seedLabels(t, data, "42")
	if err := claimIssue(e, "mlhamel/factory", "42", "20261211-041000",
		"Claim context:\n- slot: 1", 1, "/tmp/slot-1"); err != nil {
		t.Fatal(err)
	}
	st, ok := loadClaimState(claimPathFor(e, "42", "20261211-041000"))
	if !ok {
		t.Fatalf("claimIssue did not capture the comment URL")
	}
	if st.CommentID != "90142" {
		t.Errorf("CommentID = %q, want the stub's deterministic 90142", st.CommentID)
	}
}

// TestClaimCommentRidesBreakerHold pins the claim-comment surface of
// the hold (issue #1088 AC2): a hold-state flip opens one edit even
// when the session carries no fresh progress, a steady hold never
// re-edits, and a close self-heals the section out of the comment.
func TestClaimCommentRidesBreakerHold(t *testing.T) {
	dir := t.TempDir()
	e, data := relabelEnv(t)
	e.LogDir = dir
	e.BreakerStateFile = filepath.Join(dir, "breaker.json")
	logFile := filepath.Join(dir, "issue-42-20261211-040000.log")
	if err := os.WriteFile(logFile, []byte("session log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := claimFile(logFile)
	saveClaimState(sidecar, claimState{CommentID: "90142", LastPercent: -1})
	body := `{"body":"Queue drainer picked this up — an agent session is working it now."}`
	if err := os.WriteFile(filepath.Join(data, "claimcomment-90142"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// No tracker milestones in the log: a fresh session's quiet tick
	// edits nothing on its own.
	if out := updateClaimProgress(e, "mlhamel/factory", now); out != "" {
		t.Fatalf("quiet tick without a hold must stay silent, got %q", out)
	}
	// The hold flipping open is the change: one edit rides it into the
	// edited comment, and the sidecar remembers the segment.
	if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: "substrate down"}); err != nil {
		t.Fatal(err)
	}
	if out := updateClaimProgress(e, "mlhamel/factory", now); !strings.Contains(out, "live progress for #42") {
		t.Fatalf("hold flip must edit, got %q", out)
	}
	var patched map[string]string
	raw, err := os.ReadFile(filepath.Join(data, "claimcomment-90142"))
	if err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &patched) != nil {
		t.Fatalf("PATCH did not persist the JSON body: %s", raw)
	}
	want := "Queue drainer picked this up — an agent session is working it now.\n\nLive progress: infra breaker OPEN — substrate down"
	if patched["body"] != want {
		t.Errorf("edited body = %q, want %q", patched["body"], want)
	}
	st, ok := loadClaimState(sidecar)
	if !ok || st.LastHold != "infra breaker OPEN — substrate down" {
		t.Fatalf("sidecar hold not persisted: %+v ok=%v", st, ok)
	}
	// A steady hold re-passes nothing — one edit per state flip.
	if out := updateClaimProgress(e, "mlhamel/factory", now.Add(time.Minute)); out != "" {
		t.Fatalf("steady hold must stay silent, got %q", out)
	}
	// The close self-heals: the section comes back out of the comment.
	if err := writeBreaker(e, breakerRecord{State: breakerStateClosed, Reason: "probe green"}); err != nil {
		t.Fatal(err)
	}
	if out := updateClaimProgress(e, "mlhamel/factory", now.Add(4*time.Minute)); !strings.Contains(out, "live progress for #42") {
		t.Fatalf("close flip must edit, got %q", out)
	}
	raw, err = os.ReadFile(filepath.Join(data, "claimcomment-90142"))
	if err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &patched) != nil {
		t.Fatalf("PATCH did not persist the JSON body: %s", raw)
	}
	if strings.Contains(patched["body"], "Live progress:") {
		t.Errorf("close must heal the section out of the comment, got %q", patched["body"])
	}
	if st, ok = loadClaimState(sidecar); !ok || st.LastHold != "" {
		t.Fatalf("sidecar hold not cleared on close: %+v ok=%v", st, ok)
	}
}
