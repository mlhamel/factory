package telemetry

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// costRow builds one comparable cost-history record: same repo, a
// pass-kind session that shipped its PR, one duration.
func costRow(repo, issue string, dur float64) costRecord {
	return costRecord{Repo: repo, Issue: issue, Kind: "pass", Outcome: "pr", DurationS: dur}
}

// modelSignal finds one named raw signal in an estimate.
func modelSignal(est StepEstimate, name string) (estimateSignal, bool) {
	for _, sig := range est.Signals {
		if sig.Name == name {
			return sig, true
		}
	}
	return estimateSignal{}, false
}

// requireSignal fails the test unless the named signal is present.
func requireSignal(t *testing.T, est StepEstimate, name string) estimateSignal {
	t.Helper()
	sig, ok := modelSignal(est, name)
	if !ok {
		t.Fatalf("signal %q missing from %+v", name, est.Signals)
	}
	return sig
}

// noSignal fails the test when the named signal is present.
func noSignal(t *testing.T, est StepEstimate, name string) {
	t.Helper()
	if _, ok := modelSignal(est, name); ok {
		t.Errorf("signal %q must be absent, found %+v", name, est.Signals)
	}
}

// closeTo tolerates float noise on signal values.
func closeTo(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestEstimatePhaseWeights(t *testing.T) {
	cases := []struct {
		label  string
		weight float64
	}{
		{"review", 0.95},
		{"REVIEW the diff", 0.95},
		{"pr open", 0.8},
		{"preparing pr", 0.8},
		{"testing", 0.9},
		{"running checks", 0.9},
		{"verifying results", 0.9},
		{"exploring options", 0.85},
		{"research", 0.85},
		{"investigating flake", 0.85},
		{"implement", 1},
		{"progress", 1}, // token-exact: "progress" is not "pr"
	}
	for _, tc := range cases {
		est, ok := estimateFromState(estimateModelInputs{
			Todos: plan(3, 1, tc.label, 10),
			Now:   time.Now(),
		})
		if !ok {
			t.Fatalf("%q: not ok", tc.label)
		}
		sig := requireSignal(t, est, "phase-weight")
		if !closeTo(sig.Value, tc.weight) {
			t.Errorf("label %q: weight %v, want %v", tc.label, sig.Value, tc.weight)
		}
	}
	// The weighted in-progress todo contributes less than a full one:
	// 3 done + half-credit*0.8 of one doing item of 10 -> 34%, while a
	// default phase reads 35%.
	for label, want := range map[string]int{"pr open": 34, "implement": 35} {
		est, _ := estimateFromState(estimateModelInputs{
			Todos: plan(3, 1, label, 10),
			Now:   time.Now(),
		})
		if est.Percent != want {
			t.Errorf("label %q: percent %d, want %d", label, est.Percent, want)
		}
	}
}

func TestEstimateAgeCreditRamp(t *testing.T) {
	now := time.Now()
	// No history: neutral 30-minute ramp. The legacy floor (0.5)
	// holds while the step is young; credit climbs to a full count
	// once the step outlives a whole comparable session.
	cases := []struct {
		age     time.Duration
		credit  float64
		percent int
	}{
		{0, 0.5, 35},
		{10 * time.Minute, 0.5, 35},
		{15 * time.Minute, 0.5, 35},
		{20 * time.Minute, 2.0 / 3, 37},
		{30 * time.Minute, 1, 40},
		{45 * time.Minute, 1, 40},
	}
	for _, tc := range cases {
		in := estimateModelInputs{Todos: plan(3, 1, "implement", 10), Now: now, StepAt: now.Add(-tc.age)}
		est, ok := estimateFromState(in)
		if !ok {
			t.Fatalf("age %v: not ok", tc.age)
		}
		if est.Percent != tc.percent {
			t.Errorf("age %v: percent %d, want %d", tc.age, est.Percent, tc.percent)
		}
		if sig := requireSignal(t, est, "age-credit"); !closeTo(sig.Value, tc.credit) {
			t.Errorf("age %v: credit %v, want %v", tc.age, sig.Value, tc.credit)
		}
	}
	// A comparable median sets the ramp: a 5-minute median makes a
	// 2.5-minute-old step worth half and a 5-minute-old step worth a
	// full item.
	hist := []costRecord{costRow("acme/widget", "985", 300)}
	for age, credit := range map[time.Duration]float64{
		150 * time.Second: 0.5,
		5 * time.Minute:   1,
		10 * time.Minute:  1,
	} {
		est, ok := estimateFromState(estimateModelInputs{
			Todos: plan(3, 1, "implement", 10), Now: now,
			StepAt: now.Add(-age), History: hist, Repo: "acme/widget", Issue: "985",
		})
		if !ok {
			t.Fatalf("age %v with history: not ok", age)
		}
		if sig := requireSignal(t, est, "age-credit"); !closeTo(sig.Value, credit) {
			t.Errorf("age %v with 5min median: credit %v, want %v", age, sig.Value, credit)
		}
	}
}

func TestEstimateTrackerIntervalsAndConfidence(t *testing.T) {
	now := time.Now()
	base := func() estimateModelInputs {
		return estimateModelInputs{Todos: plan(3, 1, "implement", 10), Now: now, StepAt: now}
	}

	// Neutral: half 10 points around the 35% midpoint, confidence
	// high with the no-history nudge; every raw signal observable.
	est, ok := estimateFromState(base())
	if !ok {
		t.Fatal("neutral: not ok")
	}
	if est.Percent != 35 || est.Low != 25 || est.High != 45 || est.Confidence != "high" {
		t.Fatalf("neutral: %+v", est)
	}
	if est.EtaLow != 0 || est.EtaHigh != 0 {
		t.Errorf("neutral: no comparable history, eta must stay zero: %+v", est)
	}
	if sig := requireSignal(t, est, "progress"); !closeTo(sig.Value, 35) {
		t.Errorf("progress signal: %v, want 35", sig.Value)
	}
	if sig := requireSignal(t, est, "age-credit"); !closeTo(sig.Value, 0.5) {
		t.Errorf("age-credit signal: %v, want 0.5", sig.Value)
	}
	if sig := requireSignal(t, est, "churn"); sig.Value != 0 {
		t.Errorf("churn signal: %v, want 0", sig.Value)
	}
	if sig := requireSignal(t, est, "stale"); sig.Value != 0 {
		t.Errorf("stale signal: %v, want 0", sig.Value)
	}
	for _, absent := range []string{"history", "milestones", "conflict", "ci", "eta"} {
		noSignal(t, est, absent)
	}

	// Churn widens: 4 reworks double the fractional inflation and
	// shave confidence, still high.
	est, _ = estimateFromState(func() estimateModelInputs {
		in := base()
		in.Churn = 4
		return in
	}())
	if est.Percent != 35 || est.Low != 21 || est.High != 49 || est.Confidence != "high" {
		t.Errorf("churn 4: %+v", est)
	}
	if sig := requireSignal(t, est, "churn"); sig.Value != 4 {
		t.Errorf("churn signal: %v, want 4", sig.Value)
	}

	// A stale plan stamp widens and lowers confidence but never
	// shifts the midpoint.
	est, _ = estimateFromState(func() estimateModelInputs {
		in := base()
		in.StepAt = now.Add(-15 * time.Minute / 2) // staleFrac 0.5
		return in
	}())
	if est.Percent != 35 || est.Low != 24 || est.High != 47 || est.Confidence != "high" {
		t.Errorf("stale plan: %+v", est)
	}

	// Enough churn plus a badly stale plan drops to medium.
	est, _ = estimateFromState(func() estimateModelInputs {
		in := base()
		in.Churn = 2
		in.StepAt = now.Add(-15 * time.Minute)
		return in
	}())
	if est.Percent != 35 || est.Low != 19 || est.High != 51 || est.Confidence != "medium" {
		t.Errorf("churn+stale: %+v", est)
	}

	// Everything at once: churn 4, fully stale, milestone conflict,
	// failed CI - low confidence. Base half compounds to 18.2, then
	// conflict and CI add 8 and 5; the midpoint holds at 35.
	est, _ = estimateFromState(func() estimateModelInputs {
		in := base()
		in.Churn = 4
		in.StepAt = now.Add(-15 * time.Minute)
		in.Milestones = estimateMilestones{PROpened: true, CIState: "failed"}
		return in
	}())
	if est.Percent != 35 || est.Low != 4 || est.High != 66 || est.Confidence != "low" {
		t.Errorf("all degradations: %+v", est)
	}
}

func TestEstimateComparableHistoryShapesInterval(t *testing.T) {
	now := time.Now()
	base := func(hist []costRecord) estimateModelInputs {
		return estimateModelInputs{
			Todos: plan(3, 1, "implement", 10), Now: now, StepAt: now,
			History: hist, Repo: "acme/widget", Issue: "985",
		}
	}

	// A present but thin pool: the median behind the point is soft -
	// 25% wider interval, small confidence trim, a wide eta range.
	est, ok := estimateFromState(base([]costRecord{costRow("acme/widget", "999", 600)}))
	if !ok {
		t.Fatal("thin pool: not ok")
	}
	if est.Percent != 35 || est.Low != 23 || est.High != 48 || est.Confidence != "high" {
		t.Errorf("thin pool: %+v", est)
	}
	if sig := requireSignal(t, est, "history"); sig.Value != 1 || !closeTo(sig.Weight, 1.25) {
		t.Errorf("history signal: %+v, want value 1 weight 1.25", sig)
	}
	if !closeTo(est.EtaLow, 136.5) || !closeTo(est.EtaHigh, 643.5) {
		t.Errorf("thin pool eta: [%v %v], want [136.5 643.5]", est.EtaLow, est.EtaHigh)
	}
	if sig := requireSignal(t, est, "eta"); !closeTo(sig.Value, 390) {
		t.Errorf("eta signal midpoint: %v, want 390", sig.Value)
	}

	// A solid pool (3+) sharpens back: half 10, no thin-pool trim,
	// and the eta spread narrows to its floor.
	hist := []costRecord{
		costRow("acme/widget", "900", 600),
		costRow("acme/widget", "901", 600),
		costRow("acme/widget", "902", 600),
	}
	est, _ = estimateFromState(base(hist))
	if est.Percent != 35 || est.Low != 25 || est.High != 45 || est.Confidence != "high" {
		t.Errorf("solid pool: %+v", est)
	}
	if sig := requireSignal(t, est, "history"); sig.Value != 3 || !closeTo(sig.Weight, 1) {
		t.Errorf("history signal: %+v, want value 3 weight 1", sig)
	}
	if !closeTo(est.EtaLow, 253.5) || !closeTo(est.EtaHigh, 526.5) {
		t.Errorf("solid pool eta: [%v %v], want [253.5 526.5]", est.EtaLow, est.EtaHigh)
	}

	// History exists but nothing is comparable (wrong repo / a
	// needs-human outcome): the interval keeps the thin-pool
	// widening and the confidence notes the empty pool.
	empty := []costRecord{
		costRow("acme/other", "900", 600),  // wrong repo
		costRow("acme/widget", "901", 600), // right repo, wrong outcome
	}
	empty[1].Outcome = "needs-human"
	est, _ = estimateFromState(base(empty))
	if est.Percent != 35 || est.Low != 23 || est.High != 48 || est.Confidence != "high" {
		t.Errorf("history with no comparables: %+v", est)
	}
	if est.EtaLow != 0 || est.EtaHigh != 0 {
		t.Errorf("no comparable median, eta must stay zero: %+v", est)
	}
}

func TestEstimateComparablePoolFilterAndSameIssueCap(t *testing.T) {
	now := time.Now()
	rows := []costRecord{
		costRow("acme/widget", "985", 100),  // own issue: counts once
		costRow("acme/widget", "985", 200),  // own issue again: capped
		costRow("acme/widget", "985", 5000), // own issue never in pool: median stays 200
		costRow("acme/widget", "900", 300),  // comparable
		costRow("acme/other", "901", 400),   // wrong repo
		costRow("acme/widget", "902", 400),  // kind "review"
		costRow("acme/widget", "903", 400),  // outcome "needs-human"
		costRow("acme/widget", "904", 0),    // no duration
	}
	rows[5].Kind = "review"
	rows[6].Outcome = "needs-human"
	est, ok := estimateFromState(estimateModelInputs{
		Todos: plan(3, 1, "implement", 10), Now: now, StepAt: now,
		History: rows, Repo: "acme/widget", Issue: "985",
	})
	if !ok {
		t.Fatal("pool: not ok")
	}
	// Pool: own "985" once + "900" = 2 comparables, median 200s.
	if sig := requireSignal(t, est, "history"); sig.Value != 2 {
		t.Errorf("history signal: %v, want 2 (same-issue inputs capped at one)", sig.Value)
	}
	// eta: raw 35 -> remaining 65% of the 200s median, spread 0.5
	// (one input missing from the neutral pool of 3).
	if !closeTo(est.EtaLow, 65) || !closeTo(est.EtaHigh, 195) {
		t.Errorf("eta: [%v %v], want [65 195]", est.EtaLow, est.EtaHigh)
	}
	// Every comparable input being this issue's own still yields a
	// usable pool of one.
	est, _ = estimateFromState(estimateModelInputs{
		Todos: plan(3, 1, "implement", 10), Now: now, StepAt: now,
		History: []costRecord{
			costRow("acme/widget", "985", 100),
			costRow("acme/widget", "985", 100),
		},
		Repo: "acme/widget", Issue: "985",
	})
	if sig := requireSignal(t, est, "history"); sig.Value != 1 {
		t.Errorf("own-only pool: %v, want 1", sig.Value)
	}
}

func TestEstimateMilestoneLadderConflictAndCI(t *testing.T) {
	now := time.Now()
	base := func(m estimateMilestones) estimateModelInputs {
		return estimateModelInputs{Todos: plan(3, 1, "implement", 10), Now: now, StepAt: now, Milestones: m}
	}
	// Ladder rungs report their strongest reached percentage.
	rungs := []struct {
		m    estimateMilestones
		want float64
	}{
		{estimateMilestones{FirstCommit: true}, 25},
		{estimateMilestones{TestsStarted: true}, 45},
		{estimateMilestones{TestsPassed: true}, 65},
		{estimateMilestones{ReviewLaunched: true}, 75},
		{estimateMilestones{PROpened: true}, 85},
		{estimateMilestones{CIState: "passed"}, 95},
		{estimateMilestones{FirstCommit: true, TestsStarted: true, ReviewLaunched: true}, 75},
	}
	for _, tc := range rungs {
		est, _ := estimateFromState(base(tc.m))
		sig := requireSignal(t, est, "milestones")
		if !closeTo(sig.Value, tc.want) {
			t.Errorf("ladder %+v: milestone %v, want %v", tc.m, sig.Value, tc.want)
		}
	}

	// Agreement (PROpened 85 vs tracker 85): no widening, no trim.
	agree, _ := estimateFromState(estimateModelInputs{
		Todos: plan(8, 1, "implement", 10), Now: now, StepAt: now,
		Milestones: estimateMilestones{PROpened: true},
	})
	if agree.Percent != 85 || agree.Low != 75 || agree.High != 95 || agree.Confidence != "high" {
		t.Errorf("milestone agreement: %+v", agree)
	}
	noSignal(t, agree, "conflict")

	// Conflict (tracker 35, PROpened+CI 95): widen 8 (half 18) and
	// the midpoint never shifts; confidence loses the conflict's
	// 0.2 on top of the no-history 0.03: 0.62 -> medium.
	conflict, _ := estimateFromState(func() estimateModelInputs {
		in := base(estimateMilestones{PROpened: true, CIState: "passed"})
		return in
	}())
	if conflict.Percent != 35 || conflict.Low != 17 || conflict.High != 53 || conflict.Confidence != "medium" {
		t.Errorf("milestone conflict: %+v", conflict)
	}
	if sig := requireSignal(t, conflict, "conflict"); !closeTo(sig.Value, 60) {
		t.Errorf("conflict signal: %v, want 60", sig.Value)
	}

	// Failed CI: rungs unreportable, interval widens 5, confidence
	// trims 0.1; no ladder signal and no conflict.
	failed, _ := estimateFromState(base(estimateMilestones{CIState: "failed"}))
	if failed.Percent != 35 || failed.Low != 20 || failed.High != 50 || failed.Confidence != "high" {
		t.Errorf("failed CI: %+v", failed)
	}
	noSignal(t, failed, "milestones")
	noSignal(t, failed, "conflict")
	if sig := requireSignal(t, failed, "ci"); sig.Value != 1 {
		t.Errorf("ci signal: %+v, want value 1", sig)
	}
}

func TestEstimateHistoryOnlyFallback(t *testing.T) {
	now := time.Now()
	row := costRow("acme/widget", "985", 1200)

	// No tracker, nothing else: unknown.
	if est, ok := estimateFromState(estimateModelInputs{Now: now}); ok {
		t.Errorf("no inputs: ok=%v est=%+v, want unknown", ok, est)
	}
	// History but no session anchor: unknown.
	if est, ok := estimateFromState(estimateModelInputs{Now: now, History: []costRecord{row}, Repo: "acme/widget", Issue: "985"}); ok {
		t.Errorf("history without started: ok=%v est=%+v", ok, est)
	}
	// Anchor but an empty comparable pool: unknown.
	if est, ok := estimateFromState(estimateModelInputs{Now: now, Started: now.Add(-time.Hour)}); ok {
		t.Errorf("started without history: ok=%v est=%+v", ok, est)
	}

	// Halfway through the comparable median.
	est, ok := estimateFromState(estimateModelInputs{
		Now: now, Started: now.Add(-600 * time.Second),
		History: []costRecord{row}, Repo: "acme/widget", Issue: "985",
	})
	if !ok {
		t.Fatal("halfway: not ok")
	}
	if est.Percent != 45 || est.Low != 20 || est.High != 70 {
		t.Errorf("halfway: %+v", est)
	}
	if est.Confidence != "low" {
		t.Errorf("history-only confidence: %q, want low", est.Confidence)
	}
	if !closeTo(est.EtaLow, 429) || !closeTo(est.EtaHigh, 891) {
		t.Errorf("halfway eta: [%v %v], want [429 891]", est.EtaLow, est.EtaHigh)
	}

	// Way past the median: capped at 90, eta shrinks with it.
	est, _ = estimateFromState(estimateModelInputs{
		Now: now, Started: now.Add(-2 * time.Hour),
		History: []costRecord{row}, Repo: "acme/widget", Issue: "985",
	})
	if est.Percent != 90 || est.Low != 65 || est.High != 100 || est.Confidence != "low" {
		t.Errorf("capped history-only: %+v", est)
	}
	if !closeTo(est.EtaLow, 78) || !closeTo(est.EtaHigh, 162) {
		t.Errorf("capped eta: [%v %v], want [78 162]", est.EtaLow, est.EtaHigh)
	}
}

func TestFoldTrackerPlanChurnAndClear(t *testing.T) {
	ts1, ts2, ts3, ts4 := time.UnixMilli(1000), time.UnixMilli(2000), time.UnixMilli(3000), time.UnixMilli(4000)

	entry := foldTrackerPlan(estimateCacheEntry{}, plan(3, 1, "implement", 10), ts1)
	if len(entry.todos) != 10 || !entry.found || !entry.at.Equal(ts1) || !entry.stepAt.Equal(ts1) {
		t.Fatalf("first plan: %+v", entry)
	}
	if entry.churn != 0 || entry.prevDone != 3 {
		t.Errorf("first plan counts zero churn: %+v", entry)
	}

	// Re-folding an unchanged plan is rework churn; the step stamp
	// follows the newest in-progress plan.
	entry = foldTrackerPlan(entry, plan(3, 1, "implement", 10), ts2)
	if entry.churn != 1 || !entry.stepAt.Equal(ts2) {
		t.Errorf("second identical plan: churn %d stepAt %v", entry.churn, entry.stepAt)
	}

	// A done-count advance resets churn; a plan without an
	// in-progress item leaves the step stamp alone.
	entry = foldTrackerPlan(entry, plan(9, 0, "", 10), ts3)
	if entry.churn != 0 || !entry.stepAt.Equal(ts2) || !entry.at.Equal(ts3) {
		t.Errorf("advance: %+v", entry)
	}

	// An emptied plan clears the carried signal entirely.
	entry = foldTrackerPlan(entry, []trackerTodo{}, ts4)
	if entry.todos != nil || entry.found || !entry.at.IsZero() || !entry.stepAt.IsZero() {
		t.Errorf("cleared plan must reset state: %+v", entry)
	}
	if entry.churn != 0 || entry.prevDone != 0 {
		t.Errorf("cleared plan must reset churn: %+v", entry)
	}
}

func TestReadEstimateChurnWidensAndAdvanceResets(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Now()
	logFile := filepath.Join(dir, "issue-21-20261220-100000.log")

	// Baseline: the rework count starts at zero.
	appendTodowriteAt(t, logFile, now.Add(-5*time.Minute), plan(3, 1, "implement", 10))
	est, _, ok := ReadEstimate(logFile, now)
	if !ok || est.Percent != 35 {
		t.Fatalf("baseline: ok=%v est=%+v", ok, est)
	}

	// Two identical refolds: churn 2. The midpoint holds at 35 while
	// the interval widens by a fifth; confidence shaves but stays
	// high... at churn 2: half 12, conf 0.76.
	appendTodowriteAt(t, logFile, now, plan(3, 1, "implement", 10))
	appendTodowriteAt(t, logFile, now, plan(3, 1, "implement", 10))
	est, estAt, ok := ReadEstimate(logFile, now)
	if !ok || est.Percent != 35 || est.Low != 23 || est.High != 47 || est.Confidence != "high" {
		t.Errorf("churn 2: ok=%v est=%+v estAt=%v", ok, est, estAt)
	}
	if sig := requireSignal(t, est, "churn"); sig.Value != 2 {
		t.Errorf("churn signal: %v, want 2", sig.Value)
	}
	if !estAt.Equal(now.Truncate(time.Millisecond)) {
		t.Errorf("newest plan stamp: %v, want %v", estAt, now)
	}

	// The done count advancing resets churn and the interval.
	appendTodowriteAt(t, logFile, now, plan(6, 1, "implement", 10))
	est, _, ok = ReadEstimate(logFile, now)
	if !ok || est.Percent != 65 || est.Low != 55 || est.High != 75 || est.Confidence != "high" {
		t.Errorf("advance: ok=%v est=%+v", ok, est)
	}
	if sig := requireSignal(t, est, "churn"); sig.Value != 0 {
		t.Errorf("churn signal after advance: %v, want 0", sig.Value)
	}
}

func TestReadEstimateDownwardMovementAndClears(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Now()
	logFile := filepath.Join(dir, "issue-22-20261220-100000.log")

	// A far-along plan.
	appendTodowriteAt(t, logFile, now.Add(-time.Minute), plan(9, 1, "implement", 10))
	if est, _, ok := ReadEstimate(logFile, now); !ok || est.Percent != 95 {
		t.Fatalf("far along: ok=%v est=%+v", ok, est)
	}

	// The plan is restructured down to 2 done: the rebuild may move
	// the estimate down - no high-water clamp lives in the reader
	// (2 + half-credit doing of 10 -> 25%). The no-advance fold
	// records churn 1, widening by a tenth: half 11 -> 14/36.
	appendTodowriteAt(t, logFile, now, plan(2, 1, "refactor", 10))
	est, _, ok := ReadEstimate(logFile, now)
	if !ok || est.Percent != 25 || est.Low != 14 || est.High != 36 {
		t.Errorf("downward rebuild: ok=%v est=%+v", ok, est)
	}

	// An emptied plan degrades to unknown; the next milestone
	// re-establishes from a clean churn slate (2 done + half-credit
	// doing of 3 -> 83%).
	appendTodowriteAt(t, logFile, now, []trackerTodo{})
	if _, _, ok := ReadEstimate(logFile, now); ok {
		t.Error("cleared plan must not render an estimate")
	}
	appendTodowriteAt(t, logFile, now, plan(2, 1, "implement", 3))
	est, _, ok = ReadEstimate(logFile, now)
	if !ok || est.Percent != 83 || est.Confidence != "high" {
		t.Errorf("re-established: ok=%v est=%+v", ok, est)
	}
}

func TestReadEstimateNoTrackerStaysUnknown(t *testing.T) {
	resetEstimateCache()
	dir := t.TempDir()
	now := time.Now()

	// A log carrying only todos-less events never estimates.
	logFile := filepath.Join(dir, "issue-23-20261220-100000.log")
	appendTodowriteAt(t, logFile, now.Add(-time.Minute), nil)
	if _, _, ok := ReadEstimate(logFile, now); ok {
		t.Error("todos-less log must not render an estimate")
	}

	// Neither does a fresh log with no tracker milestones at all.
	// mtime inside the quiet window, but nothing to estimate on.
	bare := filepath.Join(dir, "issue-24-20261220-100000.log")
	if err := os.WriteFile(bare, []byte(`{"type":"tool_use"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bare, now, now); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ReadEstimate(bare, now); ok {
		t.Error("tracker-less log must not render an estimate")
	}
}
