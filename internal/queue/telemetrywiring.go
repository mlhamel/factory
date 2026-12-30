package queue

import (
	"encoding/json"
	"time"

	"github.com/mlhamel/factory/internal/queue/telemetry"
)

// The cost/estimate slice moved to internal/queue/telemetry (#1186):
// the drainer's cost ledger and log-estimate model, first tranche of
// the #1182 decomposition — a pure move with no behavior change. Queue
// keeps its call-site spellings through the type aliases, const
// redeclares, var aliases and wrapper funcs below (the teamwiring
// pattern), so pricing, rollup, stats, the backtests, live view and
// the renderers are untouched. telemetry's own wiring file re-points
// the moved bodies at the post-#1249 leaf homes. cost_test.go stays in
// core: the audit found it tied to the drain-harness fixtures (and a
// sayCapture provider for other core tests), so harness drag-along was
// off the table; cost coverage keeps running here through these
// wrappers.

type (
	costEntry           = telemetry.CostEntry
	stepEstimate        = telemetry.StepEstimate
	trackerTodo         = telemetry.TrackerTodo
	trackerInput        = telemetry.TrackerInput
	estimateCacheEntry  = telemetry.EstimateCacheEntry
	estimateModelInputs = telemetry.EstimateModelInputs
)

const (
	estimateQuietWindow          = telemetry.EstimateQuietWindow
	estimateNeutralDuration      = telemetry.EstimateNeutralDuration
	estimateBaseHalfPct          = telemetry.EstimateBaseHalfPct
	estimateBaseConfidence       = telemetry.EstimateBaseConfidence
	estimateMilestoneConflictPct = telemetry.EstimateMilestoneConflictPct
)

var (
	costPromptDigest = telemetry.CostPromptDigest
	costSeconds      = telemetry.CostSeconds
	recordCost       = telemetry.RecordCost
)

func appendCost(e *Env, rec costRecord) error {
	return telemetry.AppendCost(e, rec)
}

func readCostEntries(path string) ([]costEntry, int, int, error) {
	return telemetry.ReadCostEntries(path)
}

func costIssueText(raw json.RawMessage) string {
	return telemetry.CostIssueText(raw)
}

func costIssueNumber(raw json.RawMessage) int64 {
	return telemetry.CostIssueNumber(raw)
}

func parseTrackerTodos(input []byte) []trackerTodo {
	return telemetry.ParseTrackerTodos(input)
}

func estimateFromTodos(todos []trackerTodo) (stepEstimate, bool) {
	return telemetry.EstimateFromTodos(todos)
}

func eventTime(ev *logEvent) time.Time {
	return telemetry.EventTime(ev)
}

func readEstimate(logFile string, now time.Time) (est stepEstimate, at time.Time, ok bool) {
	return telemetry.ReadEstimate(logFile, now)
}

func scanTrackerEvents(logFile string, entry estimateCacheEntry) estimateCacheEntry {
	return telemetry.ScanTrackerEvents(logFile, entry)
}

func parseToolUseLine(line []byte) *logEvent {
	return telemetry.ParseToolUseLine(line)
}

func estimateAgo(d time.Duration) string {
	return telemetry.EstimateAgo(d)
}

func estimateFromState(in estimateModelInputs) (stepEstimate, bool) {
	return telemetry.EstimateFromState(in)
}

func estimateComparableDurations(history []costRecord, repo, issue string) []float64 {
	return telemetry.EstimateComparableDurations(history, repo, issue)
}
