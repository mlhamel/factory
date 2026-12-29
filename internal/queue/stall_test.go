package queue

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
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
	return startStallWatcher(ctx, logFile, window, "", nil), ctx, cancel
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

// --- #1120: the silence shape ---

func TestStallShapePhrases(t *testing.T) {
	cases := []struct {
		name  string
		ev    logEvent
		token string
		want  string
	}{
		{"step_start", logEvent{Type: "step_start"}, "step_start", "generation hung after step-start"},
		{"text", logEvent{Type: "text"}, "text", "generation hung mid-reply"},
		{"step_finish", logEvent{Type: "step_finish"}, "step_finish", "silence after step-finish"},
		{"background_wait", logEvent{Type: "background_wait"}, "background_wait", "silence after background-wait"},
		{"named tool", logEvent{Type: "tool_use", Part: logEventPart{Tool: "vitest"}}, "tool:vitest", "silence after tool vitest"},
		{"unnamed tool", logEvent{Type: "tool_use"}, "tool", "silence after tool"},
		// An unrecognized producer event carries no shape at all — the
		// generic verdict line, never a coined label.
		{"mystery", logEvent{Type: "mystery"}, "", ""},
	}
	for _, tc := range cases {
		shape := newStallShape(&tc.ev)
		if shape.kind != tc.token {
			t.Errorf("%s: newStallShape token = %q, want %q", tc.name, shape.kind, tc.token)
		}
		if got := shape.phrase(); got != tc.want {
			t.Errorf("%s: phrase = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStallTrackFold(t *testing.T) {
	var track stallTrack
	track.fold(&logEvent{Type: "mystery", SessionID: "ses_9"})
	if track.shape.kind != "" || track.sessionID != "" {
		t.Fatalf("chatter before any reset must leave the track empty, got (%q, %q)", track.shape.kind, track.sessionID)
	}
	track.fold(&logEvent{Type: "text", SessionID: "ses_1"})
	if track.shape.kind != "text" || track.sessionID != "ses_1" {
		t.Fatalf("a reset must stamp shape and session, got (%q, %q)", track.shape.kind, track.sessionID)
	}
	// Non-reset lines — chatter and an in-flight tool included — are
	// not the shape.
	track.fold(&logEvent{Type: "tool_use", Part: logEventPart{State: &toolPartState{Status: "pending"}}})
	track.fold(&logEvent{Type: "mystery", SessionID: "ses_9"})
	if track.shape.kind != "text" || track.sessionID != "ses_1" {
		t.Fatalf("non-reset lines must not move the track, got (%q, %q)", track.shape.kind, track.sessionID)
	}
	// A completed tool resets the shape; an event with no session id
	// must not clear the remembered one.
	track.fold(&logEvent{Type: "tool_use", Part: logEventPart{Tool: "vitest", State: &toolPartState{Status: "completed"}}})
	if track.shape.kind != "tool:vitest" || track.sessionID != "ses_1" {
		t.Fatalf("a completed tool resets the shape but keeps the session, got (%q, %q)", track.shape.kind, track.sessionID)
	}
	track.fold(&logEvent{Type: "step_finish", SessionID: "ses_2"})
	if track.shape.kind != "step_finish" || track.sessionID != "ses_2" {
		t.Fatalf("a new session must stamp over, got (%q, %q)", track.shape.kind, track.sessionID)
	}
}

func TestStallShapeAtTail(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	// The last reset-class line names the tail; chatter (a pending
	// tool among them) behind it changes nothing.
	body := `{"type":"step_start"}` + "\n" +
		`{"type":"text","sessionID":"ses_1"}` + "\n" +
		`{"type":"tool_use","part":{"tool":"vitest","state":{"status":"pending"}}}` + "\n" +
		`{"type":"talker"}` + "\n" +
		`{"type":"step_finish"}` + "\n"
	if err := os.WriteFile(logFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := stallShapeAtTail(logFile); got != "step_finish" {
		t.Fatalf("stallShapeAtTail = %q, want step_finish", got)
	}
	if got := stallShapeAtTail(filepath.Join(dir, "absent.jsonl")); got != "" {
		t.Fatalf("a missing transcript degrades to empty, got %q", got)
	}
	if got := stallShapeAtTail(dir); got != "" {
		t.Fatalf("a directory is not a transcript, got %q", got)
	}
}

func TestStallReasonDegradation(t *testing.T) {
	e := &Env{StallSeconds: "1"}
	dir := t.TempDir()
	tailFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(tailFile, []byte(`{"type":"step_start"}`+"\n"+`{"type":"talker"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The evidence-free path is byte-identical to the generic verdict —
	// no ride, an unreadable tail, and an unrecognized shape token all
	// degrade to the same line.
	if got, want := StallReason(e, sessionUsage{}, ""), StallVerdict(e); got != want {
		t.Errorf("no evidence: StallReason = %q, want %q", got, want)
	}
	if got, want := StallReason(e, sessionUsage{}, filepath.Join(dir, "absent.jsonl")), StallVerdict(e); got != want {
		t.Errorf("unreadable tail: StallReason = %q, want %q", got, want)
	}
	if got, want := StallReason(e, sessionUsage{stall: &stallRide{shape: "weird"}}, ""), StallVerdict(e); got != want {
		t.Errorf("unknown shape token: StallReason = %q, want %q", got, want)
	}
	// The probe alone, when it answered up, changes nothing.
	if got, want := StallReason(e, sessionUsage{stall: &stallRide{probe: "up"}}, ""), StallVerdict(e); got != want {
		t.Errorf("probe up: StallReason = %q, want %q", got, want)
	}

	// A down probe stops suspecting: the outage is named.
	if got, want := StallReason(e, sessionUsage{stall: &stallRide{probe: "down"}}, ""),
		"stalled: no session-log activity for 1s (provider unreachable at transport probe)"; got != want {
		t.Errorf("probe down: StallReason = %q, want %q", got, want)
	}
	// The ride's shape wins over the tail's.
	if got, want := StallReason(e, sessionUsage{stall: &stallRide{shape: "text"}}, tailFile),
		"stalled: no session-log activity for 1s (provider transport suspected; generation hung mid-reply)"; got != want {
		t.Errorf("ride shape: StallReason = %q, want %q", got, want)
	}
	// No ride: the transcript tail is the evidence.
	if got, want := StallReason(e, sessionUsage{}, tailFile),
		"stalled: no session-log activity for 1s (provider transport suspected; generation hung after step-start)"; got != want {
		t.Errorf("tail fallback: StallReason = %q, want %q", got, want)
	}
	// A burned recovery turn is the last clause.
	if got, want := StallReason(e, sessionUsage{stall: &stallRide{recovered: true}}, ""),
		"stalled: no session-log activity for 1s (provider transport suspected; recovery turn attempted)"; got != want {
		t.Errorf("recovered: StallReason = %q, want %q", got, want)
	}
	// The full stack: outage, shape and recovery in that order.
	if got, want := StallReason(e, sessionUsage{stall: &stallRide{shape: "tool:vitest", probe: "down", recovered: true}}, ""),
		"stalled: no session-log activity for 1s (provider unreachable at transport probe; silence after tool vitest; recovery turn attempted)"; got != want {
		t.Errorf("full evidence: StallReason = %q, want %q", got, want)
	}
}

func TestStallProbeTargetSwitch(t *testing.T) {
	if got := stallProbeTarget(&Env{}, "anthropic"); got != "anthropic" {
		t.Errorf("default switch: stallProbeTarget = %q, want anthropic", got)
	}
	if got := stallProbeTarget(&Env{StallProbe: "off"}, "anthropic"); got != "" {
		t.Errorf("switch off: stallProbeTarget = %q, want empty", got)
	}
	if got := stallProbeTarget(&Env{}, ""); got != "" {
		t.Errorf("no provider: stallProbeTarget = %q, want empty", got)
	}
}

func TestProbeProvider(t *testing.T) {
	// A local ollama has no egress host: nothing is dialed, nothing is
	// claimed.
	if got := probeProvider("ollama"); got != "" {
		t.Fatalf("no egress host: probeProvider = %q, want empty", got)
	}

	restore := stallProbeDial
	t.Cleanup(func() { stallProbeDial = restore })

	// Any HTTP answer at all acquits the transport.
	stallProbeDial = func(c *http.Client, u string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("pong")), Header: make(http.Header)}, nil
	}
	if got := probeProvider("anthropic"); got != "up" {
		t.Fatalf("seam answer: probeProvider = %q, want up", got)
	}
	stallProbeDial = func(c *http.Client, u string) (*http.Response, error) {
		return nil, errors.New("read: connection reset")
	}
	if got := probeProvider("anthropic"); got != "down" {
		t.Fatalf("seam error: probeProvider = %q, want down", got)
	}
	stallProbeDial = restore

	// The production dial too: port 1 answers nothing, and the failure
	// is a transport error — down.
	orig := providerEgressHosts["anthropic"]
	providerEgressHosts["anthropic"] = "127.0.0.1:1"
	t.Cleanup(func() { providerEgressHosts["anthropic"] = orig })
	if got := probeProvider("anthropic"); got != "down" {
		t.Fatalf("refused dial: probeProvider = %q, want down", got)
	}
}

// --- #1120: the watcher carries the evidence out ---

func TestStallWatcherFoldsEvidence(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"step_start"}`+"\n"+`{"type":"text","sessionID":"ses_27"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, ctx, cancel := startStallTestWatcher(t, logFile, 100*time.Millisecond)
	defer cancel()
	waitForWatchExit(t, w, ctx)
	if !w.Fired() {
		t.Fatal("a window of silence after the folds must fire")
	}
	shape, sessionID, probe := w.snapshot()
	if shape != "text" || sessionID != "ses_27" || probe != "" {
		t.Fatalf("snapshot = (%q, %q, %q), want (text, ses_27, \"\")", shape, sessionID, probe)
	}
	ride := w.ride()
	if ride.shape != "text" || ride.sessionID != "ses_27" || ride.probe != "" || ride.recovered {
		t.Fatalf("ride = %+v, want the snapshot with no recovery", ride)
	}
}

func TestStallWatcherProbeRecords(t *testing.T) {
	dir := t.TempDir()

	// The dial seam answers up: the probe rides the snapshot.
	restoreDial := stallProbeDial
	t.Cleanup(func() { stallProbeDial = restoreDial })
	stallProbeDial = func(c *http.Client, u string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("pong")), Header: make(http.Header)}, nil
	}
	upFile := filepath.Join(dir, "up.jsonl")
	if err := os.WriteFile(upFile, []byte(`{"type":"mystery"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctxUp, cancelUp := context.WithCancel(context.Background())
	defer cancelUp()
	wUp := startStallWatcher(ctxUp, upFile, 100*time.Millisecond, "anthropic", nil)
	waitForWatchExit(t, wUp, ctxUp)
	if _, _, probe := wUp.snapshot(); probe != "up" {
		t.Fatalf("dial seam answer: probe = %q, want up", probe)
	}

	// The real dial against a dead host lands down — the seam goes
	// back to production first.
	stallProbeDial = restoreDial
	orig := providerEgressHosts["anthropic"]
	providerEgressHosts["anthropic"] = "127.0.0.1:1"
	t.Cleanup(func() { providerEgressHosts["anthropic"] = orig })
	downFile := filepath.Join(dir, "down.jsonl")
	if err := os.WriteFile(downFile, []byte(`{"type":"mystery"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctxDown, cancelDown := context.WithCancel(context.Background())
	defer cancelDown()
	wDown := startStallWatcher(ctxDown, downFile, 100*time.Millisecond, "anthropic", nil)
	waitForWatchExit(t, wDown, ctxDown)
	if shape, _, probe := wDown.snapshot(); probe != "down" {
		t.Fatalf("refused dial: snapshot = (%q, %q), want probe down", shape, probe)
	}
}

func TestStallWatcherWhenceSkipsBacklog(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "transcript.jsonl")
	// A stale pending tool and an older step sit behind the recovery
	// turn's start offset: neither may pin in flight nor vote a shape.
	if err := os.WriteFile(logFile, []byte(`{"type":"tool_use","part":{"state":{"status":"pending"}}}`+"\n"+`{"type":"step_start"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(logFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := startStallWatcherAt(ctx, logFile, 100*time.Millisecond, info.Size(), "", nil)
	waitForWatchExit(t, w, ctx)
	if !w.Fired() {
		t.Fatal("silence after whence must fire — the backlog's pending tool cannot pin in flight")
	}
	if shape, sessionID, probe := w.snapshot(); shape != "" || sessionID != "" || probe != "" {
		t.Fatalf("snapshot = (%q, %q, %q), want all empty — the backlog never votes", shape, sessionID, probe)
	}
}

// --- #1120: the in-session recovery turn ---

// recoveryStubBin is a fake opencode that records its argv and exits
// as told, so the skip cases can prove nothing reached it.
const recoveryStubBin = `echo "opencode $*" >> "$STUB_OPENCODE_LOG"
exit ${STUB_OPENCODE_RC:-0}`

func TestSessionStallRecoverySkips(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", recoveryStubBin)
	dir := t.TempDir()
	stubLog := filepath.Join(dir, "stub.log")
	t.Setenv("STUB_OPENCODE_LOG", stubLog)
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"step_start"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ride := stallRide{sessionID: "ses_9", probe: "up"}
	on := &Env{StallSeconds: "1"}
	healthy := sessionRecoveryTurn{
		dir:        dir,
		logFile:    logFile,
		transcript: &bytes.Buffer{},
		env:        os.Environ(),
		deadline:   time.Now().Add(2 * time.Minute),
	}
	cases := []struct {
		name string
		e    *Env
		ride stallRide
		req  sessionRecoveryTurn
	}{
		{"switch off", &Env{StallSeconds: "1", StallRecover: "off"}, ride, healthy},
		{"no session id", on, stallRide{probe: "up"}, healthy},
		{"probe down", on, stallRide{sessionID: "ses_9", probe: "down"}, healthy},
		{"no transcript", on, ride, sessionRecoveryTurn{dir: dir, logFile: logFile, deadline: healthy.deadline}},
		{"no log file", on, ride, sessionRecoveryTurn{dir: dir, transcript: healthy.transcript, deadline: healthy.deadline}},
		{"thin budget", on, ride, sessionRecoveryTurn{dir: dir, logFile: logFile, transcript: healthy.transcript, deadline: time.Now().Add(30 * time.Second)}},
	}
	for _, tc := range cases {
		got, attempted := sessionStallRecovery(tc.e, tc.req, tc.ride)
		if got != 0 || attempted {
			t.Errorf("%s: sessionStallRecovery = (%d, %v), want (0, false)", tc.name, got, attempted)
		}
	}
	if raw, err := os.ReadFile(stubLog); err == nil {
		t.Fatalf("a skipped recovery must not launch opencode, stub log:\n%s", raw)
	}
}

func TestSessionStallRecoveryRunsNudge(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", recoveryStubBin)
	dir := t.TempDir()
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(dir, "stub.log"))
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"step_start","sessionID":"ses_42"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rc, attempted := sessionStallRecovery(&Env{StallSeconds: "1"}, sessionRecoveryTurn{
		dir:        dir,
		logFile:    logFile,
		transcript: &buf,
		env:        os.Environ(),
		modelFlag:  []string{"-m", "some-model"},
		deadline:   time.Now().Add(2 * time.Minute),
	}, stallRide{sessionID: "ses_42", probe: "up"})
	if !attempted || rc != 0 {
		t.Fatalf("sessionStallRecovery = (%d, %v), want (0, true)", rc, attempted)
	}
	if want := "session-recovery: resuming session ses_42 after a stall (transport probed: true)\n"; buf.String() != want {
		t.Fatalf("the marker rides the transcript first, got %q, want %q", buf.String(), want)
	}
	log, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatal(err)
	}
	want := "opencode run --format json --standalone --auto --archived --session ses_42 -m some-model -- queue: the session stopped producing output mid-run"
	if !strings.Contains(log, want) {
		t.Fatalf("want the resume argv at least once, stub log:\n%s", log)
	}
}

func TestSessionStallRecoveryHung(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", `echo "opencode $*" >> "$STUB_OPENCODE_LOG"
sleep 30 >/dev/null 2>&1`)
	dir := t.TempDir()
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(dir, "stub.log"))
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"step_start","sessionID":"ses_42"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rc, attempted := sessionStallRecovery(&Env{StallSeconds: "1"}, sessionRecoveryTurn{
		dir:        dir,
		logFile:    logFile,
		transcript: &buf,
		env:        os.Environ(),
		deadline:   time.Now().Add(2 * time.Minute),
	}, stallRide{sessionID: "ses_42", probe: "up"})
	if !attempted || rc == 0 {
		t.Fatalf("sessionStallRecovery = (%d, %v), want a nonzero code with attempted", rc, attempted)
	}
	if rc != 143 { // 128+SIGTERM: the recovery watcher's cancel killed the turn
		t.Fatalf("a hung recovery dies by the watcher's signal, got %d", rc)
	}
	if want := "session-recovery: resuming session ses_42 after a stall (transport probed: true)\n"; !strings.Contains(buf.String(), want) {
		t.Fatalf("the marker must precede the hang, got %q", buf.String())
	}
}

func TestSessionStallRecoveryFails(t *testing.T) {
	pathDir := stubPath(t)
	stubBin(t, pathDir, "opencode", recoveryStubBin)
	dir := t.TempDir()
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(dir, "stub.log"))
	t.Setenv("STUB_OPENCODE_RC", "3")
	logFile := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"type":"text"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rc, attempted := sessionStallRecovery(&Env{StallSeconds: "1"}, sessionRecoveryTurn{
		dir:        dir,
		logFile:    logFile,
		transcript: &buf,
		env:        os.Environ(),
		deadline:   time.Now().Add(2 * time.Minute),
	}, stallRide{sessionID: "ses_42", probe: "up"})
	if !attempted || rc != 3 {
		t.Fatalf("sessionStallRecovery = (%d, %v), want (3, true) — the stub's code rides out", rc, attempted)
	}
}

func TestStallRecoverySwitchesDefaultOn(t *testing.T) {
	e := &Env{}
	if !e.GetStallRecover() || !e.GetStallProbe() {
		t.Fatal("both stall switches default on — an unset env never quiets the feature")
	}
	for _, raw := range []string{"0", "false", "off", "no", "disabled", " OFF ", "No"} {
		if !envOff(raw) {
			t.Errorf("envOff(%q) = false, want the off spelling honored", raw)
		}
	}
	for _, raw := range []string{"", "1", "true", "on", "junk"} {
		if envOff(raw) {
			t.Errorf("envOff(%q) = true, want anything else left on", raw)
		}
	}
}
