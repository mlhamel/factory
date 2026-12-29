package telemetry

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue/config"
)

// UsageReader tails one session log incrementally for the stats
// surfaces: it parses exactly the bytes appended since its last read
// (offset-keeping, mirroring liveState.tail's pattern in live.go) and
// sums the step_finish token usage under the rules extractSessionUsage
// (run.go) already locks, so one code path serves live and recorded
// numbers. It is a caller-owned, single-goroutine object — the surface
// serializes Refresh calls exactly as the watch loop does for
// liveState — and it never rewrites the log.
//
// The fold deliberately differs from liveState.tail in one spot: a
// truncated or rotated log restarts the offset AND the fold, because
// this reader's invariant is extractSessionUsage parity — its state
// must always equal what extractSessionUsage computes over the file's
// current bytes, since the session-end record is computed over exactly
// those bytes. liveState keeps display counters across a restart so a
// re-read cannot double-count; here restart keeps the totals honest
// instead (pre-restart usage vanishes from reader and record alike).
type UsageReader struct {
	path   string
	offset int64
	fold   usageFold
}

// NewUsageReader targets one session log — host layout
// issue-<n>-<YYYYMMDD>-<HHMMSS>.log (optionally -review), sandbox
// fixtures included, resolution is the caller's via newestLogInDir. A
// missing file is not an error: Refresh degrades to no-op until the
// writer creates it.
func NewUsageReader(path string) *UsageReader {
	return &UsageReader{path: path}
}

// Refresh tails the log's newly appended lines in one pass, in the
// order they were appended. The offset survives across refreshes
// (rotated or truncated logs restart the read); nothing past the last
// newline is consumed, so a torn trailing write — the writer being
// mid-line — fails no parse and is re-read whole next Refresh. A
// missing or unreadable file is a quiet no-op: the counters keep
// whatever previous refreshes saw.
func (r *UsageReader) Refresh() {
	if r == nil {
		return
	}
	f, err := os.Open(r.path)
	if err != nil {
		return
	}
	defer f.Close()
	if info, serr := f.Stat(); serr == nil && info.Size() < r.offset {
		r.offset = 0
		r.fold = usageFold{}
	}
	if _, err := f.Seek(r.offset, io.SeekStart); err != nil {
		return
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return
	}
	cut := strings.LastIndex(string(rest), "\n")
	if cut < 0 {
		return
	}
	r.offset += int64(cut + 1)
	r.fold.add(string(rest[:cut+1]))
}

// usage returns the session usage so far, under the locked
// extractSessionUsage end rule. Nil means "no usable usage" — a faked
// 0 never appears, because opencode's unreliable-output signal
// all-zeros stays null exactly as the record side degrades.
func (r *UsageReader) usage() SessionUsage {
	if r == nil {
		return SessionUsage{}
	}
	return r.fold.usage()
}

// reconcile classifies the reader's total against one costs.jsonl
// record.
func (r *UsageReader) reconcile(rec costRecord) usageReconcile {
	return reconcileUsage(r.usage(), rec)
}

// elapsed reports now minus the session start stamp the log file name
// carries (issue-<n>-<YYYYMMDD>-<HHMMSS>.log, the same stamp
// WatchSpec resolves for liveState). False when the name carries no
// usable stamp or the clock skews before the start — the reader never
// invents an elapsed figure.
func (r *UsageReader) elapsed(now time.Time) (time.Duration, bool) {
	stamp := config.LogStamp(r.path)
	if !StampPattern.MatchString(stamp) {
		return 0, false
	}
	start, err := time.ParseInLocation("20060102-150405", stamp, StampZone())
	if err != nil {
		return 0, false
	}
	d := now.Sub(start)
	if d < 0 {
		return 0, false
	}
	return d, true
}

// usageFold accumulates step_finish token usage under the locked
// extractSessionUsage rules (run.go, mirroring eval/run.mjs): prefer
// part.tokens, fall back to the top level, never sum both; a
// total-only event counts as input. Fields the runner actually
// reported become non-nil at the end; float64 sums truncate to int64
// only there. The structs are the same ocStep* shapes run.go parses
// with, so an event folds identically on both sides — parity is
// asserted in consume_test.go, never restated here.
type usageFold struct {
	in, out       float64
	sawIn, sawOut bool
}

// step folds one parsed event; non-step_finish and unusable shapes
// contribute nothing.
func (f *usageFold) step(ev *OcStepEvent) {
	if ev.Type != "step_finish" {
		return
	}
	var t *OcStepUsage
	if ev.Part != nil {
		t = ev.Part.Tokens
	}
	if t == nil {
		t = ev.Tokens
	}
	if t == nil {
		return
	}
	if t.Input != nil {
		f.in += *t.Input
		f.sawIn = true
	}
	if t.Output != nil {
		f.out += *t.Output
		f.sawOut = true
	}
	if t.Input == nil && t.Output == nil && t.Total != nil {
		f.in += *t.Total
		f.sawIn = true
	}
}

// add parses the given JSONL fragment line by line, skipping blanks,
// malformed lines and anything but step_finish — the same degradation
// extractSessionUsage applies to a whole transcript.
func (f *usageFold) add(lines string) {
	for _, line := range strings.Split(lines, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev OcStepEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		f.step(&ev)
	}
}

// usage applies the locked end rule: no saw signal, or all-zero
// totals, degrade to the zero value (nil, not 0).
func (f *usageFold) usage() SessionUsage {
	if (!f.sawIn && !f.sawOut) || (f.in <= 0 && f.out <= 0) {
		return SessionUsage{}
	}
	var tokIn, tokOut *int64
	if f.sawIn {
		v := int64(f.in)
		tokIn = &v
	}
	if f.sawOut {
		v := int64(f.out)
		tokOut = &v
	}
	return SessionUsage{TokensIn: tokIn, TokensOut: tokOut}
}

// usageReconcile is the reconciliation property between the reader's
// live total and the costs.jsonl record the run appends at session
// end (AppendCost, from extractSessionUsage over the same bytes):
// Match — equal, or Explainable — the difference is the expected drain
// asymmetry, a final step not yet flushed. Any other difference is a
// divergence the surface must not paper over.
type usageReconcile struct {
	Match       bool
	Explainable bool
	Note        string
}

const (
	usageNoteMatch   = "reader total equals the record"
	usageNoteUnflush = "record ahead of the last tail — final step not yet flushed"
	usageNoteDiverge = "reader ahead of the record — record not yet written, or divergence"
)

// sideCompare classifies one token axis: 0 equal (both nil counts),
// negative reader behind the record, positive reader ahead. Nil means
// "no usable usage" on either side, never 0.
func sideCompare(live, rec *int64) int {
	switch {
	case live == nil && rec == nil:
		return 0
	case live == nil:
		return -1
	case rec == nil || *live > *rec:
		return 1
	case *live < *rec:
		return -1
	}
	return 0
}

// reconcileUsage compares one reader total with one record. Divergence
// outranks explainability — an explained shortfall on one axis must
// not mask an unexplained surplus on the other. Surface-side note: a
// zero costRecord (no terminal record yet) reconciles as reader-ahead
// by construction; callers reconcile once the run owns a record, the
// gate latestTerminalRecord already implements.
func reconcileUsage(u SessionUsage, rec costRecord) usageReconcile {
	in := sideCompare(u.TokensIn, rec.TokensIn)
	out := sideCompare(u.TokensOut, rec.TokensOut)
	switch {
	case in == 0 && out == 0:
		return usageReconcile{Match: true, Note: usageNoteMatch}
	case in > 0 || out > 0:
		return usageReconcile{Note: usageNoteDiverge}
	default:
		return usageReconcile{Explainable: true, Note: usageNoteUnflush}
	}
}

// modelFromRecords picks the model the queue run state carries — the
// newest model-bearing record wins (costs.jsonl is append-ordered,
// liveHistory's newest-wins). The session stream itself carries no
// model field, so false here means none is known; the reader reports
// none rather than inventing one.
func modelFromRecords(recs []costRecord) (string, bool) {
	model := ""
	for _, rec := range recs {
		if rec.Model != "" {
			model = rec.Model
		}
	}
	return model, model != ""
}

// ReadCostRecords parses the whole costs.jsonl one line at a time,
// skipping unparseable lines; the file is writer-owned (AppendCost),
// so a torn trailing write degrades to fewer records rather than an
// error.
func ReadCostRecords(e *Env) []costRecord {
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
