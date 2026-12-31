package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The contract backtest (#1035): a replay of the checkpoint /
// phase-budget / autopsy / size-gate contract over the per-repo data
// the drainer already records — costs.jsonl, unproductive-state.json
// and the session logs — rendered as one deterministic report.
//
// It exists to answer the #1035 acceptance sentence — unproductive
// passes, repeat failures on the same issue, time to first checkpoint,
// autopsy classes, split-before-ready rate, recovered WIP rate — on
// recorded evidence, the way estimateBacktest (#987) replays its
// scoring corpus. Like that precedent it is a test-only harness: no
// CLI wiring, callable from its own test and any future report tool.
//
// Determinism contract: every timestamp comes from an input (a cost
// record's time, a log line's timestamp, a pass stamp) — never
// clock.Now, never a file mtime. The same corpus renders the same
// report byte for byte.
//
// Advisory contract: the harness reads three corpora and writes
// nothing — no queue state mutation, no gate, no relabel. The metrics
// are evidence for humans reviewing the contract, computed like this:
//
//   - unproductive passes: the state file's per-issue tally (the file
//     keeps only the newest unproductivePassesKept passes per issue —
//     older evidence lives in the issue thread, so the report says so)
//   - autopsy classes: every recorded pass's class, counted per pass
//     so the repeat shape is visible (provider-stall ×4)
//   - repeat failures on the same issue: cost records whose outcome
//     shipped nothing — anything but "pr", "done" or empty — grouped
//     by issue and time-sorted; the issue's first failing record is
//     the first failure, the rest are repeats
//   - time to first checkpoint: for pass records whose session log is
//     present, the first tool_use line whose input hint is a git push —
//     the pushed-commit half of the #1031 checkpoint contract — minus
//     the log's first event timestamp (the logbook half of a
//     checkpoint is not session-log data, so the metric names what it
//     measures)
//   - split-before-ready rate: among issues with a recorded split-rung
//     declaration ("split smaller first milestone", "narrower
//     scope/split" on a pass), the share with no shipped `pr` cost
//     record predating the declaration stamp — split declared while
//     nothing was ready. A record whose NextMaterial is pinned to a
//     split rung but whose declaring pass was evicted is shown as
//     pinned; it has no stamp to evaluate and stays out of the rate
//   - recovered WIP rate: unproductive passes whose record carries
//     salvage evidence — a filed artifact, a salvage file list, or a
//     surviving session branch (branch-only salvage is refused on
//     missing-checkpoint and provider-stall passes: those classes mean
//     the WIP never left the slot, so it was lost, not recovered)
//   - human override declarations: passes that declared the human
//     override rung, and records pinned to it — the recorded surface
//     of the override path documented in docs/queue-drainer.md

// contractBacktestInput names the three corpora. Any of them may be
// empty; the report's counters record what was absent.
type contractBacktestInput struct {
	CostFile         string // costs.jsonl (optional)
	UnproductiveFile string // unproductive-state.json (optional)
	LogDir           string // session-log directory (optional)
}

// contractBacktestSession is one paired session log: the log's first
// event timestamp anchors the start, and the first git-push tool_use
// timestamp is the first pushed checkpoint (zero when the log carries
// none — a stalled session, say).
type contractBacktestSession struct {
	LogName         string
	Issue           string
	Start           time.Time
	FirstCheckpoint time.Time
}

// contractBacktestIssue is one issue's rollup: its pass history from
// the state file, decorated with the costs-side readiness and the
// contract metrics that key off it.
type contractBacktestIssue struct {
	Issue       string
	Passes      int
	Parked      bool
	Classes     []string  // distinct recorded classes, sorted
	SplitRung   bool      // a split rung was declared or pinned for this issue
	Declaration time.Time // the newest split declaration stamp; zero when pinned only
	Ready       bool      // a `pr` cost record exists
	ReadyBefore bool      // a `pr` record exists predating the declaration
	Recovered   int       // passes with salvage evidence
}

// contractBacktestReport is the whole replay: headline counters, the
// metric aggregates and the per-issue detail rows.
type contractBacktestReport struct {
	CostRecords       int
	Failures          int // cost records with a failing outcome
	FirstFailures     int
	RepeatFailures    int
	FirstMeanS        float64 // mean duration of first failures, seconds
	RepeatMeanS       float64 // mean duration of repeat failures, seconds
	FirstDurationMax  float64 // worst first failure, seconds
	RepeatDurationMax float64

	Issues           []contractBacktestIssue
	Passes           int
	SplitIssues      int // issues that ever reached a split rung (declared or pinned)
	SplitDeclared    int // issues with a recorded split declaration stamp
	SplitBeforeReady int // issues declared for split with no pr predating the stamp

	RecoveredN int
	OverrideN  int // human-override declarations (passes + pins)

	ClassCounts     map[string]int
	Sessions        []contractBacktestSession
	CheckpointN     int // paired logs with a pushed checkpoint
	CheckpointMeanS float64
	CheckpointMaxS  float64
}

// contractSplitRungs lists the split material rungs the autopsy
// ladders (autopsy.go's class → rungs table) offer; the metric keeps
// its own copy of the two split-shaped strings.
var contractSplitRungs = []string{"split smaller first milestone", "narrower scope/split"}

// contractBacktest runs the replay. Nothing it reads is written
// back; read failures degrade to a shorter report.
func contractBacktest(in contractBacktestInput) contractBacktestReport {
	rep := contractBacktestReport{ClassCounts: map[string]int{}}
	state := contractBacktestReadState(in.UnproductiveFile)
	costs := contractBacktestReadCosts(in.CostFile)
	rep.CostRecords = len(costs)

	// — first vs repeat failures from the cost corpus —
	perIssue := map[string][]costRecord{}
	for _, rec := range costs {
		if contractFailureOutcome(rec.Outcome, rec.Kind) {
			perIssue[rec.Issue] = append(perIssue[rec.Issue], rec)
		}
	}
	for _, recs := range perIssue {
		slicesSortStable(recs)
		for i, rec := range recs {
			rep.Failures++
			if i == 0 {
				rep.FirstFailures++
				rep.FirstMeanS = contractMean(rep.FirstMeanS, rep.FirstFailures-1, rec.DurationS)
				if rec.DurationS > rep.FirstDurationMax {
					rep.FirstDurationMax = rec.DurationS
				}
			} else {
				rep.RepeatFailures++
				rep.RepeatMeanS = contractMean(rep.RepeatMeanS, rep.RepeatFailures-1, rec.DurationS)
				if rec.DurationS > rep.RepeatDurationMax {
					rep.RepeatDurationMax = rec.DurationS
				}
			}
		}
	}

	// Ready map: which issues ever shipped a pr, at their earliest pr.
	readyAt := map[string]time.Time{}
	for _, rec := range costs {
		if rec.Outcome != "pr" {
			continue
		}
		ts := contractCostTime(rec)
		if prev, ok := readyAt[rec.Issue]; !ok || ts.Before(prev) {
			readyAt[rec.Issue] = ts
		}
	}

	// — state-file side: passes, classes, split rungs, WIP recovery —
	keys := make([]string, 0, len(state))
	for issue := range state {
		keys = append(keys, issue)
	}
	sort.Slice(keys, func(i, j int) bool { return contractIssueLess(keys[i], keys[j]) })

	for _, issue := range keys {
		rec := state[issue]
		roll := contractBacktestIssue{
			Issue:  issue,
			Parked: rec.Parked,
			Passes: len(rec.Passes),
		}
		declared := false
		for _, pass := range rec.Passes {
			rep.Passes++
			if pass.Class != "" {
				rep.ClassCounts[pass.Class]++
				if !contractClassIn(roll.Classes, pass.Class) {
					roll.Classes = append(roll.Classes, pass.Class)
				}
			}
			if contractRecoveredPass(pass) {
				roll.Recovered++
				rep.RecoveredN++
			}
			if pass.Material == unproductiveMaterialHuman {
				rep.OverrideN++
			}
			if contractDeclaredSplit(pass.Material) {
				declared = true
				if ts, ok := claimedAtFromStamp(pass.Stamp); ok && ts.After(roll.Declaration) {
					roll.Declaration = ts
				}
			}
		}
		roll.SplitRung = declared || contractDeclaredSplit(rec.NextMaterial)
		if rec.NextMaterial == unproductiveMaterialHuman {
			rep.OverrideN++
		}
		sort.Strings(roll.Classes)
		if roll.SplitRung {
			rep.SplitIssues++
		}
		if declared && !roll.Declaration.IsZero() {
			rep.SplitDeclared++
			if t, ok := readyAt[issue]; ok {
				roll.Ready = true
				roll.ReadyBefore = t.Before(roll.Declaration)
			}
			if !roll.ReadyBefore {
				rep.SplitBeforeReady++
			}
		}
		rep.Issues = append(rep.Issues, roll)
	}

	// — paired session logs: time to first checkpoint —
	contractPairLogs(in.LogDir, state, &rep)

	return rep
}

// slicesSortStable orders one issue's failing records
// deterministically (contractCostBefore) before the index-0 walk.
func slicesSortStable(recs []costRecord) {
	sort.SliceStable(recs, func(i, j int) bool {
		return contractCostBefore(recs[i], recs[j])
	})
}

// contractMean folds one observation into a running mean.
func contractMean(old float64, prevN int, x float64) float64 {
	return (old*float64(prevN) + x) / float64(prevN+1)
}

// contractClassIn reports whether classes already holds one.
func contractClassIn(classes []string, class string) bool {
	for _, c := range classes {
		if c == class {
			return true
		}
	}
	return false
}

// contractFailureOutcome reports whether one cost record ended
// without shipping. The pass-session vocabulary is pr / needs-human /
// timeout / error / stalled / interrupted and the review-family
// vocabulary is done / timeout / error / stalled; an empty outcome or
// an empty kind line is not evidence.
func contractFailureOutcome(outcome, kind string) bool {
	if outcome == "pr" || outcome == "done" {
		return false
	}
	return outcome != "" && kind != ""
}

// contractDeclaredSplit reports whether one material rung (declared
// or pinned) names a split rung.
func contractDeclaredSplit(material string) bool {
	for _, rung := range contractSplitRungs {
		if material == rung {
			return true
		}
	}
	return false
}

// contractRecoveredPass applies the salvage-evidence definition: a
// filed artifact, a salvage file list, or a surviving session branch.
// A branch alone is not salvage on a missing-checkpoint pass (that
// class classifies an unpushed log — the branch never left the slot)
// nor on a provider-stall pass (no work trail at all — #1035's four
// recorded passes are exactly this shape). Either way the WIP was
// lost, not recovered. Artifact/files count on any class.
func contractRecoveredPass(p unproductivePass) bool {
	if p.Artifact != "" || len(p.Files) > 0 {
		return true
	}
	return p.Branch != "" &&
		p.Class != autopsyClassMissingCheckpoint &&
		p.Class != autopsyClassProviderStall &&
		p.Class != autopsyClassToolUnavailable
}

// contractCostBefore orders two failing cost records deterministically:
// parsed time first, the stamp's lexical form as the tiebreak, then a
// deterministic rendering of the whole record so no two records
// compare equal.
func contractCostBefore(a, b costRecord) bool {
	ta, tb := contractCostTime(a), contractCostTime(b)
	if ta != tb {
		return ta.Before(tb)
	}
	if a.Time != b.Time {
		return a.Time < b.Time
	}
	return contractCostKey(a) < contractCostKey(b)
}

// contractCostKey renders one record comparable in the deterministic
// ordering above.
func contractCostKey(rec costRecord) string {
	return strings.Join([]string{rec.Issue, rec.Kind, rec.Outcome,
		strconv.FormatFloat(rec.DurationS, 'f', 3, 64), rec.Reason}, "\x00")
}

// contractCostTime parses a cost record's timestamp; an unparseable
// stamp sorts as the zero time (epoch, before everything).
func contractCostTime(rec costRecord) time.Time {
	ts, err := time.Parse(time.RFC3339, rec.Time)
	if err != nil {
		return time.Time{}
	}
	return ts
}

// contractIssueLess orders issue keys numerically when both are
// numbers, lexically otherwise.
func contractIssueLess(a, b string) bool {
	na, ea := strconv.Atoi(a)
	nb, eb := strconv.Atoi(b)
	if ea == nil && eb == nil {
		return na < nb
	}
	return a < b
}

// contractBacktestReadState reads the unproductive state file with
// the drainer's tolerance: a missing or torn file degrades to an
// empty tally.
func contractBacktestReadState(path string) unproductiveState {
	if path == "" {
		return unproductiveState{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return unproductiveState{}
	}
	var st unproductiveState
	if json.Unmarshal(data, &st) != nil {
		return unproductiveState{}
	}
	return st
}

// contractBacktestReadCosts reads a costs.jsonl the way
// readCostRecords does, without needing an Env.
func contractBacktestReadCosts(path string) []costRecord {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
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

// contractPairLogs pairs every pass's session log under dir and fills
// the report's session rows and checkpoint aggregates. A pass whose
// log is gone (reaped dead sessions) is skipped — the render reports
// the paired count, so unpaired passes stay visible.
func contractPairLogs(dir string, state unproductiveState, rep *contractBacktestReport) {
	if dir == "" {
		return
	}
	keys := make([]string, 0, len(state))
	for issue := range state {
		keys = append(keys, issue)
	}
	sort.Slice(keys, func(i, j int) bool { return contractIssueLess(keys[i], keys[j]) })
	for _, issue := range keys {
		rec := state[issue]
		for _, p := range rec.Passes {
			name := filepath.Base(p.LogFile)
			if name == "" || name == "." {
				name = fmt.Sprintf("issue-%s-%s.log", issue, p.Stamp)
			}
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			sess, ok := contractScanLog(name, issue, data)
			if !ok {
				continue
			}
			rep.Sessions = append(rep.Sessions, sess)
			if !sess.FirstCheckpoint.IsZero() {
				rep.CheckpointN++
			}
		}
	}
	sort.Slice(rep.Sessions, func(i, j int) bool {
		return rep.Sessions[i].LogName < rep.Sessions[j].LogName
	})
	var total, max float64
	for _, sess := range rep.Sessions {
		if sess.FirstCheckpoint.IsZero() || sess.Start.IsZero() {
			continue
		}
		d := sess.FirstCheckpoint.Sub(sess.Start).Seconds()
		if d < 0 {
			d = 0 // a clock-skewed line never makes the mean negative
		}
		total += d
		if d > max {
			max = d
		}
	}
	if rep.CheckpointN > 0 {
		rep.CheckpointMeanS = total / float64(rep.CheckpointN)
		rep.CheckpointMaxS = max
	}
}

// contractScanLog walks one session log once: the first event
// timestamp anchors the session start and the first tool_use line
// whose input hint carries a git push is the first pushed checkpoint.
// Torn-tail discipline mirrors the estimate tracker: the unterminated
// last line is not consumed.
func contractScanLog(name, issue string, data []byte) (contractBacktestSession, bool) {
	sess := contractBacktestSession{LogName: name, Issue: issue}
	end := strings.LastIndexByte(string(data), '\n')
	if end < 0 {
		return sess, false
	}
	for _, line := range strings.Split(string(data[:end]), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev logEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ts := eventTime(&ev); !ts.IsZero() {
			if sess.Start.IsZero() || ts.Before(sess.Start) {
				sess.Start = ts
			}
			if ev.Type == "tool_use" &&
				(sess.FirstCheckpoint.IsZero() || ts.Before(sess.FirstCheckpoint)) {
				if _, hint, ok := toolInputHint(&ev); ok &&
					strings.Contains(strings.ToLower(hint), "git push") {
					sess.FirstCheckpoint = ts
				}
			}
		}
	}
	if sess.Start.IsZero() {
		return sess, false
	}
	return sess, true
}

// contractBacktestRender lays the report out deterministically: the
// same report struct always renders byte-identical text.
func contractBacktestRender(rep contractBacktestReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "contract backtest — %d cost record(s) read, %d failing: %d first, %d repeat\n",
		rep.CostRecords, rep.Failures, rep.FirstFailures, rep.RepeatFailures)
	fmt.Fprintf(&b, "  first failures:  mean %s (max %s)\n",
		contractSeconds(rep.FirstFailures, rep.FirstMeanS), contractSeconds(rep.FirstFailures, rep.FirstDurationMax))
	fmt.Fprintf(&b, "  repeat failures: mean %s (max %s)\n",
		contractSeconds(rep.RepeatFailures, rep.RepeatMeanS), contractSeconds(rep.RepeatFailures, rep.RepeatDurationMax))

	fmt.Fprintf(&b, "unproductive passes — %d over %d issue(s)\n", rep.Passes, len(rep.Issues))
	if len(rep.ClassCounts) == 0 {
		b.WriteString("  autopsy classes: none recorded\n")
	} else {
		b.WriteString("  autopsy classes:\n")
		for _, class := range contractSortedClasses(rep.ClassCounts) {
			fmt.Fprintf(&b, "    %s×%d\n", class, rep.ClassCounts[class])
		}
	}
	if rep.SplitDeclared > 0 {
		fmt.Fprintf(&b, "  split rung before ready: %d/%d declared split issue(s)", rep.SplitBeforeReady, rep.SplitDeclared)
		if pin := rep.SplitIssues - rep.SplitDeclared; pin > 0 {
			fmt.Fprintf(&b, " (+%d pinned without a recorded stamp)", pin)
		}
		b.WriteString("\n")
	} else if rep.SplitIssues > 0 {
		fmt.Fprintf(&b, "  split rung before ready: %d split issue(s), all pinned without a recorded stamp\n", rep.SplitIssues)
	} else {
		b.WriteString("  split rung before ready: no split issue(s)\n")
	}
	if rep.Passes > 0 {
		fmt.Fprintf(&b, "  recovered WIP: %d/%d pass(es) carried salvage evidence\n", rep.RecoveredN, rep.Passes)
		fmt.Fprintf(&b, "  human override rung: %d declaration(s) recorded (the override path)\n", rep.OverrideN)
	}

	fmt.Fprintf(&b, "time to first checkpoint — %d/%d paired log(s) pushed\n", rep.CheckpointN, len(rep.Sessions))
	if rep.CheckpointN > 0 {
		fmt.Fprintf(&b, "  mean first checkpoint %s into the session (max %s)\n",
			contractSeconds(rep.CheckpointN, rep.CheckpointMeanS), contractSeconds(rep.CheckpointN, rep.CheckpointMaxS))
	}
	for _, roll := range rep.Issues {
		fmt.Fprintf(&b, "  #%s: %d pass(es), parked=%v, ready=%v — %s; salvage %d/%d recovered",
			roll.Issue, roll.Passes, roll.Parked, roll.Ready, contractClassList(roll.Classes), roll.Recovered, roll.Passes)
		if !roll.Declaration.IsZero() {
			if roll.ReadyBefore {
				b.WriteString("; split rung reached after ready")
			} else {
				b.WriteString("; split rung reached BEFORE ready")
			}
		} else if roll.SplitRung {
			b.WriteString("; split rung pinned (declaration stamp not recorded)")
		}
		b.WriteString("\n")
		if roll.Passes > unproductivePassesKept {
			fmt.Fprintf(&b, "    (state file keeps the newest %d passes; older evidence is in the issue thread)\n", unproductivePassesKept)
		}
	}
	if len(rep.Issues) == 0 {
		b.WriteString("  no unproductive tally recorded\n")
	}
	return b.String()
}

// contractSortedClasses lists the class counts alphabetically.
func contractSortedClasses(counts map[string]int) []string {
	out := make([]string, 0, len(counts))
	for class := range counts {
		out = append(out, class)
	}
	sort.Strings(out)
	return out
}

// contractClassList renders sorted distinct classes compactly.
func contractClassList(classes []string) string {
	if len(classes) == 0 {
		return "no class recorded"
	}
	return strings.Join(classes, ", ")
}

// contractSeconds renders a mean duration, n/a when nothing measured.
func contractSeconds(n int, mean float64) string {
	if n == 0 {
		return "n/a"
	}
	return strconv.FormatFloat(mean, 'f', 1, 64) + "s"
}
