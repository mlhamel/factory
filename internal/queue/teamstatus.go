package queue

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/teamplan"
	"github.com/mlhamel/factory/internal/theme"
)

// Team mode status rendering (#1134): a tracker whose comments carry an
// eligible team-verdict fence plus a parseable teamplan fence renders as
// a team tracker — the plan's roles, who acts next, and one line per
// slice with its state read off the matching sub-issue's queue labels.
// Everything here is display-only: no claim, relabel or ready behavior
// changes, and every miss (a comment-fetch failure, an ineligible
// verdict, an unparseable plan, a missing children page) degrades to
// the plain #1109 tracker render.

// The per-slice states a team tracker renders, mapped from the matching
// sub-issue: needs-human→failed, agent-working→running, agent-blocked
// (or a blocked-by edge in the child body)→blocked, agent-done→done,
// agent-ready→ready. A slice with no matching sub-issue renders pending
// — it awaits the #1133 expansion.
const (
	teamSlicePending = "pending"
	teamSliceReady   = "ready"
	teamSliceRunning = "running"
	teamSliceBlocked = "blocked"
	teamSliceFailed  = "failed"
	teamSliceDone    = "done"
)

// teamLabelNames is the e.Labels view of the queue labels, resolved once
// per render pass — the overrides behave exactly like the other label
// comparisons in the package.
type teamLabelNames struct {
	ready, working, done, needsHuman, blocked string
}

// teamLabelNamesOf resolves the label names for one queue env.
func teamLabelNamesOf(e *Env) teamLabelNames {
	return teamLabelNames{
		ready:      e.Labels.Ready,
		working:    e.Labels.Working,
		done:       e.Labels.Done,
		needsHuman: e.Labels.NeedsHuman,
		blocked:    e.Labels.Blocked,
	}
}

// teamTrackerStatus is the derived team-mode view of one tracker issue:
// the parsed plan, the per-slice states, the next actor — who acts next
// — and the action naming what they would do when the actor alone does
// not say it (expand, repair, assemble, waiting on an edge). total
// carries the children scan's totalCount: zero sub-issues under an
// eligible plan is the planner's expand move, not an already-running
// team.
type teamTrackerStatus struct {
	plan   teamplan.Plan
	total  int
	slices []teamSliceStatus
	actor  string
	action string
}

// teamSliceStatus is one slice of the plan with the state its matched
// sub-issue sits in. Wait names what a blocked slice waits on: the child
// body's own blocked-by numbers when the scan carried the body, else the
// plan's blocked_by ids. number is the matched sub-issue's number, 0
// while the slice is unexpanded.
type teamSliceStatus struct {
	id     string
	number int
	state  string
	wait   []string
	// note is the autopsy annotation the status render appends: a
	// failed slice's line names its class and the one next action,
	// a slice blocked on a failed slice names the blocking reason
	// (#1136). Empty without autopsy records.
	note string
}

// teamTrackerView derives the team view off a tracker's comment ledger
// and its one-level sub-issue scan. ok is false — and the caller keeps
// the plain tracker render — whenever the newest team-verdict fence is
// missing, unparseable or not eligible, or the newest teamplan fence is
// missing or unparseable: a degraded edge must never turn a plain
// tracker into an invented team one.
func teamTrackerView(comments []reconComment, children trackerChildren, labels teamLabelNames) (teamTrackerStatus, bool) {
	if _, ok := teamEligibleVerdict(comments); !ok {
		return teamTrackerStatus{}, false
	}
	raw, ok := lastFenced(comments, teamplanFence)
	if !ok {
		return teamTrackerStatus{}, false
	}
	plan, err := teamplan.ParsePlan([]byte(raw))
	if err != nil {
		return teamTrackerStatus{}, false
	}
	// #1136: the autopsy machinery annotates the derived view — a
	// failed slice's line names its class and next action, a slice
	// blocked on a failed slice names the blocking reason. Pure
	// post-processing: no display signature changes and no render
	// path re-derivation.
	return annotateTeamAutopsy(teamTrackerViewOf(plan, children, labels), comments), true
}

// teamEligibleVerdict parses the newest team-verdict fence and reports
// whether it carries an eligible judgment. The verdict is the gate's
// posted decision — reusing it (rather than re-gating here) keeps the
// status renders honest to what the drainer actually decided: a
// fallback verdict or a stale ineligible draft renders as plain
// tracker work.
func teamEligibleVerdict(comments []reconComment) (teamverdictRecord, bool) {
	raw, ok := lastFenced(comments, teamverdictFence)
	if !ok {
		return teamverdictRecord{}, false
	}
	var verdict teamverdictRecord
	if err := json.Unmarshal([]byte(raw), &verdict); err != nil {
		return teamverdictRecord{}, false
	}
	if verdict.Judgment != "eligible" {
		return teamverdictRecord{}, false
	}
	return verdict, true
}

// teamTrackerViewOf maps a parsed plan's slices onto the sub-issues the
// children scan returned. The display order is the plan's own
// integration order; a slice the order omits appends after it, in plan
// order, so an eligible-but-stale artifact cannot drop a slice from
// the view. Matching is first come first served — a child matched by an
// earlier slice is out for the later ones.
func teamTrackerViewOf(plan teamplan.Plan, children trackerChildren, labels teamLabelNames) teamTrackerStatus {
	byID := map[string]teamplan.Slice{}
	for _, s := range plan.Slices {
		byID[s.ID] = s
	}
	var names []string
	seen := map[string]bool{}
	for _, id := range plan.IntegrationOrder {
		if _, ok := byID[id]; !ok {
			continue
		}
		seen[id] = true
		names = append(names, id)
	}
	for _, s := range plan.Slices {
		if !seen[s.ID] {
			names = append(names, s.ID)
		}
	}
	used := map[int]bool{}
	status := teamTrackerStatus{plan: plan, total: children.total}
	for _, id := range names {
		s := byID[id]
		child, state := teamMatchChild(s, children, labels, used)
		st := teamSliceStatus{id: s.ID, number: child.Number, state: state}
		if state == teamSliceBlocked {
			st.wait = teamSliceWait(s, child)
		}
		status.slices = append(status.slices, st)
	}
	status.actor, status.action = teamNextActor(status)
	return status
}

// annotateTeamAutopsy post-processes a derived team view (#1136): a
// failed slice carrying an autopsy record has its line name the class
// and the record's one next action, and a slice blocked on that failed
// slice's child has its line name the blocking reason. The newest
// record per slice wins; an unparseable record annotates nothing and
// a ledger without autopsy records returns the view unchanged.
func annotateTeamAutopsy(st teamTrackerStatus, comments []reconComment) teamTrackerStatus {
	latest := map[string]teamautopsyRecord{}
	for _, rec := range teamAutopsyRecords(comments) {
		latest[rec.Slice] = rec
	}
	if len(latest) == 0 {
		return st
	}
	failedByNumber := map[int]teamautopsyRecord{}
	for i := range st.slices {
		s := &st.slices[i]
		rec, ok := latest[s.id]
		if !ok || s.state != teamSliceFailed {
			continue
		}
		s.note = fmt.Sprintf("autopsy: class %s · next: %s", rec.Class, rec.Next)
		if s.number > 0 {
			failedByNumber[s.number] = rec
		}
	}
	for i := range st.slices {
		s := &st.slices[i]
		if s.state != teamSliceBlocked {
			continue
		}
		for _, w := range s.wait {
			num, aerr := strconv.Atoi(strings.TrimPrefix(w, "#"))
			if aerr != nil {
				continue
			}
			if rec, ok := failedByNumber[num]; ok {
				s.note = fmt.Sprintf("blocked by %s — failed with %s · next: %s", w, rec.Class, rec.Next)
				break
			}
		}
	}
	return st
}

// teamMatchChild best-matches a slice to one scanned sub-issue (#1133
// fixes no title convention, so this stays best-effort): a first pass
// looks for the slice id in a not-yet-matched child title, a second for
// an exact slice-title match. No match leaves the zero child — the
// slice renders pending, awaiting the expansion.
func teamMatchChild(s teamplan.Slice, children trackerChildren, labels teamLabelNames, used map[int]bool) (ghSubState, string) {
	if s.ID != "" {
		pat := strings.ToLower(s.ID)
		for i := range children.nodes {
			if used[i] {
				continue
			}
			if strings.Contains(strings.ToLower(children.nodes[i].Title), pat) {
				used[i] = true
				return children.nodes[i], teamChildState(children.nodes[i], labels)
			}
		}
	}
	if s.Title != "" {
		for i := range children.nodes {
			if used[i] {
				continue
			}
			if strings.EqualFold(children.nodes[i].Title, s.Title) {
				used[i] = true
				return children.nodes[i], teamChildState(children.nodes[i], labels)
			}
		}
	}
	return ghSubState{}, teamSlicePending
}

// teamChildState reads one sub-issue's render state off its queue
// labels and its own blocked-by edges: the human alarm outranks the
// working claim, the working claim outranks the parked states, done
// outranks the ready arm, and a body naming "Blocked by #N" parks the
// child the same way the agent-blocked label does. An open child
// carrying none of the queue labels renders ready — the #1133 contract
// expands ordinary drainable sub-issues, and an expanded-but-unclaimed
// slice is work waiting for a worker (pending is for slices no
// sub-issue matches).
func teamChildState(child ghSubState, labels teamLabelNames) string {
	named := map[string]bool{}
	for _, l := range child.Labels.Nodes {
		named[l.Name] = true
	}
	switch {
	case named[labels.needsHuman]:
		return teamSliceFailed
	case named[labels.working]:
		return teamSliceRunning
	case named[labels.blocked] || len(ParseBlockedBy(child.Body)) > 0:
		return teamSliceBlocked
	case named[labels.done] || strings.EqualFold(child.State, "CLOSED"):
		return teamSliceDone
	case named[labels.ready]:
		return teamSliceReady
	default:
		return teamSliceReady
	}
}

// teamSliceWait names what a blocked slice waits on: the child body's
// blocked-by numbers when the scan carried the body, else the plan's
// blocked_by ids. Both ascending, both best-effort.
func teamSliceWait(s teamplan.Slice, child ghSubState) []string {
	if nums := ParseBlockedBy(child.Body); len(nums) > 0 {
		out := make([]string, 0, len(nums))
		for _, n := range nums {
			out = append(out, "#"+strconv.Itoa(n))
		}
		return out
	}
	out := append([]string(nil), s.BlockedBy...)
	if len(out) > 1 {
		sort.Strings(out)
	}
	return out
}

// teamNextActor picks who acts next, at the display-only precedence:
// nothing expanded under the plan → the planner-integrator expands it
// into worker slices; a failed slice → its repair; a running slice →
// its worker (the current actor); everything done → the
// planner-integrator assembles; a ready slice → its worker; a blocked
// slice → its worker, naming the wait; leftovers await the planner's
// remaining expansion.
func teamNextActor(status teamTrackerStatus) (actor, action string) {
	expand := "expand plan into worker slices"
	if len(status.slices) == 0 || status.total == 0 {
		return "planner-integrator", expand
	}
	if i := status.first(teamSliceFailed); i >= 0 {
		return teamSliceActor(status.slices[i]), "repair"
	}
	if i := status.first(teamSliceRunning); i >= 0 {
		return teamSliceActor(status.slices[i]), ""
	}
	if status.count(teamSliceDone) == len(status.slices) {
		return "planner-integrator", "assemble"
	}
	if i := status.first(teamSliceReady); i >= 0 {
		return teamSliceActor(status.slices[i]), ""
	}
	for _, s := range status.slices {
		if s.state == teamSliceBlocked && len(s.wait) > 0 {
			return teamSliceActor(s), "waiting on " + strings.Join(s.wait, ", ")
		}
	}
	for _, s := range status.slices {
		if s.state == teamSliceBlocked {
			return teamSliceActor(s), "unblock"
		}
	}
	if status.count(teamSlicePending) > 0 {
		return "planner-integrator", "expand remaining slices"
	}
	return "planner-integrator", expand
}

// teamSliceActor renders one slice's actor: "worker <id>", with the
// matched child's number once the expansion reached it.
func teamSliceActor(s teamSliceStatus) string {
	if s.number > 0 {
		return fmt.Sprintf("worker %s (#%d)", s.id, s.number)
	}
	return "worker " + s.id
}

// first returns the display-order index of the first slice in a state,
// or -1.
func (t teamTrackerStatus) first(state string) int {
	for i := range t.slices {
		if t.slices[i].state == state {
			return i
		}
	}
	return -1
}

// count returns how many slices sit in a state.
func (t teamTrackerStatus) count(state string) int {
	n := 0
	for i := range t.slices {
		if t.slices[i].state == state {
			n++
		}
	}
	return n
}

// expandedCount is how many slices matched a sub-issue.
func (t teamTrackerStatus) expandedCount() int {
	n := 0
	for i := range t.slices {
		if t.slices[i].number > 0 {
			n++
		}
	}
	return n
}

// countsText renders the slice counts in a stable state order, only the
// non-zero ones: "1 running · 2 ready · 1 blocked".
func (t teamTrackerStatus) countsText() string {
	order := []string{teamSliceRunning, teamSliceReady, teamSliceBlocked, teamSliceFailed, teamSliceDone, teamSlicePending}
	var segs []string
	for _, state := range order {
		if n := t.count(state); n > 0 {
			segs = append(segs, fmt.Sprintf("%d %s", n, state))
		}
	}
	return strings.Join(segs, " · ")
}

// nextParts renders the shared "next: <actor>" tail both surfaces
// print: the actor in the accent (the worker/actor role), the optional
// action and slice counts dimmed after it.
func (t teamTrackerStatus) nextParts(e *Env) string {
	p := e.HUD
	var b strings.Builder
	fmt.Fprintf(&b, "next: %s%s%s", p.Accent, t.actor, p.Reset)
	if t.action != "" {
		fmt.Fprintf(&b, " %s· %s%s", p.Fer, t.action, p.Reset)
	}
	if counts := t.countsText(); counts != "" {
		fmt.Fprintf(&b, " %s· %s%s", p.Fer, counts, p.Reset)
	}
	return b.String()
}

// listDetail renders one team tracker's list detail: the team line
// (the tracker marker, who acts next), the roles line, then one line
// per slice with its state and the wait annotations a parked state
// carries. Zero-palette envs render the same bytes minus the codes.
func (t teamTrackerStatus) listDetail(e *Env, emoji string) string {
	p := e.HUD
	var b strings.Builder
	fmt.Fprintf(&b, "    %s tracker %s· team%s · %s\n", emoji, p.Cuivre, p.Reset, t.nextParts(e))
	if roles := teamRolesText(t.plan); roles != "" {
		fmt.Fprintf(&b, "      %s%s%s\n", p.Fer, roles, p.Reset)
	}
	for _, s := range t.slices {
		b.WriteString("      ")
		if s.number > 0 {
			fmt.Fprintf(&b, "%s#%d%s ", p.Bronze, s.number, p.Reset)
		}
		b.WriteString(s.id + " — ")
		b.WriteString(teamSliceStateText(p, s.state))
		b.WriteString(p.Reset)
		if len(s.wait) > 0 {
			fmt.Fprintf(&b, " %s· waiting on %s%s", p.Fer, strings.Join(s.wait, ", "), p.Reset)
		}
		if s.note != "" {
			fmt.Fprintf(&b, " %s· %s%s", p.Fer, s.note, p.Reset)
		}
		if s.state == teamSlicePending {
			fmt.Fprintf(&b, " %s· awaits expansion%s", p.Fer, p.Reset)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// statusLine renders the status surface's team tracker line: the whole
// detail line dimmed per the status convention, with only the next
// actor in the accent.
func (t teamTrackerStatus) statusLine(e *Env, number string) string {
	p := e.HUD
	head := fmt.Sprintf("queue: #%s — team tracker · next: ", number)
	var tail strings.Builder
	if t.action != "" {
		fmt.Fprintf(&tail, " · %s", t.action)
	}
	if counts := t.countsText(); counts != "" {
		fmt.Fprintf(&tail, " · %s", counts)
	}
	return p.Fer + head + p.Reset + p.Accent + t.actor + p.Reset + p.Fer + tail.String() + p.Reset
}

// teamSliceStateText colors a slice state per the theme roles: running
// wears the accent, done the laiton, blocked the cuivre, failed the
// brique alarm; ready and pending stay plain — unexpanded slices are
// not work in flight.
func teamSliceStateText(p theme.Palette, state string) string {
	var code string
	switch state {
	case teamSliceRunning:
		code = p.Accent
	case teamSliceDone:
		code = p.Laiton
	case teamSliceBlocked:
		code = p.Cuivre
	case teamSliceFailed:
		code = p.Brique
	}
	return code + state
}

// teamRolesText renders the plan's roles line: "roles: scout octo ·
// planner-integrator octo". An agentless role drops the name.
func teamRolesText(plan teamplan.Plan) string {
	var parts []string
	for _, r := range plan.Roles {
		role := r.Role
		if r.Agent != "" {
			role += " " + r.Agent
		}
		parts = append(parts, role)
	}
	if len(parts) == 0 {
		return ""
	}
	return "roles: " + strings.Join(parts, " · ")
}

// trackerTeamStatuses derives the team views off the tracked scans,
// pure — the comment ledger and the one-level children page both
// arrive in each entry, the way gql batched them, so the render pass
// runs no gh I/O. A tracker whose entry lacks an eligible ledger
// (which covers every scan failure: the degrade lands empty) gets no
// entry and keeps its plain render.
func trackerTeamStatuses(children map[int]trackerChildren, labels teamLabelNames) map[int]teamTrackerStatus {
	out := map[int]teamTrackerStatus{}
	for n, kids := range children {
		if st, ok := teamTrackerView(kids.comments, kids, labels); ok {
			out[n] = st
		}
	}
	return out
}

// teamStatusTrackerLines renders the status surface's tracker lines
// for the open tracker numbers the snapshot collected: a tracker whose
// inline ledger + page make it a team renders its team line, every
// other tracker the #1039 marker. The REST fallback passes no kids —
// the batched snapshot is the one path carrying team data (#1134), so
// a snapshot miss degrades to the plain markers instead of growing
// per-tracker REST reads.
func teamStatusTrackerLines(e *Env, numbers []string, kids map[int]trackerChildren) []string {
	labels := teamLabelNamesOf(e)
	tracker := string(labelstate.LabelTracker)
	lines := make([]string, 0, len(numbers))
	for _, s := range numbers {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n <= 0 {
			continue
		}
		if k, ok := kids[n]; ok {
			if st, team := teamTrackerView(k.comments, k, labels); team {
				lines = append(lines, st.statusLine(e, strconv.Itoa(n)))
				continue
			}
		}
		seg := fmt.Sprintf("queue: #%d — %s", n, tracker)
		lines = append(lines, e.HUD.Fer+seg+e.HUD.Reset)
	}
	return lines
}
