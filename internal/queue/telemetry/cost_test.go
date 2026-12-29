package telemetry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAppendCostAppendsLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	e := &Env{CostFile: path}

	recs := []costRecord{
		{Time: "2026-12-05T12:00:00Z", Repo: "o/r", Issue: "42", Kind: "pass",
			Model: "glm-5.3-flash:cloud", DurationS: 42.5, Outcome: "pr"},
		{Time: "2026-12-05T12:05:00Z", Repo: "o/r", Issue: "7", Kind: "ci",
			Model: "", DurationS: 1.234, Outcome: "timeout"},
	}
	for _, rec := range recs {
		if err := AppendCost(e, rec); err != nil {
			t.Fatalf("AppendCost: %v", err)
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 JSONL lines, got %d:\n%s", len(lines), data)
	}
	for i, rec := range recs {
		var got costRecord
		if err := json.Unmarshal([]byte(lines[i]), &got); err != nil {
			t.Fatalf("bad line %q: %v", lines[i], err)
		}
		// AppendCost stamps the prompt-version digest on every record
		// (#1198) — the funnel stamp, not the callers.
		want := rec
		want.PromptDigest = costPromptDigest()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("line %d = %+v, want %+v", i, got, want)
		}
	}
}

// #1198: the funnel stamp — every record leaves AppendCost with the
// 12-hex prompt-template digest, stable across records, and an
// explicitly pre-set digest is preserved, never overwritten.
func TestAppendCostStampsPromptIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	e := &Env{CostFile: path}
	gold := costPromptDigest()
	if len(gold) != 12 {
		t.Fatalf("prompt digest = %q, want 12 hex chars", gold)
	}
	if again := costPromptDigest(); again != gold {
		t.Fatalf("prompt digest not stable: %q then %q", gold, again)
	}
	for i := range 2 {
		if err := AppendCost(e, costRecord{
			Time: "2026-12-05T12:00:00Z", Issue: "9", Kind: "pass",
			Model: "stub/model", DurationS: float64(i + 1), Outcome: "pr",
		}); err != nil {
			t.Fatalf("AppendCost: %v", err)
		}
	}
	if err := AppendCost(e, costRecord{Issue: "9", Outcome: "sentinel", PromptDigest: "preset01234"}); err != nil {
		t.Fatalf("AppendCost preset: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 JSONL lines, got %d:\n%s", len(lines), data)
	}
	for i, line := range lines[:2] {
		var got costRecord
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatalf("bad line %q: %v", line, err)
		}
		if got.PromptDigest != gold {
			t.Errorf("line %d prompt_digest = %q, want %q", i, got.PromptDigest, gold)
		}
	}
	var preset costRecord
	if err := json.Unmarshal([]byte(lines[2]), &preset); err != nil {
		t.Fatalf("bad preset line %q: %v", lines[2], err)
	}
	if preset.PromptDigest != "preset01234" {
		t.Errorf("explicit prompt_digest overwritten: %q", preset.PromptDigest)
	}
}

// #1198: pre-digest lines — every legacy costs.jsonl on disk — read
// into costEntry with empty identity fields, never an error.
func TestCostEntryReadsLegacyLineWithoutDigests(t *testing.T) {
	line := `{"time":"2026-12-05T12:00:00Z","repo":"o/r","issue":7,"kind":"pass",` +
		`"model":"old/model","tokens_in":null,"tokens_out":null,"duration_s":5,"outcome":"pr"}`
	var en costEntry
	if err := json.Unmarshal([]byte(line), &en); err != nil {
		t.Fatalf("legacy line unreadable: %v", err)
	}
	if en.ModelDigest != "" || en.PromptDigest != "" {
		t.Errorf("legacy digests must read empty, got mdig %q prompt %q", en.ModelDigest, en.PromptDigest)
	}
	if en.Model != "old/model" {
		t.Errorf("legacy model lost: %q", en.Model)
	}
}

func TestAppendCostToleratesUnknownTokens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	if err := AppendCost(&Env{CostFile: path}, costRecord{Issue: "9", Outcome: "done"}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	line := string(data)
	if !strings.Contains(line, `"tokens_in":null`) || !strings.Contains(line, `"tokens_out":null`) {
		t.Fatalf("want explicit null token fields, got:\n%s", line)
	}
}

func TestAppendCostEmptyTargetIsNoOp(t *testing.T) {
	if err := AppendCost(&Env{}, costRecord{Issue: "9"}); err != nil {
		t.Fatalf("AppendCost with no CostFile: %v", err)
	}
}

func TestAppendCostCreatesMissingDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "deeper", "costs.jsonl")
	if err := AppendCost(&Env{CostFile: path}, costRecord{Issue: "9", Outcome: "pr"}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}
	costLines(t, path)
}

func TestRecordCostWarnsOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	var say bytes.Buffer
	RecordCost(&Env{CostFile: path}, costRecord{Issue: "9"}, sayCapture(&say))
	if !strings.Contains(say.String(), "queue: WARNING cost log") {
		t.Fatalf("want a best-effort warning, got:\n%s", say.String())
	}
}

func TestCostFileDefaultAndOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_BOT_USER", "")

	e := WithTarget("a/b", "")
	if want := filepath.Join(e.Root, "costs.jsonl"); e.CostFile != want {
		t.Errorf("CostFile = %q, want %q (state root, next to the session logs)", e.CostFile, want)
	}

	custom := filepath.Join(home, "custom-costs.jsonl")
	t.Setenv("QUEUE_COST_FILE", custom)
	e = WithTarget("a/b", "")
	if e.CostFile != custom {
		t.Errorf("CostFile = %q, want the QUEUE_COST_FILE override to survive --repo", e.CostFile)
	}
}

func sayCapture(out *bytes.Buffer) func(string) {
	return func(s string) {
		out.WriteString(s)
	}
}

func costLines(t *testing.T, path string) []costRecord {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cost log %s: %v", path, err)
	}
	var recs []costRecord
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var rec costRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("bad cost line %q: %v", line, err)
		}
		recs = append(recs, rec)
	}
	return recs
}

func checkCostRecord(t *testing.T, rec costRecord, repo, issue, kind, outcome string) {
	t.Helper()
	if rec.Repo != repo {
		t.Errorf("Repo = %q, want %q", rec.Repo, repo)
	}
	if rec.Issue != issue {
		t.Errorf("Issue = %q, want %q", rec.Issue, issue)
	}
	if rec.Kind != kind {
		t.Errorf("Kind = %q, want %q", rec.Kind, kind)
	}
	if rec.Outcome != outcome {
		t.Errorf("Outcome = %q, want %q", rec.Outcome, outcome)
	}
	if rec.DurationS <= 0 {
		t.Errorf("DurationS = %v, want > 0", rec.DurationS)
	}
	if _, err := time.Parse(time.RFC3339, rec.Time); err != nil {
		t.Errorf("Time = %q, want RFC3339: %v", rec.Time, err)
	}
}

func runOneDrainForCost(t *testing.T, prBody string, tweaks func(*Env)) (string, []costRecord) {
	t.Helper()
	pathDir, data := drainSetup(t)
	drainQueue(t, data, prBody)
	e := drainEnv(t, pathDir)
	e.CostFile = filepath.Join(filepath.Dir(pathDir), "costs.jsonl")
	if tweaks != nil {
		tweaks(e)
	}
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	return out, costLines(t, e.CostFile)
}

func TestRunCostRecordPr(t *testing.T) {
	_, recs := runOneDrainForCost(t, drainPRURL, nil)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "mlhamel/factory", "42", "pass", "pr")
}

func TestRunCostRecordNeedsHuman(t *testing.T) {
	_, recs := runOneDrainForCost(t, "", nil)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "mlhamel/factory", "42", "pass", "needs-human")
}

func TestRunCostRecordError(t *testing.T) {
	t.Setenv("STUB_OPENCODE_RC", "1")
	_, recs := runOneDrainForCost(t, drainPRURL, nil)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "mlhamel/factory", "42", "pass", "error")
}

func TestRunCostRecordTimeout(t *testing.T) {
	t.Setenv("STUB_OPENCODE_SLEEP", "2")
	_, recs := runOneDrainForCost(t, drainPRURL, func(e *Env) {
		e.TimeoutSeconds = "1"
	})
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "mlhamel/factory", "42", "pass", "timeout")
}

func setupReviewCost(t *testing.T) *Env {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	// pinXdgEmpty went with the moved env tests (config package);
	// queue still needs the same pin here (#1183).
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	pathDir := stubPath(t)
	stubOpencode(t, pathDir)
	dir := t.TempDir()
	e := &Env{
		Repo:        "o/r",
		RepoDir:     dir,
		Slug:        "o--r",
		LogDir:      dir,
		WorktreeDir: filepath.Join(dir, "worktrees"),
		LockFile:    filepath.Join(dir, "drain.lock"),
		CostFile:    filepath.Join(dir, "costs.jsonl"),
	}
	if err := os.MkdirAll(e.WorktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

func runReviewForCost(t *testing.T, e *Env, secs int) []costRecord {
	t.Helper()
	slotDir := filepath.Join(e.WorktreeDir, "slot-review-cost")
	if err := os.MkdirAll(slotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tk := &reviewTask{
		dir:     slotDir,
		n:       "7",
		kind:    "ci",
		title:   "ci-fix",
		logFile: filepath.Join(e.LogDir, "issue-7-ci.log"),
	}
	var say bytes.Buffer
	if err := runReviewTask(e, e.Repo, tk, secs, sayCapture(&say), &bytes.Buffer{}); err != nil {
		t.Fatalf("runReviewTask: %v\nsay:\n%s", err, say.String())
	}
	return costLines(t, e.CostFile)
}

func TestReviewTaskCostRecordDone(t *testing.T) {
	e := setupReviewCost(t)
	recs := runReviewForCost(t, e, 5)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "o/r", "7", "ci", "done")
}

func TestReviewTaskCostRecordTimeout(t *testing.T) {
	t.Setenv("STUB_OPENCODE_SLEEP", "2")
	e := setupReviewCost(t)
	recs := runReviewForCost(t, e, 1)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "o/r", "7", "ci", "timeout")
}

func TestReviewTaskCostRecordError(t *testing.T) {
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := setupReviewCost(t)
	recs := runReviewForCost(t, e, 5)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "o/r", "7", "ci", "error")
}

const costStubStepFinish = `{"type":"step_finish","part":{"tokens":{"input":120,"output":45}}}`

func TestRunCostRecordTokensCaptured(t *testing.T) {
	t.Setenv("STUB_OPENCODE_ECHO", costStubStepFinish)
	_, recs := runOneDrainForCost(t, drainPRURL, nil)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "mlhamel/factory", "42", "pass", "pr")
	if recs[0].TokensIn == nil || *recs[0].TokensIn != 120 {
		t.Errorf("tokens_in = %v, want 120", recs[0].TokensIn)
	}
	if recs[0].TokensOut == nil || *recs[0].TokensOut != 45 {
		t.Errorf("tokens_out = %v, want 45", recs[0].TokensOut)
	}
}

func TestRunCostRecordTokensStayNullWithoutUsage(t *testing.T) {
	_, recs := runOneDrainForCost(t, drainPRURL, nil)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	if recs[0].TokensIn != nil || recs[0].TokensOut != nil {
		t.Errorf("tokens must stay null when the runner exposes no usage, got in %v out %v", recs[0].TokensIn, recs[0].TokensOut)
	}
	line, err := json.Marshal(recs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(line), `"tokens_in":null`) ||
		!strings.Contains(string(line), `"tokens_out":null`) {
		t.Errorf("costs.jsonl shape: nil tokens must still emit null keys — #293/#292 parse them, got:\n%s", line)
	}
}

func TestReviewTaskCostRecordTokensCaptured(t *testing.T) {
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"step_finish","part":{"tokens":{"input":30,"output":11}}}`)
	e := setupReviewCost(t)
	recs := runReviewForCost(t, e, 5)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "o/r", "7", "ci", "done")
	if recs[0].TokensIn == nil || *recs[0].TokensIn != 30 {
		t.Errorf("tokens_in = %v, want 30", recs[0].TokensIn)
	}
	if recs[0].TokensOut == nil || *recs[0].TokensOut != 11 {
		t.Errorf("tokens_out = %v, want 11", recs[0].TokensOut)
	}
}

func TestReviewTaskCostRecordKindDefault(t *testing.T) {
	e := setupReviewCost(t)
	slotDir := filepath.Join(e.WorktreeDir, "slot-review-kind")
	if err := os.MkdirAll(slotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tk := &reviewTask{
		dir:     slotDir,
		n:       "7",
		title:   "ci-fix",
		logFile: filepath.Join(e.LogDir, "issue-7.log"),
	}
	var say bytes.Buffer
	if err := runReviewTask(e, e.Repo, tk, 5, sayCapture(&say), &bytes.Buffer{}); err != nil {
		t.Fatalf("runReviewTask: %v\nsay:\n%s", err, say.String())
	}
	recs := costLines(t, e.CostFile)
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	checkCostRecord(t, recs[0], "o/r", "7", "review", "done")
}

// TestReadCostEntriesEdges freezes the shared reader's contract on the
// two shapes no lens test exercises directly (#1162): a missing file is
// empty (nil error, nothing counted) and blank lines pass uncounted.
func TestReadCostEntriesEdges(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		entries, read, skipped, err := readCostEntries(
			filepath.Join(t.TempDir(), "costs.jsonl"))
		if err != nil || read != 0 || skipped != 0 || entries != nil {
			t.Fatalf("missing file: got %d entries, read %d, skipped %d, err %v",
				len(entries), read, skipped, err)
		}
	})
	t.Run("blank lines uncounted", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "costs.jsonl")
		line := rollupLine(rollupNow, "o/r", 5, nil, nil, 60, "done")
		if err := os.WriteFile(path, []byte("\n\n"+line+"\n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		entries, read, skipped, err := readCostEntries(path)
		if err != nil {
			t.Fatalf("readCostEntries: %v", err)
		}
		if read != 1 || skipped != 0 || len(entries) != 1 {
			t.Fatalf("blanks: got %d entries, read %d, skipped %d",
				len(entries), read, skipped)
		}
	})
}
