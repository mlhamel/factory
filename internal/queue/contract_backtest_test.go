package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The real episode stamps the #1035 backtest replays: two park
// episodes on factory issue 1035, two provider-stall passes each.
var contractEpisodeStampA = "20261222-084337"
var contractEpisodeStampB = "20261222-132928"

// contractWrite creates (or overwrites) a fixture file.
func contractWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// contractCostLine renders one costs.jsonl line.
func contractCostLine(rec costRecord) string {
	b, err := json.Marshal(rec)
	if err != nil {
		return ""
	}
	return string(b)
}

// contractCostFixture writes costs.jsonl: one record per line.
func contractCostFixture(t *testing.T, path string, lines []string) {
	t.Helper()
	contractWrite(t, path, strings.Join(lines, "\n")+"\n")
}

// contractStateFixture writes unproductive-state.json as the tally
// type's own tags render it.
func contractStateFixture(t *testing.T, path string, st unproductiveState) {
	t.Helper()
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	contractWrite(t, path, string(b)+"\n")
}

// contractPass builds one state-file pass record; salvage carries
// branch, then artifact, then the file list.
func contractPass(stamp, class, material, logFile string, salvage ...string) unproductivePass {
	p := unproductivePass{
		Stamp: stamp, Verdict: "unproductive", LogFile: logFile,
		Class: class, Material: material,
	}
	if len(salvage) > 0 {
		p.Branch = salvage[0]
	}
	if len(salvage) > 1 {
		p.Artifact = salvage[1]
	}
	if len(salvage) > 2 {
		p.Files = salvage[2:]
	}
	return p
}

// contractRun builds the input struct from a fixture dir and replays.
func contractRun(t *testing.T, dir string) contractBacktestReport {
	t.Helper()
	return contractBacktest(contractBacktestInput{
		CostFile:         filepath.Join(dir, "costs.jsonl"),
		UnproductiveFile: filepath.Join(dir, "unproductive-state.json"),
		LogDir:           dir,
	})
}

// contractToolUseLine renders one tool_use session-log line whose
// input hint carries the given command.
func contractToolUseLine(ts time.Time, command string) string {
	return fmt.Sprintf(`{"type":"tool_use","timestamp":%d,"part":{"tool":"shell","state":{"input":{"command":%q}}}}`,
		ts.UnixMilli(), command)
}

// contractTextLine renders a non-toolUse session-log line.
func contractTextLine(ts time.Time, text string) string {
	return fmt.Sprintf(`{"type":"text","timestamp":%d,"part":{"text":%q}}`, ts.UnixMilli(), text)
}

// contractLogFixture writes a session log terminated line by line.
func contractLogFixture(t *testing.T, path string, lines []string, tornTail string) {
	t.Helper()
	content := strings.Join(lines, "\n") + "\n"
	if tornTail != "" {
		content += tornTail // last line unterminated on purpose
	}
	contractWrite(t, path, content)
}

func TestContractBacktestFailures(t *testing.T) {
	dir := t.TempDir()

	base := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	fail := func(off int, dur float64) string {
		return contractCostLine(costRecord{
			Time: base.Add(time.Duration(off) * time.Minute).Format(time.RFC3339),
			Repo: "mlhamel/factory", Issue: "100", Kind: "session",
			DurationS: dur, Outcome: "error",
		})
	}
	pr := func(off int) string {
		return contractCostLine(costRecord{
			Time: base.Add(time.Duration(off) * time.Minute).Format(time.RFC3339),
			Repo: "mlhamel/factory", Issue: "100", Kind: "session",
			DurationS: 600, Outcome: "pr",
		})
	}

	// Issue 100: the failing records are written out of time order to
	// prove the pairing sorts by timestamp, not by file order; a pr in
	// between does not join the failure run.
	contractCostFixture(t, filepath.Join(dir, "costs.jsonl"), []string{
		fail(30, 300), // 08:30 — really the repeat
		pr(20),        // 08:20
		fail(10, 900), // 08:10 — really the first failure
		// Issue 101: shipped — no failure, once as pr, once as done.
		contractCostLine(costRecord{Time: base.Add(30 * time.Minute).Format(time.RFC3339),
			Repo: "mlhamel/factory", Issue: "101", Kind: "session", DurationS: 240, Outcome: "done"}),
		// Issue 102: a zero-duration failure is still a first failure.
		contractCostLine(costRecord{Time: base.Add(45 * time.Minute).Format(time.RFC3339),
			Repo: "mlhamel/factory", Issue: "102", Kind: "session", Outcome: "needs-human"}),
		// Evidence lines that carry nothing: an empty outcome (kind ok)
		// and a missing kind (outcome ok) are not evidence.
		contractCostLine(costRecord{Time: base.Add(50 * time.Minute).Format(time.RFC3339),
			Repo: "mlhamel/factory", Issue: "103", Kind: "session"}),
		`{"time":"2026-12-20T09:00:00Z","issue":"103","kind":"","outcome":"stalled"}`,
	})

	rep := contractRun(t, dir)

	if rep.CostRecords != 6 {
		t.Fatalf("cost records %d, want 6 (the missing-kind line reads nothing)", rep.CostRecords)
	}
	if rep.Failures != 3 || rep.FirstFailures != 2 || rep.RepeatFailures != 1 {
		t.Fatalf("failures %d (%d first / %d repeat), want 3 (2/1)",
			rep.Failures, rep.FirstFailures, rep.RepeatFailures)
	}
	if rep.FirstMeanS != 450 || rep.RepeatMeanS != 300 {
		t.Fatalf("means %v first / %v repeat, want 450/300 (900+0 over two first failures, one 300 repeat)",
			rep.FirstMeanS, rep.RepeatMeanS)
	}
	if rep.FirstDurationMax != 900 || rep.RepeatDurationMax != 300 {
		t.Fatalf("max %v first / %v repeat, want 900/300",
			rep.FirstDurationMax, rep.RepeatDurationMax)
	}
	// The repeat failure beat the first one — the run got slower per
	// session, the contract's headline signal.
	if rep.RepeatMeanS >= rep.FirstMeanS {
		t.Fatalf("repeat mean %v should undercut first mean %v", rep.RepeatMeanS, rep.FirstMeanS)
	}
}

func TestContractBacktestClassCountsPerPass(t *testing.T) {
	dir := t.TempDir()

	// The real #1035 shape: two park episodes, two provider-stall
	// passes each — the state file's newest-3 cap holds all four only
	// in the split across the two episode issues.
	state := unproductiveState{
		"1035a": {Count: 2, Parked: true, Passes: []unproductivePass{
			contractPass(contractEpisodeStampA, autopsyClassProviderStall, "", "issue-1035a-a.log"),
			contractPass(contractEpisodeStampB, autopsyClassProviderStall, "", "issue-1035a-b.log"),
		}},
		"1035b": {Count: 2, Passes: []unproductivePass{
			contractPass("20261220-090000", autopsyClassProviderStall, "", "issue-1035b-a.log"),
			contractPass("20261220-140000", autopsyClassProviderStall, "", "issue-1035b-b.log"),
		}},
		// Two distinct classes on one issue: per-pass counting on the
		// report, per-issue distinct+sorted on the rollup.
		"1036": {Count: 2, Passes: []unproductivePass{
			contractPass("20261221-090000", autopsyClassProviderStall, "", "issue-1036-a.log"),
			contractPass("20261221-140000", autopsyClassMissingCheckpoint, "", "issue-1036-b.log", "agent/session-wip"),
		}},
	}
	contractStateFixture(t, filepath.Join(dir, "unproductive-state.json"), state)

	rep := contractRun(t, dir)

	if rep.Passes != 6 {
		t.Fatalf("passes %d, want 6", rep.Passes)
	}
	if rep.ClassCounts[autopsyClassProviderStall] != 5 {
		t.Fatalf("provider-stall count %d, want 5 (per pass)", rep.ClassCounts[autopsyClassProviderStall])
	}
	if rep.ClassCounts[autopsyClassMissingCheckpoint] != 1 {
		t.Fatalf("missing-checkpoint count %d, want 1", rep.ClassCounts[autopsyClassMissingCheckpoint])
	}
	for _, roll := range rep.Issues {
		if roll.Issue == "1035a" && len(roll.Classes) != 1 {
			t.Fatalf("issue 1035a classes %v, want one distinct entry", roll.Classes)
		}
		if roll.Issue == "1036" && !strings.EqualFold(strings.Join(roll.Classes, "|"),
			autopsyClassMissingCheckpoint+"|"+autopsyClassProviderStall) {
			t.Fatalf("issue 1036 classes %v, want sorted distinct pair", roll.Classes)
		}
	}
}

func TestContractBacktestSplitReadiness(t *testing.T) {
	dir := t.TempDir()

	stampA, _ := claimedAtFromStamp(contractEpisodeStampA) // 08:43:37Z
	stampB, _ := claimedAtFromStamp(contractEpisodeStampB) // 13:29:28Z
	after := stampB.Add(time.Hour).Format(time.RFC3339)
	before := stampA.Add(-time.Hour).Format(time.RFC3339)

	state := unproductiveState{
		// Declared split, nothing ever shipped: counted.
		"300": {Count: 1, Passes: []unproductivePass{
			contractPass(contractEpisodeStampA, autopsyClassProviderStall,
				"split smaller first milestone", "issue-300-a.log"),
		}},
		// Two declarations, newest stamp wins; a pr shipped after the
		// first but before the second stamp: still counted — the rate
		// is about the rung that got the retry.
		"301": {Count: 2, Passes: []unproductivePass{
			contractPass(contractEpisodeStampA, autopsyClassProviderStall,
				"split smaller first milestone", "issue-301-a.log"),
			contractPass(contractEpisodeStampB, autopsyClassMissingCheckpoint,
				"narrower scope/split", "issue-301-b.log"),
		}},
		// pr shipped before the only declaration: not counted.
		"302": {Count: 1, Passes: []unproductivePass{
			contractPass(contractEpisodeStampA, autopsyClassOversize,
				"narrower scope/split", "issue-302-a.log"),
		}},
		// Pinned without a recorded declaring pass: shown, not counted.
		"303": {Count: 1, Passes: []unproductivePass{
			contractPass("20261221-090000", autopsyClassImplementation, "", "issue-303-a.log"),
		}, NextMaterial: "narrower scope/split"},
	}
	contractStateFixture(t, filepath.Join(dir, "unproductive-state.json"), state)

	contractCostFixture(t, filepath.Join(dir, "costs.jsonl"), []string{
		contractCostLine(costRecord{Time: after, Repo: "mlhamel/factory", Issue: "301",
			Kind: "session", Outcome: "pr"}), // after the newest split stamp
		contractCostLine(costRecord{Time: before, Repo: "mlhamel/factory", Issue: "302",
			Kind: "session", Outcome: "pr"}), // before the split stamp
	})

	rep := contractRun(t, dir)

	if rep.SplitIssues != 4 || rep.SplitDeclared != 3 || rep.SplitBeforeReady != 2 {
		t.Fatalf("split issues %d (%d declared / %d before ready), want 4 (3/2)",
			rep.SplitIssues, rep.SplitDeclared, rep.SplitBeforeReady)
	}
	// The pin-only issue keeps a zero declaration stamp.
	for _, roll := range rep.Issues {
		if roll.Issue == "303" && (!roll.SplitRung || !roll.Declaration.IsZero()) {
			t.Fatalf("issue 303 splitRung=%v declaration=%v, want pinned-only",
				roll.SplitRung, roll.Declaration)
		}
	}
	out := contractBacktestRender(rep)
	if !strings.Contains(out, "split rung pinned (declaration stamp not recorded)") {
		t.Fatalf("render missing the pinned-only note:\n%s", out)
	}
	if !strings.Contains(out, "2/3 declared split issue(s) (+1 pinned without a recorded stamp)") {
		t.Fatalf("render missing the split rate line:\n%s", out)
	}
}

func TestContractBacktestCheckpointTiming(t *testing.T) {
	dir := t.TempDir()

	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	pushAt := start.Add(7 * time.Minute)

	state := unproductiveState{
		"400": {Count: 1, Passes: []unproductivePass{
			contractPass("20261220-100000", autopsyClassImplementation, "", "issue-400-20261220-100000.log"),
		}},
		"401": {Count: 1, Passes: []unproductivePass{
			contractPass("20261220-110000", autopsyClassProviderStall, "", "issue-401-20261220-110000.log"),
		}},
		"402": {Count: 1, Passes: []unproductivePass{
			contractPass("20261220-150000", autopsyClassProviderStall, "", "issue-402-20261220-150000.log"),
		}},
	}
	contractStateFixture(t, filepath.Join(dir, "unproductive-state.json"), state)

	// Issue 400: a text event anchors the start, the git-push tool_use
	// 7 minutes in is the first pushed checkpoint.
	contractLogFixture(t, filepath.Join(dir, "issue-400-20261220-100000.log"), []string{
		contractTextLine(start, "working through the plan"),
		contractTextLine(start.Add(3*time.Minute), "still working"),
		contractToolUseLine(pushAt, "git push -u origin issue-400-contract-20261220"),
	}, "")

	// Issue 401: the log is paired but the session never pushed — and a
	// torn-tail push line must be refused (unterminated last line is
	// not consumed).
	contractLogFixture(t, filepath.Join(dir, "issue-401-20261220-110000.log"), []string{
		contractTextLine(start.Add(time.Hour), "drifting without a checkpoint"),
	}, contractToolUseLine(start.Add(time.Hour+time.Minute), "git push -u origin wip"))

	rep := contractRun(t, dir)

	if len(rep.Sessions) != 2 {
		t.Fatalf("paired logs %d, want 2 (issue 402's log was reaped)", len(rep.Sessions))
	}
	if rep.CheckpointN != 1 {
		t.Fatalf("pushed checkpoints %d, want 1", rep.CheckpointN)
	}
	if rep.CheckpointMeanS != 420 || rep.CheckpointMaxS != 420 {
		t.Fatalf("checkpoint mean/max %v/%v, want 420/420",
			rep.CheckpointMeanS, rep.CheckpointMaxS)
	}
	if rep.Sessions[0].Issue != "400" || rep.Sessions[0].LogName != "issue-400-20261220-100000.log" {
		t.Fatalf("session 0 = %+v, want issue 400's log", rep.Sessions[0])
	}
	out := contractBacktestRender(rep)
	if !strings.Contains(out, "1/2 paired log(s) pushed") {
		t.Fatalf("render missing the paired count:\n%s", out)
	}
}

func TestContractBacktestRecoveredWIP(t *testing.T) {
	dir := t.TempDir()

	state := unproductiveState{
		"500": {Count: 5, Passes: []unproductivePass{
			// Bare provider-stall: nothing salvageable.
			contractPass("20261220-090000", autopsyClassProviderStall, "", "issue-500-a.log"),
			// provider-stall branch-only: the branch died with the slot.
			contractPass("20261220-090500", autopsyClassProviderStall, "", "issue-500-b.log", "agent/slot-wip"),
			contractPass("20261220-092500", autopsyClassToolUnavailable, "", "issue-500-f.log", "agent/tool-wip"),
			// missing-checkpoint with a branch: unpushed, not recovered.
			contractPass("20261220-091000", autopsyClassMissingCheckpoint, "", "issue-500-c.log", "agent/wip"),
			// implementation, branch only: the branch is salvage evidence.
			contractPass("20261220-091500", autopsyClassImplementation, "", "issue-500-d.log", "agent/kept"),
			// slow-verification with a salvage file list: recovered.
			contractPass("20261220-092000", autopsyClassSlowVerification, "", "issue-500-e.log", "", "docs/draft.md"),
		}},
	}
	contractStateFixture(t, filepath.Join(dir, "unproductive-state.json"), state)

	rep := contractRun(t, dir)

	if rep.RecoveredN != 2 {
		t.Fatalf("recovered %d, want 2 (branch-only lost on provider-stall, missing-checkpoint and tool-unavailable)", rep.RecoveredN)
	}
	out := contractBacktestRender(rep)
	if !strings.Contains(out, "salvage 2/6 recovered") {
		t.Fatalf("render missing the salvage rollup:\n%s", out)
	}
}

func TestContractBacktestReproducible(t *testing.T) {
	dir := t.TempDir()

	state := unproductiveState{
		"600": {Count: 1, Passes: []unproductivePass{
			contractPass(contractEpisodeStampA, autopsyClassAmbiguity,
				unproductiveMaterialHuman, "issue-600-a.log"),
		}},
	}
	contractStateFixture(t, filepath.Join(dir, "unproductive-state.json"), state)
	contractCostFixture(t, filepath.Join(dir, "costs.jsonl"), []string{
		contractCostLine(costRecord{Time: "2026-12-22T08:00:00Z", Repo: "mlhamel/factory",
			Issue: "600", Kind: "session", DurationS: 120, Outcome: "stalled",
			Reason: "no work trail"}),
	})
	start := time.Date(2026, 12, 22, 8, 15, 0, 0, time.UTC)
	contractLogFixture(t, filepath.Join(dir, "issue-600-a.log"), []string{
		contractTextLine(start, "clarified the premise"),
		contractToolUseLine(start.Add(2*time.Minute), "git push -u origin issue-600-x"),
	}, "")

	first := contractRun(t, dir)
	second := contractRun(t, dir)
	if contractBacktestRender(first) != contractBacktestRender(second) {
		t.Fatalf("two replays of one corpus differ:\n%s\nvs\n%s",
			contractBacktestRender(first), contractBacktestRender(second))
	}

	// Touching every input mtime to the wall clock must not move the
	// report — the harness reads stamps, not file metadata.
	for _, name := range []string{"costs.jsonl", "unproductive-state.json", "issue-600-a.log"} {
		path := filepath.Join(dir, name)
		stamp := time.Now().Add(time.Hour)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatalf("chtimes %s: %v", path, err)
		}
	}
	third := contractRun(t, dir)
	if !strings.EqualFold(contractBacktestRender(first), contractBacktestRender(third)) {
		t.Fatalf("harness depends on a live clock:\n%s\nvs\n%s",
			contractBacktestRender(first), contractBacktestRender(third))
	}
}

func TestContractBacktestEmptyCorpora(t *testing.T) {
	dir := t.TempDir()

	rep := contractRun(t, dir)
	out := contractBacktestRender(rep)

	if rep.Failures != 0 || rep.Passes != 0 || len(rep.Issues) != 0 || len(rep.Sessions) != 0 {
		t.Fatalf("empty corpora produced evidence: %+v", rep)
	}
	if !strings.Contains(out, "no unproductive tally recorded") {
		t.Fatalf("render missing the empty-tally line:\n%s", out)
	}
	if !strings.Contains(out, "n/a") {
		t.Fatalf("empty corpora should render n/a durations:\n%s", out)
	}
}

func TestContractBacktestLogShapeTolerance(t *testing.T) {
	dir := t.TempDir()

	state := unproductiveState{
		"700": {Count: 1, Passes: []unproductivePass{
			contractPass("20261221-090000", autopsyClassInfrastructure, "", "issue-700-a.log"),
		}},
	}
	contractStateFixture(t, filepath.Join(dir, "unproductive-state.json"), state)

	tornTailLine := contractToolUseLine(
		time.Date(2026, 12, 21, 9, 3, 0, 0, time.UTC), "git push -u origin torn")
	contractWrite(t, filepath.Join(dir, "issue-700-a.log"),
		strings.Join([]string{
			"this is not json",
			contractToolUseLine(time.Date(2026, 12, 21, 9, 1, 0, 0, time.UTC),
				"git status --short"),
			contractTextLine(time.Date(2026, 12, 21, 9, 2, 0, 0, time.UTC), "checking state"),
		}, "\n")+"\n"+tornTailLine)

	rep := contractRun(t, dir)
	// The unparseable line and the torn tail are refused; the log is
	// still counted — anchored on 09:01 (the git status line is a real
	// event, just not a push), no push ever recorded.
	if len(rep.Sessions) != 1 || rep.CheckpointN != 0 {
		t.Fatalf("sessions %d checkpoint %d, want 1/0", len(rep.Sessions), rep.CheckpointN)
	}
	if got := rep.Sessions[0].Start.UTC().Format(time.RFC3339); got != "2026-12-21T09:01:00Z" {
		t.Fatalf("session start %s, want the first good event", got)
	}
}
