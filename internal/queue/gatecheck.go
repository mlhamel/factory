package queue

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
)

// #1110's read-only detection pass over the open issues: it reports
// the two shapes the verification-gate migration (#1081 slice 5) is
// hunting for, with the evidence and a suggested mapping, and touches
// nothing. It is a report, not a relabeler — the only writes in the
// file are the words on stdout. The suggested mapping is always a
// sentence naming the next move, never an applied change.
//
// The vocabulary rides #1106's landed gate identity: a human gate
// marks itself in a body with the "human verification" phrase
// (reconHumanVerify — the hyphenated spell counts, the match is
// case-flattened), so an issue already carrying the marker is a gate
// and is only counted, while issues that talk like verification work
// without the marker are the candidates the migration wants. The soft
// phrases below are deliberately advisory and generous — the pass
// surfaces candidates with their quoted lines, the human judges.
//
//   - mixed: an open issue where agent work (a queue state label, AC
//     checkboxes, Closes #/Fixes #/blocked by #N refs) and a
//     verification check share one body — the #166/#178 shape. The
//     suggested mapping files or attaches the check as its own gate.
//   - gate candidate: an open direct child of a tracker-labeled parent
//     that talks like verification work, carries no marker and no
//     work signal — i.e. a gate waiting to be recognized.
//
// Everything else is counted quietly. Sub-issue links are read only
// from tracker-labeled rows' real sub_issues listings — body mentions
// are never links (the #633 discipline), the listing is the whole
// truth — so the pass costs one REST read per tracker.

// gatePhrases are the soft verification-vocabulary bits the pass keys
// on, case-flattened, matched as substrings of a title or body line.
// The strong #1106 marker ("human verification") is not listed here —
// it is read through reconHumanVerify so the one gate identity the
// machine already acts on stays single-sourced.
var gatePhrases = []string{
	// the owner's listening check — the FR/EN shape #1081 names
	"listening check",
	"listen to",
	"listens to",
	"verify by listening",
	"check by ear",
	"ecouter",
	"écouter",
	// the manual-check shapes a machine cannot do
	"manual check",
	"manual test",
	"manually test",
	"manually verify",
	"verify manually",
	"spot-check",
	"spot check",
	"sanity-check",
	"sanity check",
	"smoke-test",
	"smoke test",
	// the look-at-it-yourself phrasing
	"click through",
	"check in the browser",
}

// gateEvidenceCap bounds one row's evidence lines — a dense report is
// an unreadable report, and the first few matches already tell the
// story the human needs.
const gateEvidenceCap = 3

// gateCheckReport is the classified pass: the candidates per kind
// plus the counted rows, so the render and the tests read one struct.
type gateCheckReport struct {
	Mixed         []gateCandidate
	Children      []gateCandidate
	Scanned       int
	Trackers      int
	ChildrenTotal int
	Marked        int
	Quiet         int
	Notes         []string // degradation warnings (listing failures, rate limits)
}

// gateCandidate is one flagged row: its number, title, the first
// tracker parent when the row is a direct child, and the quoted
// evidence lines.
type gateCandidate struct {
	Number  int
	Title   string
	Parent  int // 0 when the row is not a direct child
	Tracker bool
	Check   []string
	Work    []string
}

// GateCheck lists the open issues, classifies each per the #1110
// shapes above and renders the report. It never writes: no relabels,
// no body edits, no comments, no issue refs — the only gh calls are
// the one batched open listing and one sub_issues listing per
// tracker, both reads.
func GateCheck(e *Env) (string, error) {
	t := e.startTrace("gatecheck")
	defer t.summary()
	step := time.Now()
	if err := checkPrereqs(e); err != nil {
		t.done("prereqs", step)
		return "", err
	}
	t.done("prereqs", step)
	step = time.Now()
	repo := e.Repo
	if repo == "" {
		r, ok := RepoSlug(e)
		if !ok {
			t.done("repo", step)
			return "", DieError{msg: "cannot resolve the repo — set QUEUE_REPO or add an origin remote"}
		}
		repo = r
	}
	t.done("repo", step)
	step = time.Now()

	raw := GhQuery(e, "issue", "list",
		"--repo", repo, "--state", "open",
		"--limit", strconv.Itoa(listBatchMax),
		"--json", "number,title,labels,body")
	var rows []ghIssue
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return "", fmt.Errorf("could not parse the open-issue listing: %w", err)
	}
	// A zero or duplicated number is a listing the network mangled or
	// the stub's one-label-per-row fixture model split — merge the
	// labels back onto one row (a no-op against real gh, which never
	// repeats a number), keeping first-seen order.
	open := make([]ghIssue, 0, len(rows))
	order := make([]int, 0, len(rows))
	byNum := make(map[int]ghIssue, len(rows))
	for _, row := range rows {
		if row.Number <= 0 {
			continue
		}
		prev, dup := byNum[row.Number]
		if !dup {
			byNum[row.Number] = row
			order = append(order, row.Number)
			continue
		}
		prev.Labels = append(prev.Labels, row.Labels...)
		byNum[row.Number] = prev
	}
	for _, n := range order {
		open = append(open, byNum[n])
	}
	t.done("issues", step)

	rep := classifyGateCheck(e, repo, open)
	return renderGateCheck(repo, rep), nil
}

// classifyGateCheck walks the open rows: tracker parents hand their
// children in, every row lands in exactly one gateCheckKind (mixed
// first, then the gate-child shape, then already-gated, then quiet),
// and the evidence strings are carried on the candidates for the
// render. The pass stays advisory on every degenerate lane — a
// sub-issue listing that fails demotes to a report note, never an
// error abort, the same shape the reconcile warnings keep.
func classifyGateCheck(e *Env, repo string, rows []ghIssue) gateCheckReport {
	rep := gateCheckReport{Scanned: len(rows)}

	childOf := make(map[int]int) // child number -> first tracker parent
	for _, row := range rows {
		if !gateHasLabel(row, string(labelstate.LabelTracker)) {
			continue
		}
		rep.Trackers++
		subs, err := reconSubIssues(e, repo, row.Number)
		if err != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"queue: gatecheck: %s#%d: WARNING sub-issue listing failed — its children are unreported this pass (%v)",
				repo, row.Number, err))
			continue
		}
		for _, sub := range subs {
			rep.ChildrenTotal++
			if sub.State != "closed" {
				if _, dup := childOf[sub.Number]; !dup {
					childOf[sub.Number] = row.Number
				}
			}
		}
	}

	states := gateStateSet(e)
	for _, row := range rows {
		tracker := gateHasLabel(row, string(labelstate.LabelTracker))
		check := gateCheckPhrases(row)
		marker := gateMarkerEvidence(row)
		work := gateWorkSignals(row, states)
		parent := childOf[row.Number]
		switch {
		case len(check) > 0 && len(work) > 0:
			rep.Mixed = append(rep.Mixed, gateCandidate{
				Number: row.Number, Title: row.Title,
				Parent: parent, Tracker: tracker,
				Check: check, Work: work,
			})
		case parent > 0 && len(check) > 0 && marker == "" && len(work) == 0:
			rep.Children = append(rep.Children, gateCandidate{
				Number: row.Number, Title: row.Title,
				Parent: parent, Tracker: tracker,
				Check: check,
			})
		case marker != "":
			rep.Marked++
		default:
			rep.Quiet++
		}
	}
	sortGateCandidates(rep.Mixed)
	sortGateCandidates(rep.Children)
	return rep
}

// gateStateSet folds the six configured state-label names into a set —
// the configured vocabulary, not the canonical constants, is what the
// rest of the pass matches on.
func gateStateSet(e *Env) map[string]bool {
	return map[string]bool{
		e.Labels.Triage: true, e.Labels.Ready: true, e.Labels.Working: true,
		e.Labels.Blocked: true, e.Labels.Done: true, e.Labels.NeedsHuman: true,
	}
}

func sortGateCandidates(cs []gateCandidate) {
	sort.Slice(cs, func(i, j int) bool { return cs[i].Number < cs[j].Number })
}

// gateHasLabel reports whether the row carries a label with the given
// name.
func gateHasLabel(row ghIssue, name string) bool {
	for _, l := range row.Labels {
		if l.Name == name {
			return true
		}
	}
	return false
}

// gateMarkerEvidence returns the evidence string for the row's first
// #1106 marker line ("human verification", hyphen-flattened by
// reconHumanVerify) — title included — or "" when none is carried.
func gateMarkerEvidence(row ghIssue) string {
	if reconHumanVerify(row.Title) {
		return gateQuoteEvidence(row.Title, 0)
	}
	for i, line := range gateBodyLines(row.Body) {
		if reconHumanVerify(line) {
			return gateQuoteEvidence(line, i+1)
		}
	}
	return ""
}

// gateCheckPhrases collects the soft verification-vocabulary evidence
// for one row. The marker line counts as a check too, but only the
// soft phrases drive the gate-child lane — marker-only rows are gates
// already, classified above by the marker arm.
func gateCheckPhrases(row ghIssue) []string {
	var out []string
	if evid, ok := gateLineEvidence(row.Title, 0); ok {
		out = append(out, evid)
	}
	for i, line := range gateBodyLines(row.Body) {
		if evid, ok := gateLineEvidence(line, i+1); ok {
			out = append(out, evid)
		}
	}
	if len(out) > gateEvidenceCap {
		out = append(out[:gateEvidenceCap], fmt.Sprintf("… %d more", len(out)-gateEvidenceCap))
	}
	return out
}

// gateLineEvidence returns the quote evidence for the first soft
// phrase in one title/body line, quoted and located.
func gateLineEvidence(line string, n int) (string, bool) {
	flat := strings.ToLower(line)
	for _, p := range gatePhrases {
		if strings.Contains(flat, p) {
			return gateQuoteEvidence(line, n), true
		}
	}
	return "", false
}

// gateQuoteEvidence renders one matched line: the trimmed line in
// quotes, capped, with its location — (title) or (body line N).
func gateQuoteEvidence(line string, n int) string {
	s := strings.TrimSpace(line)
	if s == "" {
		return ""
	}
	if len(s) > 80 {
		s = s[:77] + "…"
	}
	if n <= 0 {
		return fmt.Sprintf("%q (title)", s)
	}
	return fmt.Sprintf("%q (body line %d)", s, n)
}

// gateBodyLines splits the body — the pass keys its body line numbers
// on this split.
func gateBodyLines(body string) []string {
	return strings.Split(body, "\n")
}

// gateWorkSignals collects the agent-work evidence for one row: a
// configured queue state label, AC acceptance checkboxes (counted by
// the same checkboxCounts the progress bars read), and the PR or
// dependency citation shapes. Empty means no visible agent work — the
// distinguishing signal of the gate candidates.
func gateWorkSignals(row ghIssue, states map[string]bool) []string {
	var out []string
	for _, l := range row.Labels {
		if states[l.Name] {
			out = append(out, fmt.Sprintf("%q state label", l.Name))
		}
	}
	if _, total, _ := checkboxCounts(row.Body); total > 0 {
		out = append(out, fmt.Sprintf("%d acceptance checkbox(es)", total))
	}
	flat := strings.ToLower(row.Body)
	if strings.Contains(flat, "closes #") || strings.Contains(flat, "fixes #") || strings.Contains(flat, "blocked by #") {
		out = append(out, "cites a PR or dependency (Closes #/Fixes #/blocked by #)")
	}
	if len(out) > gateEvidenceCap {
		out = append(out[:gateEvidenceCap], fmt.Sprintf("… %d more", len(out)-gateEvidenceCap))
	}
	return out
}

// renderGateCheck renders the report as fixed-order plain text: the
// scan counts, the mixed section, the gate section, then the quiet
// line and the read-only promise. The two kinds render under distinct
// headings — the #1110 acceptance criterion — with the evidence and
// the suggested mapping spelled per row.
func renderGateCheck(repo string, rep gateCheckReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "gatecheck: %s\n", repo)
	fmt.Fprintf(&b, "scanned %d open issues · %d trackers · %d children · %d already marked\n",
		rep.Scanned, rep.Trackers, rep.ChildrenTotal, rep.Marked)
	for _, n := range rep.Notes {
		b.WriteString(n + "\n")
	}
	if len(rep.Mixed) > 0 {
		fmt.Fprintf(&b, "\nmixed — agent work and the owner's verification check share one body (%d)\n", len(rep.Mixed))
		for _, c := range rep.Mixed {
			fmt.Fprintf(&b, "  #%d %s\n", c.Number, c.Title)
			for _, w := range c.Work {
				fmt.Fprintf(&b, "      work    %s\n", w)
			}
			for _, chk := range c.Check {
				fmt.Fprintf(&b, "      check   %s\n", chk)
			}
			switch {
			case c.Tracker:
				b.WriteString("      suggest attach the check as a human-verification sub-issue of this tracker\n")
			case c.Parent > 0:
				fmt.Fprintf(&b, "      suggest file the check as its own human-verification issue next to parent #%d\n", c.Parent)
			default:
				b.WriteString("      suggest file the verification check as its own human-verification issue\n")
			}
		}
	}
	if len(rep.Children) > 0 {
		fmt.Fprintf(&b, "\ngates — tracker children that look like verification work (%d)\n", len(rep.Children))
		for _, c := range rep.Children {
			fmt.Fprintf(&b, "  #%d %s (child of tracker #%d)\n", c.Number, c.Title, c.Parent)
			for _, chk := range c.Check {
				fmt.Fprintf(&b, "      check   %s\n", chk)
			}
			fmt.Fprintf(&b, "      suggest mark it a human-verification gate of tracker #%d — add the marker, never drain it\n", c.Parent)
		}
	}
	if len(rep.Mixed) == 0 && len(rep.Children) == 0 {
		b.WriteString("no verification-gate candidates — nothing suggests a mapping\n")
	}
	if rep.Quiet > 0 {
		fmt.Fprintf(&b, "quiet %d issue(s) with no verification signals\n", rep.Quiet)
	}
	b.WriteString("read-only pass — no issue, label or body was changed\n")
	return b.String()
}
