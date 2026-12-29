package queue

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/queue/opencodeconfig"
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
		if err := appendCost(e, rec); err != nil {
			t.Fatalf("appendCost: %v", err)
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
		if !reflect.DeepEqual(got, rec) {
			t.Errorf("line %d = %+v, want %+v", i, got, rec)
		}
	}
}

func TestAppendCostToleratesUnknownTokens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	if err := appendCost(&Env{CostFile: path}, costRecord{Issue: "9", Outcome: "done"}); err != nil {
		t.Fatalf("appendCost: %v", err)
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
	if err := appendCost(&Env{}, costRecord{Issue: "9"}); err != nil {
		t.Fatalf("appendCost with no CostFile: %v", err)
	}
}

func TestAppendCostCreatesMissingDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "deeper", "costs.jsonl")
	if err := appendCost(&Env{CostFile: path}, costRecord{Issue: "9", Outcome: "pr"}); err != nil {
		t.Fatalf("appendCost: %v", err)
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
	recordCost(&Env{CostFile: path}, costRecord{Issue: "9"}, sayCapture(&say))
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
	pinXdgEmpty(t)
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

// ---- #1198: the per-run identity record --------------------------------

// wantHex12 asserts one recorded digest's width and alphabet: every
// identity field a costs.jsonl line carries is 12 lowercase hex chars.
func wantHex12(t *testing.T, label, got string) {
	t.Helper()
	if len(got) != digestHexLen {
		t.Fatalf("digest %s = %q, want %d hex chars", label, got, digestHexLen)
	}
	for _, c := range got {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("digest %s = %q, want lowercase hex", label, got)
		}
	}
}

func TestCostDigestHelpers(t *testing.T) {
	// The raw byte digest is stable, truncated to the recorded width
	// and sensitive to every byte.
	if got, again := bytesDigest([]byte("hello")), bytesDigest([]byte("hello")); got != again {
		t.Fatalf("bytesDigest unstable: %q vs %q", got, again)
	}
	wantHex12(t, "bytesDigest(hello)", bytesDigest([]byte("hello")))
	if bytesDigest([]byte("hello")) == bytesDigest([]byte("hello ")) {
		t.Fatal("bytesDigest must change on any byte change")
	}
	// The prompt digest hashes the raw template with its {{HOLE}}s.
	if promptDigestOf("tpl {{X}}") != bytesDigest([]byte("tpl {{X}}")) {
		t.Fatal("promptDigestOf must wrap bytesDigest")
	}
	// The model digest joins config and -m behind a NUL so the
	// boundary is unambiguous: ("ab","c") and ("a","bc") differ.
	if modelDigestOf([]byte("ab"), "c") == modelDigestOf([]byte("a"), "bc") {
		t.Fatal("modelDigestOf boundary between config and -m is ambiguous")
	}
	// The payload digest is the embedded skill home's whole-file-set
	// digest, truncated: one value per binary.
	full, err := opencodeconfig.Digest()
	if err != nil {
		t.Fatalf("opencodeconfig.Digest: %v", err)
	}
	if full == "" {
		t.Fatal("embedded payload digest must be non-empty")
	}
	got, err := payloadRecordedDigest()
	if err != nil {
		t.Fatalf("payloadRecordedDigest: %v", err)
	}
	if got != full[:digestHexLen] {
		t.Fatalf("payloadRecordedDigest = %q, want %q", got, full[:digestHexLen])
	}
}

func TestSessionIdentityResolvesTheLaunchModel(t *testing.T) {
	// No -m rode argv (the default drain launch): the identity names
	// the payload's configured model and digests the payload's
	// opencode.json plus the empty -m part.
	modelID, modelDigest, payloadDigest := sessionIdentity(nil, "")
	wantModel, err := opencodeconfig.ConfiguredModel()
	if err != nil {
		t.Fatalf("ConfiguredModel: %v", err)
	}
	if wantModel == "" {
		t.Fatal("payload must configure a default model")
	}
	if modelID != wantModel {
		t.Fatalf("modelID = %q, want the payload default %q", modelID, wantModel)
	}
	cfg, err := opencodeconfig.ConfigBytes()
	if err != nil {
		t.Fatalf("ConfigBytes: %v", err)
	}
	if modelDigest != modelDigestOf(cfg, "") {
		t.Fatalf("modelDigest = %q, want sha12(payload config + NUL + empty -m)", modelDigest)
	}
	if payloadDigest == "" {
		t.Fatal("payloadDigest must record the embedded payload's digest")
	}

	// A -m and a composed OPENCODE_CONFIG_CONTENT (the host cloud
	// branch): both win exactly — that -m, that config, that digest.
	content := []byte(`{"model":"ollama/cloud-resolved"}`)
	id, dig, _ := sessionIdentity(content, "ollama/cloud-resolved")
	if id != "ollama/cloud-resolved" {
		t.Fatalf("modelID = %q, want the -m the launch resolved", id)
	}
	if dig != modelDigestOf(content, "ollama/cloud-resolved") {
		t.Fatalf("modelDigest = %q, want sha12(config-content + NUL + -m)", dig)
	}
}

// TestCostRecordIdentityShape freezes the two JSON contracts the
// identity fields ride: the writer must omit empty identity keys (a
// drain sentinel or a costs.jsonl from an older binary gains no dead
// keys) and the reader must surface present ones while legacy lines
// without them parse into nil lens cells.
func TestCostRecordIdentityShape(t *testing.T) {
	t.Run("writer omits empty identity keys", func(t *testing.T) {
		line, err := json.Marshal(costRecord{Repo: "a/b", Issue: "7", Kind: "pass"})
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"model_id", "model_digest", "prompt_digest", "session_digest", "payload_digest"} {
			if strings.Contains(string(line), key) {
				t.Fatalf("empty identity key %q must be omitted, got:\n%s", key, line)
			}
		}
	})
	t.Run("reader parses legacy lines and full lines", func(t *testing.T) {
		var legacy costEntry
		if err := json.Unmarshal([]byte(`{"time":"2026-12-14T10:00:00Z","repo":"a/b","issue":7,"kind":"pass"}`), &legacy); err != nil {
			t.Fatalf("legacy line: %v", err)
		}
		if legacy.ModelID != nil || legacy.ModelDigest != nil || legacy.PromptDigest != nil ||
			legacy.SessionDigest != nil || legacy.PayloadDigest != nil {
			t.Fatalf("legacy identity cells must stay nil, got %+v", legacy)
		}
		var full struct {
			ModelID       string `json:"model_id"`
			ModelDigest   string `json:"model_digest"`
			PromptDigest  string `json:"prompt_digest"`
			SessionDigest string `json:"session_digest"`
			PayloadDigest string `json:"payload_digest"`
		}
		carrier, err := json.Marshal(costRecord{
			ModelID:       "ollama/glm-5.3-flash:cloud",
			ModelDigest:   "aaaaaaaaaaaa",
			PromptDigest:  "bbbbbbbbbbbb",
			SessionDigest: "cccccccccccc",
			PayloadDigest: "dddddddddddd",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(carrier, &full); err != nil {
			t.Fatal(err)
		}
		if full.ModelID == "" || full.ModelDigest == "" || full.PromptDigest == "" ||
			full.SessionDigest == "" || full.PayloadDigest == "" {
			t.Fatalf("present identity keys must round-trip, got %+v", full)
		}
	})
}

// TestRunCostRecordIdentityCaptured walks the default drain end to end
// and pins what the identity lens sees for a pass: payload-default
// model, the pr family's template digest, a transcript digest over the
// session log the stub wrote, and the embedded payload's digest.
func TestRunCostRecordIdentityCaptured(t *testing.T) {
	var env *Env
	_, recs := runOneDrainForCost(t, drainPRURL, func(e *Env) { env = e })
	if len(recs) != 1 {
		t.Fatalf("want 1 cost line, got %d", len(recs))
	}
	rec := recs[0]
	checkCostRecord(t, rec, "mlhamel/factory", "42", "pass", "pr")

	// model_id: no -m rode argv, so the payload's default applies.
	wantModel, err := opencodeconfig.ConfiguredModel()
	if err != nil {
		t.Fatalf("ConfiguredModel: %v", err)
	}
	if rec.ModelID != wantModel {
		t.Fatalf("ModelID = %q, want the payload default %q", rec.ModelID, wantModel)
	}
	// model_digest: payload config bytes + the empty -m part.
	cfg, err := opencodeconfig.ConfigBytes()
	if err != nil {
		t.Fatalf("ConfigBytes: %v", err)
	}
	if rec.ModelDigest != modelDigestOf(cfg, "") {
		t.Fatalf("ModelDigest = %q, want sha12(payload config + NUL + empty -m)", rec.ModelDigest)
	}
	// prompt_digest: the drain pr prompt renders the promptTemplate
	// const, so its digest is the recorded one.
	if rec.PromptDigest != promptDigest {
		t.Fatalf("PromptDigest = %q, want the pr template digest %q", rec.PromptDigest, promptDigest)
	}
	// session_digest: over the transcript bytes this session's log
	// holds — recomputable from the one session log the stub run
	// wrote.
	wantHex12(t, "session_digest", rec.SessionDigest)
	logs, err := filepath.Glob(filepath.Join(env.LogDir, "issue-42-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("glob session logs: %d found, err %v", len(logs), err)
	}
	transcript, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	if rec.SessionDigest != bytesDigest(transcript) {
		t.Fatalf("SessionDigest = %q, want sha12 over the %d-byte transcript", rec.SessionDigest, len(transcript))
	}
	// payload_digest: one value per binary, recomputable here.
	wantPD, err := payloadRecordedDigest()
	if err != nil {
		t.Fatalf("payloadRecordedDigest: %v", err)
	}
	if rec.PayloadDigest != wantPD {
		t.Fatalf("PayloadDigest = %q, want the embedded payload's %q", rec.PayloadDigest, wantPD)
	}
}
