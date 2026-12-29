package team

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/teamplan"
)

// Team mode is the #1132 opt-in: a claimable issue carrying the
// team-mode label routes a read-only scout session whose drafted team
// plan is judged by the drainer — a validated plan of at least two
// genuinely disjoint slices is recorded as an eligibility verdict and
// the issue is parked for the #1133 expansion, anything else is
// recorded as a fallback decision and the issue goes back on the
// normal single-agent path. Both records travel in their own comment
// fences so the recorded outcome stays readable in the thread — for
// humans and for any pass re-judging later — while the routing itself
// is the team-mode label, which the episode consumes when it records
// whichever verdict.

// The fence info strings team-mode records are exchanged in: the scout
// posts its draft in one teamplan fence; the drainer answers with the
// eligibility judgment in a team-verdict fence or the fallback
// decision in a team-fallback fence.
const (
	PlanFence     = "teamplan"
	VerdictFence  = "team-verdict"
	FallbackFence = "team-fallback"
	AutopsyFence  = "team-autopsy"
)

// SingleAgentPath is the single_agent_path every fallback decision
// names: the issue itself requeues on the ordinary drain path, nothing
// in the team machinery carries it.
const SingleAgentPath = "normal single-agent drain"

// FenceRecord renders one record as a single fenced block. Newlines in
// the payload are carried verbatim; a trailing one is dropped so the
// fence closes on its own line.
func FenceRecord(info string, payload []byte) string {
	return "```" + info + "\n" + strings.TrimRight(string(payload), "\n") + "\n```\n"
}

// LastFence returns the inner text of the last fence with the given
// info string in one markdown body, plus whether one was found. A
// fence opens on a ```info line and closes on the next ``` line: an
// unterminated block is no plan — a truncated draft must not gate.
func LastFence(body, info string) (string, bool) {
	var (
		found bool
		last  string
		rows  []string
		open  bool
	)
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if !open {
			if strings.HasPrefix(trimmed, "```") && strings.TrimSpace(strings.TrimPrefix(trimmed, "```")) == info {
				open, rows = true, nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			found, last, open = true, strings.Join(rows, "\n"), false
			continue
		}
		rows = append(rows, line)
	}
	return last, found
}

// LastFenced returns the inner text of the newest fence with the given
// info string across the comment ledger, oldest first: a later
// comment's fence is the one that counts.
func LastFenced(comments []ReconComment, info string) (string, bool) {
	found, body := false, ""
	for _, c := range comments {
		if text, ok := LastFence(c.Body, info); ok {
			found, body = true, text
		}
	}
	return body, found
}

// FencedAll returns the inner text of every fence with the given info
// string in one markdown body, in order — the ledger-shaped cousin of
// LastFence: where LastFence keeps only the newest record, the
// autopsy's per-slice counts need every record.
func FencedAll(body, info string) []string {
	var (
		rows []string
		open bool
		out  []string
	)
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if !open {
			if strings.HasPrefix(trimmed, "```") && strings.TrimSpace(strings.TrimPrefix(trimmed, "```")) == info {
				open, rows = true, nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			out = append(out, strings.Join(rows, "\n"))
			open = false
			continue
		}
		rows = append(rows, line)
	}
	return out
}

// Gate judges a parsed draft: eligibility is the teamplan
// validator's full pass — roles, an owned slice set, disjoint
// ownership unless a frozen interface covers the boundary, an acyclic
// slice DAG and a DAG-consistent integration order (so "genuinely
// disjoint" is the validator's overlap check, not a re-derivation) —
// plus the #1132 bar of at least two slices: one slice is single-agent
// work in a team-plan costume. The returned reason is the
// fallback-decision reason when eligibility fails.
func Gate(plan teamplan.Plan) (bool, string) {
	if err := plan.Validate(); err != nil {
		return false, "team plan does not validate: " + err.Error()
	}
	if len(plan.Slices) < 2 {
		return false, "team plan carries " + strconv.Itoa(len(plan.Slices)) + " slice(s); team mode needs at least two genuinely disjoint slices"
	}
	return true, ""
}

// Review is the post-scout evaluation the drainer records on the
// issue: the route the episode ends on and the record payload to post
// with it. found=false means the scout posted no plan at all — the
// caller parks the issue instead of recording (the #1136 failure
// machinery is not here).
type Review struct {
	Found    bool
	Eligible bool
	Reason   string // fallback reason when not eligible
	Slices   []string
	Record   []byte
}

// ReviewScout evaluates an episode's comments: the newest teamplan
// fence is parsed and gated; eligible drafts produce a team-verdict
// record naming the slices, everything else — an unparseable draft
// included — produces a team-fallback record with the reason. It
// never touches labels: the caller relabels from the returned route.
func ReviewScout(comments []ReconComment) Review {
	raw, ok := LastFenced(comments, PlanFence)
	if !ok {
		return Review{}
	}
	review := Review{Found: true}
	var reason string
	plan, perr := teamplan.ParsePlan([]byte(raw))
	switch {
	case perr != nil:
		reason = "latest team plan fence does not parse: " + perr.Error()
	default:
		eligible, gateReason := Gate(plan)
		if eligible {
			for _, s := range plan.Slices {
				review.Slices = append(review.Slices, s.ID)
			}
		} else {
			reason = gateReason
		}
		review.Eligible = eligible
	}
	if review.Eligible {
		record := VerdictRecord{Judgment: "eligible", Slices: review.Slices}
		payload, merr := record.Marshal()
		if merr == nil {
			review.Record = payload
			return review
		}
		// Unreachable today — the verdict record holds only
		// marshalable strings — but a failed record build takes the
		// fallback branch rather than dropping a judgment silently.
		reason = "team verdict record did not marshal: " + merr.Error()
		review.Eligible = false
	}
	// The caller reads the carried field — the fallback say-line and
	// the cost record interpolate review.Reason, not this builder's
	// local — so the gate's reason lands on the review itself.
	review.Reason = reason
	decision := teamplan.FallbackDecision{Reason: reason, SingleAgentPath: SingleAgentPath}
	if payload, merr := decision.Marshal(); merr == nil {
		review.Record = payload
	}
	return review
}

// VerdictRecord is the drainer's eligibility judgment, posted in a
// team-verdict fence: which slices passed the gate, carried so a later
// pass (or the #1133 expansion) reads the shape without re-parsing the
// draft. Field order is the canonical key order, like the teamplan
// records.
type VerdictRecord struct {
	Judgment string   `json:"judgment"`
	Slices   []string `json:"slices"`
}

// Marshal renders the verdict canonically. It cannot fail today — the
// struct has no unmarshalable fields — and stays error-bearing to
// match the teamplan record conventions.
func (r VerdictRecord) Marshal() ([]byte, error) {
	return json.Marshal(&r)
}

// Comments pages the issue's complete comment ledger, oldest first:
// both the pickup route and the episode review read every record an
// issue has accumulated, and a parent past its first episodes keeps the
// ledger running — a read that stops at page 1 cannot see them, the
// same completeness rule the reconcile sentinel walk pins. An empty
// issue returns a nil slice from the first short page.
func Comments(e *Env, repo, n string) ([]ReconComment, error) {
	var all []ReconComment
	for page := 1; ; page++ {
		out, err := GhFatal(e, "api", fmt.Sprintf("repos/%s/issues/%s/comments?per_page=100&page=%d", repo, n, page), "--jq", ".")
		if err != nil {
			return nil, err
		}
		var pageComments []ReconComment
		if trimmed := strings.TrimSpace(out); trimmed != "" {
			if jerr := json.Unmarshal([]byte(trimmed), &pageComments); jerr != nil {
				return nil, jerr
			}
		}
		all = append(all, pageComments...)
		if len(pageComments) < 100 {
			return all, nil
		}
	}
}

// PostRecord posts the drainer's judgment comment — the fence body
// the next route read machine-parses.
func PostRecord(e *Env, repo, n, info string, payload []byte) error {
	_, err := GhFatal(e, "issue", "comment", n, "--repo", repo, "--body", FenceRecord(info, payload))
	return err
}

// ScoutEpisode closes a scout pass (#1132): the drainer re-reads
// the issue's comment ledger, judges the scout's draft through the gate
// and records the outcome — a team-verdict record and the parking
// relabel to tracker for an eligible plan, a team-fallback record and
// the return to the ready pool otherwise, a needs-human block when the
// scout posted no plan at all. Every arm also strips the team-mode
// label: that label is the un-judged opt-in, and whichever way the
// episode lands, the issue keeps a recorded outcome for a human to
// read instead of re-scouting on a later claim — a human re-applying
// the label is what re-arms the scout. The record goes up before each
// relabel: a refused label write still leaves the record's fence, and
// the same opt-in re-judges on the next pass rather than double-
// recording from a half-applied relabel. The episode never reaches the
// PR scan, the salvage sweep or the autopsy: no work happened; the
// #1136 failure machinery is not here.
func ScoutEpisode(e *Env, repo string, ep Episode) (bool, error) {
	say, n, logFile, duration := ep.Say, ep.Issue, ep.LogFile, ep.Duration
	tokensIn, tokensOut := ep.TokensIn, ep.TokensOut

	comments, err := Comments(e, repo, n)
	if err != nil {
		// The ledger read refused: no judgment is recorded and the
		// issue stays working — the next pass reads the same scout
		// route and re-runs the episode (#1136 owns failure
		// bookkeeping; the surfaced error keeps the pass honest).
		say(fmt.Sprintf("queue: issue #%s: team-mode scout: comment ledger read failed — %v\n", n, err))
		return false, err
	}
	review := ReviewScout(comments)
	reason := review.Reason
	switch {
	case !review.Found:
		say(fmt.Sprintf("queue: issue #%s: team-mode scout posted no plan — parking for a human (log: %s)\n", n, logFile))
		reason = "team-mode scout posted no teamplan draft — a human must either decompose the issue or drop the team-mode opt-in"
		if berr := BlockIssue(e, repo, n, reason, ""); berr != nil {
			return true, berr
		}
		if rerr := RelabelIssueAdds(e, repo, n, nil, string(labelstate.LabelTeamMode)); rerr != nil {
			return true, rerr
		}
	case review.Eligible:
		say(fmt.Sprintf("queue: issue #%s: team plan eligible — %d genuinely disjoint slice(s) — recording the verdict and parking for the team expansion\n", n, len(review.Slices)))
		if perr := PostRecord(e, repo, n, VerdictFence, review.Record); perr != nil {
			return false, perr
		}
		if rerr := RelabelIssue(e, repo, n, string(labelstate.LabelTracker), e.Labels.Working, string(labelstate.LabelTeamMode)); rerr != nil {
			return false, rerr
		}
	default:
		say(fmt.Sprintf("queue: issue #%s: team plan not eligible — recording the fallback decision, the issue drains single-agent: %s\n", n, review.Reason))
		if perr := PostRecord(e, repo, n, FallbackFence, review.Record); perr != nil {
			return false, perr
		}
		if rerr := RelabelIssue(e, repo, n, e.Labels.Ready, e.Labels.Working, string(labelstate.LabelTeamMode)); rerr != nil {
			return false, rerr
		}
	}
	RecordCost(e, CostRecord{
		Time:      time.Now().UTC().Format(time.RFC3339),
		Repo:      repo,
		Issue:     n,
		Kind:      "pass",
		Model:     e.Model,
		TokensIn:  tokensIn,
		TokensOut: tokensOut,
		DurationS: duration,
		Outcome:   ScoutOutcome(review),
		Reason:    reason,
	}, say)
	return !review.Found, nil
}

// ScoutOutcome names the episode's cost-record outcome. None of the
// three lands in stats' outcome buckets — the switch knows only the
// work-pass outcomes — so each rolls up raw, keeping the scout's
// judgements visible instead of folded into a work bucket.
func ScoutOutcome(review Review) string {
	switch {
	case !review.Found:
		return "scout-empty"
	case review.Eligible:
		return "scout-eligible"
	default:
		return "scout-fallback"
	}
}
