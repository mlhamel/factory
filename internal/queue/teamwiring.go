package queue

import (
	"time"

	"github.com/mlhamel/factory/internal/queue/drainprompt"
	"github.com/mlhamel/factory/internal/queue/logfmt"
	"github.com/mlhamel/factory/internal/queue/numutil"
	"github.com/mlhamel/factory/internal/queue/team"
	"github.com/mlhamel/factory/internal/teamplan"
)

// The team slice moved to internal/queue/team (#1187): the scout
// episode, the tracker walk, the expansion and the autopsy are pure
// moves out of teamgate.go, teamstatus.go, teamexpand.go and
// teamautopsy.go — behavior unchanged. Queue keeps its call-site
// spellings through the aliases, wrapper funcs and const redeclares
// below, and its init wires the team seams to queue's own gh and
// bookkeeping plumbing.

func init() {
	team.GhFatal = ghFatal
	team.GhApp = GhApp
	team.RelabelIssue = RelabelIssue
	team.RelabelIssueAdds = RelabelIssueAdds
	team.ReconSubIssues = reconSubIssues
	team.ReconNames = reconNames
	team.AutopsyClamp = autopsyClamp
	team.ParseBlockedBy = ParseBlockedBy
	team.BlockIssue = blockIssue
	team.RecordCost = recordCost
}

// Type aliases for the shared defs that moved: queue spells them by
// their former names and passes them across the package boundary.
type (
	teamReview        = team.Review
	teamautopsyRecord = team.AutopsyRecord
	teamLabelNames    = team.LabelNames
	teamTrackerStatus = team.TrackerStatus

	ghLabel         = team.GhLabel
	reconComment    = team.ReconComment
	reconSubIssue   = team.ReconSubIssue
	ghSubState      = team.GhSubState
	trackerChildren = team.TrackerChildren
	costRecord      = team.CostRecord
)

// Fence and state constants redeclared off the moved definitions.
const (
	teamplanFence      = team.PlanFence
	teamverdictFence   = team.VerdictFence
	teamfallbackFence  = team.FallbackFence
	teamAutopsyFence   = team.AutopsyFence
	teamexpansionFence = team.ExpansionFence
	teamrefusalFence   = team.RefusalFence

	teamSlicePending = team.SlicePending
	teamSliceReady   = team.SliceReady
	teamSliceRunning = team.SliceRunning
	teamSliceBlocked = team.SliceBlocked
	teamSliceFailed  = team.SliceFailed
	teamSliceDone    = team.SliceDone

	teamAutopsyNextRetry    = team.NextRetry
	teamAutopsyNextShrink   = team.NextShrink
	teamAutopsyNextFallback = team.NextFallback
)

const teamSingleAgentPath = team.SingleAgentPath

// Wrapper funcs keep queue's call-site spellings over the moved bodies.
func fenceRecord(info string, payload []byte) string { return team.FenceRecord(info, payload) }

func lastFence(body, info string) (string, bool) { return team.LastFence(body, info) }

func lastFenced(comments []reconComment, info string) (string, bool) {
	return team.LastFenced(comments, info)
}

func fencedAll(body, info string) []string { return team.FencedAll(body, info) }

func teamGate(plan teamplan.Plan) (bool, string) { return team.Gate(plan) }

func reviewTeamScout(comments []reconComment) teamReview { return team.ReviewScout(comments) }

func teamComments(e *Env, repo, n string) ([]reconComment, error) {
	return team.Comments(e, repo, n)
}

func teamScoutEpisode(e *Env, repo string, t *drainTask, usage sessionUsage, duration float64, say func(string)) (bool, error) {
	return team.ScoutEpisode(e, repo, team.Episode{
		Issue:     t.n,
		LogFile:   t.logFile,
		TokensIn:  usage.tokensIn,
		TokensOut: usage.tokensOut,
		Duration:  duration,
		Say:       say,
	})
}

func trackerTeamStatuses(children map[int]trackerChildren, labels teamLabelNames) map[int]teamTrackerStatus {
	return team.TrackerStatuses(children, labels)
}

func teamStatusTrackerLines(e *Env, numbers []string, kids map[int]trackerChildren) []string {
	return team.StatusTrackerLines(e, numbers, kids)
}

func teamTrackerGuard(e *Env, repo string, number int, say func(string)) {
	team.TrackerGuard(e, repo, number, say)
}

func teamLandedSplit(subs []reconSubIssue) (landed, notLanded []int) {
	return team.LandedSplit(subs)
}

func teamSliceBody(parent int, s teamplan.Slice, plan teamplan.Plan, deps []string) string {
	return team.SliceBody(parent, s, plan, deps)
}

func teamChildState(child ghSubState, labels teamLabelNames) string {
	return team.ChildState(child, labels)
}

func teamLabelNamesOf(e *Env) teamLabelNames { return team.LabelNamesOf(e) }

func teamTrackerView(comments []reconComment, children trackerChildren, labels teamLabelNames) (teamTrackerStatus, bool) {
	return team.TrackerView(comments, children, labels)
}

func teamTrackerViewOf(plan teamplan.Plan, children trackerChildren, labels teamLabelNames) teamTrackerStatus {
	return team.TrackerViewOf(plan, children, labels)
}

func annotateTeamAutopsy(st teamTrackerStatus, comments []reconComment) teamTrackerStatus {
	return team.AnnotateAutopsy(st, comments)
}

func teamAutopsyDecide(prior int) (next, guidance string) { return team.AutopsyDecide(prior) }

func teamAutopsyMarkerOf(body string) (slice string, parent int, ok bool) {
	return team.MarkerOf(body)
}

func teamAutopsyRecords(comments []reconComment) []teamautopsyRecord {
	return team.Records(comments)
}

func teamAutopsyPriors(comments []reconComment, slice string) int {
	return team.Priors(comments, slice)
}

func teamAutopsyPlan(comments []reconComment, slice, issue, class, evidence string, now time.Time) (rec teamautopsyRecord, decision *teamplan.FallbackDecision, failures int, ok bool) {
	return team.Plan(comments, slice, issue, class, evidence, now)
}

func teamAutopsyComment(rec teamautopsyRecord, decision *teamplan.FallbackDecision, failures int) string {
	return team.Comment(rec, decision, failures)
}

func teamAutopsyPark(e *Env, repo, n, body, class, evidence string, say func(string)) {
	team.Park(e, repo, n, body, class, evidence, say)
}

// Shared defs moved to leaf packages (#1248): the producer log shape
// (logfmt), the tiny numeric helpers (numutil) and the drain-prompt
// template (drainprompt) keep their call-site spellings through the
// aliases, const redeclares and wrapper funcs below.
type (
	logEvent      = logfmt.LogEvent
	logEventPart  = logfmt.LogEventPart
	logEventJob   = logfmt.LogEventJob
	toolPartState = logfmt.ToolPartState
	tokenTotals   = logfmt.TokenTotals
)

const (
	// maxLogValueRunes and promptTemplate are consts, so these are
	// pure redeclares — value-identical (cost.go's prompt digest
	// never changes).
	maxLogValueRunes = logfmt.MaxLogValueRunes
	promptTemplate   = drainprompt.PromptTemplate
)

func oneLine(s string) string { return logfmt.OneLine(s) }

func truncLogValue(s string) string { return logfmt.TruncLogValue(s) }

func clamp01(v float64) float64 { return numutil.Clamp01(v) }

func statsMedian(xs []float64) (float64, bool) { return numutil.StatsMedian(xs) }
