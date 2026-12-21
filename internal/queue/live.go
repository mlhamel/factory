package queue

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/spinner"
	"github.com/mlhamel/factory/internal/theme"
)

// liveStopCode is the one render code the live view returns to mark
// its final frame: Watch prints that frame and exits 0 instead of
// treating a non-zero code as an error exit.
const liveStopCode = -1

// liveBarRunes is the blended-progress bar width; █/░ are the block
// glyphs the statsRamp precedent already set.
const liveBarRunes = 20

// livePhaseUnknown is what the phase line says when nothing parsed so
// far classifies — the raw log still shows in the activity line, but
// the view refuses to guess.
const livePhaseUnknown = "can't tell"

// The phase buckets the classification maps events into, in the order
// the chain decides them (see classifyEvent).
const (
	livePhasePR           = "pr"
	livePhaseTesting      = "testing"
	livePhaseImplementing = "implementing"
	livePhasePlanning     = "planning"
)

// liveTestingRe is the command-content fingerprint of a testing step:
// test/build/lint/vet invocations and the language runners. Word
// boundaries keep "latest" from reading as a test run.
var liveTestingRe = regexp.MustCompile(`\b(test|build|lint|vet|cargo|pytest|npm|pnpm|yarn)\b`)

// LiveShow builds the watch spec for `factory show <n> --watch` when a
// session for the issue is actually running: the current activity from
// the session JSONL log, a blended progress figure beside its raw
// signals (the blend is a pure function of the current signals — it
// moves whichever way they move), the estimator core's calibrated
// range on its own line, and an end frame once the session's cost
// record lands. ok=false means nothing live to show — no fresh session
// log, or a terminal record already on file — and the caller falls
// back to today's redraw of the one-shot view.
func LiveShow(e *Env, args []string, interval time.Duration, stdout io.Writer) (WatchSpec, bool) {
	// `--tree` and argument errors stay one-shot problems: Show
	// renders them in the classic path, so live declines silently.
	tree, positional := false, []string{}
	for _, arg := range args {
		if arg == "--tree" {
			tree = true
			continue
		}
		positional = append(positional, arg)
	}
	if tree || len(positional) != 1 || !isAllDigits(positional[0]) {
		return WatchSpec{}, false
	}
	n := positional[0]
	repo := e.Repo
	if repo == "" {
		r, ok := RepoSlug(e)
		if !ok {
			return WatchSpec{}, false
		}
		repo = r
	}
	// The one log resolved here is watched for the whole run: a
	// resumed session lands its own end record at-or-after this
	// session's start, so the final frame still trips — no per-tick
	// re-resolution to flip watches mid-run.
	logFile := newestLogInDir(e, n)
	if logFile == "" {
		return WatchSpec{}, false
	}
	stamp := logStamp(logFile)
	if !stampPattern.MatchString(stamp) {
		return WatchSpec{}, false
	}
	start, err := time.ParseInLocation("20060102-150405", stamp, stampZone)
	if err != nil {
		return WatchSpec{}, false
	}
	now := statusNow()
	info, err := os.Stat(logFile)
	if err != nil || now.Sub(info.ModTime()) > estimateQuietWindow {
		return WatchSpec{}, false
	}
	if _, done := latestTerminalRecord(e, repo, n, start); done {
		return WatchSpec{}, false
	}
	lv := newLiveState(e, repo, n, logFile, start, stdout, readCostRecords(e))
	return WatchSpec{
		Interval:    interval,
		MinInterval: time.Second,
		StopCode:    liveStopCode,
		Stdout:      stdout,
		Render:      lv.render(),
	}, true
}

// readCostRecords parses the whole costs.jsonl one line at a time,
// skipping unparseable lines; the file is writer-owned (appendCost),
// so a torn trailing write degrades to fewer records rather than an
// error.
func readCostRecords(e *Env) []costRecord {
	if e == nil || e.CostFile == "" {
		return nil
	}
	raw, err := os.ReadFile(e.CostFile)
	if err != nil {
		return nil
	}
	out := []costRecord{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec costRecord
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Kind == "" {
			continue
		}
		out = append(out, rec)
	}
	return out
}

// latestTerminalRecord returns the newest cost record for this issue
// whose Time is at-or-after the watched session's start — the
// session's own ending, whatever session wrote it. Records before the
// start are history, not the ending; a matching record with an
// unreadable stamp counts as terminal (conservative, and the final
// frame shows its outcome or its raw fields).
func latestTerminalRecord(e *Env, repo, n string, start time.Time) (costRecord, bool) {
	found := false
	var best costRecord
	var bestT time.Time
	for _, rec := range readCostRecords(e) {
		if rec.Repo != repo || rec.Issue != n {
			continue
		}
		t, err := time.Parse(time.RFC3339, rec.Time)
		if err != nil {
			t = start
		}
		if t.Before(start) {
			continue
		}
		if !found || t.After(bestT) {
			best, bestT, found = rec, t, true
		}
	}
	return best, found
}

// liveHistory derives the two historical signals the live view uses:
// the median duration of past successful passes for the issue (the ETA
// anchor) and the model name from the newest record that carries one.
// Records are appended chronologically, so the last one wins for the
// model.
func liveHistory(recs []costRecord, repo, n string) (median float64, ok bool, model string) {
	durations := []float64{}
	for _, rec := range recs {
		if rec.Repo != repo || rec.Issue != n {
			continue
		}
		if rec.Model != "" {
			model = rec.Model
		}
		if rec.Kind == "pass" && rec.Outcome == "pr" && rec.DurationS > 0 {
			durations = append(durations, rec.DurationS)
		}
	}
	median, ok = statsMedian(durations)
	return median, ok, model
}

// liveState carries what the live render reads across ticks: the
// watched session log, the incremental tail offset, token counters,
// and the one upfront gh snapshot. Progress is not carried state — the
// blend is recomputed per tick from the signals, so it may retreat.
type liveState struct {
	e     *Env
	repo  string
	n     string
	log   string
	start time.Time
	pal   theme.Palette

	activity string // stamp + one-line message from the newest known event

	offset     int64
	tokensIn   float64
	tokensOut  float64
	tokensSeen bool // true once a step_finish carries a token tally

	phase string

	// events counts every parsed log line so far; cumulative, so a
	// truncated-log restart must not double-count it (rule shared
	// with the token tallies)
	events int

	tick int // the watch tick, feeding the wave rule and the spinner

	// the one upfront gh call: the acceptance-box snapshot, stamped
	// with its fetch time in the raw line
	boxesAt  time.Time
	boxes    int
	boxesTot int
	boxesOK  bool

	median   float64
	medianOK bool
	model    string
}

func newLiveState(e *Env, repo, n, logFile string, start time.Time, stdout io.Writer, recs []costRecord) *liveState {
	lv := &liveState{
		e: e, repo: repo, n: n, log: logFile, start: start,
		pal: theme.For(stdout),
	}
	lv.boxes, lv.boxesTot, lv.boxesOK = issueCompletion(e, repo, n)
	lv.boxesAt = statusNow()
	lv.median, lv.medianOK, lv.model = liveHistory(recs, repo, n)
	return lv
}

func (lv *liveState) render() func() (string, int, error) {
	return func() (string, int, error) {
		lv.e.WavePhase = lv.tick
		lv.tick++
		lv.tail()
		if rec, done := latestTerminalRecord(lv.e, lv.repo, lv.n, lv.start); done {
			return lv.finalFrame(rec), liveStopCode, nil
		}
		return lv.frame(), 0, nil
	}
}

// tail reads the session log's newly appended lines in one pass. The
// offset survives across ticks (a rotated or truncated log restarts
// the read); every parsed event feeds the one-line activity, the
// phase classification and the event count, and per-step step_finish
// tallies sum the token totals. The cumulative counters persist
// across a restart so a re-read cannot double-count.
func (lv *liveState) tail() {
	f, err := os.Open(lv.log)
	if err != nil {
		return
	}
	defer f.Close()
	if info, serr := f.Stat(); serr == nil && info.Size() < lv.offset {
		lv.offset = 0
	}
	if _, err := f.Seek(lv.offset, io.SeekStart); err != nil {
		return
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return
	}
	// Advance only over complete lines: a torn tail (the writer was
	// mid-write) would fail to parse and be lost, so nothing past the
	// last newline is consumed — the line is re-read whole next tick.
	cut := strings.LastIndex(string(rest), "\n")
	if cut < 0 {
		return
	}
	lv.offset += int64(cut + 1)
	for _, line := range strings.Split(string(rest[:cut+1]), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev logEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		lv.events++
		msgs, known := eventMessages(&ev)
		if !known {
			continue
		}
		if n := len(msgs); n > 0 {
			lv.activity = truncLogValue(oneLine(eventStamp(&ev) + " " + msgs[n-1]))
		}
		if ev.Type == "step_finish" {
			if t := ev.Part.Tokens; t != nil {
				lv.tokensIn += t.Input
				lv.tokensOut += t.Output + t.Reasoning
				lv.tokensSeen = true
			}
		}
		if kind := classifyEvent(&ev); kind != "" {
			lv.phase = kind
		}
	}
}

// classifyEvent maps one known event to the phase it evidences, in
// the locked precedence: a gh pr command outranks a test/build
// command, which outranks file edits, which outrank reads, searches
// and agent text. Empty when the event says nothing — the caller
// falls back to livePhaseUnknown rather than guessing.
func classifyEvent(ev *logEvent) string {
	if ev.Type == "tool_use" {
		if _, hint, ok := toolInputHint(ev); ok {
			h := strings.ToLower(hint)
			if strings.Contains(h, "gh pr") {
				return livePhasePR
			}
			if liveTestingRe.MatchString(h) {
				return livePhaseTesting
			}
		}
		switch strings.ToLower(ev.Part.Tool) {
		case "edit", "write", "patch", "multiedit":
			return livePhaseImplementing
		case "read", "grep", "glob", "ls", "webfetch":
			return livePhasePlanning
		}
		return ""
	}
	if ev.Type == "text" {
		return livePhasePlanning
	}
	return ""
}

// blendReads is blend's per-frame read of the estimate derived from
// the session log: the log's mtime is the freshness signal, and when
// it goes quiet readEstimate stops reporting.
type blendResult struct {
	percent int
	known   bool
	est     stepEstimate
	estOK   bool
	raw     string
}

// blend folds the present raw signals into one percentage: the
// log-derived tracker estimate (weight 3), the acceptance-box snapshot
// (weight 2) and the elapsed run against the historical median
// duration (weight 1).
// Absent signals drop out with their weight and the raw line says so —
// the view never pretends a signal exists.
func (lv *liveState) blend(now time.Time) blendResult {
	num, den := 0.0, 0
	notes := []string{}

	est, at, estOK := readEstimate(lv.log, now)
	if estOK {
		num += 3 * float64(est.Percent)
		den += 3
		seg := "est ~" + strconv.Itoa(est.Percent) + "%"
		if !at.IsZero() {
			seg += " (" + estimateAgo(now.Sub(at)) + ")"
		}
		notes = append(notes, seg)
	} else {
		notes = append(notes, "est — (no estimate)")
	}
	if lv.boxesOK {
		num += 2 * 100 * float64(lv.boxes) / float64(lv.boxesTot)
		den += 2
		notes = append(notes, fmt.Sprintf("boxes %d/%d (%s)",
			lv.boxes, lv.boxesTot, lv.boxesAt.Format("15:04")))
	} else {
		// ok=false folds a failed gh call and a missing checklist into
		// one state; the note states the fact, not a guessed cause.
		notes = append(notes, "boxes — (not read)")
	}
	elapsed := now.Sub(lv.start)
	run := "run " + liveDur(elapsed)
	if lv.medianOK && lv.median > 0 {
		num += 100 * clamp01(elapsed.Seconds()/lv.median)
		den++
		run += " / median " + liveDur(time.Duration(lv.median*float64(time.Second)))
	} else {
		run += " / median — (no history)"
	}
	notes = append(notes, run)
	// the raw step/event count rides along unblended: with no local
	// denominator for it, any percent would be invented
	notes = append(notes, fmt.Sprintf("events %d", lv.events))

	out := blendResult{est: est, estOK: estOK, raw: strings.Join(notes, " · ")}
	switch {
	case den == 0:
		// nothing knowable yet: say so instead of rendering a 0 that
		// reads like a measured zero
	case lv.boxesOK && lv.boxes >= lv.boxesTot:
		// every acceptance box flipped: show the full bar without
		// the pre-final 99 cap — done is knowable from the snapshot
		out.percent, out.known = 100, true
	default:
		pct := int(num/float64(den) + 0.5)
		if pct > 99 {
			// pre-final cap: done is only knowable from the boxes
			// snapshot (handled above), so mid-run the blended bar
			// stops one short — an explicit separation, not a ratchet
			pct = 99
		}
		out.percent, out.known = pct, true
	}
	return out
}

func clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}

func (lv *liveState) frame() string {
	now := statusNow()
	p := lv.pal
	b := lv.blend(now)

	var w strings.Builder
	fmt.Fprintf(&w, "%s\n", theme.Heading(p, spinner.Frame(lv.tick)+" factory live #"+lv.n+" ("+lv.repo+")"))
	fmt.Fprintln(&w, waveRule(p, lv.tick))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "activity:"), theme.Working(p, lv.activitySegment()))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "phase:"), lv.phaseSegment(b))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "progress:"), lv.progressSegment(p, b))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "calibrated:"), lv.calibratedSegment(p, b))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "raw:"), theme.Dim(p, b.raw))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "eta:"), lv.etaSegment(p, now))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "tokens:"), theme.Dim(p, lv.tokenSegment()))
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "where:"), theme.Dim(p, lv.where()))
	fmt.Fprintln(&w, theme.Dim(p, "Ctrl-C exits; the view ends by itself with the session's end frame"))
	return w.String()
}

func (lv *liveState) activitySegment() string {
	if lv.activity == "" {
		return "— (no events yet)"
	}
	return lv.activity
}

func (lv *liveState) phaseSegment(b blendResult) string {
	phase := lv.phase
	if phase == "" {
		return theme.Dim(lv.pal, livePhaseUnknown+" (nothing decisive in the recent log)")
	}
	seg := phase
	if b.estOK && b.est.Step != "" && b.est.Step != seg {
		seg += " · est: " + b.est.Step
	}
	return theme.Working(lv.pal, seg)
}

func (lv *liveState) progressSegment(p theme.Palette, b blendResult) string {
	if !b.known {
		return theme.Dim(p, "— (no signals yet)")
	}
	filled := b.percent * liveBarRunes / 100
	bar := strings.Repeat("█", filled) + strings.Repeat("░", liveBarRunes-filled)
	return theme.Working(p, fmt.Sprintf("%s %d%%", bar, b.percent))
}

// calibratedSegment shows what the estimator core itself says about
// this session — range, ETA window, confidence — on its own line, an
// axis apart from the blended display bar above it. It is a read of
// the same estimate the raw line's `est` note came from, not a new
// one; unknown (no fresh tracker milestone) says so right here.
func (lv *liveState) calibratedSegment(p theme.Palette, b blendResult) string {
	if !b.estOK {
		return theme.Dim(p, "— (no estimate)")
	}
	return theme.Working(p, estimateCalibratedSegment(b.est))
}

func (lv *liveState) etaSegment(p theme.Palette, now time.Time) string {
	if !lv.medianOK || lv.median <= 0 {
		return theme.Dim(p, "— (no passing-run history)")
	}
	remaining := time.Duration(lv.median*float64(time.Second)) - now.Sub(lv.start)
	if remaining <= 0 {
		return theme.Alarm(p, "past the "+liveDur(time.Duration(lv.median*float64(time.Second)))+" median")
	}
	return theme.Done(p, "~"+liveDur(remaining)+" left") +
		theme.Dim(p, " at the "+liveDur(time.Duration(lv.median*float64(time.Second)))+" median")
}

func (lv *liveState) tokenSegment() string {
	if !lv.tokensSeen {
		return "— (no tokens counted yet)"
	}
	return fmt.Sprintf("in %s · out %s", liveTokens(lv.tokensIn), liveTokens(lv.tokensOut))
}

// where names the drain slot whose lock labels this session ("#717" or
// "#717 (…)") and the model the issue's records show. Both probes are
// local — a dash marks an unanswerable one instead of a guess.
func (lv *liveState) where() string {
	segments := []string{}
	slot := ""
	for _, st := range slotStates(lv.e) {
		if !st.busy {
			continue
		}
		if st.label == "#"+lv.n || strings.HasPrefix(st.label, "#"+lv.n+" ") || strings.HasPrefix(st.label, "#"+lv.n+"(") {
			slot = strconv.Itoa(st.idx)
		}
	}
	if slot != "" {
		segments = append(segments, "slot "+slot)
	} else {
		segments = append(segments, "slot —")
	}
	if lv.model != "" {
		segments = append(segments, lv.model)
	} else {
		segments = append(segments, "model — (no history)")
	}
	return strings.Join(segments, " · ")
}

// finalFrame is the end state: the outcome with a plain-language
// gloss, the PR link only for a landed PR (one extra gh call, final
// frame only), and the session's duration/tokens/model preferring the
// record's own tallies with the live counters as fallback.
func (lv *liveState) finalFrame(rec costRecord) string {
	p := lv.pal
	var w strings.Builder
	fmt.Fprintf(&w, "%s\n", theme.Heading(p, fmt.Sprintf("factory live #%s — done", lv.n)))
	fmt.Fprintln(&w, waveRule(p, lv.tick))
	outcome := liveOutcome(p, rec.Outcome)
	if reason := strings.TrimSpace(rec.Reason); reason != "" {
		outcome += theme.Dim(p, " — "+reason)
	}
	fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "outcome:"), outcome)
	if rec.Outcome == "pr" {
		if url := strings.TrimSpace(linkedPr(lv.e, lv.repo, lv.n)); url != "" {
			fmt.Fprintf(&w, "%s %s\n", theme.Dim(p, "pr:"), theme.Done(p, url))
		}
	}
	dur := liveDur(statusNow().Sub(lv.start))
	if rec.DurationS > 0 {
		dur = liveDur(time.Duration(rec.DurationS * float64(time.Second)))
	}
	vin, vout := "—", "—"
	switch {
	case rec.TokensIn != nil:
		vin = liveTokens(float64(*rec.TokensIn))
	case lv.tokensIn > 0:
		vin = liveTokens(lv.tokensIn) + " (live)"
	}
	switch {
	case rec.TokensOut != nil:
		vout = liveTokens(float64(*rec.TokensOut))
	case lv.tokensOut > 0:
		vout = liveTokens(lv.tokensOut) + " (live)"
	}
	model := rec.Model
	if model == "" {
		model = lv.model
	}
	if model == "" {
		model = "unknown"
	}
	fmt.Fprintf(&w, "%s %s · tokens in %s · out %s · %s (ended %s)\n",
		theme.Dim(p, "session:"), dur, vin, vout, model, statusNow().Format("15:04:05"))
	return w.String()
}

// liveOutcome glosses the recorded outcome in plain words; anything
// unrecognized renders raw rather than glossed.
func liveOutcome(p theme.Palette, outcome string) string {
	switch outcome {
	case "pr":
		return theme.Done(p, "landed a PR")
	case "needs-human":
		return theme.Blocked(p, "needs a human")
	case "timeout":
		return theme.Alarm(p, "timed out")
	case "error":
		return theme.Alarm(p, "errored")
	case "":
		return theme.Dim(p, "ended (no outcome recorded)")
	default:
		return theme.Dim(p, outcome+" (recorded)")
	}
}

// liveDur renders a duration for tight frame lines: 45s, 18m, 1h24m.
func liveDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// liveTokens renders a token count for frame lines: 940, 12.4k, 1.2M.
func liveTokens(v float64) string {
	switch {
	case v >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.1fk", v/1e3)
	default:
		return strconv.Itoa(int(v))
	}
}
