package queue

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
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
	// #1106 tracker-parent index, computed from the in-hand listing
	// before the walk: the issue numbers whose raw labels carry the
	// tracker mark — the only parents a gate's body citations may
	// name, and the only ones the attach lane below looks for.
	tracked := make(map[int]bool, len(issues))
	for _, is := range issues {
		if slices.Contains(reconNames(is.Labels), string(labelstate.LabelTracker)) {
			tracked[is.Number] = true
		}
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
		// #1106 attach lane: the gate's parent edge is materialized
		// before the machine's own skip — the skip fires on the
		// gate's SetOf view, where the gate is invisible, so a
		// gate-only row would otherwise never be visited at all.
		if slices.Contains(reconNames(row.Labels), string(labelstate.LabelHumanVerification)) {
			if reconGateAttach(e, repo, row, tracked, &b) {
				walkStopped = true
				break
			}
			// #1107 lifecycle lane: an open gate is wholly the gate
			// machine's subject — the walk records the gate invisible
			// to the mirror and arbitrates its phase here, and no
			// ordinary repair runs after. A closed or merged gate
			// keeps the exact #1106 flow below: strip and provenance.
			if reconState(row.State) == labelstate.StateOpen {
				issueFinal[row.Number] = labelstate.Set{}
				if reconGateLifecycle(e, repo, row, &b) {
					walkStopped = true
					break
				}
				continue
			}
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
	// #1106 gate fast-path, kept for the gate it was written for: a
	// closed or merged gate keeps its provenance lane — the machine's
	// ladder never sees the gate — SetOf drops it — so its verdict is
	// made here, keyed on the raw listing names. A gate outranks the
	// queue labels riding beside it as a triage slip, and the repair is
	// one strip of the machine's own labels through a fresh read, the
	// gate kept exactly as observed. Nothing runs after it for a gate
	// row: no parent reopen, no blocker lookup, no sub-issue evidence,
	// no mint. An open gate never reaches here at all — the walk's
	// #1107 lifecycle lane arbitrates it before the repair is asked.
	if slices.Contains(reconNames(row.Labels), string(labelstate.LabelHumanVerification)) {
		return reconGateStrip(e, repo, row, b)
	}
	state := reconState(row.State)
	ev := labelstate.Evidence{}
	closed := []int(nil)
	// #1040 reopen lane: a parent the machine closed with agent-done
	// as its provenance whose child came back — a reopened one, or a
	// new one linked after the close — hands the parent back to its
	// children. The gate is the closed strip's own provenance mark
	// (the closed lane keeps agent-done and nothing else), so a
	// parent closed by an ordinary merge stays closed. After a
	// reopen the row is open in every way but row.State, and the
	// open lanes below take over: parent evidence, tracker, the lot.
	if state == labelstate.StateClosed && row.isIssue && listed.Has(labelstate.LabelAgentDone) {
		subs, err := reconSubIssues(e, repo, row.Number)
		if err != nil {
			if reconRateLimited(err) {
				b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue listing rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
				return false, true, nil
			}
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue lookup failed on the closed parent — labels untouched, the pass continues (%v)\n", repo, row.Number, err))
			return false, false, nil
		}
		for _, sub := range subs {
			if sub.State != "closed" {
				if _, err := ghFatal(e, "issue", "reopen", strconv.Itoa(row.Number), "--repo", repo); err != nil {
					b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING parent reopen failed — the parent stays closed, the pass continues (%v)\n", repo, row.Number, err))
					return false, false, nil
				}
				b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: parent reopened — a sub-issue came back after the completion close\n", repo, row.Number))
				state = labelstate.StateOpen
				break
			}
		}
	}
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
				// #1108: an open gate is the human's work, not the
				// agent's — it never holds the tracker lane open;
				// it rides the gate evidence and holds the mint's
				// close instead.
				if reconSubGate(sub) {
					ev.OpenGates++
					continue
				}
				ev.OpenChildren++
				continue
			}
			closed = append(closed, sub.Number)
		}
	}
	// #1040 acceptance gate: the completion speech speaks only through
	// Resolve's mint arm (an open parent whose every direct sub-issue
	// link reports closed, no live claim — the working arm outranks the
	// mint), so the same condition gates the body read and the flip: a
	// working row keeps its claim — its boxes are nobody's to flip
	// yet — and the gate opens on a later, rested pass.
	mintLane := state != labelstate.StateClosed && ev.HasChildren && ev.OpenChildren == 0 && !listed.Has(labelstate.LabelAgentWorking)
	acNotes := []reconACNote(nil)
	if mintLane {
		var ok bool
		acNotes, ok = reconParentAcceptance(e, repo, row.Number, closed, b)
		if !ok {
			return false, false, nil
		}
		ev.ACBlocked = len(acNotes) > 0
	}
	target := labelstate.Resolve(state, listed, ev)
	if len(target.Add) == 0 && len(target.Remove) == 0 {
		reconCompletedEpisode(e, repo, row.Number, ev, mintLane, closed, parked[row.Number], acNotes, b)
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
	// #1040: the speech rides only where the gate actually spoke — a
	// claim that lands between the listing and the fresh label read
	// must not close an ungated parent; the next pass's listing opens
	// the lane and the standing done mark waits one pass.
	mintGateFresh := mintLane && !presentSet.Has(labelstate.LabelAgentWorking)
	target = labelstate.Resolve(state, presentSet, ev)
	if len(target.Add) == 0 && len(target.Remove) == 0 {
		reconCompletedEpisode(e, repo, row.Number, ev, mintGateFresh, closed, parked[row.Number], acNotes, b)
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
	err := RelabelIssueAdds(e, repo, strconv.Itoa(row.Number), target.Add.Names(), target.Remove.Names()...)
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
	if mintGateFresh {
		// #1040: the verdict rode the completion lane — the mint, the
		// park pair or the hold's release. The speech runs through the
		// episode helper: the parked gate gets the idempotent blocker
		// comment, a clean gate gets the completion comment and the
		// close behind it, so the parent can never close without its
		// story, and a failed close retries on the next pass's quiet
		// episode.
		reconCompletedEpisode(e, repo, row.Number, ev, mintGateFresh, closed, parked[row.Number], acNotes, b)
	}
	return true, false, reconStateOnly(labelstate.SetOf(after))
}

// reconGateStrip applies the #1106 gate verdict to a gate row the
// listing shows beside machine labels: a fresh read picks the slip up
// as the listing can lag, every machine label the fresh read reports —
// the six plus #1039's tracker, exactly the SetOf view — is removed,
// and the gate rides on untouched. The machine strips nothing of
// triage's on a gate row: it never mints, moves or removes the gate,
// and every non-machine label passes through the same way — the
// removal list is the fresh machine view alone. The returned set is
// the SetOf view of the result — empty by construction, the gate
// invisible to it — and nil means the fresh read failed and the
// mirror must not trust the row.
func reconGateStrip(e *Env, repo string, row reconObject, b *strings.Builder) (repaired, stop bool, final labelstate.Set) {
	present, ok := issueLabels(e, repo, strconv.Itoa(row.Number))
	if !ok {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING labels are unreadable — the pass continues\n", repo, row.Number))
		return false, false, nil
	}
	live := labelstate.SetOf(labelNames(present))
	before := labelNames(present)
	sort.Strings(before)
	after := make([]string, 0, len(before))
	var removes []string
	for _, name := range before {
		if live.Has(labelstate.Label(name)) {
			removes = append(removes, name)
			continue
		}
		after = append(after, name)
	}
	if len(removes) == 0 {
		// Nothing of the machine's rides beside the gate — the
		// listing lagged on a slip another pass already fixed. No
		// write, and the row stays a gate-only one.
		return false, false, labelstate.Set{}
	}
	err := RelabelIssueAdds(e, repo, strconv.Itoa(row.Number), nil, removes...)
	if err != nil && reconRateLimited(err) {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
		return false, true, nil
	}
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel failed — the pass continues (%v)\n", repo, row.Number, err))
		return false, false, nil
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: %s -> %s (gate)\n",
		repo, row.Number, strings.Join(before, ", "), strings.Join(after, ", ")))
	// The gate's correction line stands beside the #1039 tracker one:
	// the strip is not a dispute the machine arbitrated — it is the
	// queue labels never having belonged on a gate.
	b.WriteString(fmt.Sprintf("queue: label reconcile: gate: %s removed on %s#%d\n",
		strings.Join(removes, ", "), repo, row.Number))
	return true, false, labelstate.Set{}
}

// gateParentRe finds the exact paren references the split prompt's
// prose writes a gate's parent with — `(#42)` — in body order. The
// convention is the prompt template's own (#1080's wording, mirrored
// in prompt_test): #42's blocker citations are not paren refs.
var gateParentRe = regexp.MustCompile(`\(#([0-9]+)\)`)

// reconGateAttach materializes a gate row's parent edge: the first
// tracker-labeled parent among the body's `(#N)` citations becomes the
// gate's real sub-issue parent, through the same two REST calls the
// triage split rides — the gate's id read, then the parent's
// sub_issues attach. The parent's listing answers first, so an
// existing link stays silent (the pass re-runs every drain), a failed
// lookup or attach warns and the walk continues, and a rate limit
// stops the pass — reported to the caller as the stop flag. A gate
// with no tracker-labeled citation is nobody's subject to correct:
// the pass says nothing, never minting a parent from prose.
func reconGateAttach(e *Env, repo string, row reconObject, tracked map[int]bool, b *strings.Builder) bool {
	if len(tracked) == 0 {
		return false
	}
	parent := 0
	for _, m := range gateParentRe.FindAllStringSubmatch(row.Body, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && tracked[n] {
			parent = n
			break
		}
	}
	if parent == 0 {
		return false
	}
	subs, err := reconSubIssues(e, repo, parent)
	if err != nil {
		if reconRateLimited(err) {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue listing rate limited — stopping the pass, resuming on the next one\n", repo, parent))
			return true
		}
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue lookup failed on the gate's parent — attach skipped, the pass continues (%v)\n", repo, row.Number, err))
		return false
	}
	for _, sub := range subs {
		if sub.Number == row.Number {
			return false
		}
	}
	id, err := GhApp(e, "api", "repos/"+repo+"/issues/"+strconv.Itoa(row.Number), "--jq", ".id")
	if err != nil {
		if reconRateLimited(err) {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue attach rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
			return true
		}
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue attach failed — the pass continues (%v)\n", repo, row.Number, err))
		return false
	}
	if _, err := GhApp(e, "api", fmt.Sprintf("repos/%s/issues/%d/sub_issues", repo, parent),
		"-F", "sub_issue_id="+strings.TrimSpace(id)); err != nil {
		if reconRateLimited(err) {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue attach rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
			return true
		}
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING sub-issue attach failed — the pass continues (%v)\n", repo, row.Number, err))
		return false
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: gate: #%d attached to #%d (verification gate)\n",
		row.Number, parent))
	return false
}

// reconGateLifecycle applies the #1107 gate machine to one OPEN gate
// row. #1106 parked the marker; #1107 gives it a lifecycle. The body's
// blocked-by citations resolve against the repository — a number that
// resolves to nothing counts open, fail closed, and an unreadable scan
// parks the gate's actions for this pass — and the checklist section's
// Outcome slot reports a recorded verification, spent the moment its
// winning line carries the consumption token. labelstate.ResolveGate
// arbitrates: a blocked phase strips every queue label a slip left
// riding beside the gate — in the machine's view a gate carries none
// (#1106's rule) — while a needs-human phase holds needs-human and
// nothing else and renders the verification checklist the first time
// the body lacks it. A recorded, unspent FAILED verification sends the
// cited closed work back — reopen, reset to triage; a merged pull
// request is landed code, never a reopen target — and marks the slot
// spent so the same failure never reopens twice. The live checklist is
// never rewritten on any of it, the gate never holds a drainable label
// at any phase, and nothing here ever opens, closes or relabels the
// gate itself as queue work. Returns true when a rate limit stopped
// the pass; the walk resumes on the next one.
func reconGateLifecycle(e *Env, repo string, row reconObject, b *strings.Builder) bool {
	numbers := ParseBlockedBy(row.Body)
	var blockers []labelstate.GateBlocker
	if len(numbers) > 0 {
		states, err := blockerIssueStates(e, repo, numbers)
		if err != nil {
			if reconRateLimited(err) {
				b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING blocker state scan rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
				return true
			}
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING blocker states unreadable — the gate's actions are parked this pass (%v)\n", repo, row.Number, err))
			return false
		}
		blockers = make([]labelstate.GateBlocker, len(numbers))
		for i, n := range numbers {
			blockers[i] = gateBlocker(n, states[n])
		}
	}
	verdict, consumed := gateOutcome(row.Body)
	target := labelstate.ResolveGate(labelstate.GateEvidence{
		Blockers:   blockers,
		NeedsHuman: labelstate.SetOf(reconNames(row.Labels)).Has(labelstate.LabelNeedsHuman),
		Checklist:  gateChecklistHas(row.Body),
		Failed:     verdict == "FAILED" && !consumed,
	})
	// The unwired no-op: nothing cited, no needs-human in view, no
	// checklist, no failure — a gate just marked, zero calls, zero
	// speech. Anything the listing says rides on a slip, the strip
	// below still runs, as #1106's pass would.
	if target.Phase == labelstate.GateBlocked && len(target.ReopenWork) == 0 &&
		len(labelstate.SetOf(reconNames(row.Labels))) == 0 {
		return false
	}
	if target.Phase == labelstate.GateNeedsHuman {
		if stop := reconGateRelabel(e, repo, row, labelstate.SetOf([]string{string(labelstate.LabelNeedsHuman)}), b); stop {
			return true
		}
		// The checklist rides a fresh read, exactly like the #633
		// flip: the listing lags behind the human's own edits, and
		// the render must never clobber them — presence is
		// re-checked on the body as it stands, and the section is
		// spliced onto that body, not the stale one. The items are
		// still the scan-time citations with their resolved states;
		// a citation set edited mid-pass waits for a pass that reads
		// it whole.
		if fresh, ok := reconGateFreshBody(e, repo, row.Number, b); ok {
			if !gateChecklistHas(fresh) {
				items := make([]gateCheckItem, len(blockers))
				for i, bl := range blockers {
					items[i] = gateCheckItem{Number: bl.Number, Open: bl.Open, Merged: bl.Landed && !bl.Reopenable}
				}
				if reconGateSaveBody(e, repo, row.Number, strings.TrimRight(fresh, "\n")+"\n\n"+gateChecklistRender(items), b) {
					b.WriteString(fmt.Sprintf("queue: label reconcile: gate: verification checklist rendered on %s#%d\n", repo, row.Number))
				}
			}
		}
		return false
	}
	if stop := reconGateReopen(e, repo, row, target.ReopenWork, b); stop {
		return true
	}
	return reconGateRelabel(e, repo, row, labelstate.Set{}, b)
}

// gateBlocker classifies one cited blocker's resolved state for the gate
// machine: CLOSED is completed work a failed verification may reopen;
// MERGED is landed code, never a reopen target; OPEN — and a number
// that resolved to nothing at all — stands in flight, and the gate
// fails closed behind it.
func gateBlocker(number int, state string) labelstate.GateBlocker {
	switch state {
	case "CLOSED":
		return labelstate.GateBlocker{Number: number, Landed: true, Reopenable: true}
	case "MERGED":
		return labelstate.GateBlocker{Number: number, Landed: true}
	default:
		return labelstate.GateBlocker{Number: number, Open: true}
	}
}

// reconGateRelabel moves a gate from whatever the fresh read reports to
// exactly the target set of the six plus #1039's tracker — the
// reconGateStrip discipline with the verdict's target in place of the
// empty one: one fresh read, one relabel, nothing outside the SetOf
// view touched, no write and no speech when the gate already matches.
// True means a rate limit stopped the pass.
func reconGateRelabel(e *Env, repo string, row reconObject, target labelstate.Set, b *strings.Builder) bool {
	present, ok := issueLabels(e, repo, strconv.Itoa(row.Number))
	if !ok {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING labels are unreadable — the pass continues\n", repo, row.Number))
		return false
	}
	before := labelNames(present)
	sort.Strings(before)
	live := labelstate.SetOf(before)
	var removes, adds []string
	for _, name := range before {
		l := labelstate.Label(name)
		if (labelstate.IsStateLabel(l) || l == labelstate.LabelTracker) && !target.Has(l) {
			removes = append(removes, name)
		}
	}
	for _, l := range labelstate.StateLabels {
		if target.Has(l) && !live.Has(l) {
			adds = append(adds, string(l))
		}
	}
	if len(removes) == 0 && len(adds) == 0 {
		return false
	}
	err := RelabelIssueAdds(e, repo, strconv.Itoa(row.Number), adds, removes...)
	if err != nil && reconRateLimited(err) {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel rate limited — stopping the pass, resuming on the next one\n", repo, row.Number))
		return true
	}
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel failed — the pass continues (%v)\n", repo, row.Number, err))
		return false
	}
	after := make([]string, 0, len(before)+len(adds))
	for _, name := range before {
		l := labelstate.Label(name)
		if (labelstate.IsStateLabel(l) || l == labelstate.LabelTracker) && !target.Has(l) {
			continue
		}
		after = append(after, name)
	}
	after = append(after, adds...)
	sort.Strings(after)
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: %s -> %s (gate)\n",
		repo, row.Number, strings.Join(before, ", "), strings.Join(after, ", ")))
	if len(removes) > 0 {
		// The gate's correction line stands beside the #1039 tracker
		// one: the strip is not a dispute the machine arbitrated —
		// it is the queue labels never having belonged on a gate.
		b.WriteString(fmt.Sprintf("queue: label reconcile: gate: %s removed on %s#%d\n",
			strings.Join(removes, ", "), repo, row.Number))
	}
	return false
}

// reconGateReopen acts on a recorded, unspent FAILED verification: each
// reopenable citation goes back — the issue is reopened and reset to
// triage for a fresh machine run, exactly the closed-lane reopen — and
// the Outcome slot gains the consumption token naming what was actually
// sent back, so this failure is spent and a later pass reads it so. A
// citation whose reopen or relabel fails is only warned about; if
// nothing was sent back at all the slot stays unspent, and the next
// pass retries the lane it never completed. The live checklist itself
// is never touched.
func reconGateReopen(e *Env, repo string, row reconObject, reopen []int, b *strings.Builder) bool {
	if len(reopen) == 0 {
		return false
	}
	// The send-back rides the fresh body first, the same rule the
	// checklist's render keeps: the Outcome slot is the machine's
	// act-on trigger, and it must be current — a failure the human
	// resolved, re-marked or already saw spent between the listing
	// and this read is not acted on. The verdict failing this
	// re-check parks the whole lane; the next pass re-arbitrates
	// from a listing that saw the new slot itself.
	fresh, ok := reconGateFreshBody(e, repo, row.Number, b)
	if !ok {
		return false
	}
	if fv, fconsumed := gateOutcome(fresh); fv != "FAILED" || fconsumed {
		return false
	}
	var sent []int
	for _, n := range reopen {
		if _, err := ghFatal(e, "issue", "reopen", strconv.Itoa(n), "--repo", repo); err != nil {
			if reconRateLimited(err) {
				b.WriteString(fmt.Sprintf("queue: label reconcile: gate: WARNING reopen rate limited on #%d — stopping the pass, resuming on the next one\n", n))
				return true
			}
			b.WriteString(fmt.Sprintf("queue: label reconcile: gate: WARNING reopen failed on #%d — the pass continues (%v)\n", n, err))
			continue
		}
		if err := RelabelIssueAdds(e, repo, strconv.Itoa(n), []string{e.Labels.Triage}); err != nil {
			if reconRateLimited(err) {
				b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel rate limited — stopping the pass, resuming on the next one\n", repo, n))
				return true
			}
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING relabel failed — the pass continues (%v)\n", repo, n, err))
		}
		sent = append(sent, n)
		b.WriteString(fmt.Sprintf("queue: label reconcile: gate: verification failed on %s#%d — reopened #%d and reset to %s\n",
			repo, row.Number, n, e.Labels.Triage))
	}
	if len(sent) == 0 {
		return false
	}
	body := gateOutcomeConsume(fresh, sent)
	if body == fresh {
		return false
	}
	if reconGateSaveBody(e, repo, row.Number, body, b) {
		b.WriteString(fmt.Sprintf("queue: label reconcile: gate: %s#%d: failure consumed — sent %s back, the Outcome slot is marked spent\n",
			repo, row.Number, gateNumberList(sent)))
	}
	return false
}

// reconGateFreshBody reads one gate body exactly as gh serves it now,
// the reconParentAcceptance shape: a listing row's body can lag behind
// the human's own edits by whole passes, and every gate body edit —
// the checklist's render, the failure's consumption — must splice onto
// the body as it stands. False means the read failed and the edit is
// parked this pass.
func reconGateFreshBody(e *Env, repo string, number int, b *strings.Builder) (string, bool) {
	out, err := ghFatal(e, "issue", "view", strconv.Itoa(number), "--repo", repo, "--json", "body")
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING gate body lookup failed — the body edit is parked this pass (%v)\n", repo, number, err))
		return "", false
	}
	var spec struct {
		Body string `json:"body"`
	}
	if uerr := json.Unmarshal([]byte(out), &spec); uerr != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING gate body is unreadable — the body edit is parked this pass (%v)\n", repo, number, uerr))
		return "", false
	}
	return spec.Body, true
}

// reconGateSaveBody stages one gate body edit through a temp file and
// lands it in exactly one edit call, the reconSaveFlip discipline (#633).
// False means the edit is parked this pass and the failure is logged.
func reconGateSaveBody(e *Env, repo string, number int, body string, b *strings.Builder) bool {
	tmp, err := os.CreateTemp("", "factory-gate-body-*.md")
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING could not stage the gate body edit — the edit is parked this pass\n", repo, number))
		return false
	}
	bodyPath := tmp.Name()
	_, werr := tmp.WriteString(body)
	if cerr := tmp.Close(); cerr != nil && werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(bodyPath)
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING could not stage the gate body edit — the edit is parked this pass\n", repo, number))
		return false
	}
	if _, err := ghFatal(e, "issue", "edit", strconv.Itoa(number), "--repo", repo, "--body-file", bodyPath); err != nil {
		os.Remove(bodyPath)
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING gate body edit failed — the body stays as it stands this pass (%v)\n", repo, number, err))
		return false
	}
	os.Remove(bodyPath)
	return true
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

// reconSubGate reports whether the row is an open #1106
// human-verification gate: the row's listing labels carry the
// `human-verification` marker the gate attach stamps, and the row is
// not closed. A closed row is never a gate here — a closed gate folds
// into the parent's closed set like any other closed child, and the
// #1107 machine handles the gate's own lifecycle beside the parent,
// not through this evidence. An open row without the marker stays an
// open child: a row the listing left unlabeled blocks the parent's
// tracker lane instead of unlocking the close — the fail-safe read.
func reconSubGate(sub reconSubIssue) bool {
	if sub.State == "closed" {
		return false
	}
	for _, name := range reconNames(sub.Labels) {
		if name == string(labelstate.LabelHumanVerification) {
			return true
		}
	}
	return false
}

// reconCompletedComment posts the one explanatory comment of a
// completion episode (#922): a "Queue drainer" opener naming the
// finished sub-issues that earned the mint. The sentinel line inside
// names the exact closed set, so an existing comment naming that same
// set keeps the pass silent while a changed set reads as a new episode
// and posts anew. The bool is #1040's close gate: false — the comment
// could not be confirmed present, or could not be posted — and the
// close behind it is skipped this pass, the parent closing only with
// its story told, never commentless. The comment serves the labels,
// never the reverse: a failed read or post logs a warning and leaves
// the applied agent-done standing.
func reconCompletedComment(e *Env, repo string, number int, closed []int, b *strings.Builder) bool {
	if len(closed) == 0 {
		return true
	}
	sentinel := fmt.Sprintf("<!-- queue-drainer:subissues-done %s -->", reconSubIssueKey(closed))
	spoken, ok := reconSentinelPosted(e, repo, number, sentinel, b)
	if !ok {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING completion-comment check failed — the close is skipped this pass\n", repo, number))
		return false
	}
	if spoken {
		return true
	}
	names := make([]string, 0, len(closed))
	for _, n := range closed {
		names = append(names, fmt.Sprintf("#%d", n))
	}
	body := fmt.Sprintf("Queue drainer: this parent's sub-issues %s are closed, so the parent is marked agent-done. Reopening or adding a child hands it back.\n\n%s",
		strings.Join(names, ", "), sentinel)
	if _, err := ghFatal(e, "issue", "comment", strconv.Itoa(number), "--repo", repo, "--body", body); err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING completion comment failed — the labels stand, the close is skipped this pass (%v)\n", repo, number, err))
		return false
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: completion comment naming the finished sub-issues posted\n", repo, number))
	return true
}

// reconSentinelPosted walks an issue's comment pages for one
// queue-drainer sentinel, reporting (posted, ok): ok false means the
// walk failed — the caller skips its comment this pass rather than
// duplicate a story it cannot see. The listing pages at a hundred
// comments, oldest first — a parent past its first episode keeps the
// ledger of its own comments, and a read that stops at page 1 cannot
// see it, so the walk runs until the sentinel shows up or a short
// page closes it.
func reconSentinelPosted(e *Env, repo string, number int, sentinel string, b *strings.Builder) (bool, bool) {
	for page := 1; ; page++ {
		out, err := ghFatal(e, "api", fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100&page=%d", repo, number, page), "--jq", ".")
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING comment check failed — the comment is skipped this pass (%v)\n", repo, number, err))
			return false, false
		}
		var comments []reconComment
		if trimmed := strings.TrimSpace(out); trimmed != "" {
			if jerr := json.Unmarshal([]byte(trimmed), &comments); jerr != nil {
				b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING comment list is unreadable — the comment is skipped this pass (%v)\n", repo, number, jerr))
				return false, false
			}
		}
		for _, c := range comments {
			if strings.Contains(c.Body, sentinel) {
				return true, true
			}
		}
		if len(comments) < 100 {
			return false, true
		}
	}
}

// reconCompletedEpisode is the completion lane's single speech, run
// from both of its entries — the fresh-label hook of a relabeled pass
// and the no-change exits of every pass after it, which is how a close
// that failed once still lands. The gate is passed in, the mint lane
// widened by the fresh-label re-read on relabel paths (#1040: a claim
// landing between the listing and the fresh label read must never
// close an ungated parent), so working rows, childless rows and rows
// with open children keep the silence of a quiet pass. Behind the gate
// the speech decides on the criterion notes alone: blocked criteria
// post the park comment and nothing closes; a clean parent posts the
// completion comment and — unless a #929 review parks it open, its
// closing pull request doing the closing — closes the parent as
// completed behind that comment. Every rerun is idempotent on the
// comment sentinels: one speech per episode shape.
func reconCompletedEpisode(e *Env, repo string, number int, ev labelstate.Evidence, gate bool, closed []int, parked bool, acNotes []reconACNote, b *strings.Builder) {
	if !gate {
		return
	}
	if len(acNotes) > 0 {
		reconParentParkedComment(e, repo, number, acNotes, b)
		return
	}
	// #1108: an open human-verification gate holds the close. The
	// mapped box may already read checked — the flip ran while the
	// gate was closed once — but a reopened or never-closed gate keeps
	// the parent open: the close resumes only when the gate row
	// reports closed and the box speaks for real evidence again.
	if ev.OpenGates > 0 {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: %d open human-verification gate(s) hold the close — the parent stays open until the gate closes\n", repo, number, ev.OpenGates))
		return
	}
	if !reconCompletedComment(e, repo, number, closed, b) {
		return
	}
	if parked {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: parked review — the open pull request that closes this issue does the closing\n", repo, number))
		return
	}
	reconParentClose(e, repo, number, b)
}

// reconACNote is one #1040 blocker: an acceptance criterion the pass
// could not confirm done, quoted whole — the box line joined with its
// wrapped continuation lines into one text — beside the reason it
// holds the close open. The criterion is named, never guessed at.
type reconACNote struct {
	Line string
	Why  string
}

// reconParentAcceptance is #1040's gatekeeper for the completion lane:
// one read of the parent's body, a flip of every mapped box whose
// sub-issues all report closed — the same grammar and byte-splice the
// #633 flip keeps, a checked box a no-op — then a classification of
// what still stands between the parent and its close. The body edit is
// staged through a temp file exactly like the flip's, and its failure
// parks instead of half-flipping: the boxes stay unchecked in the
// unchanged body, and they join the note list as blockers, retried on
// a later pass. The bool reports the evidence read: false means the
// pass could not see the body at all and no verdict rode on it.
func reconParentAcceptance(e *Env, repo string, number int, closed []int, b *strings.Builder) ([]reconACNote, bool) {
	out, err := ghFatal(e, "issue", "view", strconv.Itoa(number), "--repo", repo, "--json", "body")
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING parent body lookup failed — the verdict is skipped this pass (%v)\n", repo, number, err))
		return nil, false
	}
	var spec struct {
		Body string `json:"body"`
	}
	if uerr := json.Unmarshal([]byte(out), &spec); uerr != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING parent body is unreadable — the verdict is skipped this pass (%v)\n", repo, number, uerr))
		return nil, false
	}
	if strings.TrimSpace(spec.Body) == "" {
		// An empty body carries no criteria and nothing to park on:
		// the close rides the sub-issue evidence alone.
		return nil, true
	}
	closedSet := make(map[int]bool, len(closed))
	for _, n := range closed {
		closedSet[n] = true
	}
	lines := strings.Split(spec.Body, "\n")
	flips := make(map[int]bool)
	refNames := make([]string, 0)
	for i, line := range lines {
		state, refs := flipBoxState(line)
		if state != "mapped" || reconHumanVerify(reconCriterionText(lines, i)) || !reconRefsClosed(refs, closedSet) {
			continue
		}
		flips[i] = true
		for _, r := range refs {
			names := fmt.Sprintf("#%d", r)
			if !slices.Contains(refNames, names) {
				refNames = append(refNames, names)
			}
		}
	}
	edited := lines
	if len(flips) > 0 {
		candidate := append([]string(nil), lines...)
		for i := range candidate {
			if flips[i] {
				candidate[i] = flipChecked(candidate[i])
			}
		}
		ok := reconSaveFlip(e, repo, number, candidate, refNames, b)
		if !ok {
			// The flip never landed: the body is unchanged, so the
			// confirmable boxes count as blockers and every later
			// classification runs over the lines as they stand.
			return reconACNotes(lines, closedSet, flips), true
		}
		edited = candidate
	}
	return reconACNotes(edited, closedSet, nil), true
}

// reconSaveFlip stages one parent body flip through a temp file and
// lands it in one exactly-one-edit call, the #633 discipline. ok false
// means the flip must be parked this pass and the failure is logged.
func reconSaveFlip(e *Env, repo string, number int, lines []string, refNames []string, b *strings.Builder) bool {
	tmp, err := os.CreateTemp("", "factory-flip-*.md")
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING could not stage the body flip — the flip is parked this pass\n", repo, number))
		return false
	}
	bodyPath := tmp.Name()
	_, werr := tmp.WriteString(strings.Join(lines, "\n"))
	if cerr := tmp.Close(); cerr != nil && werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(bodyPath)
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING could not stage the body flip — the flip is parked this pass\n", repo, number))
		return false
	}
	if _, err := ghFatal(e, "issue", "edit", strconv.Itoa(number), "--repo", repo, "--body-file", bodyPath); err != nil {
		os.Remove(bodyPath)
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING body flip failed — the boxes stay unchecked, the parent stays open this pass (%v)\n", repo, number, err))
		return false
	}
	os.Remove(bodyPath)
	slices.Sort(refNames)
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: flipped %d mapped AC box(es) — %s confirmed done by closed sub-issues\n",
		repo, number, len(refNames), strings.Join(refNames, ", ")))
	return true
}

// reconHumanVerify reports whether a criterion demands human
// verification — a verification criterion is never flipped by the
// machine, however well mapped it is (#1040: the parent stays open
// until a human checks the box). The phrasing rides the criterion
// whole, so the gate takes the criterion's folded text: a phrase
// wrapped onto a continuation line still gates the flip (#1275). The
// hyphenated spell counts too, and the match is case-flattened with
// whitespace runs collapsed, so a wrap landing mid-phrase still reads.
func reconHumanVerify(line string) bool {
	flat := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(line, "-", " ")), " "))
	return strings.Contains(flat, "human verification")
}

// reconCriterionText renders a box line's criterion as the whole
// criterion: the box line joined with its wrapped continuation lines —
// the indented, non-blank, non-checkbox lines right underneath, before
// the first blank line (#1275: a long criterion wraps, the park quotes
// it whole and the human-verification gate must see the phrase
// wherever the wrap put it). The fold is one flat line, so consumers
// may quote it inline or fence it as they choose. An indented checkbox
// stays its own criterion — flipBoxRe matches it — not this one's
// wrap, and a flush-left line is prose or the next item, never a wrap.
func reconCriterionText(lines []string, i int) string {
	text := strings.TrimSpace(lines[i])
	for j := i + 1; j < len(lines); j++ {
		next := lines[j]
		trimmed := strings.TrimSpace(next)
		if trimmed == "" || trimmed == next || flipBoxRe.FindStringSubmatch(next) != nil {
			break
		}
		text += " " + trimmed
	}
	return text
}

// reconRefsClosed reports whether a mapped criterion's every ref
// shows in the closed sub-issue set. A ref the listing does not name
// counts as not closed — the listing is the whole truth, a body
// mention is never a link (the same discipline the #633 flip keeps).
func reconRefsClosed(refs []int, closedSet map[int]bool) bool {
	for _, r := range refs {
		if !closedSet[r] {
			return false
		}
	}
	return true
}

// reconACNotes classifies one body's criterion lines into the #1040
// notes. A checked box is done and says nothing. An unchecked, mapped
// box whose flip failed this pass is a blocker — the close waits for
// the flip to land; otherwise the line is read as it stands after the
// flip and either names an unclosed sub-issue (the box is never
// flipped on an open child) or demands human verification. An
// unchecked box with no compliant (#N) mapping is a blocker either
// way, degraded mentions included — a mapping is never guessed at.
// Every note quotes the criterion whole — the box line joined with its
// wrapped continuation lines, not the box line alone (#1275).
func reconACNotes(lines []string, closedSet map[int]bool, failed map[int]bool) []reconACNote {
	notes := []reconACNote(nil)
	for i, line := range lines {
		state, refs := flipBoxState(line)
		switch state {
		case "", "checked":
			continue
		case "mapped":
			text := reconCriterionText(lines, i)
			if failed[i] {
				notes = append(notes, reconACNote{Line: text, Why: "its sub-issues are closed, but the checkbox flip edit did not land this pass — the flip retries on the next one"})
				continue
			}
			if reconHumanVerify(text) {
				notes = append(notes, reconACNote{Line: text, Why: "human verification is required — the box flips only when a human checks it"})
				continue
			}
			if !reconRefsClosed(refs, closedSet) {
				open := make([]string, 0, len(refs))
				for _, r := range refs {
					if !closedSet[r] {
						open = append(open, fmt.Sprintf("#%d", r))
					}
				}
				notes = append(notes, reconACNote{Line: text, Why: fmt.Sprintf("the criterion's sub-issues are not all closed yet: %s", strings.Join(open, ", "))})
			}
		default:
			// "ignored", "degraded" — the box keeps no mapped, closed
			// trail to the sub-issue listing.
			notes = append(notes, reconACNote{Line: reconCriterionText(lines, i), Why: "no compliant `(#N)` sub-issue mapping — the criterion is never guessed at"})
		}
	}
	return notes
}

// reconBacktickRun reports the longest run of backticks in s — the
// fence guard: a quote fence one longer than the run cannot be closed
// by any backtick sequence the quoted text carries.
func reconBacktickRun(s string) int {
	run, best := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > best {
				best = run
			}
			continue
		}
		run = 0
	}
	return best
}

// reconParkItem renders one blocked criterion as one list item: the
// reason as the headline, the criterion quoted whole inside an
// indented code fence — one longer than any backtick run the text
// carries, three when it carries none. The old inline quote wrapped
// the line in single backticks and shattered on criterion text full
// of backticked paths and commands (#1275); a fence the text cannot
// close never does.
func reconParkItem(n reconACNote) string {
	run := reconBacktickRun(n.Line) + 1
	if run < 3 {
		run = 3
	}
	fence := strings.Repeat("`", run)
	return fmt.Sprintf("- %s — quoted:\n\n  %s\n  %s\n  %s", n.Why, fence, n.Line, fence)
}

// reconParentParkedComment posts the #1040 park: one idempotent
// comment quoting the blocked criteria verbatim beside the reason each
// blocks, so a human reading the parent sees exactly what stands
// between it and the close. The sentinel is a short hash of the
// blocker set — an unchanged set stays silent across passes, a changed
// one speaks anew, and the key stays bounded however long the quoted
// criteria run (#1275). The comment serves the labels: a failed read
// or post logs a warning and the ride continues untouched.
func reconParentParkedComment(e *Env, repo string, number int, notes []reconACNote, b *strings.Builder) {
	key := make([]string, 0, len(notes))
	items := make([]string, 0, len(notes))
	for _, n := range notes {
		key = append(key, n.Why+" "+n.Line)
		items = append(items, reconParkItem(n))
	}
	sentinel := fmt.Sprintf("<!-- queue-drainer:agent-blocked %s -->", reconSentinelKey(key))
	spoken, ok := reconSentinelPosted(e, repo, number, sentinel, b)
	if !ok || spoken {
		return
	}
	body := fmt.Sprintf("Queue drainer: this parent stays open — %d acceptance criteria are not confirmed done:\n\n%s\n\nWhen the remaining criteria are done the next reconcile pass closes the parent.\n\n%s",
		len(notes), strings.Join(items, "\n"), sentinel)
	if _, err := ghFatal(e, "issue", "comment", strconv.Itoa(number), "--repo", repo, "--body", body); err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING blocked-criteria comment failed — the labels stand, the pass continues (%v)\n", repo, number, err))
		return
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: blocked-criteria comment naming the unconfirmed criteria posted\n", repo, number))
}

// reconParentClose closes a completion-lane parent as completed. The
// close lands only here — behind the completion comment, never on a
// parked review — and keeps the machine's provenance: the closed lane
// preserves agent-done, so the mark rides into the closed state. A
// failure logs a warning and waits for a later pass's quiet episode:
// the labels already stand, so a redone close just walks back in.
func reconParentClose(e *Env, repo string, number int, b *strings.Builder) {
	if _, err := ghFatal(e, "issue", "close", strconv.Itoa(number), "--repo", repo, "--reason", "completed"); err != nil {
		b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: WARNING parent close failed — it retries on the next pass (%v)\n", repo, number, err))
		return
	}
	b.WriteString(fmt.Sprintf("queue: label reconcile: %s#%d: parent closed as completed — every sub-issue and every acceptance criterion confirmed done\n", repo, number))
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

// reconSentinelKey is the park sentinel's signature for a blocker set:
// the set's strings joined, SHA-256-hashed, truncated to the first 16
// hex chars (#1275 — the old sentinel embedded the quoted criteria
// whole and grew without bound). The digest reproduces byte-identically
// across passes, so an unchanged set stays silent and a changed one
// speaks anew.
func reconSentinelKey(key []string) string {
	sum := sha256.Sum256([]byte(strings.Join(key, " | ")))
	return fmt.Sprintf("%x", sum[:8])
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
