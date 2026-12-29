package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/spinner"
	"github.com/mlhamel/factory/internal/theme"
)

type DieError struct {
	msg string
}

func (d DieError) Error() string {
	return d.msg
}

func Die(msg string) error {
	return DieError{msg: msg}
}

func Dief(format string, args ...any) error {
	return DieError{msg: fmt.Sprintf(format, args...)}
}

const listGHConcurrency = 8

type ghLabel struct {
	Name string `json:"name"`
}

type ghIssue struct {
	Number int       `json:"number"`
	Title  string    `json:"title"`
	Labels []ghLabel `json:"labels"`
	Body   string    `json:"body"`
}

func List(e *Env) (string, error) {
	t := e.startTrace("list")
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
	e.logIndex().build(e)
	sections := []listSection{
		{e.Labels.Working, "working", "🔄"},
		{e.Labels.Ready, "ready", "🟢"},
		{e.Labels.Blocked, "blocked", "🟠"},
		{e.Labels.Done, "done", "✅"},
		{e.Labels.NeedsHuman, "human", "❌"},
		// #1109: the gate gets its own section — the #1106 verification
		// gate is the owner's wait, a third thing neither ready work nor
		// the broken state is, so it buckets, renders and counts alone.
		{string(labelstate.LabelHumanVerification), "gate", "🔒"},
		{string(labelstate.LabelTracker), "tracker", "🧩"},
	}
	sp := spinner.Start("querying the queue")
	issues, err := issuesWithLabels(e, repo)
	if err != nil {
		// #1217: a failed mint or a failed issue-list call is never a
		// valid empty board — the die carries the upstream reason (the
		// gh-app-token message, gh's stderr) instead of rendering every
		// section as "(0)".
		sp.Stop()
		return "", DieError{msg: fmt.Sprintf("list: issue list failed: %v", err)}
	}
	sectionRows := make([][]ghIssue, len(sections))
	for _, issue := range issues {
		for _, si := range listBucketsOf(sections, issue) {
			sectionRows[si] = append(sectionRows[si], issue)
		}
	}
	rows := make([][]string, len(sectionRows))
	type rowJob struct {
		section, row int
		issue        ghIssue
	}
	var jobs []rowJob
	for si, sr := range sectionRows {
		rows[si] = make([]string, len(sr))
		for ri, issue := range sr {
			jobs = append(jobs, rowJob{section: si, row: ri, issue: issue})
		}
	}
	// One batched graphql call covers every shown row's extra fetch:
	// human/ready rows get each issue's LABELED_EVENT timeline (#447)
	// and done rows get each issue's linked pull request (#500), which
	// replaces the per-row `gh pr list --search "Closes #N"` calls.
	var labeled, done []int
	seenLabeled := map[int]bool{}
	seenDone := map[int]bool{}
	for _, j := range jobs {
		switch sections[j.section].role {
		case "human", "ready", "blocked":
			if !seenLabeled[j.issue.Number] {
				seenLabeled[j.issue.Number] = true
				labeled = append(labeled, j.issue.Number)
			}
		case "done":
			if !seenDone[j.issue.Number] {
				seenDone[j.issue.Number] = true
				done = append(done, j.issue.Number)
			}
		}
	}
	timelines, prs := listTimelines(e, repo, labeled, done)
	// #862: one batched blocker-state lookup feeds every hold
	// annotation the ready and blocked rows render — the annotation is
	// a computed view of the same facts the pickup walk gates on,
	// never a per-row gh call. A failed batch degrades to empty
	// states: the tokens fall back to the state-unknown form, fail
	// closed, and the hold never disappears for want of evidence.
	holdBlockers := map[int]bool{}
	for si, sr := range sectionRows {
		switch sections[si].role {
		case "ready", "blocked":
			for _, issue := range sr {
				for _, b := range ParseBlockedBy(issue.Body) {
					holdBlockers[b] = true
				}
			}
		}
	}
	holdStates := map[int]string{}
	if len(holdBlockers) > 0 {
		nums := make([]int, 0, len(holdBlockers))
		for n := range holdBlockers {
			nums = append(nums, n)
		}
		sort.Ints(nums)
		if states, err := blockerIssueStates(e, repo, nums); err == nil {
			holdStates = states
		}
	}
	// #1109: one batched sub-issue scan feeds every tracker row's
	// waiting-on-children suffix — the same one-level page the tree
	// renders off, never a per-row gh call. A failed scan degrades to
	// empty counters: the rows keep the bare #1042 tracker marker.
	var trackers []int
	for si, sr := range sectionRows {
		if sections[si].role != "tracker" {
			continue
		}
		for _, issue := range sr {
			trackers = append(trackers, issue.Number)
		}
	}
	tChildren := listTrackerChildren(e, repo, trackers)
	// #1134: the team-mode views map off the same tracker scan, pure —
	// the ledgers and children pages both arrive in the entries, so the
	// mapper runs no gh I/O; a derive miss degrades to the tracker's
	// plain render.
	trackerTeam := trackerTeamStatuses(tChildren, teamLabelNamesOf(e))
	sp.Stop()
	g := new(errgroup.Group)
	g.SetLimit(listGHConcurrency)
	for _, j := range jobs {
		g.Go(func() error {
			rows[j.section][j.row] = listRow(e, sections[j.section].role, sections[j.section].emoji, j.issue, timelines, prs, holdStates, tChildren, trackerTeam)
			return nil
		})
	}
	_ = g.Wait()
	var b strings.Builder
	p := e.HUD
	fmt.Fprintf(&b, "factory list (%s%s%s)\n", p.Or, repo, p.Reset)
	b.WriteString(waveRule(e.HUD, e.WavePhase))
	if line := breakerStatusLine(e); line != "" {
		b.WriteString(line + "\n")
	}
	for si, section := range sections {
		sectionStart := time.Now()
		c := roleColor(p, section.role)
		if len(rows[si]) == 0 {
			b.WriteString(fmt.Sprintf("%s%s (0)\n  %snone%s\n", c, section.label, p.Fer, p.Reset))
		} else {
			fmt.Fprintf(&b, "%s%s (%d)\n", c, section.label, len(rows[si]))
			for _, row := range rows[si] {
				b.WriteString(row)
			}
		}
		t.done(section.role, sectionStart)
	}
	if e.Verbose {
		b.WriteString(fmt.Sprintf("list detail: the log path per issue is the newest session log in %s\n", e.LogDir))
	}
	return b.String(), nil
}

// roleColor picks a section label's color off the role: working wears
// the accent (status.go counts working in Accent too), ready the gold,
// blocked the cuivre — a dependency-blocked row is parked, not
// claimable (#1109), done the polished laiton, human the brique alarm,
// gate the same brique — the owner's wait is the alarm family — and
// tracker the cuivre — the palette's own roles, zero palette stays
// plain.
func roleColor(p theme.Palette, role string) string {
	switch role {
	case "working":
		return p.Accent
	case "ready":
		return p.Or
	case "gate":
		return p.Brique
	case "blocked", "tracker":
		return p.Cuivre
	case "done":
		return p.Laiton
	case "human":
		return p.Brique
	}
	return ""
}

// holdAnnotation renders a ready or blocked row's hold suffix from the
// cited blockers and their batched states (#862): landed blockers
// (CLOSED/MERGED) drop out entirely, verified-open ones render `#N`
// and unresolvable ones `#N (state unknown)`, all in the ascending
// order ParseBlockedBy returns; the phrase verifies before it says
// "open" — a pure-unknown set keeps the bare "blocked by" form — and
// no cited blocker renders no annotation, byte-identical to the
// pre-#862 row.
func holdAnnotation(blockers []int, states map[int]string) string {
	tokens := make([]string, 0, len(blockers))
	verifiedOpen := false
	for _, b := range blockers {
		if blockerIssueResolved(states[b]) {
			continue
		}
		if states[b] == "" {
			tokens = append(tokens, fmt.Sprintf("#%d (state unknown)", b))
		} else {
			tokens = append(tokens, fmt.Sprintf("#%d", b))
			verifiedOpen = true
		}
	}
	if len(tokens) == 0 {
		return ""
	}
	if verifiedOpen {
		return fmt.Sprintf(" · blocked by open %s", strings.Join(tokens, ", "))
	}
	return fmt.Sprintf(" · blocked by %s", strings.Join(tokens, ", "))
}

// listRow renders one row off the two prefetched batch indexes:
// timelines feeds the human/ready/blocked dates, prs the done date;
// ready and blocked rows append the computed hold annotation (#862)
// after the log segment. tChildren feeds the tracker row's
// waiting-on-children suffix (#1109); the gate row (#1109) renders no
// queue machinery at all — the owner's wait needs no dates.
func listRow(e *Env, role, emoji string, issue ghIssue, timelines labeledSinceIndex, prs prLinkIndex, holdStates map[int]string, tChildren map[int]trackerChildren, trackerTeam map[int]teamTrackerStatus) string {
	n := strconv.Itoa(issue.Number)
	logFile := newestLogInDir(e, n)
	since := workingSince(e, n)
	checked, total, ok := checkboxCounts(issue.Body)
	prog := progressText(e, n, role, checked, total, ok)
	p := e.HUD
	logText := orEmpty(logFile, "-")
	var b strings.Builder
	fmt.Fprintf(&b, "  %s#%s%s %s\n", p.Bronze, n, p.Reset, issue.Title)
	switch role {
	case "working":
		fmt.Fprintf(&b, "    %s since %s%s%s · %s%s%s · log %s%s%s\n",
			emoji, p.Bronze, since, p.Reset, p.Fer, prog, p.Reset, p.Fer, logText, p.Reset)
	case "done":
		fmt.Fprintf(&b, "    %s since %s%s%s · done %s%s%s · %s%s%s · log %s%s%s\n",
			emoji, p.Bronze, since, p.Reset, p.Bronze, listDoneSince(prs, n), p.Reset,
			p.Fer, prog, p.Reset, p.Fer, logText, p.Reset)
	case "human":
		fmt.Fprintf(&b, "    %s since %s%s%s · broken %s%s%s · %s%s%s · log %s%s%s\n",
			emoji, p.Bronze, since, p.Reset, p.Bronze, listBrokenSince(e, timelines, n), p.Reset,
			p.Fer, prog, p.Reset, p.Fer, logText, p.Reset)
	case "ready", "blocked":
		armLabel := e.Labels.Ready
		if role == "blocked" {
			armLabel = e.Labels.Blocked
		}
		hold := holdAnnotation(ParseBlockedBy(issue.Body), holdStates)
		fmt.Fprintf(&b, "    %s armed %s%s%s · %s%s%s · log %s%s%s%s\n",
			emoji, p.Bronze, listReadySince(timelines, n, armLabel), p.Reset,
			p.Fer, prog, p.Reset, p.Fer, logText, p.Reset, hold)
	case "tracker":
		// #1042: the tracker marker alone — no state label, no progress
		// machinery (trackers are never claimed, so their progress is
		// the mapped children's, rendered on the tree). #1109: the line
		// suffices its wait — open children render the same cuivre wait
		// the tree does; a failed scan or a fully closed page keeps the
		// bare #1042 marker. #1134: when the comments carry an eligible
		// team plan, the row renders as a team tracker instead — roles,
		// who acts next, one line per slice (the slice states carry the
		// open-children story the wait line used to).
		if st, ok := trackerTeam[issue.Number]; ok {
			b.WriteString(st.listDetail(e, emoji))
			break
		}
		if c := tChildren[issue.Number]; c.total > c.closed {
			fmt.Fprintf(&b, "    %s tracker %s· waiting on open children (%d/%d closed)%s\n",
				emoji, p.Cuivre, c.closed, c.total, p.Reset)
			break
		}
		fmt.Fprintf(&b, "    %s tracker%s\n", emoji, p.Reset)
	case "gate":
		// #1109: the gate row is the owner's wait, not the drainer's —
		// never "armed", never dressed in the ready machinery.
		fmt.Fprintf(&b, "    %s gate · waiting on owner%s\n", emoji, p.Reset)
	}
	return b.String()
}

// listSection is one rendered grouping of the list: the gh label the
// bucket matches (working/ready/… the e.Labels ones, gate the #1106
// constant, tracker the #1039 one), its row role, and the header
// emoji.
type listSection struct {
	label, role, emoji string
}

// listBucketsOf maps one fetched issue onto the section indexes it
// renders under: every section label it carries, each at most once.
// #1042: a tracker parent matches only the tracker section — reconcile
// strips its state labels, and while that heal is in flight the
// residual ready/working arm stays hidden behind the marker (the same
// conflicting-state rule the reconcile applies). #1109: the same
// exclusivity for the gate — a human-verification row is the owner's
// wait, never ready or blocked work in flight, so it matches only the
// gate section; the tracker guard stays first, the two markers on one
// issue reconciling as the tracker.
func listBucketsOf(sections []listSection, issue ghIssue) []int {
	matched := map[int]bool{}
	tracker := isTrackerIssue(issue)
	gate := isGateIssue(issue)
	var out []int
	for _, label := range issue.Labels {
		for si := range sections {
			if sections[si].label != label.Name || matched[si] {
				continue
			}
			if tracker && sections[si].role != "tracker" {
				continue
			}
			if gate && sections[si].role != "gate" {
				continue
			}
			matched[si] = true
			out = append(out, si)
		}
	}
	return out
}

// isTrackerIssue reports whether the fetched issue carries the #1039
// tracker label: an open parent tracking its sub-issues, never queue
// work — the label match is case-insensitive like the renderers'.
func isTrackerIssue(issue ghIssue) bool {
	for _, label := range issue.Labels {
		if strings.EqualFold(label.Name, string(labelstate.LabelTracker)) {
			return true
		}
	}
	return false
}

// isGateIssue reports whether the fetched issue carries the #1106 gate
// label: a verification gate holding the row for its owner, never
// drainer work — the match is case-insensitive like the trackers'.
func isGateIssue(issue ghIssue) bool {
	for _, label := range issue.Labels {
		if strings.EqualFold(label.Name, string(labelstate.LabelHumanVerification)) {
			return true
		}
	}
	return false
}

// issuesWithLabels fetches every open issue once (numbers, titles,
// labels and bodies in one gh call) and bucket them per label; the
// list render never reaches back out to gh for section membership.
// The gh error rides along (#1217): a failed mint or a failed call
// dies through List instead of reading as every section "(0)".
func issuesWithLabels(e *Env, repo string) ([]ghIssue, error) {
	raw, err := GhQueryErr(e, "issue", "list",
		"--repo", repo, "--state", "open",
		"--limit", strconv.Itoa(listBatchMax),
		"--json", "number,title,labels,body")
	if err != nil {
		return nil, err
	}
	var rows []ghIssue
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	issues := make([]ghIssue, 0, len(rows))
	for _, row := range rows {
		if row.Number <= 0 || seen[row.Number] {
			continue
		}
		seen[row.Number] = true
		issues = append(issues, row)
	}
	return issues, nil
}

func linkedPr(e *Env, repo, n string) string {
	return GhQuery(e, "pr", "list",
		"--repo", repo,
		"--search", "Closes #"+n,
		"--state", "all", "--limit", "10",
		"--json", "url,state,createdAt,mergedAt",
		"--jq", jqLinkedPr)
}

func workingSince(e *Env, n string) string {
	logFile := newestLogInDir(e, n)
	if logFile == "" {
		return "unknown"
	}
	return stampToDisplay(logStamp(logFile))
}

func doneSince(e *Env, repo, n string) string {
	return doneDisplay(prFromRow(linkedPr(e, repo, n)))
}

// ghLinkedPr is the url/state/createdAt/mergedAt record jqLinkedPr
// renders from the REST search and the batched snapshot pulls from
// graphql — one shape behind the REST fallback and the batched render.
type ghLinkedPr struct {
	URL       string `json:"url"`
	State     string `json:"state"`
	CreatedAt string `json:"createdAt"`
	MergedAt  string `json:"mergedAt"`
}

// prFromRow adapts a jqLinkedPr search row into the shared record.
func prFromRow(row string) ghLinkedPr {
	fields := strings.Split(row, "\n")
	get := func(i int) string {
		if i < len(fields) {
			return fields[i]
		}
		return ""
	}
	return ghLinkedPr{URL: get(0), State: get(1), CreatedAt: get(2), MergedAt: get(3)}
}

// doneDisplay is a linked PR's "done since" date: its createdAt, else
// "unknown" — the missing-field behavior of the jq path.
func doneDisplay(pr ghLinkedPr) string {
	if pr.CreatedAt == "" {
		return "unknown"
	}
	return isoToDisplay(pr.CreatedAt)
}

// listDoneSince renders a done row's date off the prefetched index, the
// same rendering as the REST doneSince above.
func listDoneSince(prs prLinkIndex, n string) string {
	return doneDisplay(prFromRow(prs[n]))
}

func brokenSince(e *Env, repo, n string) string {
	events := GhQuery(e, "api", "repos/"+repo+"/issues/"+n+"/timeline", "--paginate",
		"--jq", jqBrokenAt(e.Labels.NeedsHuman))
	lines := sortLines(events)
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		return isoToDisplay(lines[len(lines)-1])
	}
	return logMtimeFallback(e, n)
}

// logMtimeFallback is the shared last-ditch stand-in for a "since"
// date: the newest session log's UTC mtime, else "unknown".
func logMtimeFallback(e *Env, n string) string {
	logFile := newestLogInDir(e, n)
	if logFile != "" {
		if info, err := os.Stat(logFile); err == nil {
			e.trace.disk("stat " + logFile)
			return info.ModTime().UTC().Format("2006-01-02 15:04")
		}
	}
	return "unknown"
}

func readySince(e *Env, repo, n string) string {
	events := GhQuery(e, "api", "repos/"+repo+"/issues/"+n+"/timeline", "--paginate",
		"--jq", jqBrokenAt(e.Labels.Ready))
	lines := sortLines(events)
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		return isoToDisplay(lines[len(lines)-1])
	}
	return "unknown"
}

const (
	labeledTimelineWindow = 50

	// showCrossTimelineWindow bounds show's CROSS_REFERENCED_EVENT fetch:
	// the REST linked-PR search it replaces caps at 10 rows too.
	showCrossTimelineWindow = 10

	// linkedPRTimelineWindow caps each done issue's CONNECTED_EVENT
	// timeline the way labeledTimelineWindow caps the label timeline:
	// the newest 50 connected events, newest-created linked pull
	// request wins.
	linkedPRTimelineWindow = 50

	// listBatchMax caps the batched issue count — the same ceiling
	// issuesWithLabels puts on `gh issue list --limit`.
	listBatchMax = 1000

	// trackerChildrenWindow caps each tracker's one-level sub-issue
	// page (#1109) the way the show-tree wave caps its own (#618):
	// graphql refuses the connection without a bound, and totalCount
	// carries the full count past the window anyway.
	trackerChildrenWindow = 50

	// #1134: the team-mode rider windows — trackerLabelWindow is the
	// per-child label page both selecters carry, trackerCommentWindow
	// the per-tracker comment ledger (the verdict + teamplan fences
	// live in the newest comments; the ledger arrives oldest→newest
	// either way, so lastFenced keeps its REST-ledger order).
	trackerLabelWindow   = 20
	trackerCommentWindow = 50
)

const labeledTimelineItems = `labeled: timelineItems(last: %d, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } }`

const crossReferencedItems = `cross: timelineItems(last: %d, itemTypes: [CROSS_REFERENCED_EVENT]) { nodes { ... on CrossReferencedEvent { willCloseTarget source { ... on PullRequest { url state createdAt mergedAt } } } } }`

// labeledTimelineQuery builds one batched graphql document: an aliased
// issue per shown row, each fetching its LABELED_EVENT timeline nodes —
// one gh round-trip for the whole list instead of one --paginate call
// per row (#447).
func labeledTimelineQuery(repo string, numbers []int) string {
	owner, name, _ := strings.Cut(repo, "/")
	issues := make([]string, len(numbers))
	for i, n := range numbers {
		issues[i] = fmt.Sprintf(`i%d: issue(number: %d) { %s }`, n, n, fmt.Sprintf(labeledTimelineItems, labeledTimelineWindow))
	}
	return fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { %s } }`,
		strconv.Quote(owner), strconv.Quote(name), strings.Join(issues, " "))
}

// showTimelineQuery builds show's single graphql document: each aliased
// issue fetches its LABELED_EVENT timeline (the brokenSince source) and
// its will-close cross-referenced pull requests (the pr line and
// doneSince source) — one round-trip for the whole render (#503).
func showTimelineQuery(repo string, numbers []int) string {
	owner, name, _ := strings.Cut(repo, "/")
	issues := make([]string, len(numbers))
	for i, n := range numbers {
		issues[i] = fmt.Sprintf(`i%d: issue(number: %d) { %s %s }`, n, n,
			fmt.Sprintf(labeledTimelineItems, labeledTimelineWindow),
			fmt.Sprintf(crossReferencedItems, showCrossTimelineWindow))
	}
	return fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { %s } }`,
		strconv.Quote(owner), strconv.Quote(name), strings.Join(issues, " "))
}

// listTimelineQuery builds one batched graphql document covering every
// shown row's extra fetch: an aliased issue per batch number, each
// carrying the fields that row needs — human/ready issues a
// LABELED_EVENT timeline (#447), done issues a CONNECTED_EVENT timeline
// reduced to the linked pull request (#500); an issue sitting in both
// sections carries both fields. One gh round-trip for the whole list.
//
// Windows: each timeline is capped at the newest window events and the
// batch at listBatchMax issues, so the worst document walks
// listBatchMax · (1 + labeledTimelineWindow + linkedPRTimelineWindow) =
// 101000 nodes, inside GitHub's 500000-node traversal cap
// (TestListTimelineQueryNodeBudget pins the arithmetic).
func listTimelineQuery(repo string, labeled, done []int) string {
	owner, name, _ := strings.Cut(repo, "/")
	labeledSet := make(map[int]bool, len(labeled))
	doneSet := make(map[int]bool, len(done))
	for _, n := range labeled {
		labeledSet[n] = true
	}
	for _, n := range done {
		doneSet[n] = true
	}
	seen := map[int]bool{}
	var issues []string
	add := func(n int) {
		if seen[n] {
			return
		}
		seen[n] = true
		var fields []string
		if labeledSet[n] {
			fields = append(fields, fmt.Sprintf(
				`labeled: timelineItems(last: %d, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } }`,
				labeledTimelineWindow))
		}
		if doneSet[n] {
			fields = append(fields, fmt.Sprintf(
				`prs: timelineItems(last: %d, itemTypes: [CONNECTED_EVENT]) { nodes { ... on ConnectedEvent { subject { ... on PullRequest { url state createdAt mergedAt } } } } }`,
				linkedPRTimelineWindow))
		}
		issues = append(issues, fmt.Sprintf(`i%d: issue(number: %d) { %s }`, n, n, strings.Join(fields, " ")))
	}
	for _, n := range labeled {
		add(n)
	}
	for _, n := range done {
		add(n)
	}
	return fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { %s } }`,
		strconv.Quote(owner), strconv.Quote(name), strings.Join(issues, " "))
}

type ghTimelineEvent struct {
	CreatedAt string   `json:"createdAt"`
	Label     *ghLabel `json:"label"`
}

type ghConnectedEvent struct {
	Subject *ghPullRequest `json:"subject"`
}

type ghPullRequest struct {
	URL       string `json:"url"`
	State     string `json:"state"`
	CreatedAt string `json:"createdAt"`
	MergedAt  string `json:"mergedAt"`
}

type ghLabeledTimeline struct {
	Labeled struct {
		Nodes []ghTimelineEvent `json:"nodes"`
	} `json:"labeled"`
	Cross struct {
		Nodes []ghCrossRefEvent `json:"nodes"`
	} `json:"cross"`
}

type ghIssueTimelines struct {
	ghLabeledTimeline
	PRs struct {
		Nodes []ghConnectedEvent `json:"nodes"`
	} `json:"prs"`
}

// ghCrossRefEvent is a CROSS_REFERENCED_EVENT timeline node: an issue
// or pull request whose text references this issue, with
// willCloseTarget true when closing it would close this issue — the
// graphql counterpart of `gh pr list --search "Closes #N"`. The list
// response shape never reads Cross; only the show query selects it.
type ghCrossRefEvent struct {
	WillCloseTarget bool        `json:"willCloseTarget"`
	Source          *ghLinkedPr `json:"source"`
}

type ghTimelineResp struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Data struct {
		Repository map[string]ghIssueTimelines `json:"repository"`
	} `json:"data"`
}

// labeledSinceIndex maps issue number (as rendered) → label name → the
// newest LABELED_EVENT timestamp the batched timeline call returned.
type labeledSinceIndex map[string]map[string]string

// prLinkIndex maps issue number (as rendered) → the linked pull request
// payload — the same four \n-joined lines the REST `--jq` filter emits
// (url, state, createdAt, mergedAt) — so a done row renders exactly
// like the REST path did.
type prLinkIndex map[string]string

// pickLinkedPR walks one issue's CONNECTED_EVENT subjects and returns
// the linked pull request payload: the newest-created PR with a
// non-empty url wins, regardless of the window's ordering. Subjects
// that are not pull requests (no subject, no url) are skipped; no
// eligible event yields "" — the row renders "unknown".
func pickLinkedPR(nodes []ghConnectedEvent) string {
	best := ""
	created := ""
	for _, node := range nodes {
		if node.Subject == nil || node.Subject.URL == "" {
			continue
		}
		if node.Subject.CreatedAt < created {
			continue
		}
		created = node.Subject.CreatedAt
		best = strings.Join([]string{
			node.Subject.URL,
			node.Subject.State,
			node.Subject.CreatedAt,
			node.Subject.MergedAt,
		}, "\n")
	}
	return best
}

func (ix labeledSinceIndex) at(n, label string) string {
	if ts, ok := ix[n][label]; ok {
		return isoToDisplay(ts)
	}
	return ""
}

// listTimelines makes the one batched graphql call for the whole
// list and reduces each aliased response entry: labeled events to the
// newest timestamp per label — lexicographic max of createdAt, the same
// entry the jq `… | last // empty` filter picked from the REST
// timeline's chronological ordering (#447) — and connected events to
// the linked pull request (#500). Any failure (empty batch, gh error,
// parse miss) degrades to empty indexes so the rows keep their
// existing fallbacks; a GraphQL errors[] object is treated as such a
// failure.
func listTimelines(e *Env, repo string, labeled, done []int) (labeledSinceIndex, prLinkIndex) {
	if len(labeled) == 0 && len(done) == 0 {
		return nil, nil
	}
	raw, err := GhApp(e, "api", "graphql", "-f", "query="+listTimelineQuery(repo, labeled, done))
	if err != nil {
		return nil, nil
	}
	var resp ghTimelineResp
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, nil
	}
	if len(resp.Errors) > 0 || resp.Data.Repository == nil {
		return nil, nil
	}
	timelines := labeledSinceIndex{}
	prs := prLinkIndex{}
	for alias, issue := range resp.Data.Repository {
		n := strings.TrimPrefix(alias, "i")
		if _, err := strconv.Atoi(n); err != nil {
			continue
		}
		per := map[string]string{}
		for _, node := range issue.Labeled.Nodes {
			if node.Label == nil || node.CreatedAt == "" {
				continue
			}
			if cur, ok := per[node.Label.Name]; !ok || node.CreatedAt > cur {
				per[node.Label.Name] = node.CreatedAt
			}
		}
		if len(per) > 0 {
			timelines[n] = per
		}
		if link := pickLinkedPR(issue.PRs.Nodes); link != "" {
			prs[n] = link
		}
	}
	return timelines, prs
}

// trackerChildren carries the #1109 waiting-on-children counters a
// tracker row's suffix renders off — the one-level sub-issue page's
// totalCount and how many children closed — plus #1134's nodes slice:
// the page's children as scanned (number, title, state, body, labels),
// the raw material the team slice states map off. comments rides
// along: the tracker comment ledger the team detection scans. A failed
// scan contributes no entry and the row keeps the bare marker.
type trackerChildren struct {
	closed, total int
	nodes         []ghSubState
	comments      []reconComment
}

// ghTrackerChildrenResp mirrors ghTimelineResp: the batched children
// document's wrapper, degraded quietly — errors[] and a missing
// repository both empty the counters.
type ghTrackerChildrenResp struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Data struct {
		Repository map[string]ghSubIssueNode `json:"repository"`
	} `json:"data"`
}

// ghSubIssueNode is one alias issue-node of the children scan — the
// issue object whose `subIssues` field is the one-level child page
// (totalCount plus the children's number, title, state, body and
// labels — the page #1134 reads the team slice states and the #1109
// counts off) and whose `comments` field is the tracker's own comment
// ledger, the second rider (the team fence scan). A
// gqltree-<N> fixture (the show-tree wave's shape) decodes into it: a
// thinner fixture leaves the newer fields zero (the counts keep
// working off state alone, the team detection degrades to the plain
// render).
type ghSubIssueNode struct {
	SubIssues struct {
		TotalCount int          `json:"totalCount"`
		Nodes      []ghSubState `json:"nodes"`
	} `json:"subIssues"`
	Comments struct {
		Nodes []reconComment `json:"nodes"`
	} `json:"comments"`
}

type ghSubState struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Body   string `json:"body"`
	Labels struct {
		Nodes []ghLabel `json:"nodes"`
	} `json:"labels"`
}

// listTrackerChildren batch-scans the trackers' one-level sub-issue
// pages and reduces each to its closed and total child counts — the
// same quiet-degrade contract as listTimelines: an empty batch, a gh
// error, a parse miss, a GraphQL errors[] object or a missing
// repository all degrade to an empty map so the tracker rows keep
// their bare markers.
func listTrackerChildren(e *Env, repo string, numbers []int) map[int]trackerChildren {
	out := map[int]trackerChildren{}
	if len(numbers) == 0 {
		return out
	}
	owner, name, _ := strings.Cut(repo, "/")
	seen := map[int]bool{}
	issues := make([]string, 0, len(numbers))
	for _, n := range numbers {
		if seen[n] {
			continue
		}
		seen[n] = true
		issues = append(issues, fmt.Sprintf(
			`i%d: issue(number: %d) { subIssues(first: %d) { totalCount nodes { number title state body labels(first: %d) { nodes { name } } } } comments(last: %d) { nodes { body } } }`,
			n, n, trackerChildrenWindow, trackerLabelWindow, trackerCommentWindow))
	}
	raw, err := GhApp(e, "api", "graphql", "-f", "query="+
		fmt.Sprintf(`{ repository(owner: %s, name: %s) { %s } }`,
			strconv.Quote(owner), strconv.Quote(name), strings.Join(issues, " ")))
	if err != nil {
		return out
	}
	var resp ghTrackerChildrenResp
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return out
	}
	if len(resp.Errors) > 0 || resp.Data.Repository == nil {
		return out
	}
	for alias, page := range resp.Data.Repository {
		n, err := strconv.Atoi(strings.TrimPrefix(alias, "i"))
		if err != nil {
			continue
		}
		// A totalCount of zero (a tracker with no children) lands here
		// too — the row reads it as nothing to wait on and stays bare.
		// #1134: the scanned children and comment ledger ride along
		// for the team render.
		out[n] = trackerChildren{
			closed:   closedSubIssues(page.SubIssues.Nodes),
			total:    page.SubIssues.TotalCount,
			nodes:    page.SubIssues.Nodes,
			comments: page.Comments.Nodes,
		}
	}
	return out
}

// closedSubIssues counts the CLOSED children of one scanned sub-issue
// page — the same reduction the comment-ledger-free #1109 counters ran
// before #1134, shared now with the status snapshot's inline page.
func closedSubIssues(subs []ghSubState) int {
	closed := 0
	for _, sub := range subs {
		if strings.EqualFold(sub.State, "CLOSED") {
			closed++
		}
	}
	return closed
}

// listBrokenSince renders a human row's "broken" date off the batched
// index, falling back exactly like the REST path: newest session-log
// mtime, then "unknown".
func listBrokenSince(e *Env, timelines labeledSinceIndex, n string) string {
	if since := timelines.at(n, e.Labels.NeedsHuman); since != "" {
		return since
	}
	return logMtimeFallback(e, n)
}

// listReadySince arms a ready row's "armed" date off the batched index.
func listReadySince(timelines labeledSinceIndex, n, label string) string {
	if since := timelines.at(n, label); since != "" {
		return since
	}
	return "unknown"
}

// linkedPullIndex maps issue number (as rendered) → the newest
// will-close cross-referenced pull request the batched call returned.
type linkedPullIndex map[string]ghLinkedPr

// reduceTimelines turns a batched timeline response into the shared
// indexes: per-label newest labeled-event timestamps, and per-issue
// newest will-close cross-referenced pull request. Aliases that are
// not `i<number>` are skipped, as are labeled nodes without a label or
// timestamp; labeled events reduce to the lexicographic max createdAt
// per label (the entry the jq `… | last // empty` filter picked from
// the REST timeline's chronological ordering); pull requests likewise
// reduce to the newest createdAt, keeping the state field as graphql
// delivered it so the render matches the REST row byte-for-byte.
func reduceTimelines(repo map[string]ghIssueTimelines) (labeledSinceIndex, linkedPullIndex) {
	labeled := labeledSinceIndex{}
	pulls := linkedPullIndex{}
	for alias, issue := range repo {
		n := strings.TrimPrefix(alias, "i")
		if _, err := strconv.Atoi(n); err != nil {
			continue
		}
		per := map[string]string{}
		for _, node := range issue.Labeled.Nodes {
			if node.Label == nil || node.CreatedAt == "" {
				continue
			}
			if cur, ok := per[node.Label.Name]; !ok || node.CreatedAt > cur {
				per[node.Label.Name] = node.CreatedAt
			}
		}
		if len(per) > 0 {
			labeled[n] = per
		}
		for _, node := range issue.Cross.Nodes {
			if node.Source == nil || !node.WillCloseTarget || node.Source.URL == "" {
				continue
			}
			pr := ghLinkedPr{
				URL:       node.Source.URL,
				State:     node.Source.State,
				CreatedAt: node.Source.CreatedAt,
				MergedAt:  node.Source.MergedAt,
			}
			if cur, ok := pulls[n]; !ok || pr.CreatedAt > cur.CreatedAt {
				pulls[n] = pr
			}
		}
	}
	return labeled, pulls
}

// showSnapshot makes show's one batched graphql call and reduces the
// response into the labeled timeline index and the linked-PR index —
// a single-issue render's single gh round-trip (#503). Unlike the list
// row family it degrades loudly: gh errors, unparseable bodies,
// graphql errors[] and a missing repository all surface as errors so
// Show can warn and fall back to the REST path.
func showSnapshot(e *Env, repo string, numbers []int) (labeledSinceIndex, linkedPullIndex, error) {
	if len(numbers) == 0 {
		return nil, nil, errors.New("empty issue batch")
	}
	raw, err := GhApp(e, "api", "graphql", "-f", "query="+showTimelineQuery(repo, numbers))
	if err != nil {
		return nil, nil, err
	}
	var resp ghTimelineResp
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, nil, err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, gqlErr := range resp.Errors {
			msgs[i] = gqlErr.Message
		}
		return nil, nil, fmt.Errorf("graphql errors[]: %s", strings.Join(msgs, "; "))
	}
	if resp.Data.Repository == nil {
		return nil, nil, errors.New("graphql response has no repository")
	}
	labeled, pulls := reduceTimelines(resp.Data.Repository)
	return labeled, pulls, nil
}
