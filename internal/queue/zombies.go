package queue

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/labelstate"
)

// Zombies answers #1043: an operator-facing report of the repository's
// zombie issues — every open issue that carries at least one direct
// sub-issue and whose next reconcile pass would change its state,
// whether a label move or the completion close. The report is
// report-only by nature: the machine's verdicts are computed and
// named, and nothing on GitHub is touched unless the caller passes
// --apply, which re-runs the very same machine — reconRepair — on
// exactly the reported rows, behind the drain lock like every other
// mutating verb. The rows therefore never drift from the reconciler:
// the report does not re-implement Resolve, it drives every subject
// through the machine and quotes what the machine decided.
func Zombies(e *Env, args []string) (string, error) {
	mode := "list"
	for _, arg := range args {
		if arg == "--apply" {
			mode = "apply"
			continue
		}
		return "", ArgError("zombies", fmt.Sprintf("zombies: unknown argument '%s'", arg))
	}
	MigrateLegacy(e)
	if !lookPath("gh") {
		return "", DieError{Msg: "gh not installed — run: factory setup to install the pinned gh"}
	}
	if !executable(e.TokenBin) {
		return "", DieError{Msg: fmt.Sprintf("GitHub App helper not found (%s) — run: factory setup to install the gh-app-token helper", e.TokenBin)}
	}
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{Msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
	}
	if mode == "apply" {
		lock, err := acquireDrainLock(e)
		if err != nil {
			return "", err
		}
		if lock == nil {
			return "queue: another drain is running — skipping this reap\n", nil
		}
		defer lock.Close()
	}
	var b strings.Builder
	if e.Verbose {
		fmt.Fprintf(&b, "queue: zombies: %s mode — the reconciler's pending verdicts for the open, state-labelled issues\n", mode)
	}
	return b.String() + zombieReport(e, repo, mode), nil
}

// zombieRow is one reported zombie: the listing's own row, the
// machine-tracked labels it arrived with, the pending verdict in the
// operator's words and the reason it pends.
type zombieRow struct {
	row    reconObject
	listed labelstate.Set
	action string
	reason string
}

// zombieReport prints the scan's report and, under --apply, runs the
// machine's repair on exactly the reported rows. A rate limit stops
// the scan cleanly — the rows collected so far stand, the report says
// it is incomplete and the apply is skipped, exactly the reconciler's
// own stop discipline.
func zombieReport(e *Env, repo, mode string) string {
	scan, rows, parked, scanned, stopped := zombieScan(e, repo)
	if stopped && scanned == 0 && len(rows) == 0 {
		// A failed listing — the scan never started, and the note
		// already names it.
		return scan
	}
	b := &strings.Builder{}
	b.WriteString(scan)
	if len(rows) == 0 {
		if !stopped {
			b.WriteString(fmt.Sprintf("queue: zombies: none among %d open, state-labelled issue(s) — nothing to change\n", scanned))
		}
	} else {
		b.WriteString(fmt.Sprintf("queue: zombies: %d of %d open, state-labelled issue(s) carry a pending machine verdict\n", len(rows), scanned))
		for _, r := range rows {
			row := r.row
			b.WriteString(fmt.Sprintf("#%d — %s\n", row.Number, row.Title))
			b.WriteString(fmt.Sprintf("  labels: %s\n", quoteLabels(r.listed.Names())))
			b.WriteString(fmt.Sprintf("  action: %s\n", r.action))
			b.WriteString(fmt.Sprintf("  reason: %s\n", r.reason))
		}
	}
	if stopped {
		b.WriteString("queue: zombies: WARNING the scan stopped on a rate limit — the report above is incomplete and the apply is skipped this run\n")
		return b.String()
	}
	if mode != "apply" {
		return b.String()
	}
	if len(rows) == 0 {
		return b.String()
	}
	b.WriteString("queue: zombies: apply — re-running the machine on the reported rows (evidence is re-read fresh)\n")
	repaired := 0
	apply := &strings.Builder{}
	for _, r := range rows {
		row := r.row
		row.isIssue = true
		done, stop, _ := reconRepair(e, repo, row, r.listed, parked, apply)
		b.WriteString(apply.String())
		apply.Reset()
		if done {
			repaired++
		}
		if stop {
			b.WriteString("queue: zombies: WARNING the apply stopped on a rate limit — the remaining rows resume on the next pass\n")
			return b.String()
		}
	}
	b.WriteString(fmt.Sprintf("queue: zombies: apply finished — %d of %d reported row(s) changed\n", repaired, len(rows)))
	return b.String()
}

// zombieScan drives every open, state-labelled issue through the
// machine — the same evidence harvest reconRepair runs — and keeps the
// rows whose verdict pends: a label move, or the completion close. A
// comment-only ride (the idempotent park comment, the parked lane's
// standing done mark) changes no state and is not a zombie. The
// parked-review backing map rides along for the apply's re-run, so the
// machine's parked lane sees the same backing the report did.
func zombieScan(e *Env, repo string) (string, []zombieRow, map[int]bool, int, bool) {
	issues, err := reconList(e, "issue", repo, reconIssueLimit)
	if err != nil {
		return zombieListingNote("issue", err), nil, nil, 0, true
	}
	prs, err := reconList(e, "pr", repo, reconPRLimit)
	if err != nil {
		return zombieListingNote("pull request", err), nil, nil, 0, true
	}
	// #929 parked-review backing, computed from the in-hand PR listing
	// before the walk — the same construction the reconciler runs, so
	// the report and the machine's own parked lane agree.
	parked := make(map[int]bool, len(prs))
	for _, pr := range prs {
		if reconState(pr.State) != labelstate.StateOpen {
			continue
		}
		for _, m := range closesIssueRe.FindAllStringSubmatch(pr.Body, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil {
				parked[n] = true
			}
		}
	}
	sort.Slice(issues, func(i, j int) bool { return issues[i].Number < issues[j].Number })
	var b strings.Builder
	rows := []zombieRow(nil)
	scanned := 0
	stopped := false
scan:
	for _, row := range issues {
		state := reconState(row.State)
		if state != labelstate.StateOpen {
			continue
		}
		listed := labelstate.SetOf(reconNames(row.Labels))
		if len(listed) == 0 {
			// The machine skips a queue-label-free row, and so does
			// the report — a label-free object is nobody's zombie.
			continue
		}
		scanned++
		ev := labelstate.Evidence{}
		closed := []int(nil)
		if parked[row.Number] {
			ev.ParkedReview = true
		}
		if listed.Has(labelstate.LabelAgentBlocked) {
			open, err := reconOpenBlocker(e, repo, ParseBlockedBy(row.Body))
			if err != nil {
				fmt.Fprintf(&b, "queue: zombies: %s#%d: WARNING blocker lookup failed — the row is skipped (%v)\n", repo, row.Number, err)
				continue
			}
			ev.OpenBlocker = open
		}
		subs, err := reconSubIssues(e, repo, row.Number)
		if err != nil {
			if reconRateLimited(err) {
				fmt.Fprintf(&b, "queue: zombies: %s#%d: WARNING sub-issue listing rate limited — stopping the scan, resuming on the next run\n", repo, row.Number)
				stopped = true
				break scan
			}
			fmt.Fprintf(&b, "queue: zombies: %s#%d: WARNING sub-issue lookup failed — the row is skipped (%v)\n", repo, row.Number, err)
			continue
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
		// The completion lane's own gate — reconRepair's line,
		// verbatim: a live claim keeps the boxes nobody's to flip yet.
		mintLane := state != labelstate.StateClosed && ev.HasChildren && ev.OpenChildren == 0 && !listed.Has(labelstate.LabelAgentWorking)
		acNotes := []reconACNote(nil)
		flips := 0
		if mintLane {
			notes, flipped, ok := zombiePreview(e, repo, row.Number, closed, &b)
			if !ok {
				continue
			}
			acNotes = notes
			flips = flipped
			ev.ACBlocked = len(acNotes) > 0
		}
		target := labelstate.Resolve(state, listed, ev)
		change := len(target.Add) > 0 || len(target.Remove) > 0
		closePends := mintLane && len(acNotes) == 0 && !ev.ParkedReview && ev.OpenGates == 0
		if !change && !closePends {
			continue
		}
		rows = append(rows, zombieRow{
			row:    row,
			listed: listed,
			action: strings.Join(zombiePhrases(ev, mintLane, target), "; "),
			reason: zombieReason(ev, mintLane, closed, acNotes, flips),
		})
	}
	return b.String(), rows, parked, scanned, stopped
}

// zombieListingNote mirrors the reconciler's listing-failure note in
// the zombies namespace: a failed listing is a skipped report, not a
// failed command.
func zombieListingNote(kind string, err error) string {
	if reconRateLimited(err) {
		return fmt.Sprintf("queue: zombies: WARNING %s listing rate limited — the report is skipped this run, resuming on the next one\n", kind)
	}
	return fmt.Sprintf("queue: zombies: WARNING could not list %s — the report is skipped this run (%v)\n", kind, err)
}

// zombiePreview is the report's read-only stand-in for
// reconParentAcceptance: the same body read, the same flip grammar and
// the same classification — with the flip applied to an in-memory copy
// only, because the report must never edit. The candidate body is what
// the parent carries after the next apply's real flip, so the notes
// name the criteria that will still block once the confirmable boxes
// have flipped. ok false means the body could not be read and the row
// is skipped, never guessed at.
func zombiePreview(e *Env, repo string, number int, closed []int, b *strings.Builder) ([]reconACNote, int, bool) {
	out, err := ghFatal(e, "issue", "view", strconv.Itoa(number), "--repo", repo, "--json", "body")
	if err != nil {
		fmt.Fprintf(b, "queue: zombies: %s#%d: WARNING parent body lookup failed — the row is skipped this run (%v)\n", repo, number, err)
		return nil, 0, false
	}
	var spec struct {
		Body string `json:"body"`
	}
	if uerr := json.Unmarshal([]byte(out), &spec); uerr != nil {
		fmt.Fprintf(b, "queue: zombies: %s#%d: WARNING parent body is unreadable — the row is skipped this run (%v)\n", repo, number, uerr)
		return nil, 0, false
	}
	if strings.TrimSpace(spec.Body) == "" {
		// An empty body carries no criteria and nothing to park on:
		// the close rides the sub-issue evidence alone.
		return nil, 0, true
	}
	closedSet := make(map[int]bool, len(closed))
	for _, n := range closed {
		closedSet[n] = true
	}
	lines := strings.Split(spec.Body, "\n")
	flips := make(map[int]bool)
	for i, line := range lines {
		state, refs := flipBoxState(line)
		if state != "mapped" || reconHumanVerify(reconCriterionText(lines, i)) || !reconRefsClosed(refs, closedSet) {
			continue
		}
		flips[i] = true
	}
	candidate := append([]string(nil), lines...)
	for i := range candidate {
		if flips[i] {
			candidate[i] = flipChecked(candidate[i])
		}
	}
	return reconACNotes(candidate, closedSet, nil), len(flips), true
}

// zombiePhrases names one row's pending verdicts in the operator's
// words — the fixed #1043 buckets, derived from the machine's own
// Target so the report can only name what Resolve ordered.
func zombiePhrases(ev labelstate.Evidence, mintLane bool, target labelstate.Target) []string {
	phrases := []string(nil)
	if parent := ev.HasChildren && ev.OpenChildren > 0; parent {
		if target.Add.Has(labelstate.LabelTracker) {
			phrases = append(phrases, "restore `tracker`")
		}
		if len(target.Remove) > 0 {
			phrases = append(phrases, "drop conflicts: "+quoteLabels(target.Remove.Names()))
		}
		return phrases
	}
	if mintLane {
		switch {
		case ev.ACBlocked || ev.OpenGates > 0:
			// #1108: the gate park shares #1040's phrase — the same
			// park pair, a different hold. zombieReason tells the
			// two apart.
			phrases = append(phrases, "park as `agent-done` +`needs-human`")
		case ev.ParkedReview:
			phrases = append(phrases, "relabel to `agent-done` — the close rides the open pull request's review")
		default:
			phrase := "close as `completed`"
			if len(target.Add) > 0 || len(target.Remove) > 0 {
				phrase += " after relabeling to `agent-done`"
			}
			phrases = append(phrases, phrase)
		}
		return phrases
	}
	if len(target.Add) > 0 {
		phrases = append(phrases, "add "+quoteLabels(target.Add.Names()))
	}
	if len(target.Remove) > 0 {
		phrases = append(phrases, "drop "+quoteLabels(target.Remove.Names()))
	}
	return phrases
}

// zombieReason explains why the machine pends one row, in sentences:
// the evidence that picked the lane, the criteria the gate quoted (up
// to two, verbatim — the criterion is named, never guessed at), and
// the instrumental note that an apply run flips the confirmable boxes
// first.
func zombieReason(ev labelstate.Evidence, mintLane bool, closed []int, acNotes []reconACNote, flips int) string {
	parts := []string(nil)
	switch {
	case ev.HasChildren && ev.OpenChildren > 0:
		// #1108: open gates stay out of the open count but not out
		// of the family — the denominator keeps them visible.
		parts = append(parts, fmt.Sprintf("%d of %d direct sub-issue(s) still open — the parent lane outranks every state label, the six fold into `tracker`",
			ev.OpenChildren, ev.OpenChildren+len(closed)+ev.OpenGates))
	case mintLane && ev.ACBlocked:
		parts = append(parts, "every sub-issue is closed, but the acceptance gate is blocked — the completion mints the park pair until a human verifies the criteria")
	case mintLane && ev.OpenGates > 0:
		parts = append(parts, fmt.Sprintf("%d open human-verification gate(s) hold the close — every agent sub-issue is closed, but the gate is human work: the completion mints the park pair until the gate closes", ev.OpenGates))
	case mintLane && ev.ParkedReview:
		parts = append(parts, "every sub-issue is closed and an open pull request already closes this issue — the relabel lands now, the close rides the review")
	case mintLane:
		parts = append(parts, "every direct sub-issue is closed and the acceptance gate reads clean — the completion close is pending")
	case ev.ParkedReview:
		parts = append(parts, "an open pull request already closes this issue — the review does the closing")
	default:
		parts = append(parts, "the label ladder's verdict for the observed labels — no sub-issue evidence consults this row")
	}
	for i, n := range acNotes {
		if i == 2 {
			parts = append(parts, fmt.Sprintf("… and %d more blocked criterion(s) — see the next reconcile pass's park comment", len(acNotes)-2))
			break
		}
		parts = append(parts, fmt.Sprintf("blocked criterion `%s` — %s", n.Line, n.Why))
	}
	if flips > 0 {
		parts = append(parts, fmt.Sprintf("%d mapped checkbox(es) flip when apply runs", flips))
	}
	return strings.Join(parts, "; ")
}

// quoteLabels renders a label list in the report's backticked style.
func quoteLabels(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, n := range names {
		quoted = append(quoted, "`"+n+"`")
	}
	return strings.Join(quoted, ", ")
}
