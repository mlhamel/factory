package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/queue/config"
)

// consumeFrame renders one step_finish event with the given token
// object, the shape the session logs and run_test's extraction table
// share.
func consumeFrame(tokens string) string {
	return `{"type":"step_finish","part":{"tokens":` + tokens + `}}`
}

// appendFile appends chunk to the file at path, the way the session
// writer extends the log while the run progresses.
func appendFile(path, chunk string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(chunk); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// consumePtrEq compares two optional token counts: equal when both
// nil or equal pointees.
func consumePtrEq(got, want *int64) bool {
	if (got == nil) != (want == nil) {
		return false
	}
	return got == nil || *got == *want
}

// consumeUsageEq compares two SessionUsage the way the locked rules
// mean them: nil-ness is part of the shape, never folded to 0.
func consumeUsageEq(got, want SessionUsage) bool {
	return consumePtrEq(got.TokensIn, want.TokensIn) &&
		consumePtrEq(got.TokensOut, want.TokensOut)
}

func consumeUsageString(u SessionUsage) string {
	var b strings.Builder
	b.WriteString("in=")
	if u.TokensIn == nil {
		b.WriteString("nil")
	} else {
		b.WriteString(itoaDec(*u.TokensIn))
	}
	b.WriteString(" out=")
	if u.TokensOut == nil {
		b.WriteString("nil")
	} else {
		b.WriteString(itoaDec(*u.TokensOut))
	}
	return b.String()
}

// itoaDec keeps this test file free of fmt churn; int64 values here
// are small.
func itoaDec(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var d []byte
	for v > 0 {
		d = append([]byte{byte('0' + v%10)}, d...)
		v /= 10
	}
	if neg {
		return "-" + string(d)
	}
	return string(d)
}

// TestUsageReaderIncrementalTail appends to a fixture log across
// reads: only the bytes appended since the last refresh get parsed —
// the offset advances over complete lines, a torn trailing line is
// consumed only once the writer completes it, and totals never
// double-parse the earlier bytes.
func TestUsageReaderIncrementalTail(t *testing.T) {
	log := filepath.Join(t.TempDir(), "issue-809-20261214-170000.log")
	chunk1 := consumeFrame(`{"input":120,"output":45}`) + "\n" + `{"type":"tool_use"}` + "\n"
	if err := os.WriteFile(log, []byte(chunk1), 0o644); err != nil {
		t.Fatal(err)
	}
	r := NewUsageReader(log)
	r.Refresh()
	if !consumeUsageEq(r.usage(), SessionUsage{TokensIn: ptr64(120), TokensOut: ptr64(45)}) {
		t.Fatalf("after chunk1 usage = %s, want in=120 out=45", consumeUsageString(r.usage()))
	}
	if r.offset != int64(len(chunk1)) {
		t.Fatalf("after chunk1 offset = %d, want %d", r.offset, len(chunk1))
	}

	torn := `{"type":"step_finish","part":{"tokens":{"inpu`
	chunk2 := consumeFrame(`{"input":100,"output":50}`) + "\n" + torn
	if err := appendFile(log, chunk2); err != nil {
		t.Fatal(err)
	}
	r.Refresh()
	if !consumeUsageEq(r.usage(), SessionUsage{TokensIn: ptr64(220), TokensOut: ptr64(95)}) {
		t.Fatalf("after chunk2 usage = %s, want in=220 out=95", consumeUsageString(r.usage()))
	}
	want := int64(len(chunk1) + len(chunk2) - len(torn))
	if r.offset != want {
		t.Fatalf("after chunk2 offset = %d, want %d (torn tail must stay unread)", r.offset, want)
	}
	// A reader that reparsed the whole log into its accumulated fold
	// would report the twice-tallied totals; the canonical one-pass
	// sum over the file agrees with the reader instead.
	if !consumeUsageEq(r.usage(), ExtractSessionUsage(log)) {
		t.Fatalf("after chunk2 the reader diverged from ExtractSessionUsage over the same bytes")
	}

	if err := appendFile(log, `t":30,"output":11}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	r.Refresh()
	if !consumeUsageEq(r.usage(), SessionUsage{TokensIn: ptr64(250), TokensOut: ptr64(106)}) {
		t.Fatalf("after torn-line completion usage = %s, want in=250 out=106", consumeUsageString(r.usage()))
	}
	if info, err := os.Stat(log); err != nil || r.offset != info.Size() {
		t.Fatalf("offset = %d, want the whole file (%v, %v)", r.offset, info, err)
	}
	if !consumeUsageEq(r.usage(), ExtractSessionUsage(log)) {
		t.Fatalf("at completion the reader diverged from ExtractSessionUsage over the same bytes")
	}
}

// TestUsageReaderAbsentFile: refresh on a missing or later-removed log
// is a quiet no-op that keeps the counters of previous refreshes.
func TestUsageReaderAbsentFile(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "issue-809-20261214-170000.log")
	if err := os.WriteFile(log, []byte(consumeFrame(`{"input":10,"output":4}`)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := NewUsageReader(log)
	r.Refresh()
	absent := NewUsageReader(filepath.Join(dir, "issue-812-20261214-180000.log"))
	absent.Refresh()
	if got := absent.usage(); got.TokensIn != nil || got.TokensOut != nil {
		t.Errorf("absent log must degrade to zero usage, got %s", consumeUsageString(got))
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	r.Refresh()
	if !consumeUsageEq(r.usage(), SessionUsage{TokensIn: ptr64(10), TokensOut: ptr64(4)}) {
		t.Errorf("removed log must keep previously counted totals, got %s", consumeUsageString(r.usage()))
	}
}

// TestUsageReaderNilRefresh covers the guard the ReadCostRecords style
// keeps: a nil reader is a no-op, not a panic.
func TestUsageReaderNilRefresh(t *testing.T) {
	var r *UsageReader
	r.Refresh()
	if got := r.usage(); got.TokensIn != nil || got.TokensOut != nil {
		t.Errorf("nil reader must degrade to zero usage, got %s", consumeUsageString(got))
	}
}

// TestUsageReaderTruncationRestart: a truncated or rotated log
// restarts the read AND the fold, so the reader's state always equals
// ExtractSessionUsage over the file's current bytes — the invariant
// the session-end record is computed under.
func TestUsageReaderTruncationRestart(t *testing.T) {
	log := filepath.Join(t.TempDir(), "issue-809-20261214-170000.log")
	if err := os.WriteFile(log, []byte(consumeFrame(`{"input":120,"output":45}`)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := NewUsageReader(log)
	r.Refresh()

	rewritten := consumeFrame(`{"input":7,"output":3}`) + "\n"
	if err := os.WriteFile(log, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}
	r.Refresh()
	if !consumeUsageEq(r.usage(), SessionUsage{TokensIn: ptr64(7), TokensOut: ptr64(3)}) {
		t.Fatalf("after truncation usage = %s, want in=7 out=3", consumeUsageString(r.usage()))
	}
	if r.offset != int64(len(rewritten)) {
		t.Fatalf("after truncation offset = %d, want %d", r.offset, len(rewritten))
	}
	if !consumeUsageEq(r.usage(), ExtractSessionUsage(log)) {
		t.Fatalf("after truncation the reader diverged from ExtractSessionUsage over the same bytes")
	}

	if err := appendFile(log, consumeFrame(`{"input":5,"output":2}`)+"\n"); err != nil {
		t.Fatal(err)
	}
	r.Refresh()
	if !consumeUsageEq(r.usage(), ExtractSessionUsage(log)) {
		t.Fatalf("after post-truncation appends the reader diverged from ExtractSessionUsage")
	}
}

// TestUsageFoldLockedShapes walks the same locked shapes the
// ExtractSessionUsage table in run_test.go walks, through the
// incremental reader, and cross-checks every case against
// ExtractSessionUsage over the same bytes.
func TestUsageFoldLockedShapes(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantIn  *int64
		wantOut *int64
	}{
		{"part shape 2.4.1", consumeFrame(`{"input":120,"output":45}`) + "\n", ptr64(120), ptr64(45)},
		{"top-level shape older", `{"type":"step_finish","tokens":{"input":100,"output":50}}` + "\n", ptr64(100), ptr64(50)},
		{"part wins over top, never both", `{"type":"step_finish","part":{"tokens":{"input":10,"output":5}},"tokens":{"input":999,"output":999}}` + "\n", ptr64(10), ptr64(5)},
		{"total-only counts as input", consumeFrame(`{"total":75}`) + "\n", ptr64(75), nil},
		{"zeros stay unknown", consumeFrame(`{"input":0,"output":0}`) + "\n", nil, nil},
		{"no usage object", `{"type":"step_finish"}` + "\n", nil, nil},
		{"cost alone is no usage", `{"type":"step_finish","part":{"reason":"stop","cost":999,"tokens":{}}}` + "\n", nil, nil},
		{"other events and junk ignored", "opencode: banner\n" + `{"type":"step_start"}` + "\n" + consumeFrame(`{"input":5,"output":2}`) + "\ntruncated {", ptr64(5), ptr64(2)},
		{"sums across steps", consumeFrame(`{"input":15,"output":7}`) + "\n" + consumeFrame(`{"input":20,"output":30}`) + "\n", ptr64(35), ptr64(37)},
		{"empty file", "", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Whole-log refresh: one write, one reader pass.
			log := filepath.Join(t.TempDir(), "issue-809-20261214-170000.log")
			if err := os.WriteFile(log, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			r := NewUsageReader(log)
			r.Refresh()
			if !consumeUsageEq(r.usage(), SessionUsage{TokensIn: tt.wantIn, TokensOut: tt.wantOut}) {
				t.Errorf("reader usage = %s, want in=%s out=%s", consumeUsageString(r.usage()),
					consumeUsageString(SessionUsage{TokensIn: tt.wantIn}), consumeUsageString(SessionUsage{TokensOut: tt.wantOut}))
			}
			if !consumeUsageEq(r.usage(), ExtractSessionUsage(log)) {
				t.Errorf("reader diverged from ExtractSessionUsage over the same bytes")
			}

			// Same content appended across two refreshes at a line
			// boundary: the fold must reach the identical total.
			log2 := filepath.Join(t.TempDir(), "issue-809-20261214-170001.log")
			split := strings.LastIndex(tt.content, "\n")
			if split < 0 {
				split = len(tt.content)
			}
			if err := os.WriteFile(log2, []byte(tt.content[:split]), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := appendFile(log2, tt.content[split:]); err != nil {
				t.Fatal(err)
			}
			r2 := NewUsageReader(log2)
			r2.Refresh()
			r2.Refresh()
			if !consumeUsageEq(r2.usage(), SessionUsage{TokensIn: tt.wantIn, TokensOut: tt.wantOut}) {
				t.Errorf("incremental usage = %s, want in=%s out=%s", consumeUsageString(r2.usage()),
					consumeUsageString(SessionUsage{TokensIn: tt.wantIn}), consumeUsageString(SessionUsage{TokensOut: tt.wantOut}))
			}
		})
	}
}

// TestUsageReaderMatchesExtractSessionUsage: a deterministic mixed
// append sequence — part-shaped, top-level, total-only, zero-shaped,
// junk banners, cost-carrying frames — keeps the reader equal to
// ExtractSessionUsage over the file's current bytes after every
// refresh. This is the "same rules" contract checked empirically.
func TestUsageReaderMatchesExtractSessionUsage(t *testing.T) {
	log := filepath.Join(t.TempDir(), "issue-809-20261214-170000.log")
	chunks := []string{
		"opencode: banner\n",
		consumeFrame(`{"input":120,"output":45}`) + "\n",
		`{"type":"step_start"}` + "\n",
		`{"type":"step_finish","tokens":{"input":100,"output":50}}` + "\n",
		`{"type":"step_finish","part":{"reason":"tool-calls","cost":0.042,"tokens":{"input":9000,"output":800,"reasoning":200}}}` + "\n",
		consumeFrame(`{"total":1200}`) + "\n",
		consumeFrame(`{"input":0,"output":0}`) + "\n",
		`{"type":"step_finish","part":{"reason":"stop","cost":999}}` + "\n",
		"truncated { not json\n",
		consumeFrame(`{"input":7,"output":3}`) + "\n",
	}
	r := NewUsageReader(log)
	for i, chunk := range chunks {
		if err := appendFile(log, chunk); err != nil {
			t.Fatal(err)
		}
		r.Refresh()
		if !consumeUsageEq(r.usage(), ExtractSessionUsage(log)) {
			t.Fatalf("after chunk %d the reader (%s) diverged from ExtractSessionUsage over the same bytes",
				i+1, consumeUsageString(r.usage()))
		}
	}
}

// TestUsageReaderUnterminatedTail pins the one place the reader may
// legitimately lag ExtractSessionUsage: torn-tail protection keeps a
// complete-but-unterminated final line pending until the writer
// finishes it, and the reconciliation classification for that lag is
// explainable — record ahead, final step not yet flushed.
func TestUsageReaderUnterminatedTail(t *testing.T) {
	log := filepath.Join(t.TempDir(), "issue-809-20261214-170000.log")
	line := consumeFrame(`{"input":100,"output":50}`)
	if err := os.WriteFile(log, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	r := NewUsageReader(log)
	r.Refresh()
	if !consumeUsageEq(r.usage(), SessionUsage{}) {
		t.Fatalf("unterminated final line must stay pending, got %s", consumeUsageString(r.usage()))
	}
	// The record side (ExtractSessionUsage over the current bytes)
	// leads: exactly the explainable asymmetry.
	rec := costRecord{Kind: "pr", TokensIn: ptr64(100), TokensOut: ptr64(50)}
	if got := reconcileUsage(r.usage(), rec); !got.Explainable || got.Match {
		t.Fatalf("unterminated-tail lag must reconcile as explainable, got %+v", got)
	}
	if err := appendFile(log, "\n"); err != nil {
		t.Fatal(err)
	}
	r.Refresh()
	if !consumeUsageEq(r.usage(), SessionUsage{TokensIn: ptr64(100), TokensOut: ptr64(50)}) {
		t.Fatalf("completed line must fold, got %s", consumeUsageString(r.usage()))
	}
	if got := reconcileUsage(r.usage(), rec); !got.Match {
		t.Fatalf("reconciliation with the record must match after the line completes, got %+v", got)
	}
}

// TestReconcileUsage walks the classification cases: match (equal or
// both null), explainable (record ahead — final step not yet
// flushed), divergence (reader ahead), with divergence outranking
// explainability across axes.
func TestReconcileUsage(t *testing.T) {
	tests := []struct {
		name        string
		liveIn      *int64
		liveOut     *int64
		recIn       *int64
		recOut      *int64
		wantMatch   bool
		wantExplain bool
	}{
		{"both null", nil, nil, nil, nil, true, false},
		{"equal non-nil", ptr64(120), ptr64(45), ptr64(120), ptr64(45), true, false},
		{"reader ahead by value", ptr64(130), ptr64(45), ptr64(120), ptr64(45), false, false},
		{"reader ahead by axis", ptr64(120), ptr64(45), nil, ptr64(45), false, false},
		{"reader ahead, record empty", ptr64(120), nil, nil, nil, false, false},
		{"record ahead by value", ptr64(120), ptr64(45), ptr64(140), ptr64(45), false, true},
		{"record ahead by axis", ptr64(120), nil, ptr64(120), ptr64(45), false, true},
		{"record ahead, reader empty", nil, nil, ptr64(120), ptr64(45), false, true},
		{"mixed: divergence masks explainable", ptr64(200), nil, ptr64(140), ptr64(60), false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := reconcileUsage(SessionUsage{TokensIn: tt.liveIn, TokensOut: tt.liveOut},
				costRecord{TokensIn: tt.recIn, TokensOut: tt.recOut})
			if got.Match != tt.wantMatch || got.Explainable != tt.wantExplain {
				t.Fatalf("reconcile = %+v, want match=%t explainable=%t (note %q)", got, tt.wantMatch, tt.wantExplain, got.Note)
			}
			if got.Match && got.Note != usageNoteMatch {
				t.Errorf("match note = %q, want %q", got.Note, usageNoteMatch)
			}
			if got.Explainable && got.Note != usageNoteUnflush {
				t.Errorf("explainable note = %q, want %q", got.Note, usageNoteUnflush)
			}
			if !got.Match && !got.Explainable && got.Note != usageNoteDiverge {
				t.Errorf("divergence note = %q, want %q", got.Note, usageNoteDiverge)
			}
		})
	}
}

// TestUsageReaderReconciliationEndToEnd runs the reconciliation
// property against a fixture log dir laid out like the host queue:
// the reader tails issue-809-…log, the run's own code path
// (ExtractSessionUsage + appendCost) writes the costs.jsonl record,
// and the classification moves from explainable — the record computed
// after the final frame the reader has not yet seen — to match once
// the reader catches up.
func TestUsageReaderReconciliationEndToEnd(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "issue-809-20261214-170000.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   dir,
		UnitDir:  filepath.Join(dir, "units"),
		CostFile: filepath.Join(dir, "costs.jsonl"),
	}

	// Session body, tailed incrementally as the writer appends.
	for _, chunk := range []string{
		consumeFrame(`{"input":9000,"output":800,"reasoning":200}`) + "\n",
		consumeFrame(`{"input":400,"output":120}`) + "\n",
	} {
		if err := appendFile(log, chunk); err != nil {
			t.Fatal(err)
		}
	}
	r := NewUsageReader(log)
	r.Refresh()
	if !consumeUsageEq(r.usage(), ExtractSessionUsage(log)) {
		t.Fatalf("mid-session tail diverged from ExtractSessionUsage over the same bytes")
	}

	// The final frame lands after the reader's last refresh; the run
	// computes the record from the full transcript and appends it.
	final := consumeFrame(`{"input":15,"output":7}`) + "\n"
	if err := appendFile(log, final); err != nil {
		t.Fatal(err)
	}
	u := ExtractSessionUsage(log)
	rec := costRecord{
		Time:      time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC).Format(time.RFC3339),
		Repo:      "mlhamel/factory",
		Issue:     "809",
		Kind:      "pr",
		TokensIn:  u.TokensIn,
		TokensOut: u.TokensOut,
		DurationS: 90,
		Outcome:   "done",
	}
	if err := appendCost(e, rec); err != nil {
		t.Fatal(err)
	}
	if got := reconcileUsage(r.usage(), rec); !got.Explainable {
		t.Fatalf("before the catch-up refresh the record must be ahead (final step not yet flushed), got %+v with reader %s",
			got, consumeUsageString(r.usage()))
	}
	// The catch-up refresh closes the gap: equal, on the reader and on
	// the record re-read back from costs.jsonl.
	r.Refresh()
	if !consumeUsageEq(r.usage(), u) {
		t.Fatalf("catch-up tail = %s, want the record's %s", consumeUsageString(r.usage()), consumeUsageString(u))
	}
	recs := ReadCostRecords(e)
	if len(recs) != 1 {
		t.Fatalf("costs.jsonl carries %d records, want 1", len(recs))
	}
	if got := reconcileUsage(r.usage(), recs[0]); !got.Match {
		t.Fatalf("end-of-session total must match the written record, got %+v (reader %s, record in=%s out=%s)",
			got, consumeUsageString(r.usage()), consumeUsageString(SessionUsage{TokensIn: recs[0].TokensIn}),
			consumeUsageString(SessionUsage{TokensOut: recs[0].TokensOut}))
	}
	// The record wrote no model, so no model is reported — never invented.
	if m, ok := modelFromRecords(recs); ok {
		t.Errorf("modelFromRecords on a model-less record reported %q, want none", m)
	}
}

// TestUsageReaderHostLayout resolves the freshest session log from a
// fixture log dir arranged like the host queue — session logs winning
// over companion receipts — and checks elapsed against the start
// stamp the file name carries.
func TestUsageReaderHostLayout(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "issue-809-20261214-170000.log")
	review := filepath.Join(dir, "issue-809-20261214-170500-review.log")
	other := filepath.Join(dir, "issue-812-20261214-180000.log")
	for _, f := range []string{session, review, other} {
		if err := os.WriteFile(f, []byte(consumeFrame(`{"input":10,"output":4}`)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	orig := StampZone
	defer func() { StampZone = orig }()
	StampZone = func() *time.Location { return time.UTC }

	// Per-issue resolution: the session log wins over its own
	// later-timed companion receipt (-review), config.PickNewestLog's locked
	// preference.
	perIssue, err := filepath.Glob(filepath.Join(dir, "issue-809-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if resolved := config.PickNewestLog(perIssue); resolved != session {
		t.Fatalf("config.PickNewestLog picked %q, want the session log %q over the later companion receipt", resolved, session)
	}
	// Across issues the newest session log wins overall — the 812 log
	// (no receipt suffix, later stamp) outranks the 809 pair.
	all, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if resolved := config.PickNewestLog(all); resolved != other {
		t.Fatalf("config.PickNewestLog picked %q, want the newest session log %q", resolved, other)
	}

	r := NewUsageReader(session)
	start, err := time.ParseInLocation("20060102-150405", config.LogStamp(session), StampZone)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := r.elapsed(start.Add(5 * time.Minute)); !ok || d != 5*time.Minute {
		t.Fatalf("elapsed at start+5m = (%v, %t), want (5m, true)", d, ok)
	}
	if _, ok := r.elapsed(start.Add(-time.Second)); ok {
		t.Errorf("elapsed before the start must degrade to unknown, got known")
	}
	// The review receipt carries its own stamp — config.LogStamp strips the
	// receipt suffix, not the receipt's own time — so its elapsed runs
	// from that stamp.
	if stamp := config.LogStamp(review); stamp != "20261214-170500" {
		t.Errorf("config.LogStamp on the review receipt = %q, want its own stamp 20261214-170500", stamp)
	}
	rvStart, err := time.ParseInLocation("20060102-150405", config.LogStamp(review), StampZone)
	if err != nil {
		t.Fatal(err)
	}
	rv := NewUsageReader(review)
	if d, ok := rv.elapsed(rvStart.Add(2 * time.Minute)); !ok || d != 2*time.Minute {
		t.Fatalf("review receipt elapsed = (%v, %t), want (2m, true)", d, ok)
	}
	if _, ok := NewUsageReader(filepath.Join(dir, "junk-20261214.log")).elapsed(start); ok {
		t.Errorf("a name without a usable stamp must degrade to elapsed unknown")
	}
}

// TestModelFromRecords: the model comes from the queue run state —
// the newest model-bearing record wins — and stays unknown when no
// record carries one.
func TestModelFromRecords(t *testing.T) {
	if m, ok := modelFromRecords(nil); ok {
		t.Errorf("no records reported model %q, want unknown", m)
	}
	recs := []costRecord{{Issue: "1"}, {Issue: "2", Model: ""}}
	if m, ok := modelFromRecords(recs); ok {
		t.Errorf("model-less records reported model %q, want unknown", m)
	}
	recs = []costRecord{{Issue: "1", Model: "glm-5.3-flash"}, {Issue: "2"}, {Issue: "3", Model: "glm-4.7-air"}}
	if m, ok := modelFromRecords(recs); !ok || m != "glm-4.7-air" {
		t.Errorf("modelFromRecords = (%q, %t), want (glm-4.7-air, true) — append order is chronological", m, ok)
	}
}

// ptr64 returns a pointer to n, the optional-token-count literal
// helper the reader tests share.
func ptr64(n int64) *int64 { return &n }
