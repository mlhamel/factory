package telemetry

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The backtest replay harness tests use hand-built corpora: session
// logs written with the existing todowrite helpers and a costs.jsonl
// laid down with writeCostRecords. Everything the harness reads is
// fixed-stamped UTC time, so samples, pairing and aggregates are
// deterministic and asserted against hand-computed numbers.

// btPass builds a finished pass record with its stamp set: kind pass,
// outcome pr, Time = finish (RFC3339) and DurationS = dur.
func btPass(repo, issue string, finish time.Time, dur float64) costRecord {
	rec := costRow(repo, issue, dur)
	rec.Time = finish.UTC().Format(time.RFC3339)
	return rec
}

// btCosts writes the records as a costs.jsonl inside dir and returns
// the path (the harness glob only picks up issue-*.log, so the cost
// file can live beside the logs).
func btCosts(t *testing.T, dir string, recs ...costRecord) string {
	t.Helper()
	path := filepath.Join(dir, "costs.jsonl")
	writeCostRecords(t, &Env{CostFile: path}, recs...)
	return path
}

// btRun executes the harness over the corpus under dir and fails the
// test on any error.
func btRun(t *testing.T, dir string) estimateBacktestReport {
	t.Helper()
	rep, err := estimateBacktest(estimateBacktestInput{
		LogDir:   dir,
		CostFile: filepath.Join(dir, "costs.jsonl"),
	})
	if err != nil {
		t.Fatalf("estimateBacktest failed: %v", err)
	}
	return rep
}

// btEqFloat reports whether two floats agree to within a relative
// 1e-9 tolerance.
func btEqFloat(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*(math.Abs(a)+math.Abs(b)+1)
}

// btRenderLines returns every render line starting with prefix.
func btRenderLines(render, prefix string) []string {
	var out []string
	for _, line := range strings.Split(render, "\n") {
		if strings.HasPrefix(line, prefix) {
			out = append(out, line)
		}
	}
	return out
}

// btReplay runs one direct session replay: full log bytes, their
// walked events and hand-built cost rows.
func btReplay(t *testing.T, sess estimateBacktestSession, buf []byte, rows []estimateBacktestCostRow) ([]estimateBacktestSample, []string) {
	t.Helper()
	for i := range rows {
		// The live loader derives row.finish from the RFC3339 stamp
		// (estimateBacktestCostRows); hand-built rows must carry the
		// same pairing-cut-off input or every row dodges the cut-off.
		fin, err := time.Parse(time.RFC3339, rows[i].rec.Time)
		if err != nil {
			t.Fatalf("row %d: bad RFC3339 stamp %q", i, rows[i].rec.Time)
		}
		rows[i].finish = fin
	}
	events, _ := estimateBacktestLogEvents(buf)
	return estimateBacktestReplaySession(sess, buf, events, rows, t.TempDir())
}

// btSess builds a fixed session descriptor: start 10:00Z, dur seconds
// long, log file named after issue.
func btSess(issue string, dur float64) estimateBacktestSession {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	return estimateBacktestSession{
		LogName:   "issue-" + issue + "-20261220-100000.log",
		Repo:      "mlhamel/factory",
		Issue:     issue,
		Outcome:   "pr",
		Start:     start,
		Finish:    start.Add(time.Duration(dur * float64(time.Second))),
		DurationS: dur,
	}
}

// btAt is a fixed-stamp helper on the 2026-12-20 10:00Z hour grid.
func btAt(min int) time.Time {
	return time.Date(2026, 12, 20, 10, min, 0, 0, time.UTC)
}

// — reproducibility, pairing and sample counts over a two-log corpus —
func TestEstimateBacktestReplayReproducible(t *testing.T) {
	dir := t.TempDir()

	// Comparable history for the ETA surface: two foreign passes that
	// finished before any sample stamp. All four records go in one
	// write — writeCostRecords overwrites its file.

	// Issue 11: three plan events inside a 10:00:15 … 10:30 pass
	// (first stamp avoids the exact start boundary).
	log1 := filepath.Join(dir, "issue-11-20261220-100000.log")
	appendTodowriteAt(t, log1, time.Date(2026, 12, 20, 10, 0, 15, 0, time.UTC), plan(1, 1, "w1", 3))
	appendTodowriteAt(t, log1, btAt(10), plan(2, 1, "w2", 3))
	appendTodowriteAt(t, log1, btAt(15), plan(3, 0, "w3", 3))

	// Issue 21: two plan events inside an 11:00 … 11:45 pass.
	log2 := filepath.Join(dir, "issue-21-20261221-110000.log")
	appendTodowriteAt(t, log2, time.Date(2026, 12, 21, 11, 0, 15, 0, time.UTC), plan(0, 1, "a1", 2))
	appendTodowriteAt(t, log2, time.Date(2026, 12, 21, 11, 5, 0, 0, time.UTC), plan(1, 1, "a2", 2))

	btCosts(t, dir,
		btPass("mlhamel/factory", "4", btAt(-120), 1800),
		btPass("mlhamel/factory", "7", btAt(-60), 1800),
		btPass("mlhamel/factory", "11", btAt(30), 1800),
		btPass("mlhamel/factory", "21", time.Date(2026, 12, 21, 11, 45, 0, 0, time.UTC), 2700),
	)

	rep := btRun(t, dir)
	if rep.Logs != 2 || rep.Paired != 2 || len(rep.Sessions) != 2 {
		t.Fatalf("logs=%d paired=%d sessions=%d, want 2/2/2", rep.Logs, rep.Paired, len(rep.Sessions))
	}
	if len(rep.Notes) != 0 {
		t.Fatalf("clean corpus produced notes: %v", rep.Notes)
	}
	if rep.PlanSamples != 5 || rep.FractionSamples != 6 {
		t.Fatalf("samples %d plan / %d fraction, want 5 / 6 (3+2 events, 3 fractions each)",
			rep.PlanSamples, rep.FractionSamples)
	}

	// Each log paired with its own pass record: issue 11 → 10:30Z
	// finish, issue 21 → 11:45Z finish, sessions ordered by log name.
	first, second := rep.Sessions[0], rep.Sessions[1]
	if first.Issue != "11" || second.Issue != "21" {
		t.Fatalf("sessions paired to %s/%s, want 11/21", first.Issue, second.Issue)
	}
	if first.Finish.UTC().Format(time.RFC3339) != "2026-12-20T10:30:00Z" ||
		second.Finish.UTC().Format(time.RFC3339) != "2026-12-21T11:45:00Z" {
		t.Fatalf("finishes %s / %s, want own pass records", first.Finish, second.Finish)
	}
	if first.DurationS != 1800 || second.DurationS != 2700 || first.Outcome != "pr" {
		t.Fatalf("session fields off: %+v", first)
	}

	// The calibrated model had comparable history at every sample, so it
	// always scored with a well-formed ETA interval; the tracker plan is
	// always ok. A sample whose replayed plan is already complete (done ==
	// total) collapses the interval to [0,0] — zero remaining work — that
	// is the model's behavior, not a harness failure.
	for _, sess := range rep.Sessions {
		for _, s := range sess.Samples {
			if !s.CalibOK || s.EtaLow < 0 || s.EtaLow > s.EtaHigh {
				t.Fatalf("sample %s %s: calibOK=%v malformed eta=[%f,%f]", sess.Issue, s.Kind, s.CalibOK, s.EtaLow, s.EtaHigh)
			}
			if !s.LegacyOK {
				t.Fatalf("sample %s %s: fixed blend did not score", sess.Issue, s.Kind)
			}
		}
	}

	// Reproducible: touching every input mtime to the wall clock must
	// not change the report — the scoring path carries no live clock.
	render1 := estimateBacktestRender(rep)
	// The render is fully deterministic; go test -v prints the exact
	// report text as the PR's recorded evidence.
	t.Logf("backtest render:\n%s", render1)
	now := time.Now()
	for _, path := range []string{log1, log2, filepath.Join(dir, "costs.jsonl")} {
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
	}
	rep2 := btRun(t, dir)
	if !reflect.DeepEqual(rep, rep2) {
		t.Fatal("two runs over a mtime-touched corpus produced different reports")
	}
	if render2 := estimateBacktestRender(rep2); render1 != render2 {
		t.Fatal("render is not byte-identical across runs")
	}
}

// — pairing rules: claim, finish≥lastTs, earliest fit, none —
func TestEstimateBacktestPairRules(t *testing.T) {
	last := btAt(0)
	rows := []estimateBacktestCostRow{
		{rec: costRow("r", "1", 900), finish: btAt(30)},
		{rec: costRow("r", "2", 900), finish: btAt(-30)},
		{rec: costRow("r", "3", 900), finish: btAt(60)},
		{rec: costRow("r", "4", 900), finish: btAt(30)},
	}

	idx, ok := estimateBacktestPair(last, map[int]bool{}, rows)
	if !ok || idx != 0 {
		t.Fatalf("earliest fit picked idx=%d ok=%v, want 0/true (30 < 30 < 60, input order ties)", idx, ok)
	}

	claim := map[int]bool{0: true}
	idx, ok = estimateBacktestPair(last, claim, rows)
	if !ok || idx != 3 {
		t.Fatalf("claimed idx0 not skipped: idx=%d ok=%v, want 3/true", idx, ok)
	}

	// A record finishing before the log's newest event is not a
	// candidate pairing for that log.
	early := []estimateBacktestCostRow{{rec: costRow("r", "2", 900), finish: btAt(-30)}}
	if _, ok = estimateBacktestPair(last, map[int]bool{}, early); ok {
		t.Fatal("pass record finishing before the log's newest event was paired")
	}

	if _, ok = estimateBacktestPair(last, map[int]bool{}, nil); ok {
		t.Fatal("no candidates yielded a pairing")
	}

	// Unordered input: the smallest finish at-or-after lastTs wins
	// regardless of list order.
	shuffled := []estimateBacktestCostRow{
		{rec: costRow("r", "3", 900), finish: btAt(60)},
		{rec: costRow("r", "1", 900), finish: btAt(30)},
		{rec: costRow("r", "2", 900), finish: btAt(-30)},
	}
	if idx, _ = estimateBacktestPair(last, map[int]bool{}, shuffled); idx != 1 {
		t.Fatalf("unordered input picked idx=%d, want 1", idx)
	}
}

// — skip notes: unpaired log, unreadable log, eventless log —
func TestEstimateBacktestSkipNotes(t *testing.T) {
	dir := t.TempDir()

	// Good events, but the only pass record finished before the log's
	// newest event: no unclaimed record at-or-after lastTs.
	log1 := filepath.Join(dir, "issue-40-20261220-100300.log")
	appendTodowriteAt(t, log1, btAt(3), plan(1, 0, "a", 3))
	btCosts(t, dir, btPass("mlhamel/factory", "40", btAt(2), 120))

	// A directory sitting where a log should be: unreadable, skipped
	// with a note, never a session.
	if err := os.Mkdir(filepath.Join(dir, "issue-5-broken.log"), 0o755); err != nil {
		t.Fatal(err)
	}

	// A log that walks to no events at all.
	appendLogBytes(t, filepath.Join(dir, "issue-7-empty.log"), "garbage\n")

	rep := btRun(t, dir)
	if rep.Logs != 3 || rep.Paired != 0 || len(rep.Sessions) != 0 {
		t.Fatalf("logs=%d paired=%d, want 3/0", rep.Logs, rep.Paired)
	}
	// Note order: walk-phase notes in glob order, then the pairing
	// note for the unpaired scan.
	if len(rep.Notes) != 3 {
		t.Fatalf("note count %d, want 3: %v", len(rep.Notes), rep.Notes)
	}
	if !strings.HasPrefix(rep.Notes[0], "issue-5-broken.log: unreadable — ") {
		t.Fatalf("unreadable note missing first: %v", rep.Notes)
	}
	if rep.Notes[1] != "issue-7-empty.log: no readable events" {
		t.Fatalf("eventless note %q", rep.Notes[1])
	}
	if want := "issue-40-20261220-100300.log: no unclaimed pass record at-or-after 2026-12-20T10:03:00Z"; rep.Notes[2] != want {
		t.Fatalf("unpaired note %q, want %q", rep.Notes[2], want)
	}
}

// — replay notes must survive next to the walk-phase notes —
func TestEstimateBacktestNotesSurviveReplay(t *testing.T) {
	dir := t.TempDir()

	// Eventless log: the walk leaves a note before any replay runs.
	appendLogBytes(t, filepath.Join(dir, "issue-31-20261220-120000.log"), "garbage\n")

	// Paired log whose first plan stamp is before the paired start:
	// the replay leaves its own note.
	log2 := filepath.Join(dir, "issue-32-20261220-125500.log")
	appendTodowriteAt(t, log2, btAt(55), plan(1, 0, "a", 2))
	appendTodowriteAt(t, log2, time.Date(2026, 12, 20, 13, 5, 0, 0, time.UTC), plan(2, 0, "a", 2))
	btCosts(t, dir, btPass("mlhamel/factory", "32", time.Date(2026, 12, 20, 13, 30, 0, 0, time.UTC), 1800))

	rep := btRun(t, dir)
	if rep.Paired != 1 || rep.Logs != 2 {
		t.Fatalf("paired=%d logs=%d, want 1/2", rep.Paired, rep.Logs)
	}
	wantA := "issue-31-20261220-120000.log: no readable events"
	wantB := "issue-32-20261220-125500.log: plan stamp before the paired start — skipped"
	if len(rep.Notes) != 2 || rep.Notes[0] != wantA || rep.Notes[1] != wantB {
		t.Fatalf("walk note must survive next to the replay note: %v", rep.Notes)
	}
}

// — bounds notes on events outside the paired span, via direct replay —
func TestEstimateBacktestReplayBoundsNotes(t *testing.T) {
	sess := btSess("9", 1800) // 10:00 → 10:30

	buf := []byte{}
	for _, spec := range []struct {
		min   int
		todos []trackerTodo
	}{{-10, plan(1, 0, "early", 2)}, {10, plan(2, 0, "ok", 2)}, {35, plan(2, 0, "late", 2)}} {
		buf = append(buf, (todowriteLine(t, btAt(spec.min), spec.todos) + "\n")...)
	}

	samples, notes := btReplay(t, sess, buf, nil)
	if len(samples) != 4 { // 1 in-bounds plan event + 3 fractions
		t.Fatalf("samples %d, want 4", len(samples))
	}
	wantBefore := sess.LogName + ": plan stamp before the paired start — skipped"
	wantAfter := sess.LogName + ": plan stamp after the paired finish — skipped"
	if len(notes) != 2 || notes[0] != wantBefore || notes[1] != wantAfter {
		t.Fatalf("bounds notes %v, want [%s %s]", notes, wantBefore, wantAfter)
	}
	planCount := 0
	for _, s := range samples {
		if s.Kind == "plan" {
			planCount++
		}
	}
	if planCount != 1 {
		t.Fatalf("plan targets %d, want 1 (out-of-bounds stamps are notes, not samples)", planCount)
	}
}

// — history cut-off and own-row dedup at replay time —
func TestEstimateBacktestHistoryCutoffAndOwnRow(t *testing.T) {
	sess := btSess("9", 1800) // sample stamp at 10:00

	buf := appendLogBytesFor(t, btAt(0), plan(1, 0, "a", 2))
	rows := []estimateBacktestCostRow{
		// Comparable: same repo, pass+pr, finished at-or-before the stamp.
		{rec: btPass(sess.Repo, "1", time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), 1800)},
		{rec: btPass(sess.Repo, "2", time.Date(2026, 12, 20, 9, 30, 0, 0, time.UTC), 1800)},
		// This issue's own earlier attempt: counts at most once.
		{rec: btPass(sess.Repo, "9", time.Date(2026, 12, 20, 9, 45, 0, 0, time.UTC), 1200)},
		{rec: btPass(sess.Repo, "9", time.Date(2026, 12, 20, 9, 50, 0, 0, time.UTC), 900)},
		// Wrong kind: never comparable.
		{rec: costRecord{Time: time.Date(2026, 12, 20, 9, 55, 0, 0, time.UTC).UTC().Format(time.RFC3339),
			Repo: sess.Repo, Issue: "3", Kind: "drain", Outcome: "done", DurationS: 600}},
		// Not yet finished at the stamp: behind the cut-off.
		{rec: btPass(sess.Repo, "4", time.Date(2026, 12, 20, 10, 45, 0, 0, time.UTC), 600)},
		// The session's own paired pass: finishes after every sample stamp.
		{rec: btPass(sess.Repo, "9", sess.Finish, 1800)},
	}

	samples, notes := btReplay(t, sess, buf, rows)
	if len(notes) != 0 || len(samples) == 0 {
		t.Fatalf("notes %v samples %d, want clean non-empty replay", notes, len(samples))
	}
	s := samples[0]
	if s.HistN != 3 {
		t.Fatalf("HistN %d, want 3 (2 foreign + 1 own attempt, deduped, post-stamp and drain-kind rows out)", s.HistN)
	}
	if s.EtaLow <= 0 || s.EtaHigh <= s.EtaLow {
		t.Fatalf("eta interval [%f, %f] with 3 comparable durations", s.EtaLow, s.EtaHigh)
	}

	// No comparable history: the calibrated model still scores the
	// tracker plan, but produces no ETA.
	samples, _ = btReplay(t, sess, buf, []estimateBacktestCostRow{
		{rec: costRecord{Time: sess.Finish.UTC().Format(time.RFC3339), Repo: sess.Repo,
			Issue: "9", Kind: "drain", Outcome: "done", DurationS: 600}},
	})
	s = samples[0]
	if !s.CalibOK || s.EtaHigh != 0 || s.EtaLow != 0 {
		t.Fatalf("calibOK=%v eta=[%f,%f] with no comparable history, want ok and zero ETA", s.CalibOK, s.EtaLow, s.EtaHigh)
	}
}

// appendLogBytesFor writes one terminated todowrite event and returns
// the bytes written so far as the log prefix.
func appendLogBytesFor(t *testing.T, at time.Time, todos []trackerTodo) []byte {
	t.Helper()
	return []byte(todowriteLine(t, at, todos) + "\n")
}

// — fold guards and folding fidelity —
func TestEstimateBacktestFoldGuardsAndFidelity(t *testing.T) {
	tmp := t.TempDir()
	var buf []byte
	ends := make([]int64, 4)
	for i, at := range []time.Time{btAt(0), btAt(5), btAt(10), btAt(15)} {
		var todos []trackerTodo
		switch i {
		case 0, 1:
			todos = plan(1, 1, "a", 2) // no advance between events
		case 2:
			// advance: done 1→2, and the plan re-plans to 3 steps so an
			// in-progress item survives (stepAt follows it).
			todos = plan(2, 1, "a", 3)
		case 3:
			todos = []trackerTodo{} // signal clear ({"todos":[]})
		}
		buf = append(buf, (todowriteLine(t, at, todos) + "\n")...)
		ends[i] = int64(len(buf))
	}

	// Guard: a zero or out-of-range end folds to the zero entry cleanly.
	for _, end := range []int64{0, -1, int64(len(buf)) + 10} {
		entry, err := estimateBacktestFold(buf, end, tmp, "guard")
		if err != nil {
			t.Fatalf("fold end=%d: unexpected error %v", end, err)
		}
		if !reflect.DeepEqual(entry, estimateCacheEntry{}) {
			t.Fatalf("fold end=%d: want zero entry, got %+v", end, entry)
		}
	}

	stamps := []time.Time{btAt(0), btAt(5), btAt(10), btAt(15)}
	entry, err := estimateBacktestFold(buf, ends[0], tmp, "k1")
	if err != nil {
		t.Fatal(err)
	}
	// started anchors at the first todowrite; the first plan folds churn 0
	// and sets stepAt at its own stamp (the plan carries an in-progress item).
	if entry.churn != 0 || len(entry.todos) != 2 || !entry.started.Equal(stamps[0]) ||
		!entry.stepAt.Equal(stamps[0]) || entry.offset != ends[0] {
		t.Fatalf("first plan fold: churn %d todos %d started %v stepAt %v offset %d",
			entry.churn, len(entry.todos), entry.started, entry.stepAt, entry.offset)
	}
	// Fidelity: identical plans churn, an advance clears to 0; stepAt
	// follows the newest plan carrying an in-progress item, advance or not.
	for _, want := range []struct {
		end   int64
		churn int
		step  int
	}{{
		end: ends[1], churn: 1, step: 1, // same done count → churn; still in_progress → stepAt moves
	}, {
		end: ends[2], churn: 0, step: 2, // advance → churn resets
	}} {
		entry, err = estimateBacktestFold(buf, want.end, tmp, fmt.Sprintf("k%d", want.step))
		if err != nil {
			t.Fatal(err)
		}
		if !entry.stepAt.Equal(stamps[want.step]) {
			t.Fatalf("fold through event %d: stepAt %s, want %s", want.step, entry.stepAt, stamps[want.step])
		}
		if entry.churn != want.churn {
			t.Fatalf("fold through event %d: churn %d, want %d", want.step, entry.churn, want.churn)
		}
	}
	// A real clear is {"todos":[]}: plan, at, stepAt and churn all fold
	// to zero — only the session anchor started survives (set by the scan
	// before the fold, never cleared).
	entry, err = estimateBacktestFold(buf, ends[3], tmp, "clear")
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.todos) != 0 || !entry.at.IsZero() || !entry.stepAt.IsZero() ||
		entry.found || entry.churn != 0 {
		t.Fatalf("clear fold left state: todos %d at %v stepAt %v found %v churn %d",
			len(entry.todos), entry.at, entry.stepAt, entry.found, entry.churn)
	}
	if !entry.started.Equal(stamps[0]) {
		t.Fatalf("clear fold must keep started %v, want %s", entry.started, stamps[0])
	}
}

// — input validation, FromEnv(nil), FromEnv/Backtest equivalence —
func TestEstimateBacktestValidationAndFromEnv(t *testing.T) {
	_, err := estimateBacktest(estimateBacktestInput{})
	if err == nil || err.Error() != "estimate backtest: log dir and cost file are both required" {
		t.Fatalf("empty input error %v", err)
	}

	missing := filepath.Join(t.TempDir(), "nope")
	_, err = estimateBacktest(estimateBacktestInput{LogDir: missing, CostFile: missing})
	if err == nil || err.Error() != "estimate backtest: bad log dir "+missing {
		t.Fatalf("bad log dir error %v", err)
	}

	// A file where a log directory should be is also a bad log dir.
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = estimateBacktest(estimateBacktestInput{LogDir: notDir,
		CostFile: filepath.Join(t.TempDir(), "costs.jsonl")})
	if err == nil || err.Error() != "estimate backtest: bad log dir "+notDir {
		t.Fatalf("file-as-logdir error %v", err)
	}

	_, err = estimateBacktest(estimateBacktestInput{LogDir: t.TempDir(), CostFile: missing})
	if err == nil || err.Error() != "estimate backtest: bad cost file "+missing {
		t.Fatalf("bad cost file error %v", err)
	}

	_, err = estimateBacktestFromEnv(nil, "mlhamel/factory")
	if err == nil || err.Error() != "estimate backtest: nil queue env" {
		t.Fatalf("nil env error %v", err)
	}

	// FromEnv is exactly Backtest over the env's two paths.
	dir := t.TempDir()
	costs := btCosts(t, dir, btPass("mlhamel/factory", "11", btAt(30), 1800))
	appendTodowriteAt(t, filepath.Join(dir, "issue-11-20261220-100000.log"),
		time.Date(2026, 12, 20, 10, 0, 15, 0, time.UTC), plan(1, 0, "a", 2))
	viaEnv, err := estimateBacktestFromEnv(&Env{LogDir: dir, CostFile: costs}, "mlhamel/factory")
	if err != nil {
		t.Fatal(err)
	}
	direct, err := estimateBacktest(estimateBacktestInput{LogDir: dir, CostFile: costs, Repo: "mlhamel/factory"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(viaEnv, direct) {
		t.Fatal("FromEnv and Backtest diverged on the same corpus")
	}
}

// — aggregate math against hand-computed numbers —
func TestEstimateBacktestAggregatesMath(t *testing.T) {
	// s1: both models score; calibrated interval covers the actual; no ETA.
	s1 := estimateBacktestSample{
		Kind: "plan", ActualPct: 25, RemainingS: 1650,
		LegacyOK: true, LegacyPct: 20, // |20-25| = 5
		CalibOK: true, CalibPct: 25, CalibLow: 10, CalibHigh: 30, // |25-25| = 0, width 20, covered
	}
	// s2: both score; calibrated interval misses by 15 points; an ETA
	// interval [100,200] sits under a remaining 220 (midpoint err 70).
	s2 := estimateBacktestSample{
		Kind: "fraction 50%", ActualPct: 65, RemainingS: 220,
		LegacyOK: true, LegacyPct: 60, // |60-65| = 5
		CalibOK: true, CalibPct: 55, CalibLow: 40, CalibHigh: 50, // |55-65| = 10, width 10, missed
		EtaLow: 100, EtaHigh: 200,
	}
	// s3: neither model scores — excluded from every aggregate.
	s3 := estimateBacktestSample{Kind: "plan", ActualPct: 50, LegacyPct: 90}

	legacy, calib := estimateBacktestAggregates([][]estimateBacktestSample{{s1, s2, s3}})
	if legacy.N != 2 || !btEqFloat(legacy.PointMAE, 5) || !btEqFloat(legacy.PointMax, 5) {
		t.Fatalf("legacy %+v, want N=2 MAE=5 Max=5", legacy)
	}
	if legacy.HasRange || legacy.Coverage != 0 || legacy.RangeMean != 0 {
		t.Fatalf("legacy has no interval surface: %+v", legacy)
	}
	if calib.N != 2 || !btEqFloat(calib.PointMAE, 5) || !btEqFloat(calib.PointMax, 10) {
		t.Fatalf("calib point %+v, want N=2 MAE=5 Max=10", calib)
	}
	if !calib.HasRange || !btEqFloat(calib.Coverage, 0.5) || !btEqFloat(calib.RangeMean, 15) {
		t.Fatalf("calib interval %+v, want coverage .5 mean width 15", calib)
	}
	if calib.EtaN != 1 || !btEqFloat(calib.EtaMAE, 70) || !btEqFloat(calib.EtaMax, 70) ||
		!btEqFloat(calib.EtaCoverage, 0) || !btEqFloat(calib.EtaRangeMean, 100) {
		t.Fatalf("calib eta %+v, want N=1 MAE=70 Max=70 cov=0 width=100", calib)
	}

	// Empty input: zeroed stats, no range surface.
	legacy, calib = estimateBacktestAggregates(nil)
	if legacy.N != 0 || calib.N != 0 || calib.HasRange || calib.EtaN != 0 {
		t.Fatalf("empty input %+v / %+v, want zero stats", legacy, calib)
	}
}

// — render branches: zero-surface rows, no-ETA note, weights verbatim —
func TestEstimateBacktestRenderBranches(t *testing.T) {
	base := estimateBacktestReport{
		Input: estimateBacktestInput{LogDir: "logdir", CostFile: "costs.jsonl"},
		Logs:  3, Paired: 1, PlanSamples: 3, FractionSamples: 2,
	}
	base.Sessions = []estimateBacktestSession{{
		LogName: "issue-9-x.log", Repo: "r", Issue: "9", Outcome: "pr",
		Finish:    btAt(30),
		DurationS: 600,
		Samples:   []estimateBacktestSample{{Kind: "plan", ActualPct: 25, LegacyOK: true, LegacyPct: 20}},
	}}

	// No interval, no ETA, no repo: the zero-surface branches.
	surface := base
	render := estimateBacktestRender(surface)
	for _, want := range []string{
		"estimate backtest",
		"log dir:   logdir",
		"cost file: costs.jsonl",
		"repo:      -",
		"logs: 3 · paired: 1 · samples: 5 (3 plan, 2 fraction)",
		"n/a (no interval surface)",
		"no eta samples: the calibrated model produces an ETA only with comparable history",
		"weights the calibrated model ran with (estimate_model.go)",
		"base interval half 10.0 points · churn inflates x(1+0.4*frac) · stale x(1+0.3*frac)",
		"base confidence 0.85 · deducts churn 0.12, stale 0.20, thin pool 0.08, conflict 0.20, failed CI 0.10",
		"milestone conflict threshold 15.0 points · eta spread 0.35 + 0.15 per missing comparable",
		"neutral ramp 30m replaced by the comparable-duration median · age credit clamp [0.5, 1.0]",
		"phase weights review 0.95 · tests 0.90 · explore 0.85 · pr 0.80",
	} {
		if !strings.Contains(render, want) {
			t.Fatalf("render missing %q:\n%s", want, render)
		}
	}
	calibRow := btRenderLines(render, "  calibrated")
	if len(calibRow) == 0 {
		t.Fatal("no calibrated row in the progress table")
	}
	if fields := strings.Fields(calibRow[0]); fields[len(fields)-2] != "-" || fields[len(fields)-1] != "-" {
		t.Fatalf("HasRange=false calibrated row: %q", calibRow[0])
	}

	// Ranged and ETA-covered: the numbers surface instead of n/a/-.
	repoSurface := base
	repoSurface.Input.Repo = "mlhamel/factory"
	repoSurface.Notes = []string{"skipped: pairing"}
	repoSurface.Calib = estimateBacktestStats{N: 4, PointMAE: 6, PointMax: 9,
		HasRange: true, Coverage: 0.75, RangeMean: 12.5,
		EtaN: 2, EtaMAE: 120, EtaMax: 140, EtaCoverage: 0.5, EtaRangeMean: 90}
	render = estimateBacktestRender(repoSurface)
	for _, want := range []string{
		"repo:      mlhamel/factory",
		"fixed-blend predicts no ETA",
		"- skipped: pairing",
	} {
		if !strings.Contains(render, want) {
			t.Fatalf("ranged render missing %q:\n%s", want, render)
		}
	}
	// Both tables emit a "  calibrated" row: progress (coverage padded
	// %-10.0f then %% , width %.1f) then eta (same coverage, width %.0f).
	// The padding puts spaces before the percent sign, so assert the
	// split fields, not raw adjacency.
	rows := btRenderLines(render, "  calibrated")
	if len(rows) < 2 {
		t.Fatalf("calibrated rows %d, want progress + eta", len(rows))
	}
	if f := strings.Fields(rows[0]); f[len(f)-3] != "75" || f[len(f)-2] != "%" || f[len(f)-1] != "12.5" {
		t.Fatalf("progress row %q, want trailing fields 75 %% 12.5", rows[0])
	}
	if f := strings.Fields(rows[1]); f[len(f)-3] != "50" || f[len(f)-2] != "%" || f[len(f)-1] != "90" {
		t.Fatalf("eta row %q, want trailing fields 50 %% 90", rows[1])
	}
}

// — note cap: appends stop at 10, first notes kept —
func TestEstimateBacktestNoteCap(t *testing.T) {
	notes := []string{}
	for i := 0; i < 15; i++ {
		notes = estimateBacktestNote(notes, fmt.Sprintf("note-%02d", i))
	}
	if len(notes) != 10 {
		t.Fatalf("notes %d, want cap 10", len(notes))
	}
	for i, n := range notes {
		if n != fmt.Sprintf("note-%02d", i) {
			t.Fatalf("notes[%d]=%s, want note-%02d (first ten kept)", i, n, i)
		}
	}
	// Adding to a full list is a no-op, not a replacement.
	if over := estimateBacktestNote(notes, "late"); len(over) != 10 || over[9] != "note-09" {
		t.Fatalf("append past cap changed the list: %v", over)
	}
}

// — fraction targets: stamps, kinds, plans folded, clock math —
func TestEstimateBacktestFractionTargets(t *testing.T) {
	sess := btSess("9", 2400) // 10:00 → 10:40
	buf := appendLogBytesFor(t, btAt(8), plan(1, 0, "a", 2))
	buf = append(buf, appendLogBytesFor(t, btAt(20), plan(2, 0, "a", 2))...)

	samples, notes := btReplay(t, sess, buf, nil)
	if len(notes) != 0 || len(samples) != 5 { // 2 plan events + 3 fractions
		t.Fatalf("notes %v samples %d, want clean replay of 5 samples", notes, len(samples))
	}

	planSeen := 0
	for _, s := range samples {
		if s.Kind != "plan" {
			continue
		}
		planSeen++
		at := s.At
		// First event folds its own plan; second sees both.
		if btEqFloat(s.ActualPct, 100*at.Sub(sess.Start).Seconds()/sess.DurationS) == false {
			t.Fatalf("plan sample at %s: ActualPct %f does not match the stamp math", at, s.ActualPct)
		}
		if s.LegacyOK && s.CalibOK == false {
			t.Fatalf("plan sample: calibrated model failed on a tracker plan (%+v)", s)
		}
	}
	if planSeen != 2 {
		t.Fatalf("plan samples %d, want 2", planSeen)
	}

	for _, want := range []struct {
		kind       string
		plans      int
		actualPct  float64
		remainingS float64
	}{
		{"fraction 25%", 1, 25, 1800},
		{"fraction 50%", 2, 50, 1200},
		{"fraction 75%", 2, 75, 600},
	} {
		found := false
		for _, s := range samples {
			if s.Kind != want.kind {
				continue
			}
			found = true
			if s.Plans != want.plans {
				t.Fatalf("%s: Plans %d, want %d", want.kind, s.Plans, want.plans)
			}
			if !btEqFloat(s.ActualPct, want.actualPct) || !btEqFloat(s.RemainingS, want.remainingS) {
				t.Fatalf("%s: ActualPct %f RemainingS %f, want %f/%f",
					want.kind, s.ActualPct, s.RemainingS, want.actualPct, want.remainingS)
			}
		}
		if !found {
			t.Fatalf("no %s sample", want.kind)
		}
	}
}

// — log walk: torn tail, offsets, non-todowrite stamps —
func TestEstimateBacktestLogEventsWalk(t *testing.T) {
	var buf []byte
	line1 := todowriteLine(t, btAt(0), plan(1, 0, "a", 2))
	msg := fmt.Sprintf(`{"type":"message","timestamp":%.0f}`, float64(btAt(5).UnixMilli()))
	line3 := todowriteLine(t, btAt(10), nil) // {"todos":null} — an event, not a plan
	torn := todowriteLine(t, btAt(15), plan(2, 0, "a", 2))[:40]

	buf = append(buf, (line1 + "\n")...)
	buf = append(buf, (msg + "\n")...)
	buf = append(buf, (line3 + "\n")...)
	buf = append(buf, torn...)

	events, lastTs := estimateBacktestLogEvents(buf)
	if len(events) != 2 {
		t.Fatalf("events %d, want 2 (todowrite lines only; torn tail not consumed)", len(events))
	}
	if !events[0].ts.Equal(btAt(0)) || events[0].end != int64(len(line1)+1) {
		t.Fatalf("event 0 ts=%s end=%d, want 10:00Z and offset past the first line", events[0].ts, events[0].end)
	}
	if events[1].todos != nil {
		t.Fatalf("null-clear event carries todos %v; null is a no-fold signal", events[1].todos)
	}
	if !lastTs.Equal(btAt(10)) { // the torn 10:15 line never lands
		t.Fatalf("lastTs %s, want the newest consumed event stamp (10:10Z)", lastTs)
	}

	// A message-only stamp moves the pairing anchor too.
	buf2 := append([]byte{}, (msg + "\n")...)
	_, lastTs = estimateBacktestLogEvents(buf2)
	if !lastTs.Equal(btAt(5)) {
		t.Fatalf("message line did not move lastTs: %s", lastTs)
	}
}

// — cost row parsing: RFC3339 stamps required, garbage drops out —
func TestEstimateBacktestCostRows(t *testing.T) {
	dir := t.TempDir()
	rec := costRow("r", "2", 600)
	rec.Time = "not-a-stamp"
	// One write: writeCostRecords overwrites its file, so both records —
	// the stamped pass and the garbage-stamp row — go in together.
	costs := btCosts(t, dir, btPass("r", "1", btAt(30), 900), rec)

	rows, err := estimateBacktestCostRows(costs)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !rows[0].finish.Equal(btAt(30)) {
		t.Fatalf("rows %+v, want only the stamped record at 10:30Z", rows)
	}

	if _, err = estimateBacktestCostRows(filepath.Join(dir, "missing")); err == nil ||
		err.Error() != "estimate backtest: bad cost file "+filepath.Join(dir, "missing") {
		t.Fatalf("missing cost file error %v", err)
	}
}
