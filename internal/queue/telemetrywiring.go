package queue

import (
	"time"

	"github.com/mlhamel/factory/internal/queue/telemetry"
)

// The telemetry slice moved to internal/queue/telemetry (#1186): the
// cost ledger, the stats surfaces, the backtest/estimate readers, the
// unproductive tally and the autopsy are pure moves out of cost.go,
// stats.go, rollup.go, estimate*.go, unproductive.go, autopsy.go and
// pricing.go / consume.go — behavior unchanged. Queue keeps its
// call-site spellings through the aliases, wrapper funcs and const
// redeclares below, and its init wires the telemetry seams (GhFatal,
// StatusNow, StampZone, StampPattern, LiveDur) to queue's own
// plumbing, mirroring teamwiring.go's seam idiom.

func init() {
	telemetry.GhFatal = ghFatal
	telemetry.StatusNow = func() time.Time { return statusNow() }
	telemetry.StampZone = func() *time.Location { return stampZone }
	telemetry.StampPattern = stampPattern
	telemetry.LiveDur = liveDur
	telemetry.PromptTemplate = promptTemplate
	telemetry.SlotCheckpoint = slotCheckpoint
	telemetry.CommentPosted = commentPosted
	telemetry.BreakerOpen = breakerOpen
	telemetry.ReconSubIssues = reconSubIssues
	telemetry.RelabelIssue = RelabelIssue
	telemetry.ArgError = ArgError
}

// Type aliases for the shared defs that moved: queue spells them by
// their former names and passes them across the package boundary.
type (
	sessionUsage      = telemetry.SessionUsage
	stallRide         = telemetry.StallRide
	salvageInfo       = telemetry.SalvageInfo
	stepEstimate      = telemetry.StepEstimate
	statsSource       = telemetry.StatsSource
	statsOptions      = telemetry.StatsOptions
	statsCostIndex    = telemetry.StatsCostIndex
	autopsyInfo       = telemetry.AutopsyInfo
	statsJobFrame     = telemetry.StatsJobFrame
	unproductivePass  = telemetry.UnproductivePass
	unproductiveState = telemetry.UnproductiveState
	usageReader       = telemetry.UsageReader
	checkpointInfo    = telemetry.CheckpointInfo
	logEvent          = telemetry.LogEvent
	logEventPart      = telemetry.LogEventPart
	toolPartState     = telemetry.ToolPartState //nolint:unused // stall_test/live_test spell the moved def
)

// Wrapper funcs over the exported moved defs: the queue keeps its
// lowercase call sites (run.go, live.go, watch.go, clean.go, review.go,
// resume.go, checkpoint.go, status.go, progress.go, prompt.go and the
// team/contract wiring) without spelling telemetry's names.
func appendCost(e *Env, rec costRecord) error { return telemetry.AppendCost(e, rec) }

func recordCost(e *Env, rec costRecord, say func(string)) { telemetry.RecordCost(e, rec, say) }

func costSeconds(s float64) float64 { return telemetry.CostSeconds(s) }

func autopsyClamp(s string) string { return telemetry.AutopsyClamp(s) }

func autopsyClassify(info autopsyInfo) (class, evidence string) {
	return telemetry.AutopsyClassify(info)
}

func autopsyGather(e *Env, n, dir, stamp string, rc int, first, runErr, logFile string, salvage salvageInfo, start time.Time) autopsyInfo {
	return telemetry.AutopsyGather(e, n, dir, stamp, rc, first, runErr, logFile, salvage, start)
}

func autopsyReasonClause(class, evidence string) string {
	return telemetry.AutopsyReasonClause(class, evidence)
}

func autopsyRenderPrompt(e *Env, n string) string { return telemetry.AutopsyRenderPrompt(e, n) }

func eventTime(ev *logEvent) time.Time { return telemetry.EventTime(ev) }

func readEstimate(logFile string, now time.Time) (est stepEstimate, at time.Time, ok bool) {
	return telemetry.ReadEstimate(logFile, now)
}

func estimateAgo(d time.Duration) string { return telemetry.EstimateAgo(d) }

func parseStatsArgs(rest []string, now time.Time) (statsOptions, error) {
	return telemetry.ParseStatsArgs(rest, now)
}

func statsSources(e *Env, explicit bool) []statsSource { return telemetry.StatsSources(e, explicit) }

func statsCostRecordsIndex(srcs []statsSource) statsCostIndex {
	return telemetry.StatsCostRecordsIndex(srcs)
}

func statsCostRecordsFrom(srcs []statsSource, repo, digits string) []costRecord {
	return telemetry.StatsCostRecordsFrom(srcs, repo, digits)
}

func statsTerminalRecord(recs []costRecord, start time.Time) (costRecord, bool) {
	return telemetry.StatsTerminalRecord(recs, start)
}

func statsSessionLogs(dir string) []string { return telemetry.StatsSessionLogs(dir) }

func statsMedian(xs []float64) (float64, bool) { return telemetry.StatsMedian(xs) }

func statsJobRepo(e *Env) (string, error) { return telemetry.StatsJobRepo(e) }

func statsJobStart(e *Env, digits string) (string, time.Time) {
	return telemetry.StatsJobStart(e, digits)
}

func statsJobText(label string, f statsJobFrame) string { return telemetry.StatsJobText(label, f) }

func statsJobNoneFrame() statsJobFrame { return telemetry.StatsJobNoneFrame() }

func statsJobRecordedFrame(rec costRecord, rd *usageReader) statsJobFrame {
	return telemetry.StatsJobRecordedFrame(rec, rd)
}

func statsJobLiveFrame(rd *usageReader, recs []costRecord) statsJobFrame {
	return telemetry.StatsJobLiveFrame(rd, recs)
}

func newUsageReader(path string) *usageReader { return telemetry.NewUsageReader(path) }

func unproductiveEnabled(e *Env) bool { return telemetry.UnproductiveEnabled(e) }

func readUnproductive(e *Env) unproductiveState { return telemetry.ReadUnproductive(e) }

func unproductiveAdvance(e *Env, n string, pass unproductivePass) (count int, ok bool) {
	return telemetry.UnproductiveAdvance(e, n, pass)
}

func unproductiveObserve(e *Env, n string, pass unproductivePass) {
	telemetry.UnproductiveObserve(e, n, pass)
}

func unproductiveDrop(e *Env, n string) { telemetry.UnproductiveDrop(e, n) }

func unproductiveGate(e *Env, repo, n, body string, say func(string)) (parked bool, err error) {
	return telemetry.UnproductiveGate(e, repo, n, body, say)
}

func unproductiveDirtyNames(status string) []string {
	return telemetry.UnproductiveDirtyNames(status)
}

// Const redeclares: queue's spellings of the moved constants.
const (
	unproductiveMaxAttempts   = telemetry.UnproductiveMaxAttempts
	unproductiveCommentPrefix = telemetry.UnproductiveCommentPrefix
	unproductivePassesKept    = telemetry.UnproductivePassesKept
	unproductiveMaterialHuman = telemetry.UnproductiveMaterialHuman
	estimateQuietWindow       = telemetry.EstimateQuietWindow
	statsJobNoneState         = telemetry.StatsJobNoneState

	autopsyClassInfrastructure    = telemetry.AutopsyClassInfrastructure
	autopsyClassProviderStall     = telemetry.AutopsyClassProviderStall
	autopsyClassMissingCheckpoint = telemetry.AutopsyClassMissingCheckpoint
	autopsyClassOversize          = telemetry.AutopsyClassOversize
	autopsyClassSlowVerification  = telemetry.AutopsyClassSlowVerification
	autopsyClassImplementation    = telemetry.AutopsyClassImplementation
	autopsyClassAmbiguity         = telemetry.AutopsyClassAmbiguity
	autopsyClassNeedsHumanStop    = telemetry.AutopsyClassNeedsHumanStop
	autopsyClassUnknown           = telemetry.AutopsyClassUnknown
)

// Render/checkpoint lens wrappers: logrender.go, live.go, sandbox.go,
// checkpoint.go, prompt.go and run.go keep their call-site spellings
// of the shorthands and readers that moved to telemetry. sessionLogError
// stays a pure wrapper (transcript read, first error event quote).
func oneLine(s string) string { return telemetry.OneLine(s) }

func truncLogValue(s string) string { return telemetry.TruncLogValue(s) }

func orDash(s string) string { return telemetry.OrDash(s) }

func readCostRecords(e *Env) []costRecord { return telemetry.ReadCostRecords(e) }

func claimedAtFromStamp(stamp string) (time.Time, bool) {
	return telemetry.ClaimedAtFromStamp(stamp)
}

func slotLogbookAt(dir, n, stamp string) time.Time { return telemetry.SlotLogbookAt(dir, n, stamp) }

func slotPhase(dir, n, stamp string) (string, bool) { return telemetry.SlotPhase(dir, n, stamp) }

func logbookPathFor(dir, n, stamp string) string { return telemetry.LogbookPathFor(dir, n, stamp) }

func sessionLogError(transcriptPath string) string { return telemetry.SessionLogError(transcriptPath) }

// writeUnproductive wrapper: the relocated prompt-injection test in
// prompt_test.go seeds a full tally (the only queue-side caller).
func writeUnproductive(e *Env, st unproductiveState) error {
	return telemetry.WriteUnproductive(e, st)
}

// Rollup/Stats re-exports: cmd/factory's argv entry points spell
// queue.Rollup and queue.Stats.
func Rollup(e *Env, args []string) (string, error) { return telemetry.Rollup(e, args) }

func Stats(e *Env, rest []string, explicit bool) (string, error) {
	return telemetry.Stats(e, rest, explicit)
}

// Const redeclare: run.go's drain sentinel spelling.
const drainKind = telemetry.DrainKind
