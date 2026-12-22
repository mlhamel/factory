package queue

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/labelstate"
)

// #907 label reconcile: the drain pass's housekeeping arm that applies
// the #902 label-state machine (internal/labelstate) to every issue and
// pull request in the repo carrying at least one of the six queue state
// labels, repairing invalid combinations through the App credentials.
// Closed objects keep agent-done alone among the state labels — the
// closed lane strips the actives and never mints — and open objects run
// the ladder: reopen residue returns to needs-triage unless the #929
// parked-review backing holds — an open pull request whose body carries
// a closing reference to the object, derived from the in-hand PR
// listing — in which case agent-done stands for review; and an open
// parent whose every real sub-issue link reports closed earns the #922
// completion mint, agent-done as the sole state label plus the one
// explanatory comment naming the finished children. A valid object is
// read and left alone: the Resolve verdict is computed first, and only
// an actual combo change reaches the label API, so already-valid labels
// cost the pass nothing but the listing.

const (
	reconIssueLimit = 1000
	reconPRLimit    = 200
)

// reconObject is one row of a state-all listing: the ghIssue shape plus
// the state the machine resolves on (ghIssue predates the machine, and
// the open-only listings never needed it). Issues and pull requests
// share the number space, so the merged walk sorts the two listings
// together without collisions. isIssue is stamped on the issue rows
// after the listing parse — unexported, so it survives no JSON round
// trip and lives only inside the walk — because the #922 sub-issue read
// is an issue exclusive: a pull request never carries sub-issue links.
type reconObject struct {
	Number int       `json:"number"`
	State  string    `json:"state"`
	Title  string    `json:"title"`
	Labels []ghLabel `json:"labels"`
	Body   string    `json:"body"`

	isIssue bool
}

// reconcileLabelState walks the repo's state-all listings, hands every
// state-labelled object to the machine and applies the verdict. Errors
// are handled inline — a failed repair skips its object and continues,
// a rate-limited call stops the pass cleanly (resumed on the next
// drain) — because the reconcile pass must never fail the drain pass
// it runs inside.
func reconcileLabelState(e *Env, repo string) string {
	issues, err := reconList(e, "issue", repo, reconIssueLimit)
	if err != nil {
		return reconListingNote("issues", err)
	}
	prs, err := reconList(e, "pr", repo, reconPRLimit)
	if err != nil {
		return reconListingNote("pull requests", err)
	}
	// #929 parked-review backing, computed from the in-hand PR
	// listing before the walk: the issue numbers that at least one
	// genuinely open pull request closes in its body. A closed or
	// merged PR stops backing — its lane already answered — and a
	// body closing several issues parks every one of them. No
	// further gh call: the scan rides the listing the pass fetches
	// anyway. reconState folds an unresolvable PR state to open —
	// the machine's own lenient-but-self-correcting fallback, and a
	// fail-open here costs no edit and re-reads on the next pass.
	openCloses := make(map[int]bool, len(prs))
	for _, pr := range prs {
		if reconState(pr.State) != labelstate.StateOpen {
			continue
		}
		for _, m := range closesIssueRe.FindAllStringSubmatch(pr.Body, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil {
				openCloses[n] = true
			}
		}
	}
	for i := range issues {
		issues[i].isIssue = true
	}
	// #975 The walk is two-phase: the issues first — the machine's own
	// subjects, and the queue's source of truth — then the pull
	// requests, once. One merged number-sorted slice keeps both passes
	// deterministic; each row is visited once per phase, and the kind
	// stamps decide who it is.
	rows := make([]reconObject, 0, len(issues)+len(prs))
	rows = append(rows, issues...)
	rows = append(rows, prs...)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Number < rows[j].Number })
	var b strings.Builder
	scanned, repaired := 0, 0
	// Phase one, the issues: every listed topic rides the machine
	// exactly as before, and each open issue's final queue-label set is
	// recorded for the mirror. An open topic with no queue label
	// records the empty set — that is what strips a linked pull
	// request's stale labels later in the pass. A repair that could
	// not complete (unreadable labels, failed evidence lookup, a rate
	// limit) records nothing, and the pull requests citing it skip the
	// mirror rather than guess. A closed or merged issue keeps its
	// provenance — the machine's closed strip rides, but nothing is
	// recorded for the mirror to consult.
	var (
		issueFinal  = make(map[int]labelstate.Set, len(issues))
		walkStopped = false
	)
	for _, row := range rows {
		if !row.isIssue {
			continue
		}
		present := labelstate.SetOf(reconNames(row.Labels))
		if len(present) == 0 {
			// The machine skips a queue-label-free row — unless it
			// is an open issue the mirror records the empty set
			// for, the instruction that strips the stale labels of
			// a linked pull request later in the pass.
			if reconState(row.State) == labelstate.StateOpen {
				issueFinal[row.Number] = labelstate.Set{}
			}
			continue
		}
		scanned++
		r, stop, final := reconRepair(e, repo, row, present, openCloses, &b)
		if r {
			repaired++
		}
		if stop {
			walkStopped = true
			break
		}
		// Only an open issue hands the mirror its final set: a
		// closed or merged one keeps its provenance outright and
		// no pull request should ever copy it.
		if reconState(row.State) == labelstate.StateOpen && final != nil {
			issueFinal[row.Number] = final
		}
	}
	// Phase two, the pull requests: an open pull request whose body
	// closes an open, resolvable issue adopts that issue's recorded
	// set instead of the machine ladder — the issue is authoritative,
	// and the mirror keeps the two sides identical with no flapping
	// against the machine's own pull-request ladder. Everything else
	// — an unlinked pull request, a pull request citing only closed
	// or unresolvable issues — rides the ladder as before the mirror,
	// and a closed or merged pull request keeps its provenance
	// outright.
	if !walkStopped {
		for _, row := range rows {
			if row.isIssue {
				continue
			}
			present := labelstate.SetOf(reconNames(row.Labels))
			if reconState(row.State) != labelstate.StateOpen {
				// A closed or merged pull request keeps its
				// provenance — none of the mirror's business, but
				// the closed strip still rides the ladder.
				if len(present) == 0 {
					continue
				}
				scanned++
				r, stop, _ := reconRepair(e, repo, row, present, openCloses, &b)
				if r {
					repaired++
				}
				if stop {
					break
				}
				continue
			}
			mirror, known, warn := reconMirrorTarget(repo, row.Number, row.Body, issueFinal)
			if len(present) == 0 && !known {
				// The machine skips a queue-label-free row: never
				// stamps one from nothing — the mirror's linked
				// exception below is the only way such a row moves.
				// A disputed note rides the !known branch below,
				// never this silent skip.
				continue
			}
			scanned++
			if !known {
				if warn != "" {
					b.WriteString(warn)
				}
				r, stop, _ := reconRepair(e, repo, row, present, openCloses, &b)
				if r {
					repaired++
				}
				if stop {
					break
				}
				continue
			}
			r, stop := reconMirrorApply(e, repo, row.Number, present, mirror, &b)
			if r {
				repaired++
			}
			if stop {
				break
			}
		}
	}
	if repaired == 0 {
		// A clean pass is silent — the housekeeping convention: the
		// summary line rides only with repairs or with the notes above.
		return b.String()
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s: scanned %d, repaired %d\n", repo, scanned, repaired))
	return b.String()
}

// reconList reads one state-all listing wholesale and parses it; the
// local filter (≥1 state label) happens in the walk, not in a search
// query — the six labels must be found wherever they are.
func reconList(e *Env, kind, repo string, limit int) ([]reconObject, error) {
	out, err := ghFatal(e, kind, "list", "--repo", repo, "--state", "all",
		"--limit", strconv.Itoa(limit), "--json", "number,state,title,labels,body")
	if err != nil {
		return nil, err
	}
	var rows []reconObject
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, fmt.Errorf("could not parse the %s listing: %w", kind, err)
	}
	return rows, nil
}

func reconListingNote(kind string, err error) string {
	if reconRateLimited(err) {
		return fmt.Sprintf("queue: label reconcile: WARNING %s listing rate limited — stopping the pass, resuming on the next one\n", kind)
	}
	return fmt.Sprintf("queue: label reconcile: WARNING could not list %s — the pass is skipped this pass (%v)\n", kind, err)
}

// reconRepair drives one state-labelled object through the machine and
// reports whether a label change was applied, plus whether the pass
// must stop before further objects (the rate-limit lane). Two evidence
// reads serve the rules that consult them: an open agent-blocked row
// fetches the states of its body's `blocked by #N` citations in one
// batched GraphQL read, and an open issue fetches its direct
// sub-issue links (#922; #1039 widened the read to working rows — a
// tracked parent must be seen behind a live claim) in one REST read. The #929
// parked-review backing is no read at all — parked was computed from
// the PR listing before the walk.
//
// The third result, #975, is the machine's final queue-label set for
// the object — what the label run would read as the state labels once
// the verdict lands, whether or not a write was needed. A nil set
// means the verdict could not be reached this pass (failed evidence
// lookup, unreadable labels, rate limit) and the mirror must not use
// the row as a source of truth.
func reconRepair(e *Env, repo string, row reconObject, listed labelstate.Set, parked map[int]bool, b *strings.Builder) (repaired, stop bool, final labelstate.Set) {
	state := reconState(row.State)
	ev := labelstate.Evidence{}
	closed := []int(nil)
	// #929 parked-review evidence: an open issue whose number some
	// open PR closes in its body stays parked for review. The
	// machine still arbitrates — a live claim or an un-completed
	// parent outranks the park — so the flag rides along as plain
	// evidence.
	if state == labelstate.StateOpen && row.isIssue && parked[row.Number] {
		ev.ParkedReview = true
	}
	if state == labelstate.StateOpen && listed.Has(labelstate.LabelAgentBlocked) {
		open, err := reconOpenBlocker(e, repo, ParseBlockedBy(row.Body))
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING blocker lookup failed — labels untouched, the pass continues (%v)\n", repo, row.Number, err))
			return false, false, nil
		}
		ev.OpenBlocker = open
	}
	// #922/#1039 parent evidence: an open issue reports its direct
	// sub-issues through the real sub_issues listing, one REST read —
	// working rows included. The #1039 tracker lane outranks the
	// working lane, so a parent behind a live claim must still reach
	// the machine with evidence: the claim is one of the conflicts the
	// parent verdict displaces. A body mention of #N is not a link and
	// never counts; only the API list does. A failed read touches no
	// labels: no evidence, no mint, and the pass moves on (a rate
	// limit stops it cleanly — every later row would only deepen the
	// throttle).
	if state == labelstate.StateOpen && row.isIssue {
		subs, err := reconSubIssues(e, repo, row.Number)
		if err != nil {
			if reconRateLimited(err) {
				b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue listing rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
				return false, true, nil
			}
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue lookup failed — labels untouched, the pass continues (%v)\n", repo, row.Number, err))
			return false, false, nil
		}
		ev.HasChildren = len(subs) > 0
		for _, sub := range subs {
			if sub.State != "closed" {
				ev.OpenChildren++
				continue
			}
			closed = append(closed, sub.Number)
		}
	}
	target := labelstate.Resolve(state, listed, ev)
	if len(target.Add) == 0 && len(target.Remove) == 0 {
		reconCompletedEpisode(e, repo, row.Number, ev, closed, b)
		return false, false, reconStateOnly(listed)
	}
	// The verdict demands a change, but the listing can lag the live
	// labels (a concurrent pass may have moved them): resolve once more
	// against a fresh read, the same truth source RelabelIssue itself
	// consults before writing. The state is not re-read — its drift
	// window is the listing round trip, and a label verdict computed
	// one state late is corrected on the next pass.
	present, ok := issueLabels(e, repo, strconv.Itoa(row.Number))
	if !ok {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING labels are unreadable — the pass continues\n", repo, row.Number))
		return false, false, nil
	}
	presentSet := labelstate.SetOf(labelNames(present))
	target = labelstate.Resolve(state, presentSet, ev)
	if len(target.Add) == 0 && len(target.Remove) == 0 {
		reconCompletedEpisode(e, repo, row.Number, ev, closed, b)
		return false, false, reconStateOnly(presentSet)
	}
	// The repair record covers the full label set — non-state labels
	// pass the machine untouched, and the log says so.
	before := make([]string, 0, len(present))
	for name := range present {
		before = append(before, name)
	}
	sort.Strings(before)
	after := make([]string, 0, len(present)+1)
	for name := range present {
		if !target.Remove.Has(labelstate.Label(name)) {
			after = append(after, name)
		}
	}
	after = append(after, target.Add.Names()...)
	sort.Strings(after)
	add := ""
	if adds := target.Add.Names(); len(adds) > 0 {
		add = adds[0] // Resolve adds at most one label: a state mint or the tracker add, never both
	}
	err := RelabelIssue(e, repo, strconv.Itoa(row.Number), add, target.Remove.Names()...)
	if err != nil && reconRateLimited(err) {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
		return false, true, nil
	}
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel failed — the pass continues (%v)\n", repo, row.Number, err))
		return false, false, nil
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: %s -> %s (%s)\n",
		repo, row.Number, strings.Join(before, ", "), strings.Join(after, ", "), string(state)))
	// #1039 correction line: when the tracked-parent verdict displaces
	// queue state labels, the log names the correction explicitly —
	// tracker is the sole state and everything beside it was a
	// conflict, whatever combination it arrived in.
	if parentLane := state != labelstate.StateClosed && ev.HasChildren && ev.OpenChildren > 0; parentLane && len(target.Remove) > 0 {
		b.WriteString(fmt.Sprintf("queue: label reconcile: tracker: %s removed on %s#%d\n",
			strings.Join(target.Remove.Names(), ", "), repo, row.Number))
	}
	if target.Add.Has(labelstate.LabelAgentDone) {
		// The completion mint went through: one explanatory comment
		// per episode, naming the finished sub-issues. A demotion
		// posts nothing — the reopened child told its story already.
		reconCompletedComment(e, repo, row.Number, closed, b)
	}
	return true, false, reconStateOnly(labelstate.SetOf(after))
}

// #975 mirror helpers — the walk's second phase.

// reconStateOnly narrows a full label set to the six queue labels:
// the mirror compares and moves only those, and every other label is
// none of its business.
func reconStateOnly(s labelstate.Set) labelstate.Set {
	out := make(labelstate.Set, len(labelstate.StateLabels))
	for _, l := range labelstate.StateLabels {
		if s.Has(l) {
			out[l] = struct{}{}
		}
	}
	return out
}

// reconSameSet reports whether two label sets carry the same names —
// the mirror's equality, nil and empty alike.
func reconSameSet(a, c labelstate.Set) bool {
	if len(a) != len(c) {
		return false
	}
	for l := range a {
		if !c.Has(l) {
			return false
		}
	}
	return true
}

// reconSetDiff names the queue-label movement from the live set to
// the target set, in StateLabels order — deterministic, so a retry
// after a partial failure replays the same plan.
func reconSetDiff(from, to labelstate.Set) (adds, removes []string) {
	for _, l := range labelstate.StateLabels {
		switch {
		case to.Has(l) && !from.Has(l):
			adds = append(adds, string(l))
		case !to.Has(l) && from.Has(l):
			removes = append(removes, string(l))
		}
	}
	return adds, removes
}

// reconMirrorTarget resolves the mirror input for one open pull
// request: the recorded machine verdict of every open issue its body
// closes. One such issue decides; two recording different final sets
// is an anomaly the robot refuses to guess its way out of — the
// mirror reports not-known and hands the dispute note back to the
// caller, which emits the WARNING only past its label-free skip, on
// a row the pass actually looked at. A pull request whose citations
// resolve to nothing mirrorable — nothing cited, or every citation
// closed or beyond this pass's reach — reports not-known and keeps
// the ladder.
func reconMirrorTarget(repo string, number int, body string, issueFinal map[int]labelstate.Set) (labelstate.Set, bool, string) {
	var (
		target labelstate.Set
		detail []string
		seen   = make(map[int]bool)
	)
	for _, m := range closesIssueRe.FindAllStringSubmatch(body, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil || seen[n] {
			continue
		}
		seen[n] = true
		set, ok := issueFinal[n]
		if !ok {
			continue
		}
		names := strings.Join(set.Names(), ", ")
		if names == "" {
			names = "(none)"
		}
		detail = append(detail, fmt.Sprintf("#%d: %s", n, names))
		if target != nil && !reconSameSet(target, set) {
			return nil, false, fmt.Sprintf("queue: label reconcile: %s#%d: WARNING linked issues disagree on the target labels (%s) — the mirror is skipped this pass\n", repo, number, strings.Join(detail, ", "))
		}
		target = set
	}
	return target, target != nil, ""
}

// reconMirrorApply moves one open pull request's queue labels onto
// the recorded issue set — the write half of the mirror. The listing
// can lag the live labels (a concurrent pass may have moved them), so
// the apply resolves once more against a fresh read before writing,
// the same guard the machine's own repairs use. Non-queue labels pass
// through untouched, and a pull request already at its issue's set is
// left completely alone. The machine adds at most one label, but the
// mirror must reach full equality: one relabel call carries the
// removals and the first addition, and a further addition rides its
// own call — a partial pass self-corrects on the next one.
func reconMirrorApply(e *Env, repo string, number int, listed labelstate.Set, target labelstate.Set, b *strings.Builder) (repaired, stop bool) {
	own := reconStateOnly(listed)
	if reconSameSet(own, target) {
		return false, false
	}
	present, ok := issueLabels(e, repo, strconv.Itoa(number))
	if !ok {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING labels are unreadable — the pass continues\n", repo, number))
		return false, false
	}
	fresh := reconStateOnly(labelstate.SetOf(labelNames(present)))
	if reconSameSet(fresh, target) {
		return false, false
	}
	adds, removes := reconSetDiff(fresh, target)
	before := strings.Join(fresh.Names(), ", ")
	after := strings.Join(target.Names(), ", ")
	if before == "" {
		before = "(none)"
	}
	if after == "" {
		after = "(none)"
	}
	add := ""
	if len(adds) > 0 {
		add, adds = adds[0], adds[1:]
	}
	err := RelabelIssue(e, repo, strconv.Itoa(number), add, removes...)
	if err != nil && reconRateLimited(err) {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel rate limited — stopping the pass, resuming on the next one\n", repo, number))
		return false, true
	}
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel failed — the pass continues (%v)\n", repo, number, err))
		return false, false
	}
	repaired = true
	for _, a := range adds {
		err = RelabelIssue(e, repo, strconv.Itoa(number), a)
		if err != nil && reconRateLimited(err) {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel rate limited — stopping the pass, resuming on the next one\n", repo, number))
			return repaired, true
		}
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel failed — the pass continues (%v)\n", repo, number, err))
			return repaired, false
		}
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: %s -> %s (mirror)\n", repo, number, before, after))
	return repaired, false
}

// reconOpenBlocker computes the machine's blocked evidence: a cited
// blocker that is open keeps the hold, and so does one whose state
// could not be resolved at all — the missing answer reads as the same
// fail-closed "" blockerIssueStates returns, and open is the safe side
// of an unfinished blocker.
func reconOpenBlocker(e *Env, repo string, cites []int) (bool, error) {
	if len(cites) == 0 {
		return false, nil
	}
	states, err := blockerIssueStates(e, repo, cites)
	if err != nil {
		return false, err
	}
	for _, n := range cites {
		if !blockerIssueResolved(states[n]) {
			return true, nil
		}
	}
	return false, nil
}

// reconSubIssue is one row of the sub_issues listing: the child's
// number and the state GitHub reports it in.
type reconSubIssue struct {
	Number int    `json:"number"`
	State  string `json:"state"`
}

// reconSubIssues reads a parent's real sub-issue links — the same REST
// listing respondFlip flips the body checkboxes with — and reports every
// direct child. Body text never counts: `blocked by #N`-style mentions
// are not links, and the sub_issues listing is the sole truth source for
// the #922 parent evidence. The listing pages at a hundred children, so
// the reads walk page numbers until a short page closes the walk — a
// single hundred-row page is a mid-listing page, not the end.
func reconSubIssues(e *Env, repo string, number int) ([]reconSubIssue, error) {
	var subs []reconSubIssue
	for page := 1; ; page++ {
		out, err := GhApp(e, "api", fmt.Sprintf("repos/%s/issues/%d/sub_issues?per_page=100&page=%d", repo, number, page))
		if err != nil {
			return nil, err
		}
		var rows []reconSubIssue
		if out := strings.TrimSpace(out); out != "" {
			if err := json.Unmarshal([]byte(out), &rows); err != nil {
				return nil, fmt.Errorf("could not parse the sub-issue listing: %w", err)
			}
		}
		subs = append(subs, rows...)
		if len(rows) < 100 {
			break
		}
	}
	return subs, nil
}

// reconComment is one row of an issue-comment listing; only the body
// matters — the sentinel scan runs on bodies alone.
type reconComment struct {
	Body string `json:"body"`
}

// reconCompletedComment posts the one explanatory comment of a
// completion episode (#922): a "Queue drainer" opener naming the
// finished sub-issues that earned the mint. The sentinel line inside
// names the exact closed set, so an existing comment naming that same
// set keeps the pass silent while a changed set reads as a new episode
// and posts anew. The comment serves the labels, never the reverse: a
// failed read or post logs a warning and leaves the applied agent-done
// standing.
func reconCompletedComment(e *Env, repo string, number int, closed []int, b *strings.Builder) {
	if len(closed) == 0 {
		return
	}
	// The listing pages at a hundred comments, oldest first — a parent
	// past its first episode keeps the ledger of its own completion
	// comment, and a read that stops at page 1 cannot see it, so every
	// pass re-posts. The check walks until the matching sentinel shows
	// up or a short page closes the walk.
	sentinel := fmt.Sprintf("<!-- queue-drainer:subissues-done %s -->", reconSubIssueKey(closed))
	for page := 1; ; page++ {
		out, err := ghFatal(e, "api", fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100&page=%d", repo, number, page), "--jq", ".")
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING completion-comment check failed — the comment is skipped this pass (%v)\n", repo, number, err))
			return
		}
		var comments []reconComment
		if out := strings.TrimSpace(out); out != "" {
			if err := json.Unmarshal([]byte(out), &comments); err != nil {
				b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING completion comment list is unreadable — the comment is skipped this pass (%v)\n", repo, number, err))
				return
			}
		}
		for _, c := range comments {
			if strings.Contains(c.Body, sentinel) {
				return
			}
		}
		if len(comments) < 100 {
			break
		}
	}
	names := make([]string, 0, len(closed))
	for _, n := range closed {
		names = append(names, fmt.Sprintf("#%d", n))
	}
	body := fmt.Sprintf("Queue drainer: this parent's sub-issues %s are closed, so the parent is marked agent-done. Reopening or adding a child hands it back.\n\n%s",
		strings.Join(names, ", "), sentinel)
	if _, err := ghFatal(e, "issue", "comment", strconv.Itoa(number), "--repo", repo, "--body", body); err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING completion comment failed — the labels stand, the pass continues (%v)\n", repo, number, err))
		return
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: completion comment naming the finished sub-issues posted\n", repo, number))
}

// reconCompletedEpisode runs the #922 episode check for a quiet parent:
// an open parent whose verdict was a no-op has rested at a standing
// agent-done, and children can still have changed under it — one
// closed, or arrived already closed, without a demotion in between.
// The gate is the mint lane's own (at least one direct sub-issue, none
// open), so childless rows, open children, closed rows and working
// rows keep the no-comment economics of a quiet pass; the check itself
// recognizes the standing set and only speaks on a newly completed
// one.
func reconCompletedEpisode(e *Env, repo string, number int, ev labelstate.Evidence, closed []int, b *strings.Builder) {
	if !ev.HasChildren || ev.OpenChildren != 0 {
		return
	}
	reconCompletedComment(e, repo, number, closed, b)
}

// reconSubIssueKey renders a sub-issue set as its completion-comment
// signature: the numbers ascending, comma-joined. Sentinels match when,
// and only when, the two sets are equal.
func reconSubIssueKey(closed []int) string {
	nums := append([]int(nil), closed...)
	sort.Ints(nums)
	parts := make([]string, 0, len(nums))
	for _, n := range nums {
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, ",")
}

// reconState folds gh's state spelling onto the machine's two States;
// real gh exports OPEN/CLOSED and reports a MERGED pull request as
// landed code, closed. Anything unresolvable runs the open rules —
// Resolve's documented fallback.
func reconState(raw string) labelstate.State {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "CLOSED", "MERGED":
		return labelstate.StateClosed
	default:
		return labelstate.StateOpen
	}
}

// reconRateLimited reports whether a failed gh call hit the rate
// limits — gh's own message spelling (missing permissions answer the
// same 403 code but phrase themselves differently). A rate-limited
// pass stops cleanly: retrying the listing or the relabel inside the
// same pass would only deepen the throttle.
func reconRateLimited(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "rate limit")
}

func reconNames(labels []ghLabel) []string {
	names := make([]string, 0, len(labels))
	for _, l := range labels {
		names = append(names, l.Name)
	}
	return names
}

func labelNames(present map[string]bool) []string {
	names := make([]string, 0, len(present))
	for name := range present {
		names = append(names, name)
	}
	return names
}
