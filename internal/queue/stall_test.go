package queue

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStallPollIntervalClamps(t *testing.T) {
	cases := []struct {
		window time.Duration
		want   time.Duration
	}{
		{500 * time.Millisecond, 200 * time.Millisecond}, // 100ms floors up
		{time.Second, 200 * time.Millisecond},            // 200ms exactly
		{1500 * time.Millisecond, 300 * time.Millisecond},
		{30 * time.Second, 6 * time.Second},
		{90 * time.Second, 15 * time.Second}, // 18s caps down
		{10 * time.Minute, 15 * time.Second},
	}
	for _, tc := range cases {
		if got := stallPollInterval(tc.window); got != tc.want {
			t.Errorf("stallPollInterval(%s) = %s, want %s", tc.window, got, tc.want)
		}
	}
}

func TestStallEventMatrix(t *testing.T) {
	cases := []struct {
		name           string
		ev             logEvent
		reset, blocked bool
	}{
		{"step_start", logEvent{Type: "step_start"}, true, false},
		{"text", logEvent{Type: "text"}, true, false},
		{"step_finish", logEvent{Type: "step_finish"}, true, false},
		{"background_wait", logEvent{Type: "background_wait"}, true, false},
		{"tool completed", logEvent{Type: "tool_use", Part: logEventPart{State: &toolPartState{Status: "completed"}}}, true, false},
		// A transport-error tool part is the #746 chatter: not a reset.
		{"tool error", logEvent{Type: "tool_use", Part: logEventPart{State: &toolPartState{Status: "error"}}}, false, false},
		{"tool pending", logEvent{Type: "tool_use", Part: logEventPart{State: &toolPartState{Status: "pending"}}}, false, true},
		{"tool running", logEvent{Type: "tool_use", Part: logEventPart{State: &toolPartState{Status: "running"}}}, false, true},
		// A tool part with no state yet counts as in flight.
		{"tool no state", logEvent{Type: "tool_use"}, false, true},
		{"mystery type", logEvent{Type: "mystery"}, false, false},
	}
	for _, tc := range cases {
		reset, blocked := stallEvent(&tc.ev)
		if reset != tc.reset || blocked != tc.blocked {
			t.Errorf("%s: stallEvent = (%v, %v), want (%v, %v)", tc.name, reset, blocked, tc.reset, tc.blocked)
		}
	}
}

func TestStallVerdictLabels(t *testing.T) {
	cases := []struct {
		stallSeconds string
		want         string
	}{
		{"", "15m"},    // default
		{"900", "15m"}, // the default, spelled out
		{"1", "1s"},    // tiny test windows
		{"60", "1m"},   // whole minutes minute-abbreviate
		{"90", "90s"},  // 1.5m stays seconds
		{"0", "15m"},   // a non-second value never disables the detector
		{"-3", "15m"},
		{"junk", "15m"},
	}
	for _, tc := range cases {
		e := &Env{StallSeconds: tc.stallSeconds}
		if got := StallVerdict(e); got != "stalled: no session-log activity for "+tc.want+" (provider transport suspected)" {
			t.Errorf("StallVerdict(QUEUE_STALL_SECONDS=%q) = %q, want the %s label", tc.stallSeconds, got, tc.want)
		}
	}
}

func TestStallAttemptsKey(t *testing.T) {
	if got := stallAttemptsKey("42"); got != "stall:42" {
		t.Fatalf("stallAttemptsKey(42) = %q, want %q", got, "stall:42")
	}
}

// startStallTestWatcher starts a watcher over a fresh file and returns
// it plus its transcript path. watch exits — closing done — on a fire
// or when the context ends, so waiting on done with the context as the
// deadline bounds every case.
func startStallTestWatcher(t *testing.T, logFile string, window time.Duration) (*stallWatcher, context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return startStallWatcher(ctx, logFile, window, nil), ctx, cancel
}

func waitForWatchExit(t *testing.T, w *stallWatcher, ctx context.Context) {
	t.Helper()
	select {
	case <-w.done:
	case <-ctx.Done():
		t.Fatal("the watcher context finished before the watcher exited")
	case <-time.After(10 * time.Second):
		t.Fatal("watcher did not return")
	}
}

func TestStallWatcherFiresOnIdle(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"mystery"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, ctx, cancel := startStallTestWatcher(t, logFile, 100*time.Millisecond)
	defer cancel()
	waitForWatchExit(t, w, ctx)
	if !w.Fired() {
		t.Fatal("a window of pure chatter must fire")
	}
}

func TestStallWatcherResetKeepsAlive(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"step_start"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, ctx, cancel := startStallTestWatcher(t, logFile, 100*time.Millisecond)
	defer cancel()
	// One reset line every 50ms outlasts window after window of 200ms
	// polls; the watcher must never fire while growth keeps restarting
	// the window.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 24; i++ {
			f, err := os.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				return
			}
			f.WriteString(`{"type":"step_start"}` + "\n")
			f.Close()
			time.Sleep(50 * time.Millisecond)
		}
	}()
	<-done
	if w.Fired() {
		t.Fatal("continuous resets must keep the session alive")
	}
	// Now the writer has stopped: the window finally expires.
	waitForWatchExit(t, w, ctx)
	if !w.Fired() {
		t.Fatal("after the resets stop the watcher must fire")
	}
}

func TestStallWatcherPendingToolStaysAlive(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"tool_use","part":{"state":{"status":"running"}}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, _, cancel := startStallTestWatcher(t, logFile, 100*time.Millisecond)
	defer cancel()
	// Five-plus windows of silence with a tool part still pending: the
	// slow-test-suite guard, not a provider hang.
	select {
	case <-w.done:
		t.Fatalf("a pending tool part must not fire (fired=%v)", w.Fired())
	case <-time.After(1200 * time.Millisecond):
	}
	if w.Fired() {
		t.Fatal("a pending tool part must not fire")
	}
}

func TestStallWatcherTailCarryFires(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	// A JSONL line with no newline yet: the bytes are carried, never
	// classified, until the writer finishes the line — silence after a
	// partial line is still a stall.
	if err := os.WriteFile(logFile, []byte(`{"type":"step_start"`), 0o644); err != nil {
		t.Fatal(err)
	}
	w, ctx, cancel := startStallTestWatcher(t, logFile, 100*time.Millisecond)
	defer cancel()
	waitForWatchExit(t, w, ctx)
	if !w.Fired() {
		t.Fatal("an unfinished trailing line is not activity")
	}
}

func TestStallWatcherMissingFileWaits(t *testing.T) {
	dir := t.TempDir()
	// The docker script creates the transcript seconds into the run;
	// until then there is nothing to tail and the session timeout
	// stays the backstop.
	w, _, cancel := startStallTestWatcher(t, filepath.Join(dir, "absent.jsonl"), 100*time.Millisecond)
	defer cancel()
	select {
	case <-w.done:
		t.Fatalf("a missing transcript must wait, not fire (fired=%v)", w.Fired())
	case <-time.After(1200 * time.Millisecond):
	}
	if w.Fired() {
		t.Fatal("a missing transcript must wait, not fire")
	}
}

func TestStallWatcherShrunkenFileRebaselines(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte("chatter1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, ctx, cancel := startStallTestWatcher(t, logFile, time.Second)
	defer cancel()
	// A re-baseline mid-run (the transcript restarted under the
	// watcher): the window restarts from the shrink. Without the
	// re-baseline the original sighting would fire at ~1.0-1.2s, so
	// the not-fired check at ~1.3s is what proves the re-baseline;
	// the re-baselined window fires one window after the shrink,
	// ~1.55-1.75s on the 200ms poll.
	time.Sleep(550 * time.Millisecond)
	if err := os.WriteFile(logFile, []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.done:
		t.Fatalf("a shrunken transcript must re-baseline, not fire (fired=%v)", w.Fired())
	case <-time.After(750 * time.Millisecond):
	}
	if w.Fired() {
		t.Fatal("a shrunken transcript must re-baseline, not fire")
	}
	waitForWatchExit(t, w, ctx)
	if !w.Fired() {
		t.Fatal("the re-baselined window never fired after the shrink")
	}
}

func TestStallAttemptsAdvanceAndDrop(t *testing.T) {
	dir := t.TempDir()
	e := &Env{ConflictsStateFile: filepath.Join(dir, "conflicts-state.json")}
	// A foreign watermark rides along untouched.
	if err := os.WriteFile(e.ConflictsStateFile, []byte("{\n  \"k1\": \"v1\",\n  \"__sentinel__\": null\n}"), 0o644); err != nil {
		t.Fatal(err)
	}
	count, ok := stallAttemptsAdvance(e, "42")
	if !ok || count != 1 {
		t.Fatalf("first advance = (%d, %v), want (1, true)", count, ok)
	}
	raw, err := os.ReadFile(e.ConflictsStateFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"stall:42": "1"`) || !strings.Contains(string(raw), `"k1": "v1"`) {
		t.Fatalf("want the count beside the foreign key, state:\n%s", raw)
	}
	count, ok = stallAttemptsAdvance(e, "42")
	if !ok || count != 2 {
		t.Fatalf("second advance = (%d, %v), want (2, true)", count, ok)
	}
	stallAttemptsDrop(e, "42")
	raw, err = os.ReadFile(e.ConflictsStateFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"stall:42"`) || !strings.Contains(string(raw), `"k1": "v1"`) {
		t.Fatalf("the drop must forget only the stall key, state:\n%s", raw)
	}
}

func TestStallAttemptsAdvanceFailsClosed(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Env{ConflictsStateFile: filepath.Join(blocker, "conflicts-state.json")}
	if _, ok := stallAttemptsAdvance(e, "42"); ok {
		t.Fatal("an unwritable state file must report !ok — fail-closed")
	}
}

func TestStallAttemptsCountReadsThrough(t *testing.T) {
	dir := t.TempDir()
	e := &Env{ConflictsStateFile: filepath.Join(dir, "missing.json")}
	if got := stallAttempts(e, "42"); got != 0 {
		t.Fatalf("stallAttempts without a state file = %d, want 0", got)
	}
}
