package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/teamplan"
)

// Plan expansion and the team tracker guard are the #1133 close of team
// mode: a validated team plan parked on the tracker label (#1132's
// eligible verdict) expands into one real sub-issue per slice the next
// time the pickup walk reaches the parent, and from then on the parent
// is only a tracker — pickup skips it for as long as its team slices
// are open, with the skip reason spoken. The slices themselves are
// ordinary drainable issues: needs-triage at creation, triage relabels
// them, the DAG's `Blocked by #N` edges order them like any blocked
// issue, and nothing in their pickup is team-aware.
//
// Both halves ride the same comment-ledger machinery as the scout
// episode: fences carry the records (the expansion's minted child
// numbers, a refusal's reason), and the walk's tracked branch consults
// that ledger before it decides what it is looking at — an ordinary
// #1041 tracker, a #1133 team tracker at one of its lifecycle stations,
// or an unexpanded parent owed its children.

// The fence info strings #1133 records are exchanged in: the expansion
// posts its minted child numbers in a team-expansion fence, and a
// refused plan parks the refusal reason in a team-refusal fence so a
// later pass never re-refuses (the reason itself also lands in the
// blockIssue comment, a human-readable duplicate).
const (
	teamexpansionFence = "team-expansion"
	teamrefusalFence   = "team-refusal"
)

// teamexpansionRecord reports the sub-issue numbers one expansion
// minted, carried so a later pass reads the shape without re-deriving
// it from the sub-issue listing. Field order is the canonical key
// order, like the teamplan and verdict records.
type teamexpansionRecord struct {
	Children []int `json:"children"`
}

// marshal renders the expansion record canonically. It cannot fail
// today — the struct has no unmarshalable fields — and stays
// error-bearing to match the record conventions.
func (r teamexpansionRecord) marshal() ([]byte, error) {
	return json.Marshal(&r)
}

// teamrefusalRecord carries the reason one refusing pass found, posted
// in a team-refusal fence: its presence — not the comment prose — is
// what stops the next pass from re-judging and re-refusing.
type teamrefusalRecord struct {
	Reason string `json:"reason"`
}

// marshal renders the refusal record canonically.
func (r teamrefusalRecord) marshal() ([]byte, error) {
	return json.Marshal(&r)
}

// teamTrackerGuard is the walk's tracked branch (#1041 skip sharpened
// by #1133). It says the plain tracker line unless the ledger marks the
// row as team machinery, and on a team parent with no children yet it
// re-validates the parked plan and expands it. Every arm ends in a
// say-line and a continue: a tracked row is never claimed, never
// parked, never armed back, and a read or write failure never fails
// the scan — the next pass walks the same row again.
func teamTrackerGuard(e *Env, repo string, number int, say func(string)) {
	comments, err := teamComments(e, repo, strconv.Itoa(number))
	if err != nil {
		// The ledger read refused: nothing is known about the row
		// beyond its label — speak the plain line and leave the
		// machinery to the next pass.
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (team ledger read failed: %v)\n", number, err))
		return
	}
	var (
		planRaw, hasPlan = lastFenced(comments, teamplanFence)
		_, hasExpansion  = lastFenced(comments, teamexpansionFence)
		_, hasRefusal    = lastFenced(comments, teamrefusalFence)
	)
	if !hasPlan && !hasExpansion && !hasRefusal {
		// The ordinary #1041 tracker: no team fence anywhere in
		// the ledger — not queue work and nothing to expand.
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work\n", number))
		return
	}
	subs, serr := reconSubIssues(e, repo, number)
	if serr != nil {
		// An unread listing never gates a decision: skipping is
		// the fail-safe read for a guard and for an expansion
		// alike (an expansion into an unknown child set could
		// double-file a slice).
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (team sub-issue read failed: %v)\n", number, serr))
		return
	}
	if hasRefusal {
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (team plan expansion was refused; the reason is recorded on the issue)\n", number))
		return
	}
	if open := openSubIssues(subs); len(open) > 0 {
		// #1135 landed mark: an open child carries agent-done the
		// moment its worker session opened the slice PR — closure is
		// the merge. Every open child marked and at least one so
		// marked is the landed predicate, and the guard arms the
		// tracker for the integrator instead of skipping; an open
		// child without the mark is still being worked and the
		// plain skip stands.
		landed, notLanded := teamLandedSplit(subs)
		if len(landed) > 0 && len(notLanded) == 0 {
			teamTrackerArm(e, repo, number, landed, say)
			return
		}
		say(fmt.Sprintf("queue: issue #%d skipped — team tracker with open slice sub-issue(s): %s\n", number, numList(open)))
		return
	}
	if len(subs) > 0 {
		if !hasExpansion {
			// Children landed but no mint was ever recorded:
			// a mid-expansion failure leaves the never-filed
			// slices stranded, and re-filing blindly could
			// double-file them — the recovery belongs to a
			// human, not to the next pass's skip.
			say(fmt.Sprintf("queue: issue #%d skipped — team tracker slice sub-issue(s) all landed, but no team expansion record exists — the plan's remaining slices are stranded (needs a human)\n", number))
			return
		}
		say(fmt.Sprintf("queue: issue #%d skipped — team tracker slice sub-issue(s) all landed\n", number))
		return
	}
	if hasExpansion {
		// An expansion was recorded but the listing is empty: a
		// human detached the children or the listing misread —
		// never re-expand on top of a recorded mint.
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (team expansion already recorded, no sub-issue children remain)\n", number))
		return
	}
	verdictRaw, hasVerdict := lastFenced(comments, teamverdictFence)
	if !hasVerdict {
		// The parked plan has no recorded drainer judgment yet:
		// nothing has said this plan expands — the plain line is
		// the fail-safe read and the next pass re-walks the row.
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (no team verdict recorded)\n", number))
		return
	}
	teamTrackerExpand(e, repo, number, verdictRaw, planRaw, hasPlan, say)
}

// openSubIssues reports the still-open rows of a sub-issue listing, in
// listing order: any open child keeps the parent a tracker (AC3).
func openSubIssues(subs []reconSubIssue) []int {
	var open []int
	for _, s := range subs {
		if s.State != "closed" {
			open = append(open, s.Number)
		}
	}
	return open
}

// teamLandedSplit partitions a sub-issue listing's open rows by the
// #1135 landed mark: an open child labeled agent-done has its worker
// session's slice branch ready for the integrator (the slice PR is
// open; the human merge is what closes the child), while an open
// child without the mark is still being worked. Both results keep
// listing order — landed feeds the integration arm, notLanded names
// the blockers of the plain skip.
func teamLandedSplit(subs []reconSubIssue) (landed, notLanded []int) {
	for _, s := range subs {
		if s.State == "closed" {
			continue
		}
		if slices.Contains(reconNames(s.Labels), string(labelstate.LabelAgentDone)) {
			landed = append(landed, s.Number)
			continue
		}
		notLanded = append(notLanded, s.Number)
	}
	return landed, notLanded
}

// teamTrackerArm is the integration arm (#1135): every open slice
// child is landed, so the tracker crosses from the expansion family
// to the integrator lane in one relabel — agent-ready claims it,
// team-integrate routes the next claim's session through the branch
// assembly, and the plain tracker parking comes off so the claim
// never re-parks on what the arm armed. Idempotent as a whole: a
// half-applied arm retried on the next pass re-adds both marks and
// drops a tracker a concurrent pass re-minted, and the recompute
// preserves the result (the labelstate integrate lane guards the
// marks and never re-mints tracker), so this is a once-only
// crossing. Nothing is claimed on this pass: the row leaves the
// tracker family and the next drain pass does the pickup.
func teamTrackerArm(e *Env, repo string, number int, landed []int, say func(string)) {
	if err := RelabelIssueAdds(e, repo, strconv.Itoa(number),
		[]string{e.Labels.Ready, string(labelstate.LabelTeamIntegrate)},
		string(labelstate.LabelTracker)); err != nil {
		say(fmt.Sprintf("queue: issue #%d: team tracker integration arm failed — %v (armed state not recorded; the next pass retries)\n", number, err))
		return
	}
	say(fmt.Sprintf("queue: issue #%d: team tracker armed for integration — open landed slice(s) %s: agent-ready + team-integrate on, tracker off; the next pass routes the integrator\n",
		number, numList(landed)))
}

// numList renders numbers as "#a, #b" for the say-lines.
func numList(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = "#" + strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

// teamTrackerExpand is the expansion arm: an eligible verdict is
// re-checked against the newest teamplan fence by re-running the same
// ParsePlan+Validate the draft judged with (AC2's re-validation — a
// plan edited or degraded after the verdict must refuse here, not
// expand), and a validated plan files one sub-issue per slice.
func teamTrackerExpand(e *Env, repo string, number int, verdictRaw, planRaw string, ok bool, say func(string)) {
	var verdict teamverdictRecord
	if jerr := json.Unmarshal([]byte(verdictRaw), &verdict); jerr != nil {
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (team verdict does not parse: %v)\n", number, jerr))
		return
	}
	if verdict.Judgment != "eligible" {
		// A fallback-routed parent never expands: the drainer's
		// recorded judgment sent it single-agent, and only a
		// human re-arming the scout route can change that.
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (team verdict not eligible)\n", number))
		return
	}
	if !ok {
		// A parked parent the walk cannot see a plan fence for:
		// nothing to expand, nothing to re-validate — the plain
		// tracker line is the fail-safe read.
		say(fmt.Sprintf("queue: issue #%d skipped — tracker-labeled, not queue work (no teamplan fence on the issue)\n", number))
		return
	}
	plan, perr := teamplan.ParsePlan([]byte(planRaw))
	if perr != nil {
		teamExpandRefuse(e, repo, number, "latest team plan fence does not parse: "+perr.Error(), say)
		return
	}
	if eligible, gateReason := teamGate(plan); !eligible {
		teamExpandRefuse(e, repo, number, gateReason, say)
		return
	}
	children, xerr := teamExpand(e, repo, number, plan, say)
	if xerr != nil {
		// A mid-expansion failure leaves the parent untouched —
		// no expansion record — and the filed slices visible to
		// the next pass through the open-children arm above.
		say(fmt.Sprintf("queue: issue #%d: team plan expansion failed — %v (the parent stays tracker-labeled; filed slices are visible on it)\n", number, xerr))
		return
	}
	record := teamexpansionRecord{Children: children}
	payload, merr := record.marshal()
	if merr != nil {
		say(fmt.Sprintf("queue: issue #%d: team expansion record did not marshal — %v (the children are filed)\n", number, merr))
		return
	}
	if perr := teamPostRecord(e, repo, strconv.Itoa(number), teamexpansionFence, payload); perr != nil {
		say(fmt.Sprintf("queue: issue #%d: team expansion record failed to post — %v (the children are filed)\n", number, perr))
		return
	}
	say(fmt.Sprintf("queue: issue #%d: team plan expanded — %d slice(s) filed as sub-issue(s) %s — the parent stays a tracker until they land\n", number, len(children), numList(children)))
}

// teamExpandRefuse is the AC2 refusal: the reason surfaces in a
// say-line, in a team-refusal fence (the next pass's never-refuse
// marker) and in a blockIssue comment — the same needs-human park any
// refused issue takes, so the parent waits for a human instead of
// looping the walk. The fence posts first: a parked fence beats a
// failed relabel, and the refusal never doubles.
func teamExpandRefuse(e *Env, repo string, number int, reason string, say func(string)) {
	say(fmt.Sprintf("queue: issue #%d: team plan expansion refused — %s\n", number, reason))
	payload, merr := (teamrefusalRecord{Reason: reason}).marshal()
	if merr == nil {
		if perr := teamPostRecord(e, repo, strconv.Itoa(number), teamrefusalFence, payload); perr != nil {
			say(fmt.Sprintf("queue: issue #%d: team refusal record failed to post — %v\n", number, perr))
			return
		}
	}
	if berr := blockIssue(e, repo, strconv.Itoa(number), "team plan expansion refused: "+reason, ""); berr != nil {
		say(fmt.Sprintf("queue: issue #%d: team expansion refusal comment failed — %v\n", number, berr))
	}
}

// teamExpand files one sub-issue per slice in the plan's integration
// order, so every `Blocked by #N` edge resolves to an already-minted
// child number — the validator pins deps to integrate after their
// blockers, and an edge that does not resolve is a loud error, never a
// partial file. Each child rides the real sub-issues API (a REST POST
// with a staged payload file) and carries the agent-task template,
// its declared ownership, only the triage label at creation.
func teamExpand(e *Env, repo string, parent int, plan teamplan.Plan, say func(string)) ([]int, error) {
	byID := make(map[string]teamplan.Slice, len(plan.Slices))
	for _, s := range plan.Slices {
		byID[s.ID] = s
	}
	order := plan.IntegrationOrder
	if len(order) == 0 {
		// A validated plan always carries an integration order
		// naming every slice; this keeps the walk total anyway.
		for _, s := range plan.Slices {
			order = append(order, s.ID)
		}
	}
	label := e.Labels.Triage
	if label == "" {
		label = string(labelstate.LabelNeedsTriage)
	}
	var (
		filed = make(map[string]int, len(order))
		nums  []int
	)
	for _, id := range order {
		s, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("integration order names unknown slice %q", id)
		}
		deps := make([]string, 0, len(s.BlockedBy))
		for _, dep := range s.BlockedBy {
			depNum, ok := filed[dep]
			if !ok {
				return nil, fmt.Errorf("slice %q is blocked by %q, which is not filed yet", s.ID, dep)
			}
			deps = append(deps, fmt.Sprintf("Blocked by #%d (slice `%s` lands first — team plan DAG.)", depNum, dep))
		}
		payload, perr := json.Marshal(struct {
			Title  string   `json:"title"`
			Body   string   `json:"body"`
			Labels []string `json:"labels"`
		}{
			Title:  fmt.Sprintf("team slice %s: %s", s.ID, s.Title),
			Body:   teamSliceBody(parent, s, plan, deps),
			Labels: []string{label},
		})
		if perr != nil {
			return nil, perr
		}
		tmp, err := os.CreateTemp("", "team-sub-issue-*.json")
		if err != nil {
			return nil, err
		}
		path := tmp.Name()
		if _, werr := tmp.Write(payload); werr != nil {
			tmp.Close()
			os.Remove(path)
			return nil, werr
		}
		if cerr := tmp.Close(); cerr != nil {
			os.Remove(path)
			return nil, cerr
		}
		out, aerr := GhApp(e, "api", fmt.Sprintf("repos/%s/issues/%d/sub_issues", repo, parent), "--input", path)
		os.Remove(path)
		if aerr != nil {
			return nil, fmt.Errorf("file slice %q as a sub-issue of #%d: %w", s.ID, parent, aerr)
		}
		var created struct {
			Number int `json:"number"`
		}
		if jerr := json.Unmarshal([]byte(strings.TrimSpace(out)), &created); jerr != nil || created.Number == 0 {
			return nil, fmt.Errorf("sub-issue create for slice %q returned no issue number", s.ID)
		}
		filed[s.ID] = created.Number
		nums = append(nums, created.Number)
		say(fmt.Sprintf("queue: issue #%d: team expansion: file slice `%s` as sub-issue #%d\n", parent, s.ID, created.Number))
	}
	return nums, nil
}

// teamSliceBody renders one slice's agent-task body: the template's
// sections with the slice's own facts — the frozen interfaces its
// ownership touches, the DAG edges resolved to child numbers, its ACs,
// its owned paths and the plan's stop conditions, and the other
// slices' ownership as out of scope.
func teamSliceBody(parent int, s teamplan.Slice, plan teamplan.Plan, deps []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `## Context

Team slice `+"`%s`"+` of the validated team plan recorded on #%d: the scout draft and the drainer's eligibility verdict are in the parent's comment ledger. This issue is one independently drainable slice of that plan — the parent stays a tracker, never work, until every slice lands.
`, s.ID, parent)
	if ifaces := teamSliceInterfaces(s, plan); ifaces != "" {
		b.WriteString("\nInterfaces frozen where this slice meets the others:\n\n" + ifaces + "\n")
	}
	b.WriteString("\n## Task\n\n" + s.Title + ".\n")
	b.WriteString("\n## Dependencies\n\n")
	if len(deps) == 0 {
		b.WriteString("None.\n")
	} else {
		for _, d := range deps {
			b.WriteString("- " + d + "\n")
		}
	}
	b.WriteString("\n## Acceptance criteria\n\n")
	if len(s.Acceptance) == 0 {
		b.WriteString("- [ ] The slice's acceptance list was empty in the plan — a human should check this child.\n")
	} else {
		for _, a := range s.Acceptance {
			b.WriteString("- [ ] " + a + "\n")
		}
	}
	b.WriteString("\n## Constraints\n\nOwned paths — the only files or modules in scope: " + quotePaths(s.Owns) + ".\n")
	if len(plan.StopConditions) > 0 {
		b.WriteString("Team plan stop conditions: " + strings.Join(plan.StopConditions, "; ") + ".\n")
	}
	b.WriteString("\n## Out of scope\n\nAnything another slice owns: " + teamSliceOutScope(s, plan) + ".\n")
	return b.String()
}

// teamSliceInterfaces lists the plan's frozen interfaces that touch the
// slice: every pair it is named in, and every boundary-wide one (a
// Between-less interface covers any pair crossing the boundary).
func teamSliceInterfaces(s teamplan.Slice, plan teamplan.Plan) string {
	var lines []string
	for _, fi := range plan.FrozenInterfaces {
		named := len(fi.Between) == 0
		for _, id := range fi.Between {
			if id == s.ID {
				named = true
			}
		}
		if !named {
			continue
		}
		if len(fi.Between) == 0 {
			lines = append(lines, "- At `"+fi.Boundary+"` (any pair crossing the boundary): "+fi.Contract)
		} else {
			lines = append(lines, "- At `"+fi.Boundary+"`: "+fi.Contract)
		}
	}
	return strings.Join(lines, "\n")
}

// teamSliceOutScope renders the other slices' owned paths, quoted with
// their slice ids, as this child's out of scope.
func teamSliceOutScope(s teamplan.Slice, plan teamplan.Plan) string {
	var parts []string
	for _, o := range plan.Slices {
		if o.ID == s.ID {
			continue
		}
		for _, p := range o.Owns {
			parts = append(parts, "`"+p+"` (slice `"+o.ID+"`)")
		}
	}
	if len(parts) == 0 {
		return "nothing is owned by another slice"
	}
	return strings.Join(parts, ", ")
}

// quotePaths renders owned paths backticked, comma-joined.
func quotePaths(paths []string) string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = "`" + p + "`"
	}
	return strings.Join(quoted, ", ")
}
