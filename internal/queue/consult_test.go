package queue

// Tests for the #1240 advisor-consult slice. The engine seam
// (consultLaunch) is stubbed to script replies, exit codes and launch
// failures without touching opencode; the disabled case asserts zero
// machinery: no launch, no record file, no cost line.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// consultTranscript writes one --format-json event whose text part
// carries the given raw text back, the shape show.go renders from.
func consultTranscript(t *testing.T, path, text string) {
	t.Helper()
	enc, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"type":"text","part":{"type":"text","text":` + string(enc) + `}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

// consultTestEnv returns a disabled-by-config-free Env pointed at a
// temp log dir and cost file, with the advisor opt-in on.
func consultTestEnv(t *testing.T) *Env {
	t.Helper()
	dir := t.TempDir()
	return &Env{
		LogDir:       dir,
		CostFile:     filepath.Join(dir, "costs.jsonl"),
		Repo:         "o/r",
		Advisor:      "stubadvisor",
		AdvisorModel: "advisor-large",
	}
}

const consultGoodReply = "```json\n{\"approach\": \"split into two PRs\", \"risks\": \"the second PR races CI\", \"next_step\": \"land the queue slice first\"}\n```"

func consultLaunchStub(t *testing.T, transcript string, rc int, runErr error) func(*Env, string, string, string) (int, sessionUsage, error) {
	t.Helper()
	return func(e *Env, dir, logFile, question string) (int, sessionUsage, error) {
		if err := os.WriteFile(logFile, []byte(transcript), 0o644); err != nil {
			t.Fatal(err)
		}
		return rc, sessionUsage{tokensIn: int64p(120), tokensOut: int64p(45)}, runErr
	}
}

func int64p(v int64) *int64 { return &v }

// Disabled gate: no advisor provider, zero machinery — no launch, no
// record, no cost line, no say output.
func TestConsultDisabledWithoutAdvisor(t *testing.T) {
	e := consultTestEnv(t)
	e.Advisor = ""
	calls := 0
	consultLaunch = func(*Env, string, string, string) (int, sessionUsage, error) {
		calls++
		return 0, sessionUsage{}, nil
	}
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	var out bytes.Buffer
	if got := consult(e, "7", time.Now().UTC().Format("20060102-150405"), consultTriggerPlan, "packet", sayCapture(&out)); got != "" {
		t.Fatalf("consult = %q, want empty", got)
	}
	if calls != 0 {
		t.Fatalf("launch called %d times with no advisor configured", calls)
	}
	if out.Len() != 0 {
		t.Fatalf("say wrote %q with no advisor configured", out.String())
	}
	hits, _ := filepath.Glob(filepath.Join(e.LogDir, "*consult*.json"))
	if len(hits) != 0 {
		t.Fatalf("record written while disabled: %v", hits)
	}
	if data, err := os.ReadFile(e.CostFile); err == nil && strings.TrimSpace(string(data)) != "" {
		t.Fatalf("cost lines written while disabled: %s", data)
	}
}

// The cap ledger: with consult_max = 1 (default), the second consult
// on the same (issue, stamp, trigger) triple never launches; a fresh
// stamp or a raised max re-opens the phase budget.
func TestConsultCapEnforcedPerPhase(t *testing.T) {
	e := consultTestEnv(t)
	calls := 0
	consultLaunch = func(e *Env, dir, logFile, question string) (int, sessionUsage, error) {
		calls++
		consultTranscript(t, logFile, consultGoodReply)
		return 0, sessionUsage{}, nil
	}
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	var sink bytes.Buffer
	sayCapture(&sink)
	stamp := "20261231-120000"
	if got := consult(e, "7", stamp, consultTriggerPlan, "packet", nil); got == "" {
		t.Fatalf("first consult should apply, got empty")
	}
	if got := consult(e, "7", stamp, consultTriggerPlan, "packet", nil); got != "" {
		t.Fatalf("second consult should be capped, got %q", got)
	}
	if calls != 1 {
		t.Fatalf("launch called %d times, want 1 (cap=1)", calls)
	}
	// A different stamp is a different phase: it launches again.
	if got := consult(e, "7", "20261231-130000", consultTriggerPlan, "packet", nil); got == "" {
		t.Fatalf("fresh stamp should launch again, got empty")
	}
	if calls != 2 {
		t.Fatalf("launch called %d times after fresh stamp, want 2", calls)
	}
	// A raised cap lets the original phase spend again.
	e.ConsultMax = "2"
	if got := consult(e, "7", stamp, consultTriggerPlan, "packet", nil); got == "" {
		t.Fatalf("cap=2 should allow a second consult on the same stamp, got empty")
	}
	if calls != 3 {
		t.Fatalf("launch called %d times after raise, want 3", calls)
	}
	// consult_max = 0 is the explicit off: no launch at all.
	e.ConsultMax = "0"
	before := calls
	if got := consult(e, "7", "20261231-140000", consultTriggerPlan, "packet", nil); got != "" {
		t.Fatalf("cap=0 must disable consults entirely, got %q", got)
	}
	if calls != before {
		t.Fatalf("launch called with cap=0")
	}
}

// Happy path: the stub writes a contract-satisfying reply; consult
// returns the rendered reply and the record + cost lines say applied
// with the token usage.
func TestConsultAppliedRecordAndCost(t *testing.T) {
	e := consultTestEnv(t)
	consultLaunch = consultLaunchStub(t, consultGoodReply, 0, nil)
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	var out bytes.Buffer
	say := sayCapture(&out)
	got := consult(e, "7", "20261231-120000", consultTriggerPlan, "<packet-body>", say)
	if got == "" {
		t.Fatal("consult returned empty, want the rendered reply")
	}
	want := "- approach: split into two PRs\n- risks: the second PR races CI\n- next step: land the queue slice first"
	if !strings.Contains(got, want) {
		t.Fatalf("reply = %q, want it to contain %q", got, want)
	}
	if !strings.Contains(got, "Advisor consult (plan):") {
		t.Fatalf("reply = %q, want the trigger-marked prefix", got)
	}
	if strings.Contains(out.String(), "consult-FAILED") || strings.Contains(out.String(), "advisor consult parse-failed") {
		t.Fatalf("say reported failure on a good reply: %q", out.String())
	}

	recPath := filepath.Join(e.LogDir, "issue-7-20261231-120000-planconsult.json")
	data, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatalf("record file: %v", err)
	}
	var rec consultRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("record json: %v\n%s", err, data)
	}
	if rec.Trigger != "plan" || rec.Outcome != consultOutcomeApplied {
		t.Fatalf("record trigger/outcome = %s/%s", rec.Trigger, rec.Outcome)
	}
	if rec.Question != "<packet-body>" {
		t.Fatalf("record question = %q, want the packet", rec.Question)
	}
	if rec.Reply == nil || rec.Reply.NextStep != "land the queue slice first" {
		t.Fatalf("record reply = %+v", rec.Reply)
	}
	if rec.TokensIn == nil || *rec.TokensIn != 120 {
		t.Fatalf("record tokens_in = %+v", rec.TokensIn)
	}
	if !strings.Contains(rec.Model, "advisor-large") {
		t.Fatalf("record model = %q", rec.Model)
	}
	// The credential value never lands in any record or prompt.
	if strings.Contains(rec.Question, "advisor-large-key") || strings.Contains(string(data), "advisor-large-key") {
		t.Fatalf("secret leaked into the consult record")
	}
	if !strings.Contains(rec.Transcript, "planconsult.log") {
		t.Fatalf("record transcript = %q", rec.Transcript)
	}

	cdata, err := os.ReadFile(e.CostFile)
	if err != nil {
		t.Fatalf("cost file: %v", err)
	}
	var entry costRecord
	if err := json.Unmarshal(firstLine(cdata), &entry); err != nil {
		t.Fatalf("cost line json: %v\n%s", err, cdata)
	}
	if entry.Kind != consultCostKind || entry.Outcome != consultOutcomeApplied {
		t.Fatalf("cost entry kind/outcome = %s/%s", entry.Kind, entry.Outcome)
	}
	if entry.Reason != "plan" {
		t.Fatalf("cost entry reason = %q", entry.Reason)
	}
	if entry.TokensIn == nil || *entry.TokensIn != 120 {
		t.Fatalf("cost entry tokens_in = %+v", entry.TokensIn)
	}
}

// Malformed replies are recorded as parse-failed and never returned to
// the caller — the deterministic contract, not a best-effort guess.
func TestConsultParseFailedRecorded(t *testing.T) {
	e := consultTestEnv(t)
	consultLaunch = consultLaunchStub(t, "The plan is fine, ship it. (no fenced block here)", 0, nil)
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	var out bytes.Buffer
	if got := consult(e, "7", "20261231-120000", consultTriggerRequeue, "packet", sayCapture(&out)); got != "" {
		t.Fatalf("malformed reply must not be applied, got %q", got)
	}
	if !strings.Contains(out.String(), "parse-failed") {
		t.Fatalf("say = %q, want a parse-failed line", out.String())
	}
	data, err := os.ReadFile(filepath.Join(e.LogDir, "issue-7-20261231-120000-requeueconsult.json"))
	if err != nil {
		t.Fatalf("record file: %v", err)
	}
	var rec consultRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("record json: %v", err)
	}
	if rec.Outcome != consultOutcomeParseFailed {
		t.Fatalf("record outcome = %q, want parse-failed", rec.Outcome)
	}
	if rec.Reply != nil {
		t.Fatalf("record reply = %+v, want nil on a parse failure", rec.Reply)
	}
}

// Launch failures degrade to a failed record + say-line, never an
// error out of the caller's flow.
func TestConsultLaunchFailureDegrades(t *testing.T) {
	e := consultTestEnv(t)
	consultLaunch = func(*Env, string, string, string) (int, sessionUsage, error) {
		return 0, sessionUsage{}, context.DeadlineExceeded
	}
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	var out bytes.Buffer
	if got := consult(e, "7", "20261231-120000", consultTriggerPlan, "packet", sayCapture(&out)); got != "" {
		t.Fatalf("failed consult must not apply, got %q", got)
	}
	data, err := os.ReadFile(filepath.Join(e.LogDir, "issue-7-20261231-120000-planconsult.json"))
	if err != nil {
		t.Fatalf("record file: %v", err)
	}
	var rec consultRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("record json: %v", err)
	}
	if rec.Outcome != consultOutcomeFailed || rec.Error == "" {
		t.Fatalf("record outcome/error = %s/%q", rec.Outcome, rec.Error)
	}
}

// A nonzero exit (say, theadvisor runner dying) reads exactly the same
// degrade path with the exit code in the record.
func TestConsultNonzeroExitRecorded(t *testing.T) {
	e := consultTestEnv(t)
	consultLaunch = func(e *Env, dir, logFile, question string) (int, sessionUsage, error) {
		consultTranscript(t, logFile, consultGoodReply)
		return 137, sessionUsage{}, nil
	}
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	if got := consult(e, "7", "20261231-120000", consultTriggerPlan, "packet", nil); got != "" {
		t.Fatalf("nonzero exit must not apply, got %q", got)
	}
	data, err := os.ReadFile(filepath.Join(e.LogDir, "issue-7-20261231-120000-planconsult.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec consultRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != consultOutcomeFailed || !strings.Contains(rec.Error, "137") {
		t.Fatalf("record outcome/error = %s/%q", rec.Outcome, rec.Error)
	}
}

// Unit-table for the deterministic parse: first contract-satisfying
// fenced block wins, later junk is skipped, bare json is a fallback,
// bad spellings come back not-ok.
func TestParseConsultReply(t *testing.T) {
	good := func(approach, risks, nextStep string) string {
		return "```json\n{\"approach\": \"" + approach + "\", \"risks\": \"" + risks + "\", \"next_step\": \"" + nextStep + "\"}\n```"
	}
	cases := []struct {
		name  string
		text  string
		ok    bool
		check func(consultReply) bool
	}{
		{"fenced", good("a", "r", "n"), true, func(r consultReply) bool { return r.Approach == "a" && r.NextStep == "n" }},
		{"surrounded_by_prose", "Lead in.\n" + good("a", "r", "n") + "\nTrailing notes.", true, func(r consultReply) bool { return r.Risks == "r" }},
		{"bare_json", "{\"approach\":\"a\",\"risks\":\"r\",\"next_step\":\"n\"}", true, func(r consultReply) bool { return r.NextStep == "n" }},
		{"skip_bad_block_then_good", "```json\nnot json\n```\n" + good("a", "r", "n"), true, func(r consultReply) bool { return r.Approach == "a" }},
		{"missing_field", "```json\n{\"approach\": \"a\", \"risks\": \"r\"}\n```", false, nil},
		{"empty_field", good("a", "  ", "n"), false, nil},
		{"no_block", "plain text advice", false, nil},
		{"empty", "", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, ok := parseConsultReply(tc.text)
			if ok != tc.ok {
				t.Fatalf("parseConsultReply ok = %v (%+v), want %v", ok, r, tc.ok)
			}
			if ok && tc.check != nil && !tc.check(r) {
				t.Fatalf("reply = %+v, failed the case check", r)
			}
		})
	}
}

// Packets are bounded no matter what the caller hands over: the whole
// question stays inside the packet cap and the heaviest section is
// truncated, with multibyte runes never split.
func TestConsultPacketCaps(t *testing.T) {
	if got := consultPacketCap("hello", 4); len(got) == 0 || !strings.Contains(got, "truncated") {
		t.Fatalf("short-cap = %q", got)
	}
	multi := strings.Repeat("é", 4096) // 2-byte runes
	capped := consultPacketCap(multi, 10)
	if got := strings.TrimSuffix(capped, "\n…[truncated]"); got != strings.Repeat("é", 5) {
		t.Fatalf("rune-boundary truncation: %q (%d bytes)", capped, len(got))
	}

	var launchQuestion string
	e := consultTestEnv(t)
	consultLaunch = func(e *Env, dir, logFile, question string) (int, sessionUsage, error) {
		launchQuestion = question
		consultTranscript(t, logFile, consultGoodReply)
		return 0, sessionUsage{}, nil
	}
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	huge := strings.Repeat("x", 200*1024)
	if got := advisePlan(e, "7", "20261231-120000", huge, huge, nil); got == "" {
		t.Fatal("consult should still apply on a huge packet")
	}
	if len(launchQuestion) > consultPacketMaxBytes+2048 {
		t.Fatalf("question = %d bytes, want inside the packet cap", len(launchQuestion))
	}
}

// The requeue hook's evidence reader: seek-tail of the session log,
// bounded, missing files read empty.
func TestConsultFileTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tail.log")
	if got := consultFileTail(path, 10); got != "" {
		t.Fatalf("missing file tail = %q", got)
	}
	if err := os.WriteFile(path, []byte("head"+strings.Repeat("t", 500)+"END"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := consultFileTail(path, 3)
	if got != "END" {
		t.Fatalf("tail = %q, want END", got)
	}
	if full := consultFileTail(path, 4096); full[0:4] != "head" {
		t.Fatalf("small-file tail lost its head: %q…%q", full[0:4], full[len(full)-3:])
	}
}

// The knob: default 1, the explicit 0, junk and negatives fall back.
func TestGetConsultMax(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", 1},
		{"1", 1},
		{"3", 3},
		{"0", 0},
		{"-1", 1},
		{"garbage", 1},
	}
	for _, tc := range cases {
		e := &Env{ConsultMax: tc.raw}
		if got := e.GetConsultMax(); got != tc.want {
			t.Fatalf("GetConsultMax(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}
}

func firstLine(data []byte) []byte {
	s := string(data)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return []byte(s[:i])
	}
	return data
}

// The #1240 hook 3 gate: only a review launch may consult. prepareLaunch
// also serves the conflicts/ci signal kinds, and those must not spend a
// consult — nor a record, nor a cost line — under the review phase's
// trigger and cap. A nil task means prepareLaunch skipped before the
// hook (read or checkout failure), so every case must produce a task to
// prove the flow reached the gate.
func TestPrepareLaunchConsultsOnlyReviewKind(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	e.Advisor = "stubadvisor"
	e.AdvisorModel = "advisor-large"
	e.CostFile = filepath.Join(e.LogDir, "costs.jsonl")
	// A bespoke gh stub (the closeref pattern): a non-empty diff for
	// the review kind — the shared stub never serves `pr diff` — plus
	// the two `pr view` reads prepareLaunch makes.
	stubBin(t, pathDir, "gh", `if [ -n "$GH_STUB_LOG" ]; then echo "gh $*" >> "$GH_STUB_LOG"; fi
case "$*" in
  *"pr diff"*)
    printf 'diff --git a/a.go b/a.go\n+x = 1\n'
    exit 0
    ;;
  *"headRefName"*)
    echo "${GH_STUB_PR_HEAD-agent-42}"
    exit 0
    ;;
  *"--json"*)
    printf '%s' 'Closes #42.'
    exit 0
    ;;
  *)
    exit 1
    ;;
esac
`)
	calls := 0
	consultLaunch = func(_ *Env, _ string, _ string, _ string) (int, sessionUsage, error) {
		calls++
		// A reply-less run: the engine records parse-failed and the
		// hook must ride the original prompt unchanged.
		return 0, sessionUsage{}, nil
	}
	t.Cleanup(func() { consultLaunch = consultSessionRun })

	prompt := func(head, closing string) string { return "plan for head " + head + " closing #" + closing }
	task, out, err := prepareLaunch(e, e.Repo, "42", "review", prompt, nil, filepath.Join(t.TempDir(), "wt-review"))
	if err != nil || task == nil {
		t.Fatalf("review kind must prepare a launch, got (task %v, err %v, out %q)", task != nil, err, out)
	}
	if calls != 1 {
		t.Fatalf("review kind must consult exactly once, got %d calls", calls)
	}
	if task.prompt != "plan for head agent-42 closing #42" {
		t.Fatalf("a malformed advisor reply must never ride into the review prompt, got %q", task.prompt)
	}
	hits, gerr := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*-reviewconsult*.json"))
	if gerr != nil || len(hits) != 1 {
		t.Fatalf("review kind must leave exactly one consult record, got %d (%v)", len(hits), gerr)
	}
	raw, cerr := os.ReadFile(e.CostFile)
	if cerr != nil {
		t.Fatalf("the review consult must record its cost line: %v", cerr)
	}
	if !strings.Contains(string(raw), `"kind":"consult"`) {
		t.Fatalf("the review consult cost line must carry kind consult, got:\n%s", raw)
	}

	for _, kind := range []string{"conflicts", "ci"} {
		calls = 0
		tk, outK, errK := prepareLaunch(e, e.Repo, "42", kind, prompt, nil, filepath.Join(t.TempDir(), "wt-"+kind))
		if errK != nil || tk == nil {
			t.Fatalf("%s kind must prepare a launch (task %v, err %v, out %q)", kind, tk != nil, errK, outK)
		}
		if calls != 0 {
			t.Fatalf("%s kind must not consult, got %d calls", kind, calls)
		}
	}
	left, lerr := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*consult*.json"))
	if lerr != nil || len(left) != 1 {
		t.Fatalf("conflicts/ci kinds must leave exactly the review record, got %d (%v)", len(left), lerr)
	}
	cost, cerr := os.ReadFile(e.CostFile)
	if cerr != nil {
		t.Fatal(cerr)
	}
	if n := strings.Count(string(cost), "\n"); n != 1 {
		t.Fatalf("conflicts/ci kinds must not record cost — want the single review consult line, got %d:\n%s", n, cost)
	}
}
