package telemetry

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// estimate_model.go turns the drainer's folded session state into a
// full step estimate: a percent midpoint, an interval [Low, High], a
// confidence label, an ETA range and the raw per-signal values behind
// them. estimate.go's scan folds the raw state (todos, churn, event
// stamps); this file is the pure model — no file I/O, no clock reads —
// so the same inputs always rebuild the same estimate, and callers that
// wire in cost history or milestone stamps get sharper numbers than the
// todo tracker alone can give.
//
// The default ReadEstimate path (no history, no milestones) reproduces
// estimateFromTodos exactly on Percent/Step: the age-credit floor of
// 0.5 covers every live log age, since two neutral quiet windows span
// one ramp.

const (
	// estimateNeutralDuration is the age-credit ramp width when no
	// comparable history exists: two quiet windows, so a live log's
	// in-progress credit is pinned at the legacy 0.5 by the ramp's
	// floor (ratio age/ramp ≤ 0.5 there).
	estimateNeutralDuration = 30 * time.Minute

	// estimateBaseHalfPct is the neutral interval half-width in
	// percent points; estimateBaseConfidence the neutral confidence.
	estimateBaseHalfPct    = 10.0
	estimateBaseConfidence = 0.85

	// estimateMilestoneConflictPct is the tracker-vs-milestone gap
	// that counts as disagreement worth widening for.
	estimateMilestoneConflictPct = 15.0

	// estimateHistoryOnlyCapPct caps the no-tracker fallback so an
	// estimate without a tracker behind it never reads as certain.
	estimateHistoryOnlyCapPct = 90.0
)

// estimateSignal carries one raw model input for display and tests: a
// percent midpoint folds several of these away, and they must stay
// observable to keep the estimate honest about what backs it.
type estimateSignal struct {
	Name   string  `json:"name"`
	Value  float64 `json:"value"`
	Weight float64 `json:"weight"`
	Note   string  `json:"note,omitempty"`
}

// estimateMilestones are the hard progress anchors a caller lifts from
// the log stream (commit/test/review/PR events). CIState is "" until a
// CI run is seen ("failed"/"passed").
type estimateMilestones struct {
	FirstCommit    bool
	TestsStarted   bool
	TestsPassed    bool
	ReviewLaunched bool
	PROpened       bool
	CIState        string
}

// estimateModelInputs carries the full state one estimate is built
// from. The default ReadEstimate fills only Todos/Now/StepAt/Started/
// Churn — History and Milestones are wired in by callers that have
// them; the tracker path with either supplied still pins the midpoint
// (milestone disagreement widens, never shifts).
type estimateModelInputs struct {
	Todos      []trackerTodo
	Now        time.Time
	StepAt     time.Time // newest plan stamp carrying an in-progress todo
	Started    time.Time // first todowrite stamp — the session anchor
	Churn      int       // todowrites since the done count last advanced
	History    []costRecord
	Repo       string
	Issue      string
	Milestones estimateMilestones
}

// estimateFromState is the estimator entry point: with a tracker plan
// the full model runs; without one but with comparable history a
// low-confidence history fallback runs; with neither there is no signal
// at all and the estimate degrades to unknown (ok=false).
func estimateFromState(in estimateModelInputs) (StepEstimate, bool) {
	if len(in.Todos) > 0 {
		return estimateTrackerModel(in), true
	}
	est, ok := estimateHistoryModel(in)
	return est, ok
}

// estimateTrackerModel builds the estimate from a tracker plan plus
// whatever else the caller supplied. Percent and Step reproduce
// estimateFromTodos on the default path (weight 1.0, credit floored at
// 0.5 for any live-log age); Low/High/Confidence/Eta widen or narrow
// with churn, staleness, milestone agreement and the shape of the
// comparable history. Downward movement is allowed — the model is a
// pure function of its inputs, so percent and interval rebuild per
// read.
func estimateTrackerModel(in estimateModelInputs) StepEstimate {
	total := len(in.Todos)
	done, doing, label := 0, 0, ""
	for _, td := range in.Todos {
		switch td.Status {
		case "completed":
			done++
		case "in_progress":
			doing++
			if label == "" {
				label = OneLine(td.Content)
			}
		}
	}
	weight := estimatePhaseWeight(label)

	age := in.Now.Sub(in.StepAt)
	if in.StepAt.IsZero() || age < 0 {
		// An unknown step stamp is neutral, not "since the epoch".
		age = 0
	}
	comps := estimateComparableDurations(in.History, in.Repo, in.Issue)
	medianS := 0.0
	if m, ok := StatsMedian(comps); ok && m > 0 {
		medianS = m
	}
	ramp := estimateNeutralDuration
	if medianS > 0 {
		ramp = time.Duration(medianS * float64(time.Second))
	}
	credit := estimateAgeCredit(age, ramp)
	raw := 100 * (float64(done) + credit*weight*float64(doing)) / float64(total)
	percent := int(math.Round(raw))
	if percent > 100 {
		percent = 100
	}
	step := fmt.Sprintf("%d/%d", done, total)
	if label != "" {
		step += " — " + TruncLogValue(label)
	}

	churnFrac := Clamp01(float64(in.Churn) / 4)
	staleFrac := Clamp01(float64(age) / float64(EstimateQuietWindow))

	// Interval: neutral half 10 points, inflated by rework churn and
	// by a stale plan stamp; a present-but-thin history means the
	// median behind the point is itself soft — widen 25% more.
	halfMult := 1.0
	if len(in.History) > 0 && len(comps) < 3 {
		halfMult = 1.25
	}
	half := estimateBaseHalfPct * halfMult * (1 + 0.4*churnFrac) * (1 + 0.3*staleFrac)

	conf := estimateBaseConfidence
	conf -= 0.12 * churnFrac
	conf -= 0.2 * staleFrac
	switch {
	case len(comps) >= 3:
		// solid comparable pool backs the median
	case len(comps) >= 1:
		conf -= 0.08 // thin comparable pool
	case len(in.History) > 0:
		conf -= 0.08 // history exists, nothing comparable in it
	default:
		conf -= 0.03 // no history signal at all
	}

	// Milestone ladder: reached rungs are hard anchors; a big
	// disagreement with the tracker widens for, never shifts the
	// midpoint. A failed CI run keeps the rungs but says the pace
	// they imply is not being met.
	milPct, haveMil := estimateMilestonePct(in.Milestones)
	milDiff := 0.0
	if haveMil {
		milDiff = math.Abs(float64(milPct) - float64(percent))
		if milDiff > estimateMilestoneConflictPct {
			half += 8
			conf -= 0.2
		}
	}
	failedCI := in.Milestones.CIState == "failed"
	if failedCI {
		half += 5
		conf -= 0.1
	}
	if conf > 1 {
		conf = 1
	}

	// ETA: remaining fraction of the comparable median duration, plus
	// a relative spread that grows with how much of a pool is missing.
	etaMid, etaHalf := 0.0, 0.0
	if medianS > 0 {
		etaMid = medianS * (1 - raw/100)
		missing := 3 - len(comps)
		if missing > 2 {
			missing = 2
		}
		if missing < 0 {
			missing = 0
		}
		etaHalf = 0.35 + 0.15*float64(missing)
	}

	low := int(math.Round(float64(percent) - half))
	high := int(math.Round(float64(percent) + half))
	if low < 0 {
		low = 0
	}
	if high > 100 {
		high = 100
	}
	if low > percent {
		low = percent
	}
	if high < percent {
		high = percent
	}

	signals := []estimateSignal{
		{Name: "progress", Value: raw, Weight: 1,
			Note: fmt.Sprintf("%d done, %d in progress of %d", done, doing, total)},
		{Name: "phase-weight", Value: weight, Weight: 1,
			Note: fmt.Sprintf("in-progress label %q → %s", label, estimatePhaseName(weight))},
		{Name: "age-credit", Value: credit, Weight: 1,
			Note: fmt.Sprintf("age %s vs %s ramp", age, ramp)},
		{Name: "churn", Value: float64(in.Churn), Weight: churnFrac,
			Note: "todowrites without a done-count advance"},
		{Name: "stale", Value: age.Minutes(), Weight: staleFrac,
			Note: "minutes since the plan stamp"},
	}
	if len(in.History) > 0 {
		signals = append(signals, estimateSignal{Name: "history", Value: float64(len(comps)), Weight: halfMult,
			Note: fmt.Sprintf("%d comparable sessions; interval ×%.2f", len(comps), halfMult)})
	}
	if haveMil {
		signals = append(signals, estimateSignal{Name: "milestones", Value: float64(milPct), Weight: milDiff,
			Note: "strongest reached rung vs tracker midpoint"})
	}
	if milDiff > estimateMilestoneConflictPct {
		signals = append(signals, estimateSignal{Name: "conflict", Value: milDiff, Weight: 1,
			Note: "milestone disagrees with the tracker beyond 15 points"})
	}
	if failedCI {
		signals = append(signals, estimateSignal{Name: "ci", Value: 1, Weight: 1,
			Note: "CIState failed"})
	}
	if medianS > 0 {
		signals = append(signals, estimateSignal{Name: "eta", Value: etaMid, Weight: etaHalf,
			Note: "remaining fraction of the comparable median ±relative spread"})
	}

	return StepEstimate{
		Percent:    percent,
		Step:       step,
		Low:        low,
		High:       high,
		Confidence: estimateConfidenceLabel(conf),
		EtaLow:     math.Max(0, etaMid*(1-etaHalf)),
		EtaHigh:    math.Max(0, etaMid*(1+etaHalf)),
		Signals:    signals,
	}
}

// estimateAgeCredit is the in-progress item's contribution factor: the
// ratio of the step's age to one comparable (or neutral) session
// length, clamped to [0.5, 1.0]. A step is past its zero point when it
// starts (the 0.5 floor — the legacy half-credit), and near-done once
// it has outlived a full comparable session length.
func estimateAgeCredit(age, ramp time.Duration) float64 {
	frac := float64(age) / float64(ramp)
	switch {
	case frac > 1:
		return 1
	case frac < 0.5:
		return 0.5
	default:
		return frac
	}
}

// estimatePhaseWeight weights an in-progress item by its phase, token
// matching on the label (word-exact, case-folded: "progress" is not
// "pr"). Precedence review → pr → testing → exploration; anything
// else, implementation included, is the default full weight.
func estimatePhaseWeight(label string) float64 {
	tokens := strings.Fields(strings.ToLower(label))
	if estimateTokenIn(tokens, "review") {
		return 0.95
	}
	if estimateTokenIn(tokens, "pr") {
		return 0.8
	}
	if estimateTokenIn(tokens, "test", "tests", "testing", "check", "checks", "verifying") {
		return 0.9
	}
	if estimateTokenIn(tokens, "explore", "exploring", "exploration", "research", "investigating") {
		return 0.85
	}
	return 1
}

func estimateTokenIn(tokens []string, want ...string) bool {
	for _, t := range tokens {
		for _, w := range want {
			if t == w {
				return true
			}
		}
	}
	return false
}

func estimatePhaseName(weight float64) string {
	switch weight {
	case 0.95:
		return "review"
	case 0.8:
		return "pr"
	case 0.9:
		return "testing"
	case 0.85:
		return "exploration"
	default:
		return "default"
	}
}

// estimateMilestonePct folds the milestone ladder into its strongest
// reached percentage: FirstCommit 25, TestsStarted 45, TestsPassed 65,
// ReviewLaunched 75, PROpened 85, CI passed 95.
func estimateMilestonePct(m estimateMilestones) (int, bool) {
	pct, have := 0, false
	set := func(hit bool, v int) {
		if hit && v > pct {
			pct, have = v, true
		}
	}
	set(m.FirstCommit, 25)
	set(m.TestsStarted, 45)
	set(m.TestsPassed, 65)
	set(m.ReviewLaunched, 75)
	set(m.PROpened, 85)
	set(m.CIState == "passed", 95)
	return pct, have
}

// estimateComparableDurations pools durations of comparable sessions
// from the cost history: same repo, kind "pass", outcome "pr". This
// issue's own earlier attempts count at most once — an issue that
// restarts repeatedly must not saturate the pool with its own pace.
func estimateComparableDurations(history []costRecord, repo, issue string) []float64 {
	durs := make([]float64, 0, len(history))
	seenOwn := false
	for _, rec := range history {
		if rec.Repo != repo || rec.Kind != "pass" || rec.Outcome != "pr" {
			continue
		}
		if rec.DurationS <= 0 {
			continue
		}
		if rec.Issue == issue {
			if seenOwn {
				continue
			}
			seenOwn = true
		}
		durs = append(durs, rec.DurationS)
	}
	return durs
}

// estimateHistoryModel is the no-tracker fallback: with a session
// anchor and a comparable-duration median, elapsed wall time against
// that median still bounds progress (capped 90%). Confidence is low
// and the interval wide — a number with no tracker behind it.
func estimateHistoryModel(in estimateModelInputs) (StepEstimate, bool) {
	comps := estimateComparableDurations(in.History, in.Repo, in.Issue)
	medianS := 0.0
	if m, ok := StatsMedian(comps); ok {
		medianS = m
	}
	if len(comps) == 0 || in.Started.IsZero() || medianS <= 0 {
		return StepEstimate{}, false
	}
	elapsed := in.Now.Sub(in.Started)
	if elapsed < 0 {
		elapsed = 0
	}
	raw := Clamp01(float64(elapsed)/(medianS*float64(time.Second))) * estimateHistoryOnlyCapPct
	percent := int(math.Round(raw))
	low, high := percent-25, percent+25
	if low < 0 {
		low = 0
	}
	if high > 100 {
		high = 100
	}
	etaMid := medianS * (1 - raw/100)
	if etaMid < 0 {
		etaMid = 0
	}
	return StepEstimate{
		Percent: percent,
		Low:     low,
		High:    high,
		// no tracker: the estimate never rises past medium — it is
		// elapsed wall time talking, not work items.
		Confidence: "low",
		EtaLow:     math.Max(0, etaMid*0.65),
		EtaHigh:    etaMid * 1.35,
		Signals: []estimateSignal{
			{Name: "progress", Value: raw, Weight: 1,
				Note: "elapsed against the comparable median (no tracker plan)"},
			{Name: "history", Value: float64(len(comps)), Weight: 1,
				Note: "comparable sessions behind the history-only estimate"},
			{Name: "eta", Value: etaMid, Weight: 0.35,
				Note: "remaining median duration ±relative spread"},
		},
	}, true
}

func estimateConfidenceLabel(conf float64) string {
	switch {
	case conf >= 0.65:
		return "high"
	case conf >= 0.4:
		return "medium"
	default:
		return "low"
	}
}

// Clamp01 clamps a ratio into [0,1]: estimate inputs (hit shares,
// replay rates) arrive hand-written or scraped and never get to blow
// a scale.
func Clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}
