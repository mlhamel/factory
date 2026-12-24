package queue

import (
	"encoding/json"
	"strconv"
	"strings"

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
