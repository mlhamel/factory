package queue

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/teamplan"
)

// Team mode is the #1132 opt-in: a claimed issue carrying the marker
// line routes a read-only scout session whose drafted team plan is
// judged by the drainer — a validated plan of at least two genuinely
// disjoint slices is recorded as an eligibility verdict and the issue
// is parked for the #1133 expansion, anything else is recorded as a
// fallback decision and the issue goes back on the normal single-agent
// path. Both records travel in their own comment fences so the pickup
// route of every later pass reads them off the issue's ledger instead
// of re-deriving it.

// teamModeMarker is the body line that opts an issue into team mode.
// Line-exact after trimming: prose that mentions the marker or a list
// entry that carries it is not the opt-in — only a line whose trimmed
// text equals the marker is.
const teamModeMarker = "team-mode: opt-in"

// The fence info strings team-mode records are exchanged in: the scout
// posts its draft in one teamplan fence; the drainer answers with the
// eligibility judgment in a team-verdict fence or the fallback
// decision in a team-fallback fence.
const (
	teamplanFence     = "teamplan"
	teamverdictFence  = "team-verdict"
	teamfallbackFence = "team-fallback"
)

// teamSingleAgentPath is the single_agent_path every fallback decision
// names: the issue itself requeues on the ordinary drain path, nothing
// in the team machinery carries it.
const teamSingleAgentPath = "normal single-agent drain"

// teamMarked reports whether an issue body opted into team mode. The
// match is by exact trimmed line, not substring — a passing mention in
// prose must not send an issue through the scout.
func teamMarked(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == teamModeMarker {
			return true
		}
	}
	return false
}

// fenceRecord renders one record as a single fenced block. Newlines in
// the payload are carried verbatim; a trailing one is dropped so the
// fence closes on its own line.
func fenceRecord(info string, payload []byte) string {
	return "```" + info + "\n" + strings.TrimRight(string(payload), "\n") + "\n```\n"
}

// lastFence returns the inner text of the last fence with the given
// info string in one markdown body, plus whether one was found. A
// fence opens on a ```info line and closes on the next ``` line: an
// unterminated block is no plan — a truncated draft must not gate.
func lastFence(body, info string) (string, bool) {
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

// lastFenced returns the inner text of the newest fence with the given
// info string across the comment ledger, oldest first: a later
// comment's fence is the one that counts.
func lastFenced(comments []reconComment, info string) (string, bool) {
	found, body := false, ""
	for _, c := range comments {
		if text, ok := lastFence(c.Body, info); ok {
			found, body = true, text
		}
	}
	return body, found
}

// teamRoute is the pickup decision for a marked issue, read off its
// own comment ledger: scout until a record lands, then the record's
// route — a verdict parks the issue for the #1133 expansion, a
// fallback returns it to the ordinary drain. A verdict outranks a
// fallback: it only follows a passed gate, never a declined one, and
// the pass that records a verdict also parks the issue.
type teamRoute int

const (
	teamRouteScout   teamRoute = iota // no record yet: run the scout
	teamRoutePlanned                  // verdict recorded: parked, not queue work
	teamRouteSingle                   // fallback recorded: the normal path
)

// teamRouteOf reads the route off the ledger. An eligible verdict
// outranks a fallback in the same ledger because the evaluation posts
// exactly one record per scout run: a fallback can never follow a
// verdict for one episode.
func teamRouteOf(comments []reconComment) teamRoute {
	if _, ok := lastFenced(comments, teamverdictFence); ok {
		return teamRoutePlanned
	}
	if _, ok := lastFenced(comments, teamfallbackFence); ok {
		return teamRouteSingle
	}
	return teamRouteScout
}

// teamGate judges a parsed draft: eligibility is the teamplan
// validator's full pass — roles, an owned slice set, disjoint
// ownership unless a frozen interface covers the boundary, an acyclic
// slice DAG and a DAG-consistent integration order (so "genuinely
// disjoint" is the validator's overlap check, not a re-derivation) —
// plus the #1132 bar of at least two slices: one slice is single-agent
// work in a team-plan costume. The returned reason is the
// fallback-decision reason when eligibility fails.
func teamGate(plan teamplan.Plan) (bool, string) {
	if err := plan.Validate(); err != nil {
		return false, "team plan does not validate: " + err.Error()
	}
	if len(plan.Slices) < 2 {
		return false, "team plan carries " + strconv.Itoa(len(plan.Slices)) + " slice(s); team mode needs at least two genuinely disjoint slices"
	}
	return true, ""
}

// teamReview is the post-scout evaluation the drainer records on the
// issue: the route the episode ends on and the record payload to post
// with it. found=false means the scout posted no plan at all — the
// caller parks the issue instead of recording (the #1136 failure
// machinery is not here).
type teamReview struct {
	found    bool
	eligible bool
	reason   string // fallback reason when not eligible
	Slices   []string
	record   []byte
}

// reviewTeamScout evaluates an episode's comments: the newest teamplan
// fence is parsed and gated; eligible drafts produce a team-verdict
// record naming the slices, everything else — an unparseable draft
// included — produces a team-fallback record with the reason. It
// never touches labels: the caller relabels from the returned route.
func reviewTeamScout(comments []reconComment) teamReview {
	raw, ok := lastFenced(comments, teamplanFence)
	if !ok {
		return teamReview{}
	}
	review := teamReview{found: true}
	var reason string
	plan, perr := teamplan.ParsePlan([]byte(raw))
	switch {
	case perr != nil:
		reason = "latest team plan fence does not parse: " + perr.Error()
	default:
		eligible, gateReason := teamGate(plan)
		if eligible {
			for _, s := range plan.Slices {
				review.Slices = append(review.Slices, s.ID)
			}
		} else {
			reason = gateReason
		}
		review.eligible = eligible
	}
	if review.eligible {
		record := teamverdictRecord{Judgment: "eligible", Slices: review.Slices}
		payload, merr := record.marshal()
		if merr == nil {
			review.record = payload
			return review
		}
		// Unreachable today — the verdict record holds only
		// marshalable strings — but a failed record build takes the
		// fallback branch rather than dropping a judgment silently.
		reason = "team verdict record did not marshal: " + merr.Error()
		review.eligible = false
	}
	// The caller reads the carried field — the fallback say-line and
	// the cost record interpolate review.reason, not this builder's
	// local — so the gate's reason lands on the review itself.
	review.reason = reason
	decision := teamplan.FallbackDecision{Reason: reason, SingleAgentPath: teamSingleAgentPath}
	if payload, merr := decision.Marshal(); merr == nil {
		review.record = payload
	}
	return review
}

// teamverdictRecord is the drainer's eligibility judgment, posted in a
// team-verdict fence: which slices passed the gate, carried so a later
// pass (or the #1133 expansion) reads the shape without re-parsing the
// draft. Field order is the canonical key order, like the teamplan
// records.
type teamverdictRecord struct {
	Judgment string   `json:"judgment"`
	Slices   []string `json:"slices"`
}

// marshal renders the verdict canonically. It cannot fail today — the
// struct has no unmarshalable fields — and stays error-bearing to
// match the teamplan record conventions.
func (r teamverdictRecord) marshal() ([]byte, error) {
	return json.Marshal(&r)
}

// teamComments pages the issue's complete comment ledger, oldest first:
// both the pickup route and the episode review read every record an
// issue has accumulated, and a parent past its first episodes keeps the
// ledger running — a read that stops at page 1 cannot see them, the
// same completeness rule the reconcile sentinel walk pins. An empty
// issue returns a nil slice from the first short page.
func teamComments(e *Env, repo, n string) ([]reconComment, error) {
	var all []reconComment
	for page := 1; ; page++ {
		out, err := ghFatal(e, "api", fmt.Sprintf("repos/%s/issues/%s/comments?per_page=100&page=%d", repo, n, page), "--jq", ".")
		if err != nil {
			return nil, err
		}
		var pageComments []reconComment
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

// teamPostRecord posts the drainer's judgment comment — the fence body
// the next route read machine-parses.
func teamPostRecord(e *Env, repo, n, info string, payload []byte) error {
	_, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", fenceRecord(info, payload))
	return err
}

// teamScoutEpisode closes a scout pass (#1132): the drainer re-reads
// the issue's comment ledger, judges the scout's draft through the gate
// and records the outcome — a team-verdict record and the parking
// relabel to tracker for an eligible plan, a team-fallback record and
// the return to the ready pool otherwise, a needs-human block when the
// scout posted no plan at all. The record goes up before the relabel:
// an issue whose label write refused still reads its route off the
// ledger next pass instead of re-scouting. Fallback does not remove the
// marker — the recorded decision is what keeps later passes on the
// single-agent route. The episode never reaches the PR scan, the
// salvage sweep or the autopsy: no work happened; the #1136 failure
// machinery is not here.
func teamScoutEpisode(e *Env, repo string, t *drainTask, usage sessionUsage, duration float64, say func(string)) (bool, error) {
	comments, err := teamComments(e, repo, t.n)
	if err != nil {
		// The ledger read refused: no judgment is recorded and the
		// issue stays working — the next pass reads the same scout
		// route and re-runs the episode (#1136 owns failure
		// bookkeeping; the surfaced error keeps the pass honest).
		say(fmt.Sprintf("queue: issue #%s: team-mode scout: comment ledger read failed — %v\n", t.n, err))
		return false, err
	}
	review := reviewTeamScout(comments)
	reason := review.reason
	switch {
	case !review.found:
		say(fmt.Sprintf("queue: issue #%s: team-mode scout posted no plan — parking for a human (log: %s)\n", t.n, t.logFile))
		reason = "team-mode scout posted no teamplan draft — a human must either decompose the issue or drop the team-mode opt-in"
		if berr := blockIssue(e, repo, t.n, reason, ""); berr != nil {
			return true, berr
		}
	case review.eligible:
		say(fmt.Sprintf("queue: issue #%s: team plan eligible — %d genuinely disjoint slice(s) — recording the verdict and parking for the team expansion\n", t.n, len(review.Slices)))
		if perr := teamPostRecord(e, repo, t.n, teamverdictFence, review.record); perr != nil {
			return false, perr
		}
		if rerr := RelabelIssue(e, repo, t.n, string(labelstate.LabelTracker), e.Labels.Working); rerr != nil {
			return false, rerr
		}
	default:
		say(fmt.Sprintf("queue: issue #%s: team plan not eligible — recording the fallback decision, the issue drains single-agent: %s\n", t.n, review.reason))
		if perr := teamPostRecord(e, repo, t.n, teamfallbackFence, review.record); perr != nil {
			return false, perr
		}
		if rerr := RelabelIssue(e, repo, t.n, e.Labels.Ready, e.Labels.Working); rerr != nil {
			return false, rerr
		}
	}
	recordCost(e, costRecord{
		Time:      time.Now().UTC().Format(time.RFC3339),
		Repo:      repo,
		Issue:     t.n,
		Kind:      "pass",
		Model:     e.Model,
		TokensIn:  usage.tokensIn,
		TokensOut: usage.tokensOut,
		DurationS: duration,
		Outcome:   teamScoutOutcome(review),
		Reason:    reason,
	}, say)
	return !review.found, nil
}

// teamScoutOutcome names the episode's cost-record outcome. None of the
// three lands in stats' outcome buckets — the switch knows only the
// work-pass outcomes — so each rolls up raw, keeping the scout's
// judgements visible instead of folded into a work bucket.
func teamScoutOutcome(review teamReview) string {
	switch {
	case !review.found:
		return "scout-empty"
	case review.eligible:
		return "scout-eligible"
	default:
		return "scout-fallback"
	}
}
