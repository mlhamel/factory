package queue

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/teamplan"
)

// Issue #1136: a failed team-slice worker gets an autopsy. The park
// that materializes a needs-human slice also records, on the parent
// tracker's comment ledger, the failure class plus EXACTLY ONE bounded
// next action per slice: the first park proposes retrying the slice
// after a material change, the second shrinking it, and the third and
// later record the single-agent fallback decision (reusing the
// teamplan fallback machinery) so the parent's one remaining route is
// on the ledger too. Records travel in the team-autopsy fence, oldest
// first — a later record supersedes an earlier one per slice, and the
// ladder indexes on the records already present, so the autopsy itself
// never spawns an unbounded retry loop. The recording is best-effort:
// the park has already succeeded, so a refused comment warns and
// continues, and a body without the slice marker records nothing.

// The next actions the autopsy ladder names, one per record: exactly
// one bounded action per failure, never an automatic retry.
const (
	teamAutopsyNextRetry    = "retry-differently"
	teamAutopsyNextShrink   = "shrink"
	teamAutopsyNextFallback = "single-agent fallback"
)

// teamautopsyRecord is one failed slice's autopsy, posted in a
// team-autopsy fence on the parent tracker: the failure class the
// post-pass autopsy classified, the single next action the ladder
// names for this slice's park count, and the one-line guidance to act
// on. Field order is the canonical key order, like the other team
// records.
type teamautopsyRecord struct {
	Slice    string `json:"slice"`
	Issue    string `json:"issue"`
	Class    string `json:"class"`
	Next     string `json:"next"`
	Guidance string `json:"guidance"`
	Detail   string `json:"detail"`
	Time     string `json:"time"`
}

// marshal renders the record canonically. It cannot fail today — the
// struct holds only marshalable strings — and stays error-bearing to
// match the teamplan record conventions.
func (r teamautopsyRecord) marshal() ([]byte, error) {
	return json.Marshal(&r)
}

// teamAutopsyDecide is the bounded next-action ladder, indexed on how
// many autopsy records the slice already carries: the first park names
// a different approach, the second a smaller slice, the third and
// later the single-agent fallback. Every record names exactly one
// action; the ladder terminates in the fallback record — no rung asks
// for another identical retry, and no rung requeues anything by
// itself.
func teamAutopsyDecide(prior int) (next, guidance string) {
	switch {
	case prior == 0:
		return teamAutopsyNextRetry,
			"one more pass on this slice, changing the approach the class names — never the same shape again"
	case prior == 1:
		return teamAutopsyNextShrink,
			"narrow or split this slice so one pass can land it — the slice is too wide, not merely unlucky"
	default:
		return teamAutopsyNextFallback,
			"stop working the plan's slices: take the parent back on the ordinary single-agent drain and integrate the landed slices on the existing machinery"
	}
}

// teamAutopsyMarkerOf parses the slice body's own marker — the first
// section the expansion rendered, "Team slice `id` of the validated
// team plan recorded on #parent" — into its slice id and parent
// tracker. ok is false for a not-a-slice body: the autopsy machinery
// is a no-op off the team path.
func teamAutopsyMarkerOf(body string) (slice string, parent int, ok bool) {
	const head = "Team slice `"
	const tail = "` of the validated team plan recorded on #"
	i := strings.Index(body, head)
	if i < 0 {
		return "", 0, false
	}
	rest := body[i+len(head):]
	j := strings.Index(rest, tail)
	if j < 0 {
		return "", 0, false
	}
	slice = rest[:j]
	if slice == "" || strings.ContainsAny(slice, " \n\t`") {
		return "", 0, false
	}
	rest = rest[j+len(tail):]
	k := strings.IndexByte(rest, ':')
	if k <= 0 {
		return "", 0, false
	}
	parent, err := strconv.Atoi(strings.TrimSpace(rest[:k]))
	if err != nil || parent <= 0 {
		return "", 0, false
	}
	return slice, parent, true
}

// teamAutopsyRecords lists every parseable autopsy record across the
// comment ledger, oldest first: the newest per slice is the one that
// counts.
func teamAutopsyRecords(comments []reconComment) []teamautopsyRecord {
	var out []teamautopsyRecord
	for _, c := range comments {
		for _, raw := range fencedAll(c.Body, teamAutopsyFence) {
			var rec teamautopsyRecord
			if err := json.Unmarshal([]byte(raw), &rec); err == nil && rec.Slice != "" {
				out = append(out, rec)
			}
		}
	}
	return out
}

// teamAutopsyPriors counts the autopsy records a slice already
// carries — the ladder's index.
func teamAutopsyPriors(comments []reconComment, slice string) int {
	n := 0
	for _, rec := range teamAutopsyRecords(comments) {
		if rec.Slice == slice {
			n++
		}
	}
	return n
}

// teamAutopsyPlan is the pure autopsy decision for one failed slice:
// it requires an eligible team ledger (a non-team parent records
// nothing), counts the slice's prior autopsies, and returns the record
// to post plus — from the ladder's third rung on — the single-agent
// fallback decision the parent's return to the ordinary drain path
// needs. failures is the slice's park count at decision time (the
// priors plus this one).
func teamAutopsyPlan(comments []reconComment, slice, issue, class, evidence string, now time.Time) (rec teamautopsyRecord, decision *teamplan.FallbackDecision, failures int, ok bool) {
	if _, verdict := teamEligibleVerdict(comments); !verdict {
		return teamautopsyRecord{}, nil, 0, false
	}
	prior := teamAutopsyPriors(comments, slice)
	next, guidance := teamAutopsyDecide(prior)
	rec = teamautopsyRecord{
		Slice:    slice,
		Issue:    issue,
		Class:    autopsyClamp(class),
		Next:     next,
		Guidance: guidance,
		Detail:   autopsyClamp(evidence),
		Time:     now.UTC().Format(time.RFC3339),
	}
	if next != teamAutopsyNextFallback {
		return rec, nil, prior + 1, true
	}
	decision = &teamplan.FallbackDecision{
		Reason:          fmt.Sprintf("slice `%s` failed %d times (class %s) — the bounded autopsy ladder ends here", slice, prior+1, rec.Class),
		SingleAgentPath: teamSingleAgentPath,
	}
	return rec, decision, prior + 1, true
}

// teamAutopsyComment renders the parent comment: the readable verdict
// line, the machine-parseable autopsy fence and — past the ladder's
// second rung — the fallback fence, so one parked slice's one autopsy
// comment carries both records.
func teamAutopsyComment(rec teamautopsyRecord, decision *teamplan.FallbackDecision, failures int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "queue: slice autopsy — `%s` (issue #%s) failed as `%s`; next action: %s. %s\n",
		rec.Slice, rec.Issue, rec.Class, rec.Next, rec.Guidance)
	if payload, err := rec.marshal(); err == nil {
		b.WriteString(fenceRecord(teamAutopsyFence, payload))
	}
	if decision != nil {
		fmt.Fprintf(&b, "\n%d failures — the parent falls back to a single-agent drain; the landed slices integrate as usual.\n", failures)
		if payload, err := decision.Marshal(); err == nil {
			b.WriteString(fenceRecord(teamfallbackFence, payload))
		}
	}
	return b.String()
}

// teamAutopsyPark records the failed-worker autopsy onto the parent
// tracker after a successful park of a team slice. Best effort in both
// directions: a body without the slice marker records nothing, and a
// refused read or comment warns (the failing child's own block comment
// already names the class) while keeping the park intact.
func teamAutopsyPark(e *Env, repo, n, body, class, evidence string, say func(string)) {
	slice, parent, ok := teamAutopsyMarkerOf(body)
	if !ok {
		return
	}
	comments, err := teamComments(e, repo, strconv.Itoa(parent))
	if err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING slice autopsy not recorded — the parent tracker #%d's comments refused: %v\n", n, parent, err))
		return
	}
	rec, decision, failures, ok := teamAutopsyPlan(comments, slice, n, class, evidence, time.Now())
	if !ok {
		return
	}
	if _, err := ghFatal(e, "issue", "comment", strconv.Itoa(parent), "--repo", repo, "--body", teamAutopsyComment(rec, decision, failures)); err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING slice autopsy not recorded on tracker #%d (%v)\n", n, parent, err))
		return
	}
	say(fmt.Sprintf("queue: issue #%s: slice autopsy recorded on tracker #%d — class %s, next: %s\n", n, parent, rec.Class, rec.Next))
}
