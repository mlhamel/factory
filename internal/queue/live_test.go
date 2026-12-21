package queue

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// liveFixtures assembles the stub landscape the live-view tests run
// on: a PATH holding the gh stub, its canned-data dir, an invocation
// log, and an Env pointing at a private LogDir, UnitDir and CostFile.
// issueCompletion — the live view's one upfront gh call — reads the
// body-<n> fixture, so callers write it when they want the
// acceptance-box signal present.
func liveFixtures(t *testing.T) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	logDir := t.TempDir()
	e := &Env{
		Repo:        "mlhamel/factory",
		LogDir:      logDir,
		UnitDir:     filepath.Join(logDir, "units"),
		MaxParallel: "1",
		TokenBin:    tokenPath,
		Labels:      defaultLabels,
		CostFile:    filepath.Join(logDir, "costs.jsonl"),
	}
	return e, data
}

// liveIsolate repoints the env at fresh log/cost locations so sibling
// subtests never pick up each other's log files. Env locks its state
// (sync.Once), so the fields the live path reads are copied one by one.
func liveIsolate(t *testing.T, e *Env) *Env {
	t.Helper()
	logDir := t.TempDir()
	return &Env{
		Repo:        e.Repo,
		RepoDir:     e.RepoDir,
		LogDir:      logDir,
		UnitDir:     filepath.Join(logDir, "units"),
		MaxParallel: e.MaxParallel,
		TokenBin:    e.TokenBin,
		Labels:      e.Labels,
		CostFile:    filepath.Join(logDir, "costs.jsonl"),
	}
}

// liveGhLog reads the stub invocation log; a missing file means no gh
// call ran, which reads as an empty log.
func liveGhLog(t *testing.T) string {
	t.Helper()
	gh, err := envLog(t, "GH_STUB_LOG")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return gh
}

// liveNow pins the test clock in the local zone — the log-name stamp
// parses as local wall-clock, so durations render the same on any
// host.
func liveNow(t *testing.T, at time.Time) {
	t.Helper()
	orig := statusNow
	statusNow = func() time.Time { return at }
	t.Cleanup(func() { statusNow = orig })
}

// writeSessionLog writes producer JSON lines and backdates the file's
// mtime — the freshness signal the gate and readEstimate both stat.
func writeSessionLog(t *testing.T, path string, mtime time.Time, lines ...string) {
	t.Helper()
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func writeCostRecords(t *testing.T, e *Env, recs ...costRecord) {
	t.Helper()
	var w strings.Builder
	for _, rec := range recs {
		line, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(line)
		w.WriteString("\n")
	}
	if err := os.WriteFile(e.CostFile, []byte(w.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func int64Ptr(v int64) *int64 { return &v }

// liveRunStamp is the log-name stamp for a session starting 10:00:00
// local.
const liveRunStamp = "20261212-100000"

func TestLiveShowDeclinesNonLiveArgs(t *testing.T) {
	liveFixtures(t)
	for _, args := range [][]string{
		{"--tree"},
		{"--tree", "717"},
		{},
		{"717", "718"},
		{"x7"},
	} {
		var buf bytes.Buffer
		spec, ok := LiveShow(&Env{}, args, time.Second, &buf)
		if ok {
			t.Errorf("args %v: live view must decline", args)
		}
		if spec.Render != nil || spec.StopCode != 0 || spec.MinInterval != 0 {
			t.Errorf("args %v: declining must not build a spec: %+v", args, spec)
		}
		if gh := liveGhLog(t); gh != "" {
			t.Errorf("args %v: declining must stay gh-free; log: %q", args, gh)
		}
	}
}

func TestLiveShowDeclinesWithoutRunningSession(t *testing.T) {
	e, data := liveFixtures(t)
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.Local)
	liveNow(t, now)
	fresh := now.Add(-1 * time.Minute)

	t.Run("repo missing", func(t *testing.T) {
		noRepo := liveIsolate(t, e)
		noRepo.Repo = ""
		noRepo.RepoDir = filepath.Join(t.TempDir(), "no-such-checkout")
		if _, ok := LiveShow(noRepo, []string{"717"}, time.Second, &bytes.Buffer{}); ok {
			t.Fatal("live view must decline without a repo slug")
		}
	})

	t.Run("no log", func(t *testing.T) {
		if _, ok := LiveShow(liveIsolate(t, e), []string{"717"}, time.Second, &bytes.Buffer{}); ok {
			t.Fatal("live view must decline with no session log")
		}
	})

	t.Run("log without a parseable stamp", func(t *testing.T) {
		local := liveIsolate(t, e)
		name := filepath.Join(local.LogDir, "issue-717-notastamp.log")
		writeSessionLog(t, name, fresh)
		if _, ok := LiveShow(local, []string{"717"}, time.Second, &bytes.Buffer{}); ok {
			t.Fatal("live view must decline on an unparseable log stamp")
		}
	})

	t.Run("stale log", func(t *testing.T) {
		local := liveIsolate(t, e)
		name := filepath.Join(local.LogDir, "issue-717-"+liveRunStamp+".log")
		writeSessionLog(t, name, now.Add(-20*time.Minute))
		if _, ok := LiveShow(local, []string{"717"}, time.Second, &bytes.Buffer{}); ok {
			t.Fatal("live view must decline on a stale log")
		}
	})

	t.Run("already-terminated session", func(t *testing.T) {
		local := liveIsolate(t, e)
		name := filepath.Join(local.LogDir, "issue-717-"+liveRunStamp+".log")
		writeSessionLog(t, name, fresh)
		writeStubData(t, data, "body-717", "- [x] a\n- [ ] b\n")
		start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
		writeCostRecords(t, local, costRecord{
			Time: start.Add(2 * time.Minute).Format(time.RFC3339),
			Repo: local.Repo, Issue: "717", Kind: "pass", Outcome: "pr",
		})
		if _, ok := LiveShow(local, []string{"717"}, time.Second, &bytes.Buffer{}); ok {
			t.Fatal("live view must decline when the session already has an end record")
		}
		if gh := liveGhLog(t); gh != "" {
			t.Fatalf("declining must stay gh-free; log: %q", gh)
		}
	})
}

// TestLiveShowBuildsLiveSpec walks the happy path: a fresh running
// session carrying tracker milestones in its log, an acceptance-box
// snapshot and one historical pass record. It pins the spec shape, the
// frame's honesty lines, the blended bar and the one-upfront-gh-call
// budget.
func TestLiveShowBuildsLiveSpec(t *testing.T) {
	e, data := liveFixtures(t)
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.Local)
	liveNow(t, now)
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)

	logFile := filepath.Join(e.LogDir, "issue-717-"+liveRunStamp+".log")
	writeSessionLog(t, logFile, now.Add(-1*time.Minute))
	// The tracker milestones live in the session log: 3 of 10 done plus
	// a started implementing step → ~35% — estimate, stamped at the
	// plan's own timestamp (start, five minutes before now) while the
	// log keeps its live mtime for the running-session gate.
	appendTodowriteAt(t, logFile, start, plan(3, 1, "implementing", 10))
	if err := os.Chtimes(logFile, now.Add(-1*time.Minute), now.Add(-1*time.Minute)); err != nil {
		t.Fatal(err)
	}
	writeStubData(t, data, "body-717", "- [x] a\n- [x] b\n- [ ] c\n- [ ] d\n")
	writeCostRecords(t, e, costRecord{
		Time: start.Add(-2 * time.Hour).Format(time.RFC3339),
		Repo: e.Repo, Issue: "717", Kind: "pass", Outcome: "pr",
		Model: "glm-5.3-flash", DurationS: 600,
		TokensIn: int64Ptr(3000), TokensOut: int64Ptr(900),
	})

	var buf bytes.Buffer
	spec, ok := LiveShow(e, []string{"717"}, 1500*time.Millisecond, &buf)
	if !ok {
		t.Fatal("live view must build on a running session")
	}
	if spec.Interval != 1500*time.Millisecond || spec.MinInterval != time.Second {
		t.Fatalf("interval spec: %+v", spec)
	}
	if spec.StopCode != liveStopCode || spec.Stdout != &buf || spec.Render == nil {
		t.Fatalf("live spec shape: %+v", spec)
	}

	var frames strings.Builder
	for i := 0; i < 3; i++ {
		frame, code, err := spec.Render()
		if err != nil {
			t.Fatalf("render %d: err %v", i, err)
		}
		if code != 0 {
			t.Fatalf("render %d: code %d before any terminal record", i, code)
		}
		frames.WriteString(frame)
	}
	frame := frames.String()

	// weights: est(3)·35 + boxes(2)·50 + elapsed(1)·50 = 255 / 6 → 43
	bar := strings.Repeat("█", 43*liveBarRunes/100) +
		strings.Repeat("░", liveBarRunes-43*liveBarRunes/100)
	for _, want := range []string{
		"factory live #717 (mlhamel/factory)",
		"activity: 10:00:00 todowrite",
		"phase:", "can't tell",
		"est ~35%", "boxes 2/4 (10:05)", "run 5m / median 10m",
		bar + " 43%",
		"~5m left at the 10m median",
		"tokens: — (no tokens counted yet)",
		"slot — · glm-5.3-flash",
		"Ctrl-C exits",
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("frame missing %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "done") {
		t.Errorf("no terminal record, so no end frame:\n%s", frame)
	}

	gh := liveGhLog(t)
	if n := strings.Count(gh, "gh issue view 717"); n != 1 {
		t.Fatalf("the live view makes exactly one upfront gh call, logged %d:\n%s", n, gh)
	}
	if !strings.Contains(gh, "--json body") {
		t.Errorf("upfront call must read the issue body; gh log:\n%s", gh)
	}
	if strings.Contains(gh, "pr list") {
		t.Errorf("no PR probe before the final frame; gh log:\n%s", gh)
	}
}

// TestLiveTailBuildsActivityPhaseTokens feeds tailed JSONL events and
// pins the counters they feed: the one-line activity, the classified
// phase, the event count and the step-finish token sums.
func TestLiveTailBuildsActivityPhaseTokens(t *testing.T) {
	logDir := t.TempDir()
	logFile := filepath.Join(logDir, "issue-717-"+liveRunStamp+".log")
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	ms := func(after time.Duration) int64 { return start.Add(after).UnixMilli() }
	// An event-less log carries no parsed activity; the renderer falls
	// back honestly instead of fabricating a line.
	empty := filepath.Join(logDir, "issue-716-"+liveRunStamp+".log")
	writeSessionLog(t, empty, start)
	emptyLv := &liveState{e: &Env{}, log: empty, start: start}
	emptyLv.tail()
	if got := emptyLv.activitySegment(); got != "— (no events yet)" {
		t.Errorf("empty log carries the honest fallback: %q", got)
	}
	events := []string{
		fmt.Sprintf(`{"type":"text","timestamp":%d,"part":{"text":"reading the plan"}}`, ms(time.Second)),
		fmt.Sprintf(`{"type":"tool_use","timestamp":%d,"part":{"tool":"bash","state":{"input":{"command":"go test ./internal/queue"}}}}`, ms(2*time.Second)),
		fmt.Sprintf(`{"type":"tool_use","timestamp":%d,"part":{"tool":"edit","state":{"input":{"path":"/repo/a.go"}}}}`, ms(3*time.Second)),
		fmt.Sprintf(`{"type":"step_finish","timestamp":%d,"part":{"reason":"done","cost":0.4,"tokens":{"input":1200,"output":300,"reasoning":40}}}`, ms(4*time.Second)),
	}
	writeSessionLog(t, logFile, start.Add(time.Second), events...)

	lv := &liveState{e: &Env{}, log: logFile, start: start}
	lv.tail()
	if !strings.Contains(lv.activity, "step finish") {
		t.Errorf("newest event is the step_finish line: %q", lv.activity)
	}
	if lv.phase != livePhaseImplementing {
		t.Errorf("newest decisive event is the edit: phase %q", lv.phase)
	}
	if lv.tokensIn != 1200 || lv.tokensOut != 340 {
		t.Errorf("token sums: in %v out %v", lv.tokensIn, lv.tokensOut)
	}
	if lv.events != 4 {
		t.Errorf("every parsed event feeds the count: %d", lv.events)
	}
	if got := lv.tokenSegment(); !strings.Contains(got, "in 1.2k · out 340") {
		t.Errorf("tokenSegment shows the tallies once counted: %q", got)
	}

	gh := fmt.Sprintf(`{"type":"tool_use","timestamp":%d,"part":{"tool":"bash","state":{"input":{"command":"gh pr create --title ship"}}}}`, ms(5*time.Second))
	f, err := os.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, gh)
	f.Close()
	lv.tail()
	if lv.phase != livePhasePR {
		t.Errorf("appended gh pr command must move the phase to %q, got %q", livePhasePR, lv.phase)
	}
	if !strings.Contains(lv.activity, "gh pr create") {
		t.Errorf("activity must trail the newest event: %q", lv.activity)
	}
	if lv.events != 5 {
		t.Errorf("the appended event is counted once: %d", lv.events)
	}

	// A rotated or truncated log resets the offset, so the file is
	// re-read from zero — and the vanished step_finish line is not
	// counted twice.
	if err := os.WriteFile(logFile, []byte(fmt.Sprintf(
		`{"type":"text","timestamp":%d,"part":{"text":"after restart"}}`+"\n",
		ms(6*time.Second))), 0o644); err != nil {
		t.Fatal(err)
	}
	lv.tail()
	if !strings.Contains(lv.activity, "after restart") {
		t.Errorf("truncated log must restart the tail: %q", lv.activity)
	}
	if lv.tokensIn != 1200 || lv.tokensOut != 340 {
		t.Errorf("truncation must not double-count tokens: in %v out %v", lv.tokensIn, lv.tokensOut)
	}
	if lv.events != 6 {
		t.Errorf("the restart's one event counts once — no reset, no double count: %d", lv.events)
	}
}

// TestLiveTailKeepsTornLines pins the offset rule: a line cut mid-write
// (no newline yet) is not consumed — nothing past the last newline is
// parsed, and the line is read whole (once) after the writer finishes.
func TestLiveTailKeepsTornLines(t *testing.T) {
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	logFile := filepath.Join(t.TempDir(), "issue-717-"+liveRunStamp+".log")
	first := fmt.Sprintf(`{"type":"text","timestamp":%d,"part":{"text":"first event"}}`, start.Add(time.Second).UnixMilli())
	writeSessionLog(t, logFile, start.Add(time.Second), first)

	lv := &liveState{e: &Env{}, log: logFile, start: start}
	lv.tail()
	if lv.events != 1 || !strings.Contains(lv.activity, "first event") {
		t.Fatalf("complete line parsed once: events %d activity %q", lv.events, lv.activity)
	}

	torn := `{"type":"text","timestamp":` // the writer is cut mid-line
	if err := appendSessionLog(t, logFile, torn); err != nil {
		t.Fatal(err)
	}
	lv.tail()
	if lv.events != 1 || strings.Contains(lv.activity, "torn") {
		t.Fatalf("a torn tail must keep the offset and stay unparsed: events %d activity %q", lv.events, lv.activity)
	}

	rest := fmt.Sprintf(`%d,"part":{"text":"torn line"}}`+"\n", start.Add(2*time.Second).UnixMilli())
	if err := appendSessionLog(t, logFile, rest); err != nil {
		t.Fatal(err)
	}
	lv.tail()
	if lv.events != 2 || !strings.Contains(lv.activity, "torn line") {
		t.Fatalf("the completed line must parse exactly once: events %d activity %q", lv.events, lv.activity)
	}
}

func appendSessionLog(t *testing.T, logFile, line string) error {
	t.Helper()
	f, err := os.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprint(f, line)
	return err
}

// TestLiveBlendWeightsAndHonesty: est (3) · boxes (2) · run/median (1),
// events ride unblended; an unknown signal never invents its number
// and the percent follows the visible signals back down — no
// high-water clamp, the blend is a pure function of the now-visible
// signals, down included.
func TestLiveBlendWeightsAndHonesty(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.Local)
	start := now.Add(-time.Minute)
	mkLog := func(t *testing.T, fresh bool) string {
		t.Helper()
		logFile := filepath.Join(t.TempDir(), "issue-717-"+liveRunStamp+".log")
		if fresh {
			writeSessionLog(t, logFile, now)
		}
		return logFile
	}

	t.Run("no signals at all", func(t *testing.T) {
		logFile := mkLog(t, false)
		lv := &liveState{log: logFile, start: start}
		b := lv.blend(now)
		if b.known || b.percent != 0 {
			t.Fatalf("no signals must render unknown: %+v", b)
		}
		for _, want := range []string{"est — (no estimate)", "boxes — (not read)", "median — (no history)"} {
			if !strings.Contains(b.raw, want) {
				t.Errorf("raw line missing %q: %q", want, b.raw)
			}
		}
	})

	t.Run("weighted blend", func(t *testing.T) {
		logFile := mkLog(t, true)
		// One of two done renders a 50 estimate stamped at now.
		appendTodowriteAt(t, logFile, now, plan(1, 0, "", 2))
		lv := &liveState{
			log: logFile, start: now.Add(-60 * time.Second),
			boxesOK: true, boxes: 3, boxesTot: 5, boxesAt: now,
			medianOK: true, median: 600,
		}
		b := lv.blend(now)
		// (3·50 + 2·60 + 100·60/600) / 6 = 46.67 → 47
		if !b.known || b.percent != 47 {
			t.Fatalf("weighted blend: %+v raw %q", b, b.raw)
		}
	})

	t.Run("percent falls with the signals", func(t *testing.T) {
		logFile := mkLog(t, true)
		lv := &liveState{
			log: logFile, start: now.Add(-60 * time.Second),
			boxesOK: true, boxes: 3, boxesTot: 5, boxesAt: now,
			medianOK: true, median: 600,
		}
		appendTodowriteAt(t, logFile, now, plan(3, 0, "", 5))
		// (3·60 + 2·60 + 100·60/600) / 6 = 51.67 → 52
		if b := lv.blend(now); b.percent != 52 {
			t.Fatalf("first blend must render the current signals: %+v raw %q", b, b.raw)
		}
		appendTodowriteAt(t, logFile, now, plan(2, 0, "", 5))
		b := lv.blend(now)
		// (3·40 + 2·60 + 100·60/600) / 6 = 41.67 → 42, plainly below
		// the last render: no high-water clamp — the blend is a pure
		// function of the now-visible signals, down included
		if b.percent != 42 {
			t.Fatalf("percent must follow the signals down: %+v raw %q", b, b.raw)
		}
	})

	t.Run("pre-final cap at 99", func(t *testing.T) {
		logFile := mkLog(t, true)
		appendTodowriteAt(t, logFile, now, plan(1, 0, "", 1))
		lv := &liveState{
			log: logFile, start: now.Add(-700 * time.Second),
			medianOK: true, median: 600,
		}
		b := lv.blend(now)
		// (3·100 + 100·700/600 → 100) / 4 = 100, capped: done is only
		// knowable from a complete-boxes snapshot
		if !b.known || b.percent != 99 {
			t.Fatalf("cap: %+v raw %q", b, b.raw)
		}
	})

	t.Run("complete boxes mean 100", func(t *testing.T) {
		logFile := mkLog(t, false)
		lv := &liveState{log: logFile, start: start, boxesOK: true, boxes: 5, boxesTot: 5, boxesAt: now}
		b := lv.blend(now)
		if !b.known || b.percent != 100 {
			t.Fatalf("complete boxes: %+v", b)
		}
	})
}

// TestLiveFrameShowsCalibratedAxis pins the calibrated line in the
// watch frame: the estimator core's own range · ETA · confidence read
// on its axis when a fresh tracker milestone exists, and an explicit
// "no estimate" there when it does not — thin signal never becomes a
// precise-looking number. The blended bar above stays a display.
func TestLiveFrameShowsCalibratedAxis(t *testing.T) {
	e, _ := liveFixtures(t)
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.Local)
	liveNow(t, now)
	start := now.Add(-5 * time.Minute)

	t.Run("fresh tracker milestone", func(t *testing.T) {
		logFile := filepath.Join(e.LogDir, "issue-717-"+liveRunStamp+".log")
		writeSessionLog(t, logFile, now.Add(-2*time.Minute))
		appendTodowriteAt(t, logFile, now.Add(-2*time.Minute), plan(3, 1, "implement", 10))
		lv := newLiveState(e, e.Repo, "717", logFile, start, &bytes.Buffer{}, readCostRecords(e))
		frame := lv.frame()
		// Half-credit for the 2-minute-old start → ~35% inside the
		// ±10.4 quiet window → ~25–45%, confidence 0.79 → high; no
		// comparable history backs the ETA read, and the segment says
		// so instead of borrowing the interval.
		want := "calibrated: ~25–45% · ETA — (no comparable history) · confidence high"
		if !strings.Contains(frame, want) {
			t.Fatalf("frame missing the calibrated axis %q:\n%s", want, frame)
		}
	})

	t.Run("no estimate", func(t *testing.T) {
		logFile := filepath.Join(e.LogDir, "issue-718-"+liveRunStamp+".log")
		writeSessionLog(t, logFile, now.Add(-2*time.Minute))
		lv := newLiveState(e, e.Repo, "718", logFile, start, &bytes.Buffer{}, readCostRecords(e))
		frame := lv.frame()
		if !strings.Contains(frame, "calibrated: — (no estimate)") {
			t.Fatalf("frame must keep the calibrated axis honest without a tracker milestone:\n%s", frame)
		}
		if strings.Contains(frame, "calibrated: ~") {
			t.Errorf("a missing estimate must not render a number:\n%s", frame)
		}
	})
}

// TestLiveFinalFrameOnTerminalRecord appends the session's end record
// after one normal tick and pins the end frame: outcome gloss, PR link
// (the one final-frame gh call), and the record's own tallies.
func TestLiveFinalFrameOnTerminalRecord(t *testing.T) {
	e, data := liveFixtures(t)
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.Local)
	liveNow(t, now)
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	logFile := filepath.Join(e.LogDir, "issue-717-"+liveRunStamp+".log")
	writeSessionLog(t, logFile, now.Add(-time.Minute))
	writeStubData(t, data, "body-717", "- [x] a\n- [ ] b\n")
	writeStubData(t, data, "pr-717",
		"https://github.com/mlhamel/factory/pull/999\nOPEN\n2026-12-12T10:05:00Z\n")

	var buf bytes.Buffer
	spec, ok := LiveShow(e, []string{"717"}, time.Second, &buf)
	if !ok {
		t.Fatal("live view must build on a running session")
	}
	var frames strings.Builder
	f1, code, err := spec.Render()
	if err != nil || code != 0 {
		t.Fatalf("running tick: code %d err %v", code, err)
	}
	frames.WriteString(f1)
	if strings.Contains(frames.String(), "done") {
		t.Fatalf("no end record yet, no end frame:\n%s", frames.String())
	}

	writeCostRecords(t, e, costRecord{
		Time: start.Add(3 * time.Minute).Format(time.RFC3339),
		Repo: e.Repo, Issue: "717", Kind: "pass", Outcome: "pr",
		Model: "glm-5.3-flash", DurationS: 7200,
		TokensIn: int64Ptr(9400), TokensOut: int64Ptr(2100),
	})
	end, code, err := spec.Render()
	if err != nil {
		t.Fatal(err)
	}
	if code != liveStopCode {
		t.Fatalf("terminal tick must return the live stop code, got %d", code)
	}
	frames.WriteString(end)
	end = frames.String()[strings.Index(frames.String(), "factory live #717 — done"):]
	for _, want := range []string{
		"factory live #717 — done",
		"landed a PR",
		"https://github.com/mlhamel/factory/pull/999",
		"2h0m",
		"tokens in 9.4k · out 2.1k",
		"glm-5.3-flash (ended 10:05",
	} {
		if !strings.Contains(end, want) {
			t.Errorf("end frame missing %q:\n%s", want, end)
		}
	}

	gh := liveGhLog(t)
	if n := strings.Count(gh, "gh pr list"); n != 1 {
		t.Errorf("the PR link is fetched once, on the final frame (logged %d):\n%s", n, gh)
	}
}

// TestLiveFinalFrameDegradesHonesty ends the session with a record
// that carries no outcome, duration, tokens or model: the end frame
// says so instead of guessing, and no PR probe runs.
func TestLiveFinalFrameDegradesHonesty(t *testing.T) {
	e, _ := liveFixtures(t)
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.Local)
	liveNow(t, now)
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	logFile := filepath.Join(e.LogDir, "issue-717-"+liveRunStamp+".log")
	writeSessionLog(t, logFile, now.Add(-time.Minute))

	lv := newLiveState(e, e.Repo, "717", logFile, start, &bytes.Buffer{}, readCostRecords(e))
	tick := lv.render()
	if _, _, err := tick(); err != nil {
		t.Fatal(err)
	}
	writeCostRecords(t, e, costRecord{
		Time: start.Add(time.Minute).Format(time.RFC3339),
		Repo: e.Repo, Issue: "717", Kind: "pass",
	})
	end, code, err := tick()
	if err != nil {
		t.Fatal(err)
	}
	if code != liveStopCode {
		t.Fatalf("stop code: %d", code)
	}

	for _, want := range []string{
		"ended (no outcome recorded)",
		"5m · tokens in — · out — · unknown (ended",
	} {
		if !strings.Contains(end, want) {
			t.Errorf("end frame missing %q:\n%s", want, end)
		}
	}
	gh := liveGhLog(t)
	if strings.Contains(gh, "pr list") {
		t.Errorf("no PR probe without a pr outcome; gh log:\n%s", gh)
	}
}

// TestLiveFinalFrameCarriesReason pins box 25: a timeout/error/
// needs-human end frame states the recorded reason, and a pr outcome
// with no recorded reason adds none.
func TestLiveFinalFrameCarriesReason(t *testing.T) {
	e, _ := liveFixtures(t)
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.Local)
	liveNow(t, now)
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	logFile := filepath.Join(e.LogDir, "issue-717-"+liveRunStamp+".log")
	writeSessionLog(t, logFile, now.Add(-time.Minute))

	lv := newLiveState(e, e.Repo, "717", logFile, start, &bytes.Buffer{}, nil)
	end := lv.finalFrame(costRecord{
		Time:      start.Add(2 * time.Minute).Format(time.RFC3339),
		Repo:      e.Repo,
		Issue:     "717",
		Kind:      "pass",
		Outcome:   "needs-human",
		DurationS: 120,
		Reason:    "no open PR with Closes #717 — see issue-719-fake.log",
	})
	for _, want := range []string{
		"needs a human",
		"no open PR with Closes #717",
	} {
		if !strings.Contains(end, want) {
			t.Errorf("end frame missing %q:\n%s", want, end)
		}
	}

	plain := lv.finalFrame(costRecord{
		Repo: e.Repo, Issue: "717", Kind: "pass", Outcome: "pr", DurationS: 60,
	})
	if strings.Contains(plain, "landed a PR —") {
		t.Errorf("no reason, no dash:\n%s", plain)
	}
}

// TestLivePhaseClassifier pins the precedence: gh pr outranks testing,
// testing outranks editing, editing outranks reading, and anything
// inconclusive stays empty.
func TestLivePhaseClassifier(t *testing.T) {
	ev := func(typ, tool, input string) *logEvent {
		return &logEvent{Type: typ, Part: logEventPart{
			Tool:  tool,
			State: &toolPartState{Input: json.RawMessage(input)},
		}}
	}
	cases := []struct {
		name string
		ev   *logEvent
		want string
	}{
		{"gh pr command", ev("tool_use", "bash", `{"command":"gh pr create --title x"}`), livePhasePR},
		{"testing command", ev("tool_use", "bash", `{"command":"make test"}`), livePhaseTesting},
		{"edit", ev("tool_use", "edit", `{"path":"/a.go"}`), livePhaseImplementing},
		{"read", ev("tool_use", "read", `{"path":"/a.go"}`), livePhasePlanning},
		{"grep", ev("tool_use", "grep", `{"pattern":"x"}`), livePhasePlanning},
		{"agent text", &logEvent{Type: "text", Part: logEventPart{Text: "thinking"}}, livePhasePlanning},
		{"undecidable tool", ev("tool_use", "bash", `{"command":"echo hi"}`), ""},
		{"step boundary", &logEvent{Type: "step_start"}, ""},
	}
	for _, tc := range cases {
		if got := classifyEvent(tc.ev); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}
