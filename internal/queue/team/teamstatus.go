package team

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
	SlicePending = "pending"
	SliceReady   = "ready"
	SliceRunning = "running"
	SliceBlocked = "blocked"
	SliceFailed  = "failed"
	SliceDone    = "done"
)

// LabelNames is the e.Labels view of the queue labels, resolved once
// per render pass — the overrides behave exactly like the other label
// comparisons in the package.
type LabelNames struct {
	ready, working, done, needsHuman, blocked string
}

// LabelNamesOf resolves the label names for one queue env.
func LabelNamesOf(e *Env) LabelNames {
	return LabelNames{
		ready:      e.Labels.Ready,
		working:    e.Labels.Working,
		done:       e.Labels.Done,
		needsHuman: e.Labels.NeedsHuman,
		blocked:    e.Labels.Blocked,
	}
}

// TrackerStatus is the derived team-mode view of one tracker issue:
// the parsed plan, the per-slice states, the next actor — who acts next
// — and the action naming what they would do when the actor alone does
// not say it (expand, repair, assemble, waiting on an edge). total
// carries the children scan's totalCount: zero sub-issues under an
// eligible plan is the planner's expand move, not an already-running
// team.
type TrackerStatus struct {
	Plan   teamplan.Plan
	Total  int
	Slices []SliceStatus
	Actor  string
	Action string
}

// SliceStatus is one slice of the plan with the state its matched
// sub-issue sits in. Wait names what a blocked slice waits on: the child
// body's own blocked-by numbers when the scan carried the body, else the
// plan's blocked_by ids. Number is the matched sub-issue's number, 0
// while the slice is unexpanded.
type SliceStatus struct {
	ID     string
	Number int
	State  string
	Wait   []string
	// Note is the autopsy annotation the status render appends: a
	// failed slice's line names its class and the one next action,
	// a slice blocked on a failed slice names the blocking reason
	// (#1136). Empty without autopsy records.
	Note string
}

// TrackerView derives the team view off a tracker's comment ledger
// and its one-level sub-issue scan. ok is false — and the caller keeps
// the plain tracker render — whenever the newest team-verdict fence is
// missing, unparseable or not eligible, or the newest teamplan fence is
// missing or unparseable: a degraded edge must never turn a plain
// tracker into an invented team one.
func TrackerView(comments []ReconComment, children TrackerChildren, labels LabelNames) (TrackerStatus, bool) {
	if _, ok := EligibleVerdict(comments); !ok {
		return TrackerStatus{}, false
	}
	raw, ok := LastFenced(comments, PlanFence)
	if !ok {
		return TrackerStatus{}, false
	}
	plan, err := teamplan.ParsePlan([]byte(raw))
	if err != nil {
		return TrackerStatus{}, false
	}
	// #1136: the autopsy machinery annotates the derived view — a
	// failed slice's line names its class and next action, a slice
	// blocked on a failed slice names the blocking reason. Pure
	// post-processing: no display signature changes and no render
	// path re-derivation.
	return AnnotateAutopsy(TrackerViewOf(plan, children, labels), comments), true
}

// EligibleVerdict parses the newest team-verdict fence and reports
// whether it carries an eligible judgment. The verdict is the gate's
// posted decision — reusing it (rather than re-gating here) keeps the
// status renders honest to what the drainer actually decided: a
// fallback verdict or a stale ineligible draft renders as plain
// tracker work.
func EligibleVerdict(comments []ReconComment) (VerdictRecord, bool) {
	raw, ok := LastFenced(comments, VerdictFence)
	if !ok {
		return VerdictRecord{}, false
	}
	var verdict VerdictRecord
	if err := json.Unmarshal([]byte(raw), &verdict); err != nil {
		return VerdictRecord{}, false
	}
	if verdict.Judgment != "eligible" {
		return VerdictRecord{}, false
	}
	return verdict, true
}

// TrackerViewOf maps a parsed plan's slices onto the sub-issues the
// children scan returned. The display order is the plan's own
// integration order; a slice the order omits appends after it, in plan
// order, so an eligible-but-stale artifact cannot drop a slice from
// the view. Matching is first come first served — a child matched by an
// earlier slice is out for the later ones.
func TrackerViewOf(plan teamplan.Plan, children TrackerChildren, labels LabelNames) TrackerStatus {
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
	status := TrackerStatus{Plan: plan, Total: children.Total}
	for _, id := range names {
		s := byID[id]
		child, state := MatchChild(s, children, labels, used)
		st := SliceStatus{ID: s.ID, Number: child.Number, State: state}
		if state == SliceBlocked {
			st.Wait = SliceWait(s, child)
		}
		status.Slices = append(status.Slices, st)
	}
	status.Actor, status.Action = NextActor(status)
	return status
}

// AnnotateAutopsy post-processes a derived team view (#1136): a
// failed slice carrying an autopsy record has its line name the class
// and the record's one next action, and a slice blocked on that failed
// slice's child has its line name the blocking reason. The newest
// record per slice wins; an unparseable record annotates nothing and
// a ledger without autopsy records returns the view unchanged.
func AnnotateAutopsy(st TrackerStatus, comments []ReconComment) TrackerStatus {
	latest := map[string]AutopsyRecord{}
	for _, rec := range Records(comments) {
		latest[rec.Slice] = rec
	}
	if len(latest) == 0 {
		return st
	}
	failedByNumber := map[int]AutopsyRecord{}
	for i := range st.Slices {
		s := &st.Slices[i]
		rec, ok := latest[s.ID]
		if !ok || s.State != SliceFailed {
			continue
		}
		s.Note = fmt.Sprintf("autopsy: class %s · next: %s", rec.Class, rec.Next)
		if s.Number > 0 {
			failedByNumber[s.Number] = rec
		}
	}
	for i := range st.Slices {
		s := &st.Slices[i]
		if s.State != SliceBlocked {
			continue
		}
		for _, w := range s.Wait {
			num, aerr := strconv.Atoi(strings.TrimPrefix(w, "#"))
			if aerr != nil {
				continue
			}
			if rec, ok := failedByNumber[num]; ok {
				s.Note = fmt.Sprintf("blocked by %s — failed with %s · next: %s", w, rec.Class, rec.Next)
				break
			}
		}
	}
	return st
}

// MatchChild best-matches a slice to one scanned sub-issue (#1133
// fixes no title convention, so this stays best-effort): a first pass
// looks for the slice id in a not-yet-matched child title, a second for
// an exact slice-title match. No match leaves the zero child — the
// slice renders pending, awaiting the expansion.
func MatchChild(s teamplan.Slice, children TrackerChildren, labels LabelNames, used map[int]bool) (GhSubState, string) {
	if s.ID != "" {
		pat := strings.ToLower(s.ID)
		for i := range children.Nodes {
			if used[i] {
				continue
			}
			if strings.Contains(strings.ToLower(children.Nodes[i].Title), pat) {
				used[i] = true
				return children.Nodes[i], ChildState(children.Nodes[i], labels)
			}
		}
	}
	if s.Title != "" {
		for i := range children.Nodes {
			if used[i] {
				continue
			}
			if strings.EqualFold(children.Nodes[i].Title, s.Title) {
				used[i] = true
				return children.Nodes[i], ChildState(children.Nodes[i], labels)
			}
		}
	}
	return GhSubState{}, SlicePending
}

// ChildState reads one sub-issue's render state off its queue
// labels and its own blocked-by edges: the human alarm outranks the
// working claim, the working claim outranks the parked states, done
// outranks the ready arm, and a body naming "Blocked by #N" parks the
// child the same way the agent-blocked label does. An open child
// carrying none of the queue labels renders ready — the #1133 contract
// expands ordinary drainable sub-issues, and an expanded-but-unclaimed
// slice is work waiting for a worker (pending is for slices no
// sub-issue matches).
func ChildState(child GhSubState, labels LabelNames) string {
	named := map[string]bool{}
	for _, l := range child.Labels.Nodes {
		named[l.Name] = true
	}
	switch {
	case named[labels.needsHuman]:
		return SliceFailed
	case named[labels.working]:
		return SliceRunning
	case named[labels.blocked] || len(ParseBlockedBy(child.Body)) > 0:
		return SliceBlocked
	case named[labels.done] || strings.EqualFold(child.State, "CLOSED"):
		return SliceDone
	case named[labels.ready]:
		return SliceReady
	default:
		return SliceReady
	}
}

// SliceWait names what a blocked slice waits on: the child body's
// blocked-by numbers when the scan carried the body, else the plan's
// blocked_by ids. Both ascending, both best-effort.
func SliceWait(s teamplan.Slice, child GhSubState) []string {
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

// NextActor picks who acts next, at the display-only precedence:
// nothing expanded under the plan → the planner-integrator expands it
// into worker slices; a failed slice → its repair; a running slice →
// its worker (the current actor); everything done → the
// planner-integrator assembles; a ready slice → its worker; a blocked
// slice → its worker, naming the wait; leftovers await the planner's
// remaining expansion.
func NextActor(status TrackerStatus) (actor, action string) {
	expand := "expand plan into worker slices"
	if len(status.Slices) == 0 || status.Total == 0 {
		return "planner-integrator", expand
	}
	if i := status.first(SliceFailed); i >= 0 {
		return SliceActor(status.Slices[i]), "repair"
	}
	if i := status.first(SliceRunning); i >= 0 {
		return SliceActor(status.Slices[i]), ""
	}
	if status.count(SliceDone) == len(status.Slices) {
		return "planner-integrator", "assemble"
	}
	if i := status.first(SliceReady); i >= 0 {
		return SliceActor(status.Slices[i]), ""
	}
	for _, s := range status.Slices {
		if s.State == SliceBlocked && len(s.Wait) > 0 {
			return SliceActor(s), "waiting on " + strings.Join(s.Wait, ", ")
		}
	}
	for _, s := range status.Slices {
		if s.State == SliceBlocked {
			return SliceActor(s), "unblock"
		}
	}
	if status.count(SlicePending) > 0 {
		return "planner-integrator", "expand remaining slices"
	}
	return "planner-integrator", expand
}

// SliceActor renders one slice's actor: "worker <id>", with the
// matched child's number once the expansion reached it.
func SliceActor(s SliceStatus) string {
	if s.Number > 0 {
		return fmt.Sprintf("worker %s (#%d)", s.ID, s.Number)
	}
	return "worker " + s.ID
}

// first returns the display-order index of the first slice in a state,
// or -1.
func (t TrackerStatus) first(state string) int {
	for i := range t.Slices {
		if t.Slices[i].State == state {
			return i
		}
	}
	return -1
}

// count returns how many slices sit in a state.
func (t TrackerStatus) count(state string) int {
	n := 0
	for i := range t.Slices {
		if t.Slices[i].State == state {
			n++
		}
	}
	return n
}

// expandedCount is how many slices matched a sub-issue.
func (t TrackerStatus) expandedCount() int {
	n := 0
	for i := range t.Slices {
		if t.Slices[i].Number > 0 {
			n++
		}
	}
	return n
}

// CountsText renders the slice counts in a stable state order, only the
// non-zero ones: "1 running · 2 ready · 1 blocked".
func (t TrackerStatus) CountsText() string {
	order := []string{SliceRunning, SliceReady, SliceBlocked, SliceFailed, SliceDone, SlicePending}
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
func (t TrackerStatus) nextParts(e *Env) string {
	p := e.HUD
	var b strings.Builder
	fmt.Fprintf(&b, "next: %s%s%s", p.Accent, t.Actor, p.Reset)
	if t.Action != "" {
		fmt.Fprintf(&b, " %s· %s%s", p.Fer, t.Action, p.Reset)
	}
	if counts := t.CountsText(); counts != "" {
		fmt.Fprintf(&b, " %s· %s%s", p.Fer, counts, p.Reset)
	}
	return b.String()
}

// ListDetail renders one team tracker's list detail: the team line
// (the tracker marker, who acts next), the roles line, then one line
// per slice with its state and the wait annotations a parked state
// carries. Zero-palette envs render the same bytes minus the codes.
func (t TrackerStatus) ListDetail(e *Env, emoji string) string {
	p := e.HUD
	var b strings.Builder
	fmt.Fprintf(&b, "    %s tracker %s· team%s · %s\n", emoji, p.Cuivre, p.Reset, t.nextParts(e))
	if roles := RolesText(t.Plan); roles != "" {
		fmt.Fprintf(&b, "      %s%s%s\n", p.Fer, roles, p.Reset)
	}
	for _, s := range t.Slices {
		b.WriteString("      ")
		if s.Number > 0 {
			fmt.Fprintf(&b, "%s#%d%s ", p.Bronze, s.Number, p.Reset)
		}
		b.WriteString(s.ID + " — ")
		b.WriteString(SliceStateText(p, s.State))
		b.WriteString(p.Reset)
		if len(s.Wait) > 0 {
			fmt.Fprintf(&b, " %s· waiting on %s%s", p.Fer, strings.Join(s.Wait, ", "), p.Reset)
		}
		if s.Note != "" {
			fmt.Fprintf(&b, " %s· %s%s", p.Fer, s.Note, p.Reset)
		}
		if s.State == SlicePending {
			fmt.Fprintf(&b, " %s· awaits expansion%s", p.Fer, p.Reset)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// StatusLine renders the status surface's team tracker line: the whole
// detail line dimmed per the status convention, with only the next
// actor in the accent.
func (t TrackerStatus) StatusLine(e *Env, number string) string {
	p := e.HUD
	head := fmt.Sprintf("queue: #%s — team tracker · next: ", number)
	var tail strings.Builder
	if t.Action != "" {
		fmt.Fprintf(&tail, " · %s", t.Action)
	}
	if counts := t.CountsText(); counts != "" {
		fmt.Fprintf(&tail, " · %s", counts)
	}
	return p.Fer + head + p.Reset + p.Accent + t.Actor + p.Reset + p.Fer + tail.String() + p.Reset
}

// SliceStateText colors a slice state per the theme roles: running
// wears the accent, done the laiton, blocked the cuivre, failed the
// brique alarm; ready and pending stay plain — unexpanded slices are
// not work in flight.
func SliceStateText(p theme.Palette, state string) string {
	var code string
	switch state {
	case SliceRunning:
		code = p.Accent
	case SliceDone:
		code = p.Laiton
	case SliceBlocked:
		code = p.Cuivre
	case SliceFailed:
		code = p.Brique
	}
	return code + state
}

// RolesText renders the plan's roles line: "roles: scout octo ·
// planner-integrator octo". An agentless role drops the name.
func RolesText(plan teamplan.Plan) string {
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

// TrackerStatuses derives the team views off the tracked scans,
// pure — the comment ledger and the one-level children page both
// arrive in each entry, the way gql batched them, so the render pass
// runs no gh I/O. A tracker whose entry lacks an eligible ledger
// (which covers every scan failure: the degrade lands empty) gets no
// entry and keeps its plain render.
func TrackerStatuses(children map[int]TrackerChildren, labels LabelNames) map[int]TrackerStatus {
	out := map[int]TrackerStatus{}
	for n, kids := range children {
		if st, ok := TrackerView(kids.Comments, kids, labels); ok {
			out[n] = st
		}
	}
	return out
}

// StatusTrackerLines renders the status surface's tracker lines
// for the open tracker numbers the snapshot collected: a tracker whose
// inline ledger + page make it a team renders its team line, every
// other tracker the #1039 marker. The REST fallback passes no kids —
// the batched snapshot is the one path carrying team data (#1134), so
// a snapshot miss degrades to the plain markers instead of growing
// per-tracker REST reads.
func StatusTrackerLines(e *Env, numbers []string, kids map[int]TrackerChildren) []string {
	labels := LabelNamesOf(e)
	tracker := string(labelstate.LabelTracker)
	lines := make([]string, 0, len(numbers))
	for _, s := range numbers {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n <= 0 {
			continue
		}
		if k, ok := kids[n]; ok {
			if st, team := TrackerView(k.Comments, k, labels); team {
				lines = append(lines, st.StatusLine(e, strconv.Itoa(n)))
				continue
			}
		}
		seg := fmt.Sprintf("queue: #%d — %s", n, tracker)
		lines = append(lines, e.HUD.Fer+seg+e.HUD.Reset)
	}
	return lines
}
