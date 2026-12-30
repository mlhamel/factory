package telemetry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// todo builds one tracker plan item.
func todo(content, status string) TrackerTodo {
	return TrackerTodo{Content: content, Status: status}
}

// plan builds a tracker snapshot with done completed items, doing
// in-progress items (labeled with label) and the rest pending.
func plan(done, doing int, label string, total int) []TrackerTodo {
	todos := make([]TrackerTodo, 0, total)
	for i := 0; i < total; i++ {
		switch {
		case i < done:
			todos = append(todos, todo("done step", "completed"))
		case i < done+doing:
			todos = append(todos, todo(label, "in_progress"))
		default:
			todos = append(todos, todo("pending step", "pending"))
		}
	}
	return todos
}

// todowriteLine renders the producer-shaped JSONL event a todowrite
// invocation logs: a tool_use part whose state.input carries the plan.
func todowriteLine(t *testing.T, at time.Time, todos []TrackerTodo) string {
	t.Helper()
	input, err := json.Marshal(TrackerInput{Todos: todos})
	if err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(logEvent{
		Type:      "tool_use",
		Timestamp: float64(at.UnixMilli()),
		Part: logEventPart{
			Tool:  "todowrite",
			State: &toolPartState{Status: "running", Input: input},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

// appendLogBytes appends raw bytes to a session log (no newline added,
// no mtime touched) — the way a producer writing mid-line behaves.
func appendLogBytes(t *testing.T, logFile, chunk string) {
	t.Helper()
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(chunk); err != nil {
		t.Fatal(err)
	}
}

// appendTodowriteAt appends one todowrite milestone event dated at (the
// event timestamp AND the log mtime, both feed the estimate: the stamp
// the "updated Nm ago" clause reads, the mtime the freshness gate
// reads) and carries the plan snapshot todos. A nil todos marshals as
// {"todos":null} — the no-signal shape.
func appendTodowriteAt(t *testing.T, logFile string, at time.Time, todos []TrackerTodo) {
	t.Helper()
	line := todowriteLine(t, at, todos)
	appendLogBytes(t, logFile, line+"\n")
	if err := os.Chtimes(logFile, at, at); err != nil {
		t.Fatal(err)
	}
}

// appendTodowrite appends a milestone dated to the current wall clock.
func appendTodowrite(t *testing.T, logFile string, todos []TrackerTodo) {
	t.Helper()
	appendTodowriteAt(t, logFile, time.Now(), todos)
}

func TestEstimateFromTodosHalfCredit(t *testing.T) {
	cases := []struct {
		name    string
		todos   []TrackerTodo
		wantOK  bool
		percent int
		step    string
	}{
		{"empty plan is no signal", []TrackerTodo{}, false, 0, ""},
		{"all pending is a zero estimate", plan(0, 0, "", 4), true, 0, "0/4"},
		{"one of ten", plan(1, 0, "", 10), true, 10, "1/10"},
		{"three of ten", plan(3, 0, "", 10), true, 30, "3/10"},
		{"one of three rounds to nearest", plan(1, 0, "", 3), true, 33, "1/3"},
		{"two of five", plan(2, 0, "", 5), true, 40, "2/5"},
		{"half of a pair", plan(1, 0, "", 2), true, 50, "1/2"},
		{"nine of ten", plan(9, 0, "", 10), true, 90, "9/10"},
		{"a started step counts half", plan(3, 1, "implement", 10), true, 35, "3/10 — implement"},
		{"five done plus a start", plan(5, 1, "running checks", 10), true, 55, "5/10 — running checks"},
		{"every step done", plan(4, 0, "", 4), true, 100, "4/4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			est, ok := EstimateFromTodos(tc.todos)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if est.Percent != tc.percent || est.Step != tc.step {
				t.Errorf("est = %d %% step %q, want %d %% step %q", est.Percent, est.Step, tc.percent, tc.step)
			}
		})
	}
}

func TestEstimateTodoLabelSanitized(t *testing.T) {
	// A long in-progress title with a line break: flattened with
	// oneLine first, then capped to maxLogValueRunes runes ending in "…".
	todos := []TrackerTodo{
		todo("finish", "completed"),
		todo(strings.Repeat("x", 150)+"\nafter a break", "in_progress"),
	}
	est, ok := EstimateFromTodos(todos)
	if !ok || est.Percent != 75 {
		t.Fatalf("est = %+v ok=%v, want 75%%", est, ok)
	}
	label := strings.TrimPrefix(est.Step, "1/2 — ")
	if label == est.Step {
		t.Errorf("step must carry a 1/2 — label prefix: %q", est.Step)
	}
	if runes := len([]rune(label)); runes != maxLogValueRunes {
		t.Errorf("label is %d runes, want %d", runes, maxLogValueRunes)
	}
	if !strings.HasPrefix(label, "x") || !strings.HasSuffix(label, "…") {
		t.Errorf("truncated label ends in …: %q", label)
	}
	if strings.ContainsAny(est.Step, "\n\r") {
		t.Errorf("label must be one line: %q", est.Step)
	}
}

func TestParseTrackerTodosShapes(t *testing.T) {
	obj := []byte(`{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"in_progress"}]}`)
	todos := ParseTrackerTodos(obj)
	if len(todos) != 2 || todos[0].Status != "completed" || todos[1].Content != "b" {
		t.Errorf("wrapped object: %+v", todos)
	}

	bare := []byte(`[{"content":"c","status":"pending"}]`)
	if todos = ParseTrackerTodos(bare); len(todos) != 1 || todos[0].Content != "c" {
		t.Errorf("bare array tolerated: %+v", todos)
	}

	if todos = ParseTrackerTodos([]byte(`{"todos":[]}`)); todos == nil || len(todos) != 0 {
		t.Errorf("empty wrapped plan is a clear signal, got %#v", todos)
	}

	for name, input := range map[string]string{
		"empty input":      "",
		"bare empty array": `[]`,
		"object no todos":  `{"status":"running"}`,
		"null todos":       `{"todos":null}`,
		"not json":         `{not json`,
		"array of strings": `["a","b"]`,
	} {
		if todos := ParseTrackerTodos([]byte(input)); todos != nil {
			t.Errorf("%s (%s) must yield no plan, got %+v", name, input, todos)
		}
	}
}

func TestParseToolUseLineMatchesTodowriteEvents(t *testing.T) {
	good := fmt.Sprintf(`{"type":"tool_use","timestamp":%d,"part":{"tool":"todowrite","state":{"status":"running","input":{"todos":[]}}}}`, time.Now().UnixMilli())
	if ev := ParseToolUseLine([]byte(good)); ev == nil || ev.Part.Tool != "todowrite" {
		t.Errorf("todowrite event must match: %+v", ev)
	}
	if ev := ParseToolUseLine([]byte(strings.Replace(good, `"todowrite"`, `"TodoWrite"`, 1))); ev == nil {
		t.Error("matcher is case-insensitive on the tool name")
	}
	for name, line := range map[string]string{
		"wrong event type": strings.Replace(good, `"tool_use"`, `"tool_result"`, 1),
		"other tool":       strings.Replace(good, `"todowrite"`, `"bash"`, 1),
		"no state part":    `{"type":"tool_use","part":{"tool":"todowrite","text":"todo"}}`,
		"not json":         `{not json` + "\n",
		"no type":          `{"part":{"tool":"todowrite"}}`,
	} {
		if ev := ParseToolUseLine([]byte(line)); ev != nil {
			t.Errorf("%s must not match: %+v", name, ev)
		}
	}
}

func TestEventTimeParsesMillisecondStamps(t *testing.T) {
	ms := int64(1765663200000) // 2025-12-13 22:00:00 UTC
	for name, stamp := range map[string]any{
		"number":   float64(ms),
		"string":   fmt.Sprintf("%d", ms),
		"negative": float64(-5),
		"garbage":  "not a number",
		"bool":     true,
		"null":     nil,
	} {
		raw, err := json.Marshal(logEvent{Type: "tool_use", Timestamp: stamp})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var ev logEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := EventTime(&ev)
		switch {
		case name == "number", name == "string":
			if !got.Equal(time.UnixMilli(ms)) {
				t.Errorf("%s: got %v, want %v", name, got, time.UnixMilli(ms))
			}
		default:
			if !got.IsZero() {
				t.Errorf("%s must fall through to zero time, got %v", name, got)
			}
		}
	}
}

func TestReadEstimateLivenessAndPairing(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	logFile := filepath.Join(dir, "issue-5-20261208-115800.log")
	appendTodowriteAt(t, logFile, now.Add(-2*time.Minute), plan(3, 0, "", 10))
	est, at, ok := ReadEstimate(logFile, now)
	if !ok || est.Percent != 30 || est.Step != "3/10" {
		t.Fatalf("live estimate from tracker milestones: ok=%v est=%+v", ok, est)
	}
	wantAt := now.Add(-2 * time.Minute)
	if !at.Equal(wantAt) {
		t.Errorf("event timestamp carried as the updated stamp: got %v, want %v", at, wantAt)
	}

	stale := filepath.Join(dir, "issue-6-20261208-110000.log")
	appendTodowriteAt(t, stale, now.Add(-20*time.Minute), plan(9, 0, "", 10))
	if _, _, ok := ReadEstimate(stale, now); ok {
		t.Error("log quiet past the window must not render an estimate")
	}
	// ... but a fresh milestone on the same log revives it.
	appendTodowriteAt(t, stale, now.Add(-time.Minute), plan(6, 2, "ship", 20))
	if est, at, ok = ReadEstimate(stale, now); !ok || est.Percent != 35 || !at.Equal(now.Add(-time.Minute)) {
		t.Errorf("fresh appends revive the estimate: ok=%v est=%+v at=%v", ok, est, at)
	}

	edge := filepath.Join(dir, "issue-7-20261208-114500.log")
	appendTodowriteAt(t, edge, now.Add(-EstimateQuietWindow), plan(1, 0, "", 10))
	if _, _, ok := ReadEstimate(edge, now); !ok {
		t.Error("log at exactly the window edge is still live")
	}

	quiet := writeLogFile(t, dir, "issue-8-20261208-115500.log", now.Add(-time.Minute))
	if _, _, ok := ReadEstimate(quiet, now); ok {
		t.Error("log without tracker events must not render an estimate")
	}
	if _, _, ok = ReadEstimate(filepath.Join(dir, "issue-4-20261208-120000.log"), now); ok {
		t.Error("missing log must not render an estimate")
	}

	// A milestone line with no usable timestamp still yields the
	// estimate; it just has no updated stamp (omitted downstream).
	noStamp := filepath.Join(dir, "issue-9-20261208-115900.log")
	line := `{"type":"tool_use","part":{"tool":"todowrite","state":{"input":{"todos":[{"content":"a","status":"completed"}]}}}}`
	appendLogBytes(t, noStamp, line+"\n")
	if err := os.Chtimes(noStamp, now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	est, at, ok = ReadEstimate(noStamp, now)
	if !ok || est.Percent != 100 || est.Step != "1/1" {
		t.Errorf("unstamped milestone still renders: ok=%v est=%+v", ok, est)
	}
	if !at.IsZero() {
		t.Errorf("no timestamp in the event means no updated stamp, got %v", at)
	}
}

func TestReadEstimatePlanClearsAndReestablishes(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Now()
	logFile := filepath.Join(dir, "issue-12-20261214-090000.log")

	appendTodowriteAt(t, logFile, now.Add(-5*time.Minute), plan(3, 0, "", 10))
	if est, _, ok := ReadEstimate(logFile, now); !ok || est.Percent != 30 {
		t.Fatalf("baseline: ok=%v est=%+v", ok, est)
	}

	// A producer logging a todos-less event leaves the carried signal
	// untouched ({"todos":null is no plan at all).
	appendTodowriteAt(t, logFile, now.Add(-3*time.Minute), nil)
	est, at, ok := ReadEstimate(logFile, now)
	if !ok || est.Percent != 30 || !at.Equal(now.Add(-5*time.Minute).Truncate(time.Millisecond)) {
		t.Errorf("todos-less event keeps the carried signal: ok=%v est=%+v at=%v", ok, est, at)
	}

	// An emptied plan clears the estimate...
	appendTodowriteAt(t, logFile, now.Add(-2*time.Minute), plan(0, 0, "", 0))
	if _, _, ok = ReadEstimate(logFile, now); ok {
		t.Error("an emptied tracker plan must clear the estimate")
	}
	// ... until the next milestone lands.
	appendTodowriteAt(t, logFile, now.Add(-time.Minute), plan(9, 0, "", 10))
	if est, _, ok = ReadEstimate(logFile, now); !ok || est.Percent != 90 {
		t.Errorf("cleared signal re-establishes: ok=%v est=%+v", ok, est)
	}
}

func TestReadEstimateResumesFromCachedOffset(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Now()
	logFile := filepath.Join(dir, "issue-11-20261214-090000.log")

	appendTodowriteAt(t, logFile, now.Add(-time.Minute), plan(3, 0, "", 10))
	if est, _, ok := ReadEstimate(logFile, now); !ok || est.Percent != 30 {
		t.Fatalf("first read: ok=%v est=%+v", ok, est)
	}

	appendTodowriteAt(t, logFile, now, plan(9, 0, "", 10))
	est, at, ok := ReadEstimate(logFile, now)
	if !ok || est.Percent != 90 {
		t.Errorf("newest milestone wins after appends: ok=%v est=%+v", ok, est)
	}
	if !at.Equal(now.Truncate(time.Millisecond)) {
		t.Errorf("updated stamp follows the newest event: at=%v want %v", at, now)
	}
}

func TestReadEstimateHoldsTornTailUntilComplete(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Now()
	logFile := filepath.Join(dir, "issue-13-20261214-090000.log")

	appendTodowriteAt(t, logFile, now.Add(-time.Minute), plan(3, 0, "", 10))
	if _, _, ok := ReadEstimate(logFile, now); !ok {
		t.Fatal("baseline estimate must land")
	}

	// A producer mid-write: the second milestone's line has no newline.
	full := todowriteLine(t, now, plan(9, 0, "", 10))
	split := len(full) / 2
	appendLogBytes(t, logFile, full[:split])
	if est, _, ok := ReadEstimate(logFile, now); !ok || est.Percent != 30 {
		t.Errorf("torn tail must not consume or corrupt the carried estimate: ok=%v est=%+v", ok, est)
	}

	// The write completes: the whole line is parsed on the next read.
	appendLogBytes(t, logFile, full[split:]+"\n")
	if est, _, ok := ReadEstimate(logFile, now); !ok || est.Percent != 90 {
		t.Errorf("completed line lands after re-read: ok=%v est=%+v", ok, est)
	}
}

func TestReadEstimateResetsOnShrunkLog(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Now()
	logFile := filepath.Join(dir, "issue-14-20261214-090000.log")

	// A long milestone inflates the log past the cached offset, so a
	// replace-whole of the baseline file drops size below the offset.
	// The fresh, shorter session must then be rescanned from scratch.
	appendTodowriteAt(t, logFile, now.Add(-time.Minute), plan(3, 1, strings.Repeat("long step description ", 12), 10))
	if est, _, ok := ReadEstimate(logFile, now); !ok || est.Percent != 35 {
		t.Fatalf("baseline: ok=%v est=%+v", ok, est)
	}

	short := todowriteLine(t, now, plan(1, 0, "", 2)) + "\n"
	if err := os.WriteFile(logFile, []byte(short), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(logFile, now, now); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if est, _, ok := ReadEstimate(logFile, now); !ok || est.Percent != 50 {
		t.Errorf("shrunk log is rescanned: ok=%v est=%+v (size %d)", ok, est, info.Size())
	}
}

func TestEstimateSegmentAndAgoRendering(t *testing.T) {
	if got := estimateSegment(StepEstimate{Percent: 40}); got != "~40% (estimate)" {
		t.Errorf("segment: %q", got)
	}
	if got := EstimateAgo(90 * time.Second); got != "1m" {
		t.Errorf("ago truncates minutes: %q", got)
	}
	if got := EstimateAgo(2 * time.Hour); got != "2h" {
		t.Errorf("ago switches to hours: %q", got)
	}
	if got := EstimateAgo(-time.Minute); got != "0m" {
		t.Errorf("future stamps clamp to 0m: %q", got)
	}
}

func TestEstimateTailSegmentContent(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	logFile := filepath.Join(dir, "issue-5-20261208-115800.log")

	appendTodowriteAt(t, logFile, now.Add(-5*time.Minute), plan(2, 0, "", 5))
	want := "~40% (estimate) · 2/5 · updated 5m ago"
	if got := estimateTailSegment(logFile, now); got != want {
		t.Errorf("tail segment: want %q, got %q", want, got)
	}

	// An in-progress step labels the tail segment.
	appendTodowriteAt(t, logFile, now.Add(-4*time.Minute), plan(2, 1, "ship", 5))
	want = "~50% (estimate) · 2/5 — ship · updated 4m ago"
	if got := estimateTailSegment(logFile, now); got != want {
		t.Errorf("tail segment with label: want %q, got %q", want, got)
	}

	// No usable event timestamp: the updated clause is omitted instead
	// of showing a nonsense age.
	line := `{"type":"tool_use","part":{"tool":"todowrite","state":{"input":{"todos":[` +
		`{"content":"a","status":"completed"},{"content":"b","status":"completed"}]}}}}`
	appendLogBytes(t, logFile, line+"\n")
	want = "~100% (estimate) · 2/2"
	if got := estimateTailSegment(logFile, now); got != want {
		t.Errorf("tail segment without a stamp: want %q, got %q", want, got)
	}

	resetEstimateCache()
	stale := filepath.Join(dir, "issue-6-20261208-110000.log")
	if got := estimateTailSegment(stale, now); got != "" {
		t.Errorf("missing log renders nothing: %q", got)
	}
	appendTodowriteAt(t, stale, now.Add(-30*time.Minute), plan(4, 0, "", 4))
	if got := estimateTailSegment(stale, now); got != "" {
		t.Errorf("stale log renders nothing: %q", got)
	}
}

// writeLogFile is the estimator-suite's local copy of the fixture
// helper from core's fixture_test.go (#1186): a dated session-log
// skeleton carrying the "log\n" marker content.
func writeLogFile(t *testing.T, dir, name string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return path
}
