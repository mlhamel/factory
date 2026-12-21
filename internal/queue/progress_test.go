package queue

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProgressSegmentCheckboxFallbackAndNA(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()
	writeStubData(t, data, "body-70", "- [x] plan it\n- [x] ship it\n- [ ] verify it\n- [x] document it\n")
	writeStubData(t, data, "body-71", "plain prose — no acceptance criteria here\n")
	writeStubData(t, data, "body-72", "- [ ] only an open box\n")
	e := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}

	// The stamp is written in local wall-clock time, so now must live in
	// the same zone for the rendered duration to match the wall-clock
	// gap on any host, however time.Local is set here.
	orig := statusNow
	statusNow = func() time.Time { return time.Date(2026, 12, 4, 8, 40, 0, 0, time.Local) }
	defer func() { statusNow = orig }()
	writeLogFile(t, logDir, "issue-71-20261204-080000.log", time.Date(2026, 12, 4, 8, 40, 0, 0, time.UTC))

	if got := progressSegment(e, "mlhamel/factory", "70", "working"); got != "75% (3/4 criteria)" {
		t.Errorf("checked boxes: %q", got)
	}

	if got := progressSegment(e, "mlhamel/factory", "71", "working"); got != "session for 40 min" {
		t.Errorf("checkbox-free live claim: %q", got)
	}
	if got := progressSegment(e, "mlhamel/factory", "71", "done"); got != "n/a" {
		t.Errorf("non-working without boxes must be n/a, got %q", got)
	}
	if got := progressSegment(e, "mlhamel/factory", "72", "working"); got != "0% (0/1 criteria)" {
		t.Errorf("zero checked boxes with a total: %q", got)
	}

	noLog := &Env{Repo: "mlhamel/factory", LogDir: filepath.Join(logDir, "empty"), TokenBin: tokenPath, Labels: defaultLabels}
	if got := progressSegment(noLog, "mlhamel/factory", "71", "working"); got != "n/a" {
		t.Errorf("no boxes and no log: %q", got)
	}
}

func TestSessionRuntimeSegmentNonUTCLocalZone(t *testing.T) {
	// Issue #415: the stamp is a local wall clock, the reader once
	// parsed it as UTC, so on a local-UTC-minus-5 host a 44-minute
	// session rendered as "session for 344 min". Exercise a zone five
	// hours behind UTC explicitly so the symptom reproduces on any
	// host: stamp and now agree on the zone, the duration is the
	// wall-clock gap, not gap plus zone offset.
	zone := time.FixedZone("utc-5", -5*60*60)
	orig := stampZone
	defer func() { stampZone = orig }()
	logDir := t.TempDir()
	writeLogFile(t, logDir, "issue-73-20261204-080000.log", time.Date(2026, 12, 4, 8, 44, 0, 0, zone))

	e := &Env{LogDir: logDir}

	stampZone = zone
	now := time.Date(2026, 12, 4, 8, 44, 0, 0, zone)
	if got := sessionRuntimeSegment(e, "73", now); got != "session for 44 min" {
		t.Errorf("stamp and now in a %v zone: %q, want session for 44 min", zone, got)
	}

	ahead := time.FixedZone("utc+7", 7*60*60)
	stampZone = ahead
	now = time.Date(2026, 12, 4, 9, 14, 0, 0, ahead)
	if got := sessionRuntimeSegment(e, "73", now); got != "session for 74 min" {
		t.Errorf("stamp and now in a %v zone: %q, want session for 74 min", ahead, got)
	}
}

func TestProgressTextEstimateLadder(t *testing.T) {
	logDir := t.TempDir()
	now := time.Date(2026, 12, 4, 8, 40, 0, 0, time.Local)
	orig := statusNow
	statusNow = func() time.Time { return now }
	defer func() { statusNow = orig }()

	liveLog := writeLogFile(t, logDir, "issue-60-20261204-080000.log", now.Add(-2*time.Minute))
	// 3 of 10 done plus 2 started — a ~30% point estimate centered on
	// the ~40% milestone, stamped three minutes ago. The interval is
	// the neutral half (10) inflated by the plan stamp's staleness
	// (3 of the 15 quiet minutes → ·1.06 → 10.6): 40 ± 10.6 → ~29–51%.
	appendTodowriteAt(t, liveLog, now.Add(-3*time.Minute), plan(3, 2, "ship", 10))
	writeLogFile(t, logDir, "issue-61-20261204-070000.log", now.Add(-30*time.Minute))
	_ = writeLogFile(t, logDir, "issue-62-20261204-070000.log", now.Add(-time.Minute))
	_ = writeLogFile(t, logDir, "issue-62-20261204-082000.log", now.Add(-time.Minute))
	garbageLog := writeLogFile(t, logDir, "issue-63-20261204-081000.log", now.Add(-time.Minute))
	if err := os.WriteFile(garbageLog, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := func() *Env {
		return &Env{Repo: "mlhamel/factory", LogDir: logDir, Labels: defaultLabels}
	}

	if got, want := progressText(env(), "60", "working", 3, 4, true),
		"~29–51% · ETA — (no comparable history) · confidence high · 75% (3/4 criteria)"; got != want {
		t.Errorf("live estimate + boxes: want %q, got %q", want, got)
	}
	if got, want := progressText(env(), "60", "working", 0, 0, false),
		"~29–51% · ETA — (no comparable history) · confidence high"; got != want {
		t.Errorf("live estimate beats session runtime: want %q, got %q", want, got)
	}
	if got, want := progressText(env(), "60", "done", 3, 4, true), "75% (3/4 criteria)"; got != want {
		t.Errorf("estimate only renders while working: want %q, got %q", want, got)
	}
	if got, want := progressText(env(), "61", "working", 3, 4, true), "75% (3/4 criteria)"; got != want {
		t.Errorf("quiet log falls back to boxes: want %q, got %q", want, got)
	}
	if got, want := progressText(env(), "61", "working", 0, 0, false), "session for 100 min"; got != want {
		t.Errorf("quiet log falls back to session runtime: want %q, got %q", want, got)
	}
	if got, want := progressText(env(), "62", "working", 0, 0, false), "session for 20 min"; got != want {
		t.Errorf("previous session's estimate never consulted: want %q, got %q", want, got)
	}
	if got, want := progressText(env(), "63", "working", 3, 4, true), "75% (3/4 criteria)"; got != want {
		t.Errorf("garbage log falls back to boxes: want %q, got %q", want, got)
	}
}

func TestEstimateCalibratedRendering(t *testing.T) {
	// The calibrated triplet: range, ETA window, confidence — the
	// numbers surface, not a single precise-looking point when the
	// model carries an interval.
	if got, want := estimateRangeSegment(stepEstimate{Low: 55, High: 75}), "~55–75%"; got != want {
		t.Errorf("interval: %q, want %q", got, want)
	}
	if got, want := estimateCalibratedSegment(stepEstimate{Low: 55, High: 75, EtaLow: 480, EtaHigh: 1080, Confidence: "medium"}),
		"~55–75% · ETA 8–18 min · confidence medium"; got != want {
		t.Errorf("triplet: %q, want %q", got, want)
	}

	// A collapsed interval is one point; the dash would invent spread.
	if got, want := estimateRangeSegment(stepEstimate{Low: 40, High: 40}), "~40%"; got != want {
		t.Errorf("collapsed interval: %q, want %q", got, want)
	}

	// No comparable history behind the ETA read: the window says so
	// instead of borrowing the interval's numbers.
	if got, want := estimateCalibratedSegment(stepEstimate{Low: 55, High: 75, Confidence: "medium"}),
		"~55–75% · ETA — (no comparable history) · confidence medium"; got != want {
		t.Errorf("no ETA basis: %q, want %q", got, want)
	}

	// The ETA range floors the low end and ceils the high end, so
	// rounding never promises less than the model did; past 90
	// minutes the window switches to hours.
	if got, want := estimateEtaRange(480, 1080), "8–18 min"; got != want {
		t.Errorf("minute window: %q, want %q", got, want)
	}
	if got, want := estimateEtaRange(125, 3660), "2–61 min"; got != want {
		t.Errorf("floor/ceil: %q, want %q", got, want)
	}
	if got, want := estimateEtaRange(5401, 7260), "2–3 h"; got != want {
		t.Errorf("hour window: %q, want %q", got, want)
	}

	// The tail composer splices the step label and the read's age
	// after the triplet; a zero stamp carries no updated clause.
	now := time.Date(2026, 12, 4, 8, 40, 0, 0, time.Local)
	full := estimateCalibratedTailSegment(stepEstimate{
		Low: 55, High: 75, EtaLow: 480, EtaHigh: 1080, Confidence: "medium",
		Step: "6/20 — implement",
	}, now.Add(-2*time.Minute), now)
	if want := "~55–75% · ETA 8–18 min · confidence medium · 6/20 — implement · updated 2m ago"; full != want {
		t.Errorf("tail: %q, want %q", full, want)
	}
	if got, want := estimateCalibratedTailSegment(stepEstimate{Low: 30, High: 30, Confidence: "low"}, time.Time{}, now),
		"~30% · ETA — (no comparable history) · confidence low"; got != want {
		t.Errorf("collapsed tail, no stamp: %q, want %q", got, want)
	}
}

func TestLinkedIssueProgressClosesBody(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	writeStubData(t, data, "body-42", "- [x] a\n- [x] b\n- [x] c\n- [ ] d\n")
	e := &Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels}

	closes := GhQuery(e, "pr", "view", "99", "--repo", e.Repo, "--json", "body", "--jq", jqClosesIssue)
	if closes != "42" {
		t.Fatalf("jqClosesIssue = %q, want 42 from the default stub body", closes)
	}
	if got := linkedIssueProgress(e, "mlhamel/factory", 99); got != "75% (3/4 criteria)" {
		t.Errorf("linked issue progress: %q", got)
	}
}
