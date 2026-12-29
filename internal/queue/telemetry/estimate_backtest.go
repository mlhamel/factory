package telemetry

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// estimate_backtest.go is the progress estimator's backtest harness
// (issue #987, parent #983): it replays historical session logs at
// sampled timestamps, runs the estimator both as the legacy fixed
// blend (estimateFromTodos) and as the calibrated core (estimateFromState
// with point-in-time cost history), and scores the predictions against
// the actual outcome recorded in costs.jsonl — the paired session's
// wall duration — as point error, range error and interval coverage
// for progress percent and ETA seconds.
//
// Reproducibility contract: every timestamp in the scoring path comes
// from the inputs themselves (log event stamps, cost record stamps);
// there is no clock.Now() and no mtime read, so the same log+cost
// corpus always renders the same report. Sampling is stable: one
// sample per todowrite plan event plus fixed 25/50/75% fractions of
// the session span, always in that recorded order.
//
// Replay never goes through ReadEstimate: its global cache and the
// mtime-vs-now freshness gate belong to the live watch. Each sample's
// fold state is rebuilt through scanTrackerEvents over a truncated
// copy of the log — every complete line up to the newest todowrite
// event at-or-before the sample stamp, plan or signal-clearing alike —
// so the live folding code runs verbatim with no global state touched.
// The model's Milestones input stays zero: those anchors arrive from
// callers watching sources outside the log+cost corpus, so the report
// scores exactly what log+cost data can feed.
//
// The harness is evidence tooling only: it writes nothing into the
// queue state, gates nothing, and stays advisory like the estimate
// itself. The legacy blend predicts a bare percent — no interval or
// ETA surface — so range and coverage are reported for the calibrated
// model only and marked n/a for the fixed blend.

// estimateBacktestInput selects the replay corpus: the queue's session
// logs plus the finished-pass records, the two files the estimate is
// live-fed from.
type estimateBacktestInput struct {
	LogDir   string
	CostFile string
	Repo     string // empty = accept every repo in the cost log
}

// estimateBacktestSample is one replayed scoring point: the clock
// truth at At and the two models' predictions on the state folded up
// to that point.
type estimateBacktestSample struct {
	Kind       string // "plan" (a todowrite milestone) or "fraction NN%"
	Plans      int    // plan events folded into the state
	At         time.Time
	ActualPct  float64 // linear clock progress from the paired duration
	RemainingS float64 // paired finish minus At
	LegacyOK   bool
	LegacyPct  int
	CalibOK    bool
	CalibPct   int
	CalibLow   int
	CalibHigh  int
	EtaLow     float64
	EtaHigh    float64
	HistN      int // comparable durations visible at At
}

// estimateBacktestSession is a paired log + pass record with the
// samples replayed from it.
type estimateBacktestSession struct {
	LogName   string
	Repo      string
	Issue     string
	Outcome   string
	Model     string
	Start     time.Time
	Finish    time.Time
	DurationS float64
	Samples   []estimateBacktestSample
}

// estimateBacktestStats aggregates one model's score. Progress metrics
// run over every scored sample; ETA metrics over the samples where the
// calibrated model produced an interval (comparable history present).
type estimateBacktestStats struct {
	N            int
	PointMAE     float64 // percent points
	PointMax     float64
	HasRange     bool // legacy blend has no interval surface
	Coverage     float64
	RangeMean    float64 // mean interval width, percent points
	EtaN         int
	EtaMAE       float64 // seconds, at the interval midpoint
	EtaMax       float64
	EtaCoverage  float64
	EtaRangeMean float64 // seconds
}

// estimateBacktestReport is the harness output: the recorded inputs,
// the paired sessions with their samples, the skip notes, and the two
// models' aggregates.
type estimateBacktestReport struct {
	Input           estimateBacktestInput
	Logs            int
	Paired          int
	Notes           []string
	Sessions        []estimateBacktestSession
	PlanSamples     int
	FractionSamples int
	Legacy          estimateBacktestStats
	Calib           estimateBacktestStats
}

// estimateBacktestFractions is the fixed non-event sampling grid.
var estimateBacktestFractions = []float64{0.25, 0.5, 0.75}

// estimateBacktestFromEnv runs the harness against an Env's live
// corpus: the session logs in e.LogDir and the finished passes in
// e.CostFile.
func estimateBacktestFromEnv(e *Env, repo string) (estimateBacktestReport, error) {
	if e == nil {
		return estimateBacktestReport{}, fmt.Errorf("estimate backtest: nil queue env")
	}
	return estimateBacktest(estimateBacktestInput{
		LogDir:   e.LogDir,
		CostFile: e.CostFile,
		Repo:     repo,
	})
}

// estimateBacktest pairs every session log with its pass record and
// scores the replay. Logs with no pairing pass record land in Notes,
// not in the score.
func estimateBacktest(in estimateBacktestInput) (estimateBacktestReport, error) {
	if in.LogDir == "" || in.CostFile == "" {
		return estimateBacktestReport{}, fmt.Errorf("estimate backtest: log dir and cost file are both required")
	}
	if fi, err := os.Stat(in.LogDir); err != nil || !fi.IsDir() {
		return estimateBacktestReport{}, fmt.Errorf("estimate backtest: bad log dir %s", in.LogDir)
	}
	rows, err := estimateBacktestCostRows(in.CostFile)
	if err != nil {
		return estimateBacktestReport{}, err
	}

	names, err := filepath.Glob(filepath.Join(in.LogDir, "issue-*.log"))
	if err != nil {
		return estimateBacktestReport{}, err
	}
	sort.Strings(names)

	// Read each log once; the walk yields the todowrite events with
	// their truncation offsets and the newest event stamp (the pairing
	// anchor). Unreadable or eventless logs degrade to notes.
	type logScan struct {
		name   string
		buf    []byte
		events []estimateBacktestEvent
		lastTs time.Time
	}
	var scans []logScan
	report := estimateBacktestReport{Input: in}
	for _, name := range names {
		buf, err := os.ReadFile(name)
		if err != nil {
			report.Notes = estimateBacktestNote(report.Notes, filepath.Base(name)+": unreadable — "+err.Error())
			continue
		}
		events, lastTs := estimateBacktestLogEvents(buf)
		if lastTs.IsZero() {
			report.Notes = estimateBacktestNote(report.Notes, filepath.Base(name)+": no readable events")
			continue
		}
		scans = append(scans, logScan{name: filepath.Base(name), buf: buf, events: events, lastTs: lastTs})
	}
	report.Logs = len(names)

	// Pair oldest-first: each log takes the unused pass record with the
	// smallest finish at-or-after its newest event. Drains are
	// chronological, so this assigns each log its own pass.
	sort.SliceStable(scans, func(i, j int) bool {
		if !scans[i].lastTs.Equal(scans[j].lastTs) {
			return scans[i].lastTs.Before(scans[j].lastTs)
		}
		return scans[i].name < scans[j].name
	})
	var candidates []estimateBacktestCostRow
	for _, row := range rows {
		if in.Repo != "" && row.rec.Repo != in.Repo {
			continue
		}
		if row.rec.Kind == "pass" && row.rec.DurationS > 0 {
			candidates = append(candidates, row)
		}
	}
	claim := make(map[int]bool, len(candidates))

	tmpDir, err := os.MkdirTemp("", "estimate-backtest-*")
	if err != nil {
		return estimateBacktestReport{}, err
	}
	defer os.RemoveAll(tmpDir)

	for _, scan := range scans {
		idx, paired := estimateBacktestPair(scan.lastTs, claim, candidates)
		if !paired {
			report.Notes = estimateBacktestNote(report.Notes,
				scan.name+": no unclaimed pass record at-or-after "+scan.lastTs.UTC().Format(time.RFC3339))
			continue
		}
		claim[idx] = true
		row := candidates[idx]
		sess := estimateBacktestSession{
			LogName:   scan.name,
			Repo:      row.rec.Repo,
			Issue:     row.rec.Issue,
			Outcome:   row.rec.Outcome,
			Model:     row.rec.Model,
			Finish:    row.finish,
			DurationS: row.rec.DurationS,
			Start:     row.finish.Add(-time.Duration(row.rec.DurationS * float64(time.Second))),
		}
		sessSamples, sessNotes := estimateBacktestReplaySession(sess, scan.buf, scan.events, rows, tmpDir)
		sess.Samples = sessSamples
		// Route replay notes through the capped helper too: the report's
		// flood guard is global, not per session.
		for _, note := range sessNotes {
			report.Notes = estimateBacktestNote(report.Notes, note)
		}
		report.Sessions = append(report.Sessions, sess)
	}
	sort.SliceStable(report.Sessions, func(i, j int) bool { return report.Sessions[i].LogName < report.Sessions[j].LogName })

	var all [][]estimateBacktestSample
	for _, sess := range report.Sessions {
		for _, s := range sess.Samples {
			if s.Kind == "plan" {
				report.PlanSamples++
			} else {
				report.FractionSamples++
			}
		}
		all = append(all, sess.Samples)
	}
	report.Paired = len(report.Sessions)
	report.Legacy, report.Calib = estimateBacktestAggregates(all)
	return report, nil
}

// estimateBacktestEvent is one todowrite invocation inside a log: its
// stamp, the byte offset just past its line — the truncation point a
// per-sample replay folds through — and the plan snapshot it carried,
// nil when the invocation cleared the signal (a plan event is an event
// with a snapshot; every event, cleared or not, moves fold state).
type estimateBacktestEvent struct {
	ts    time.Time
	end   int64
	todos []trackerTodo
}

// estimateBacktestLogEvents walks whole log lines once, collecting the
// todowrite events plus the newest event stamp of any kind (the pairing
// anchor). It mirrors scanTrackerEvents' torn-tail discipline: an
// unterminated last line is not consumed, so replay folds exactly the
// bytes the live scan would.
func estimateBacktestLogEvents(buf []byte) (events []estimateBacktestEvent, lastTs time.Time) {
	r := bufio.NewReader(strings.NewReader(string(buf)))
	var offset int64
	for {
		line, rerr := r.ReadBytes('\n')
		if rerr != nil {
			break // torn tail or read failure: not consumed
		}
		offset += int64(len(line))
		if ev := parseToolUseLine(line); ev != nil {
			ts := EventTime(ev)
			if ts.After(lastTs) {
				lastTs = ts
			}
			events = append(events, estimateBacktestEvent{ts: ts, end: offset, todos: parseTrackerTodos(ev.Part.State.Input)})
			continue
		}
		var ev LogEvent
		if json.Unmarshal(line, &ev) == nil {
			if ts := EventTime(&ev); ts.After(lastTs) {
				lastTs = ts
			}
		}
	}
	return events, lastTs
}

// estimateBacktestCostRows parses the cost log with the live reader
// (ReadCostRecords protocol: skip torn and garbage lines) and pre-parses
// the finish stamps the replay and the history cut-offs need. A record
// with an unreadable stamp is not replayable and drops out.
func estimateBacktestCostRows(path string) ([]estimateBacktestCostRow, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("estimate backtest: bad cost file %s", path)
	}
	recs := ReadCostRecords(&Env{CostFile: path})
	rows := make([]estimateBacktestCostRow, 0, len(recs))
	for _, rec := range recs {
		finish, err := time.Parse(time.RFC3339, rec.Time)
		if err != nil {
			continue
		}
		rows = append(rows, estimateBacktestCostRow{rec: rec, finish: finish})
	}
	return rows, nil
}

type estimateBacktestCostRow struct {
	rec    costRecord
	finish time.Time
}

// estimateBacktestPair picks the unused candidate with the smallest
// finish at-or-after lastTs; earliest-fit assigns each log its own
// pass when an issue drained more than once.
func estimateBacktestPair(lastTs time.Time, claim map[int]bool, candidates []estimateBacktestCostRow) (int, bool) {
	best := -1
	for i, row := range candidates {
		if claim[i] {
			continue
		}
		if row.finish.Before(lastTs) {
			continue
		}
		if best < 0 || row.finish.Before(candidates[best].finish) {
			best = i
		}
	}
	if best < 0 {
		return best, false
	}
	return best, true
}

// estimateBacktestTarget is one sample: its stamp, the truncation
// point whose fold feeds the models, and how many plan events that
// fold consumed.
type estimateBacktestTarget struct {
	kind  string
	at    time.Time
	end   int64
	plans int
}

// estimateBacktestReplaySession builds and scores the sample grid for
// one paired session: every plan event, then the fixed fractions. Each
// sample's fold state is rebuilt through the live folding code on a
// truncated log copy; history is the cost log truncated to the sample
// stamp, so nothing after the sample leaks into the prediction.
func estimateBacktestReplaySession(sess estimateBacktestSession, buf []byte, events []estimateBacktestEvent, rows []estimateBacktestCostRow, tmpDir string) ([]estimateBacktestSample, []string) {
	notes := []string{}
	var targets []estimateBacktestTarget
	plans := 0
	for _, ev := range events {
		if ev.todos == nil {
			continue // a signal-clearing invocation is no milestone
		}
		if ev.ts.Before(sess.Start) {
			notes = estimateBacktestNote(notes, sess.LogName+": plan stamp before the paired start — skipped")
			continue
		}
		if ev.ts.After(sess.Finish) {
			notes = estimateBacktestNote(notes, sess.LogName+": plan stamp after the paired finish — skipped")
			continue
		}
		plans++
		targets = append(targets, estimateBacktestTarget{kind: "plan", at: ev.ts, end: ev.end, plans: plans})
	}
	for i, f := range estimateBacktestFractions {
		at := sess.Start.Add(time.Duration(f * sess.DurationS * float64(time.Second)))
		k := sort.Search(len(events), func(j int) bool { return events[j].ts.After(at) })
		end, sofar := int64(0), 0
		for _, ev := range events[:k] {
			if ev.todos != nil {
				sofar++
			}
			end = ev.end
		}
		targets = append(targets, estimateBacktestTarget{kind: fmt.Sprintf("fraction %d%%", int(estimateBacktestFractions[i]*100)), at: at, end: end, plans: sofar})
	}

	samples := []estimateBacktestSample{}
	for _, tg := range targets {
		state, err := estimateBacktestFold(buf, tg.end, tmpDir, fmt.Sprintf("%d-%s", tg.plans, strings.ReplaceAll(tg.kind, " ", "_")))
		if err != nil {
			notes = estimateBacktestNote(notes, sess.LogName+": replay fold failed — "+err.Error())
			continue
		}
		history := make([]costRecord, 0, len(rows))
		for _, row := range rows {
			if !row.finish.After(tg.at) {
				history = append(history, row.rec)
			}
		}
		sample := estimateBacktestSample{
			Kind:       tg.kind,
			Plans:      tg.plans,
			At:         tg.at,
			ActualPct:  100 * tg.at.Sub(sess.Start).Seconds() / sess.DurationS,
			RemainingS: sess.Finish.Sub(tg.at).Seconds(),
			HistN:      len(estimateComparableDurations(history, sess.Repo, sess.Issue)),
		}
		if est, ok := estimateFromTodos(state.todos); ok {
			sample.LegacyOK, sample.LegacyPct = true, est.Percent
		}
		if est, ok := estimateFromState(estimateModelInputs{
			Todos:   state.todos,
			Now:     tg.at,
			StepAt:  state.stepAt,
			Started: state.started,
			Churn:   state.churn,
			History: history,
			Repo:    sess.Repo,
			Issue:   sess.Issue,
		}); ok {
			sample.CalibOK = true
			sample.CalibPct = est.Percent
			sample.CalibLow = est.Low
			sample.CalibHigh = est.High
			sample.EtaLow = est.EtaLow
			sample.EtaHigh = est.EtaHigh
		}
		samples = append(samples, sample)
	}
	return samples, notes
}

// estimateBacktestFold replays the live fold over the first end bytes
// of the log: a temp copy truncated at a line boundary, scanned by
// scanTrackerEvents from a fresh entry — the state a live read would
// hold if the log ended right there. end 0 (no event yet) yields the
// zero state.
func estimateBacktestFold(buf []byte, end int64, tmpDir, name string) (estimateCacheEntry, error) {
	if end <= 0 || int64(len(buf)) < end {
		return estimateCacheEntry{}, nil
	}
	tmp := filepath.Join(tmpDir, name)
	if err := os.WriteFile(tmp, buf[:end], 0o644); err != nil {
		return estimateCacheEntry{}, err
	}
	return scanTrackerEvents(tmp, estimateCacheEntry{}), nil
}

// estimateBacktestNote appends a skip note, capped so a pathological
// corpus cannot flood the report.
func estimateBacktestNote(notes []string, msg string) []string {
	if len(notes) < 10 {
		return append(notes, msg)
	}
	return notes
}

// estimateBacktestAggregates scores both models over every session's
// samples. The legacy blend is scored on progress point error only —
// it has no interval or ETA surface. The calibrated model scores
// progress (point, mean interval width, coverage) and, where it
// produced an ETA — comparable history present — ETA point (interval
// midpoint), width and coverage against the actual remaining seconds.
func estimateBacktestAggregates(all [][]estimateBacktestSample) (estimateBacktestStats, estimateBacktestStats) {
	var legacy, calib estimateBacktestStats
	for _, samples := range all {
		for _, s := range samples {
			if s.LegacyOK {
				legacy.N++
				d := math.Abs(float64(s.LegacyPct) - s.ActualPct)
				legacy.PointMAE += d
				if d > legacy.PointMax {
					legacy.PointMax = d
				}
			}
			if !s.CalibOK {
				continue
			}
			calib.HasRange = true
			calib.N++
			d := math.Abs(float64(s.CalibPct) - s.ActualPct)
			calib.PointMAE += d
			if d > calib.PointMax {
				calib.PointMax = d
			}
			if s.ActualPct >= float64(s.CalibLow) && s.ActualPct <= float64(s.CalibHigh) {
				calib.Coverage++
			}
			calib.RangeMean += float64(s.CalibHigh - s.CalibLow)
			if s.EtaLow > 0 || s.EtaHigh > 0 {
				calib.EtaN++
				etaMid := (s.EtaLow + s.EtaHigh) / 2
				ed := math.Abs(etaMid - s.RemainingS)
				calib.EtaMAE += ed
				if ed > calib.EtaMax {
					calib.EtaMax = ed
				}
				if s.RemainingS >= s.EtaLow && s.RemainingS <= s.EtaHigh {
					calib.EtaCoverage++
				}
				calib.EtaRangeMean += s.EtaHigh - s.EtaLow
			}
		}
	}
	if legacy.N > 0 {
		legacy.PointMAE /= float64(legacy.N)
	}
	if calib.N > 0 {
		calib.PointMAE /= float64(calib.N)
		calib.RangeMean /= float64(calib.N)
		calib.Coverage /= float64(calib.N)
	}
	if calib.EtaN > 0 {
		calib.EtaMAE /= float64(calib.EtaN)
		calib.EtaRangeMean /= float64(calib.EtaN)
		calib.EtaCoverage /= float64(calib.EtaN)
	}
	return legacy, calib
}

// estimateBacktestRender renders the report deterministically: the
// recorded inputs, the session table, the skip notes, the score
// tables, and the shipped weights the calibrated model ran with —
// the constants this report's verdicts are traceable to in
// estimate_model.go.
func estimateBacktestRender(r estimateBacktestReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "estimate backtest\n")
	fmt.Fprintf(&b, "  log dir:   %s\n", r.Input.LogDir)
	fmt.Fprintf(&b, "  cost file: %s\n", r.Input.CostFile)
	fmt.Fprintf(&b, "  repo:      %s\n", OrDash(r.Input.Repo))
	fmt.Fprintf(&b, "  logs: %d · paired: %d · samples: %d (%d plan, %d fraction)\n",
		r.Logs, r.Paired, r.PlanSamples+r.FractionSamples, r.PlanSamples, r.FractionSamples)
	fmt.Fprintf(&b, "  sampling: each todowrite plan event + 25/50/75%% of the session span; no wall clock in the scoring path\n")
	fmt.Fprintf(&b, "  model surface: log+cost inputs only — the milestone-anchor surface (commits, tests, PR, CI) is not replayable from these files\n")

	if len(r.Sessions) > 0 {
		fmt.Fprintf(&b, "\nsessions\n")
		fmt.Fprintf(&b, "  %-7s %-24s %-12s %-20s %-9s %s\n", "issue", "log", "outcome", "finish (UTC)", "duration", "samples")
		for _, sess := range r.Sessions {
			plan, fraction := 0, 0
			for _, s := range sess.Samples {
				if s.Kind == "plan" {
					plan++
				} else {
					fraction++
				}
			}
			fmt.Fprintf(&b, "  %-7s %-24s %-12s %-20s %-9.0fs %d plan + %d fraction\n",
				sess.Issue, TruncLogValue(sess.LogName), sess.Outcome,
				sess.Finish.UTC().Format(time.RFC3339), sess.DurationS, plan, fraction)
		}
	}
	if len(r.Notes) > 0 {
		fmt.Fprintf(&b, "\nskip notes\n")
		for _, n := range r.Notes {
			fmt.Fprintf(&b, "  - %s\n", n)
		}
	}

	fmt.Fprintf(&b, "\nprogress — percent points (actual: linear clock progress from the paired duration)\n")
	fmt.Fprintf(&b, "  %-12s %-4s %-11s %-11s %-10s %s\n", "model", "n", "point MAE", "point max", "coverage", "mean width")
	fmt.Fprintf(&b, "  %-12s %-4d %-11.1f %-11.1f %-10s %s\n", "fixed-blend", r.Legacy.N, r.Legacy.PointMAE, r.Legacy.PointMax, "n/a", "n/a (no interval surface)")
	if r.Calib.HasRange {
		fmt.Fprintf(&b, "  %-12s %-4d %-11.1f %-11.1f %-10.0f%% %.1f\n",
			"calibrated", r.Calib.N, r.Calib.PointMAE, r.Calib.PointMax, 100*r.Calib.Coverage, r.Calib.RangeMean)
	} else {
		fmt.Fprintf(&b, "  %-12s %-4d %-11.1f %-11.1f %-10s %s\n", "calibrated", r.Calib.N, r.Calib.PointMAE, r.Calib.PointMax, "-", "-")
	}

	fmt.Fprintf(&b, "\neta — seconds (actual remaining: paired finish minus sample stamp; point = interval midpoint)\n")
	if r.Calib.EtaN > 0 {
		fmt.Fprintf(&b, "  %-12s %-4s %-11s %-11s %-10s %s\n", "model", "n", "point MAE", "point max", "coverage", "mean width")
		fmt.Fprintf(&b, "  %-12s %-4d %-11.0f %-11.0f %-10.0f%% %.0f\n",
			"calibrated", r.Calib.EtaN, r.Calib.EtaMAE, r.Calib.EtaMax, 100*r.Calib.EtaCoverage, r.Calib.EtaRangeMean)
		fmt.Fprintf(&b, "  fixed-blend predicts no ETA\n")
	} else {
		fmt.Fprintf(&b, "  no eta samples: the calibrated model produces an ETA only with comparable history\n")
	}

	// The report states the weights the model ran with so backtest
	// numbers stay traceable to the estimator. Values that are named
	// constants in estimate_model.go are read from them — a bump there
	// cannot leave this block stale. The remaining inline literals are
	// structural mirrors of estimateFromState/estimateBacktest internals
	// (deducts, eta spread, age clamp, phase weights); update them in
	// tandem with the estimator.
	fmt.Fprintf(&b, "\nweights the calibrated model ran with (estimate_model.go)\n")
	fmt.Fprintf(&b, "  base interval half %.1f points · churn inflates x(1+0.4*frac) · stale x(1+0.3*frac)\n", estimateBaseHalfPct)
	fmt.Fprintf(&b, "  base confidence %.2f · deducts churn 0.12, stale 0.20, thin pool 0.08, conflict 0.20, failed CI 0.10\n", estimateBaseConfidence)
	fmt.Fprintf(&b, "  milestone conflict threshold %.1f points · eta spread 0.35 + 0.15 per missing comparable\n", estimateMilestoneConflictPct)
	fmt.Fprintf(&b, "  neutral ramp %dm replaced by the comparable-duration median · age credit clamp [0.5, 1.0]\n", int(estimateNeutralDuration/time.Minute))
	fmt.Fprintf(&b, "  phase weights review 0.95 · tests 0.90 · explore 0.85 · pr 0.80\n")
	return b.String()
}
