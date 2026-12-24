package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Stall detection (issue #760). Evidence from #746: a session claimed
// and worked productively, then the model provider stopped responding
// — a ~53-minute gap between one `step_finish` and the next
// `step_start` in the JSONL transcript, wrapped in transport retries
// — and the drainer burned the full 3600s session timeout before
// anything reacted. The watcher here tails the same transcript the
// runner writes and kills the session early when meaningful activity
// stops: a window with no known event resets is a stall. Chatter is
// not progress — transport retries, transport-error tool parts and
// anything the log renderer does not treat as a known event type leave
// the window alone — and a tool part still in flight is protected
// (a long test suite is not a provider hang), with the session timeout
// as the backstop for both.
//
// SessionRun reports a watcher kill as SessionStalledRC, distinct from
// the 124 timeout convention; the drain requeues the issue with the
// stall named until stall_max_attempts is reached, and salvageSlot
// commits and pushes whatever work the killed session left behind.
const SessionStalledRC = 125

// stallSecondsDefault is the stall window when QUEUE_STALL_SECONDS is
// unset: 15 minutes, well under the 3600s session timeout it fronts.
const stallSecondsDefault = 900

const (
	stallPollMax = 15 * time.Second
	stallPollMin = 200 * time.Millisecond
)

// stallPollInterval is how often the watcher re-tails the transcript:
// a fifth of the window, clamped so short windows never busy-loop and
// long ones never sleep past their own horizon.
func stallPollInterval(window time.Duration) time.Duration {
	poll := window / 5
	switch {
	case poll > stallPollMax:
		return stallPollMax
	case poll < stallPollMin:
		return stallPollMin
	}
	return poll
}

// stallWindowLabel renders the stall window the way the verdict has
// always spelt it — "15m" for whole minutes, raw seconds otherwise.
func stallWindowLabel(e *Env) string {
	secs := e.stallSeconds()
	label := fmt.Sprintf("%ds", secs)
	if secs >= 60 && secs%60 == 0 {
		label = fmt.Sprintf("%dm", secs/60)
	}
	return label
}

// StallVerdict is the shared stall reason line — the verdict the claim
// comment, the cost ledger reason and the drain log all carry. Callers
// append " — see <log>". The shape-aware upgrade is StallReason; this
// generic line is what remains when a run left no evidence at all.
func StallVerdict(e *Env) string {
	return fmt.Sprintf("stalled: no session-log activity for %s (provider transport suspected)", stallWindowLabel(e))
}

// stallRide is the stall evidence a killed run carries back to the
// requeue ladder and the claim comment through sessionUsage. The
// watcher folds shape and sessionID out of the transcript tail as it
// tails; the transport probe fills probe; recovered marks that an
// in-session recovery turn already ran and did not save the pass.
// Nothing here is interpreted before it reaches a verdict — the ride
// is evidence, the verdict is prose.
type stallRide struct {
	shape     string // last reset-class activity before the silence
	sessionID string // the opencode session the transcript belongs to
	probe     string // transport probe outcome: "", "up" or "down"
	recovered bool   // a recovery turn ran; the pass still failed
}

// stallShape is the silence shape: which reset-class activity the
// transcript was last doing before it went quiet. A shape is a
// classification, not a verdict — the phrase table below does the
// naming, and an unrecognized producer event degrades to the generic
// line rather than coining a wrong label.
type stallShape struct {
	kind string // step_start, text, step_finish, background_wait or tool:<name>
}

// newStallShape classifies one reset-class event into its shape token.
func newStallShape(ev *logEvent) stallShape {
	switch ev.Type {
	case "step_start", "text", "step_finish", "background_wait":
		return stallShape{kind: ev.Type}
	case "tool_use":
		if ev.Part.Tool != "" {
			return stallShape{kind: "tool:" + ev.Part.Tool}
		}
		return stallShape{kind: "tool"}
	}
	return stallShape{}
}

// phrase names the shape for the verdict line: a step_start or text
// reset means the model turn never produced anything (a generation
// hang); the longer-lived marks mean work completed and generation
// never picked the baton back up.
func (s stallShape) phrase() string {
	switch s.kind {
	case "step_start":
		return "generation hung after step-start"
	case "text":
		return "generation hung mid-reply"
	case "step_finish":
		return "silence after step-finish"
	case "background_wait":
		return "silence after background-wait"
	}
	if name, ok := strings.CutPrefix(s.kind, "tool:"); ok {
		return "silence after tool " + name
	}
	if s.kind == "tool" {
		return "silence after tool"
	}
	return ""
}

// stallTrack folds transcript events into the shape snapshot: it
// watches for reset-class activity and remembers the most recent
// reset's shape and session. The watcher folds while it tails; the
// transcript-tail fallback folds the whole file at verdict time.
type stallTrack struct {
	shape     stallShape
	sessionID string
}

// fold consumes one decoded event. Non-reset events — the transport
// chatter of #746 included — change nothing: the shape names the last
// meaningful activity, not the last line.
func (t *stallTrack) fold(ev *logEvent) {
	if reset, _ := stallEvent(ev); !reset {
		return
	}
	t.shape = newStallShape(ev)
	if ev.SessionID != "" {
		t.sessionID = ev.SessionID
	}
}

// stallShapeAtTail recovers the shape token from a transcript on disk
// for evidence-free verdicts (the docker path reports its ride, but
// any other caller may hold only the log path). Best-effort by design:
// a missing or unreadable tail degrades to an empty token — the
// generic line — and only the last stallTailBytes are folded, which is
// all the "what was it last doing" question needs.
func stallShapeAtTail(logFile string) string {
	const stallTailBytes = 256 << 10
	info, err := os.Stat(logFile)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	offset := info.Size() - stallTailBytes
	if offset < 0 {
		offset = 0
	}
	chunk, err := readTailFrom(logFile, offset)
	if err != nil {
		return ""
	}
	var track stallTrack
	for {
		line, leftover, ok := splitTailLine(chunk)
		if !ok {
			break
		}
		chunk = leftover
		var ev logEvent
		if json.Unmarshal(line, &ev) == nil {
			track.fold(&ev)
		}
	}
	return track.shape.kind
}

// StallReason is the shape-aware stall verdict: the generic stall line
// upgraded with whatever evidence the run carried — the silence shape
// from the transcript tail, the transport probe's result, and whether
// an in-session recovery turn was already tried. usage rides the
// evidence opaquely (sessionUsage is unexported; cross-package
// callers pass it straight through); logFile is the transcript, used
// only when the ride holds no shape — a stale claim re-rendered from
// disk. Anything missing degrades silently to the generic verdict:
// this line must always build.
func StallReason(e *Env, usage sessionUsage, logFile string) string {
	clauses := []string{"provider transport suspected"}
	if ride := usage.stall; ride != nil && ride.probe == "down" {
		// The transport was dialed and refused to answer: no more
		// "suspected" — the probe named the outage.
		clauses[0] = "provider unreachable at transport probe"
	}
	shape := ""
	if ride := usage.stall; ride != nil {
		shape = ride.shape
	}
	if shape == "" && logFile != "" {
		shape = stallShapeAtTail(logFile)
	}
	if phrase := (stallShape{kind: shape}).phrase(); phrase != "" {
		clauses = append(clauses, phrase)
	}
	if usage.stall != nil && usage.stall.recovered {
		clauses = append(clauses, "recovery turn attempted")
	}
	return fmt.Sprintf("stalled: no session-log activity for %s (%s)", stallWindowLabel(e), strings.Join(clauses, "; "))
}

// stallEvent classifies one parsed JSONL log line. A `reset` result is
// meaningful activity — the stall window restarts. A `blocked` result
// is a tool part still in flight — the watcher must not fire, because
// a slow test suite is not a provider hang. Everything else leaves
// both flags unset: transport retries and transport-error tool parts
// (the #746 burn) are chatter, and no line at all is, a fortiori, not
// progress either.
func stallEvent(ev *logEvent) (reset, blocked bool) {
	switch ev.Type {
	case "step_start", "text", "step_finish", "background_wait":
		return true, false
	case "tool_use":
		status := ""
		if ev.Part.State != nil {
			status = ev.Part.State.Status
		}
		switch status {
		case "completed":
			return true, false
		case "error":
			return false, false
		default: // pending, running, or a part with no state yet
			return false, true
		}
	}
	return false, false
}

// stallWatcher is the per-session stall detector: a goroutine that
// tails the JSONL transcript and, once a window passes with no
// meaningful activity and no tool in flight, reports Fired() and
// cancels the run context. Along the way it folds the evidence the
// stall verdict rides — the silence shape and the transcript's
// session — and, on fire, dials the provider to confirm or acquit the
// transport (issue #1120).
type stallWatcher struct {
	fired atomic.Bool
	done  chan struct{}

	provider string // egress host source for the transport probe; "" = skip
	whence   int64  // start-of-tail offset; -1 = the whole transcript

	mu        sync.Mutex
	shape     string // last reset-class activity token before the silence
	sessionID string // the opencode session the transcript events name
	probe     string // the fire-time transport probe: "", "up" or "down"
}

// Fired reports whether this watcher killed the session. Always false
// for a nil watcher, so call sites run unchanged when the feature is
// stubbed out.
func (w *stallWatcher) Fired() bool {
	return w != nil && w.fired.Load()
}

// snapshot hands the recorded stall evidence to the stalled-run
// handler. All-zero for a nil watcher — evidence the verdict degrades
// on, never a panic.
func (w *stallWatcher) snapshot() (shape, sessionID, probe string) {
	if w == nil {
		return "", "", ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.shape, w.sessionID, w.probe
}

// ride builds the stall evidence bundle the requeue ladder and claim
// comment read: the folded silence shape, the transcript's session and
// the fire-time transport probe. recovered stays false here — the
// recovery path sets it when its turn ran and still failed.
func (w *stallWatcher) ride() stallRide {
	shape, sessionID, probe := w.snapshot()
	return stallRide{shape: shape, sessionID: sessionID, probe: probe}
}

// stallProbeTarget names the provider the fire-time transport probe
// should dial: the run's provider while the switch is on, "" when the
// switch is off or no provider is configured (a local ollama dials
// nothing). The run's session needs that provider anyway to be
// reachable at all — the probe confirms, it never discovers.
func stallProbeTarget(e *Env, provider string) string {
	if provider != "" && e.stallProbe() {
		return provider
	}
	return ""
}

// startStallWatcher tails logFile (the same transcript the runner
// appends every event to, and the one the docker script creates inside
// the mount seconds into the run) for the given window. provider names
// the run's provider for the fire-time transport probe; "" skips the
// probe. The watcher stops when ctx is done; onFire — in practice the
// run context's cancel — is invoked exactly once, the first time the
// window expires quietly.
func startStallWatcher(ctx context.Context, logFile string, window time.Duration, provider string, onFire func()) *stallWatcher {
	return startStallWatcherAt(ctx, logFile, window, -1, provider, onFire)
}

// startStallWatcherAt is startStallWatcher with a whence offset: a
// watcher born mid-transcript — the recovery turn's — tails from
// there instead of the start, so the backlog behind the stall cannot
// vote, and a stale pending tool in it cannot pin inFlight.
func startStallWatcherAt(ctx context.Context, logFile string, window time.Duration, whence int64, provider string, onFire func()) *stallWatcher {
	w := &stallWatcher{done: make(chan struct{}), whence: whence, provider: provider}
	go w.watch(ctx, logFile, window, onFire)
	return w
}

func (w *stallWatcher) fire(onFire func()) {
	if !w.fired.CompareAndSwap(false, true) {
		return
	}
	// The transport dial happens now, while the hang is live: the
	// probe is evidence about this outage, not the next one. It is
	// best-effort and bounded well under the window remainder.
	if p := probeProvider(w.provider); p != "" {
		w.mu.Lock()
		w.probe = p
		w.mu.Unlock()
	}
	if onFire != nil {
		onFire()
	}
}

// watch is the tail loop. offset tracks how much of the transcript has
// been consumed; only complete JSONL lines are classified, a trailing
// partial line is carried over to the next poll. A missing file just
// waits (the docker script creates it late); a vanished or shrunken
// file restarts the baseline. A window that passes with no reset —
// and no pending tool part — fires the kill.
func (w *stallWatcher) watch(ctx context.Context, logFile string, window time.Duration, onFire func()) {
	defer close(w.done)
	poll := stallPollInterval(window)
	timer := time.NewTimer(poll)
	defer timer.Stop()
	var (
		offset   int64      = -1 // transcript not seen yet
		rest     []byte          // incomplete trailing JSONL line
		lastGood time.Time       // last meaningful activity
		inFlight bool            // a tool part is pending — do not fire
		track    stallTrack      // the shape evidence folding out of the tail
	)
	if w.whence >= 0 {
		// Born mid-transcript (the recovery watcher): the backlog
		// behind whence is the pre-stall record — never
		// re-classified, so a stale pending tool in it cannot pin
		// inFlight, and the silence clock starts now.
		offset, inFlight, lastGood = w.whence, false, time.Now()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		info, err := os.Stat(logFile)
		if err != nil || !info.Mode().IsRegular() {
			// The docker script creates the transcript seconds
			// into the run; until it exists there is nothing to
			// tail and the session timeout stays the backstop.
			timer.Reset(poll)
			continue
		}
		if offset < 0 || info.Size() < offset {
			// First sighting, or the file went backwards (the run
			// restarted it): the baseline is now.
			offset, rest, inFlight = 0, nil, false
			lastGood = time.Now()
		}
		if info.Size() == offset {
			if !inFlight && time.Since(lastGood) >= window {
				w.fire(onFire)
				return
			}
			timer.Reset(poll)
			continue
		}
		chunk, readErr := readTailFrom(logFile, offset)
		if readErr != nil || len(chunk) == 0 {
			timer.Reset(poll)
			continue
		}
		offset += int64(len(chunk))
		sawGood := false
		buf := append(rest, chunk...)
		rest = nil
		for {
			line, leftover, ok := splitTailLine(buf)
			if !ok {
				// The buffer ends mid-line: carry it over and
				// keep waiting for the rest (a poll that adds
				// nothing re-tails from offset, so the carried
				// bytes are never re-classified twice).
				rest = leftover
				break
			}
			buf = leftover
			var ev logEvent
			if json.Unmarshal(line, &ev) == nil {
				reset, blocked := stallEvent(&ev)
				track.fold(&ev)
				if reset {
					sawGood = true
					inFlight = false
					// The evidence rides out: record the
					// snapshot the moment a reset moves it,
					// so a fire that lands mid-poll leaves
					// with the tail's last word.
					w.mu.Lock()
					w.shape, w.sessionID = track.shape.kind, track.sessionID
					w.mu.Unlock()
				}
				if blocked {
					inFlight = true
				}
			}
		}
		if sawGood {
			lastGood = time.Now()
		}
		if !inFlight && time.Since(lastGood) >= window {
			w.fire(onFire)
			return
		}
		timer.Reset(poll)
	}
}

// readTailFrom reads the transcript from an offset to its current end,
// whatever the next poll adds on top.
func readTailFrom(logFile string, offset int64) ([]byte, error) {
	f, err := os.Open(logFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// stallProbeTimeout bounds the fire-time transport dial: the probe is
// evidence, not a waiting room — an unanswered dial after this long
// names the transport unreachable.
const stallProbeTimeout = 5 * time.Second

// probeProvider answers one question about the transport: is the
// provider's public front door answering at all? Any response — any
// status code, no credentials involved — proves the network path
// alive ("up"); a transport error, timeout included, names it
// unreachable ("down"). A provider without a public egress host (a
// local ollama, an unset provider) is not probed: returns "", the
// verdict's signal to say nothing. Best-effort in both directions —
// the probe never blocks recovery longer than its timeout and never
// holds credentials.
func probeProvider(provider string) string {
	host := providerEgressHost(provider)
	if host == "" {
		return ""
	}
	client := &http.Client{Timeout: stallProbeTimeout}
	resp, err := stallProbeDial(client, "https://"+host+"/")
	if err != nil {
		return "down"
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return "up"
}

// stallProbeDial is the fire-time GET itself, a seam only tests use:
// the probe always dials the provider's real egress host, so a
// scripted "up" answer needs a dial that can be pointed at a local
// listener. Production keeps the client's plain Get.
var stallProbeDial = func(c *http.Client, url string) (*http.Response, error) {
	return c.Get(url)
}

// splitTailLine peels one complete JSONL line off the front of the
// buffer. The second result is whatever is left — including a
// same-length empty leftover when the buffer held no newline yet (the
// carry case: keep waiting for the rest of the line).
func splitTailLine(buf []byte) (line, leftover []byte, ok bool) {
	i := indexByteIn(buf, '\n')
	if i < 0 {
		return nil, buf, false
	}
	return buf[:i], buf[i+1:], true
}

func indexByteIn(buf []byte, b byte) int {
	for i := range buf {
		if buf[i] == b {
			return i
		}
	}
	return -1
}

// stallAttemptsKey namespaces the stall retry count inside the shared
// state file (e.ConflictsStateFile): "stall:<n>", where the conflicts
// GC only ever collects "<pr>#:…" keys, so a stall count survives the
// GC untouched, and review tasks never write stall keys.
func stallAttemptsKey(n string) string {
	return "stall:" + n
}

// stallAttempts reads how many stalled kills one issue has already
// burned. A missing, unreadable or unparseable record counts as none:
// the cap then simply starts over, never blocks a first retry.
func stallAttempts(e *Env, n string) int {
	cur, err := strconv.Atoi(strings.TrimSpace(reviewWatermark(e.ConflictsStateFile, stallAttemptsKey(n))))
	if err != nil || cur < 0 {
		return 0
	}
	return cur
}

// stallAttemptsAdvance bumps the stall retry count and returns the new
// value. ok is false when the state file could not be written — the
// caller treats that as over-cap, fail-closed: an untrackable stall
// must not be allowed to requeue forever.
func stallAttemptsAdvance(e *Env, n string) (count int, ok bool) {
	count = stallAttempts(e, n) + 1
	if err := reviewAdvance(e.ConflictsStateFile, stallAttemptsKey(n), strconv.Itoa(count)); err != nil {
		return count, false
	}
	return count, true
}

// stallAttemptsDrop forgets the count: on any non-stall ending the
// issue's runs start over with the full retry grace.
func stallAttemptsDrop(e *Env, n string) {
	dropWatermarkKey(e.ConflictsStateFile, stallAttemptsKey(n))
}

// sessionRunBaseArgs is the argv prefix every native session launch
// shares — the original `opencode run` and the stall recovery turn
// both. One list, so a producer flag change reaches the resume path.
func sessionRunBaseArgs() []string {
	return []string{"run", "--format", "json", "--standalone", "--auto", "--archived"}
}

// sessionRecoveryTurn is what a mid-run recovery needs from its
// caller, all composed by whoever already resolved it once: the
// launch directory, the transcript path and the very writer the
// stalled run streamed into, the session environment (the provider
// key rides only there) and the model flag the original turn launched
// with.
type sessionRecoveryTurn struct {
	dir        string
	logFile    string
	transcript io.Writer
	env        []string
	modelFlag  []string
	deadline   time.Time // the original run's; the recovery inherits the remainder
}

// stallRecoveryNudge is the static prompt the recovery turn resumes a
// hung session with. It is a constant on purpose: a nudge travels on
// the argv — visible in any process listing — and must never carry
// issue content; the task itself rides in the session's own prompt
// history.
const stallRecoveryNudge = "queue: the session stopped producing output mid-run. Read the transcript so far and continue the task from where it went quiet; if a tool call or a reply never finished, redo that step."

// sessionStallRecovery is one attempt to save a stalled native
// session before the requeue ladder starts burning stall attempts
// (#1120): with a transport probe that did not come back down and a
// session id in hand, resume the same session with a one-line nudge,
// stream into the same transcript, and watch the resume with a fresh
// stall watcher born at the transcript's current end — the pre-stall
// backlog behind whence cannot vote and cannot pin inFlight.
//
// Skipped — rc 0, attempted false — for every reason there is to not
// try: the switch off, no session id, a transport the probe named
// unreachable, or a budget the rest of the run cannot fit. Attempted
// returns the subcommand's exit code: 0 means the session finished
// (caller re-reads the transcript and returns a passing run), anything
// else means the nudge did not take and the ordinary stalled-run path
// carries the requeue ladder.
func sessionStallRecovery(e *Env, req sessionRecoveryTurn, ride stallRide) (int, bool) {
	if !e.stallRecover() || ride.sessionID == "" || ride.probe == "down" {
		return 0, false
	}
	if req.transcript == nil || req.logFile == "" {
		return 0, false
	}
	window := time.Duration(e.stallSeconds()) * time.Second
	remaining := time.Until(req.deadline)
	if remaining < window+time.Minute {
		// The recovery turn must get a fair shot: enough budget to
		// survive one silent window and still make progress after.
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), remaining)
	defer cancel()

	// Marker over JSON on purpose: the transcript is a JSONL stream
	// every parser treats as chatter lines when it is not JSON, and
	// the recovery's own provenance belongs in the record.
	fmt.Fprintf(req.transcript, "session-recovery: resuming session %s after a stall (transport probed: %v)\n", ride.sessionID, ride.probe == "up")

	args := append(sessionRunBaseArgs(), "--session", ride.sessionID)
	args = append(args, req.modelFlag...)
	args = append(args, "--", stallRecoveryNudge)
	cmd := exec.CommandContext(ctx, "opencode", args...)
	cmd.Dir = req.dir
	cmd.Env = req.env
	cmd.Stdout = req.transcript
	cmd.Stderr = req.transcript
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 10 * time.Second
	whence, err := os.Stat(req.logFile)
	whenceOffset := int64(-1)
	if err == nil {
		whenceOffset = whence.Size()
	}
	// The recovery is watched exactly like the original run, from
	// the offset the backlog ends at: its window fire cancels the
	// recovery command (a hung recovery burns nothing — the ride
	// stays the original one and the ladder resumes), its evidence
	// rides nothing, and there is no recovery inside the recovery.
	startStallWatcherAt(ctx, req.logFile, window, whenceOffset, "", cancel)
	runErr := cmd.Run()
	if runErr == nil {
		return 0, true
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 124, true
	}
	return exitCodeOf(runErr), true
}

func dropWatermarkKey(path, key string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	drop := regexp.MustCompile(`(?m)^  "` + regexp.QuoteMeta(key) + `": "[^"]*",\n`)
	cleaned := drop.ReplaceAll(data, nil)
	if string(cleaned) == string(data) {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return
	}
	if _, err := tmp.Write(cleaned); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
	}
}
