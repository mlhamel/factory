package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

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
	sections := []struct {
		label, role, emoji string
	}{
		{e.Labels.Working, "working", "🔄"},
		{e.Labels.Ready, "ready", "🟢"},
		{e.Labels.Done, "done", "✅"},
		{e.Labels.NeedsHuman, "human", "❌"},
	}
	issues := issuesWithLabels(e, repo)
	sectionRows := make([][]ghIssue, len(sections))
	for _, issue := range issues {
		matched := map[int]bool{}
		for _, label := range issue.Labels {
			for si := range sections {
				if sections[si].label == label.Name && !matched[si] {
					matched[si] = true
					sectionRows[si] = append(sectionRows[si], issue)
				}
			}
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
	// One batched graphql call covers every shown human/ready row: it
	// fetches each issue's LABELED_EVENT timeline once, replacing the
	// per-row `gh api …/timeline --paginate` round-trips (#447).
	var batch []int
	seenBatch := map[int]bool{}
	for _, j := range jobs {
		role := sections[j.section].role
		if (role == "human" || role == "ready") && !seenBatch[j.issue.Number] {
			seenBatch[j.issue.Number] = true
			batch = append(batch, j.issue.Number)
		}
	}
	timelines := labeledTimelines(e, repo, batch)
	g := new(errgroup.Group)
	g.SetLimit(listGHConcurrency)
	for _, j := range jobs {
		g.Go(func() error {
			rows[j.section][j.row] = listRow(e, repo, sections[j.section].role, sections[j.section].emoji, j.issue, timelines)
			return nil
		})
	}
	_ = g.Wait()
	var b strings.Builder
	p := e.HUD
	fmt.Fprintf(&b, "queue list (%s%s%s)\n", p.Or, repo, p.Reset)
	b.WriteString(waveRule(e.HUD, e.WavePhase))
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
// done the polished laiton, human the brique alarm — the palette's own
// roles, zero palette stays plain.
func roleColor(p theme.Palette, role string) string {
	switch role {
	case "working":
		return p.Accent
	case "ready":
		return p.Or
	case "done":
		return p.Laiton
	case "human":
		return p.Brique
	}
	return ""
}

func listRow(e *Env, repo, role, emoji string, issue ghIssue, timelines labeledSinceIndex) string {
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
			emoji, p.Bronze, since, p.Reset, p.Bronze, doneSince(e, repo, n), p.Reset,
			p.Fer, prog, p.Reset, p.Fer, logText, p.Reset)
	case "human":
		fmt.Fprintf(&b, "    %s since %s%s%s · broken %s%s%s · %s%s%s · log %s%s%s\n",
			emoji, p.Bronze, since, p.Reset, p.Bronze, listBrokenSince(e, timelines, n), p.Reset,
			p.Fer, prog, p.Reset, p.Fer, logText, p.Reset)
	case "ready":
		fmt.Fprintf(&b, "    %s armed %s%s%s · %s%s%s · log %s%s%s\n",
			emoji, p.Bronze, listReadySince(timelines, n, e.Labels.Ready), p.Reset,
			p.Fer, prog, p.Reset, p.Fer, logText, p.Reset)
	}
	return b.String()
}

// issuesWithLabels fetches every open issue once (numbers, titles,
// labels and bodies in one gh call) and bucket them per label; the
// list render never reaches back out to gh for section membership.
func issuesWithLabels(e *Env, repo string) []ghIssue {
	raw := GhQuery(e, "issue", "list",
		"--repo", repo, "--state", "open",
		"--limit", "1000",
		"--json", "number,title,labels,body")
	var rows []ghIssue
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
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
	return issues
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

const labeledTimelineWindow = 50

// showCrossTimelineWindow bounds show's CROSS_REFERENCED_EVENT fetch:
// the REST linked-PR search it replaces caps at 10 rows too.
const showCrossTimelineWindow = 10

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

type ghTimelineEvent struct {
	CreatedAt string   `json:"createdAt"`
	Label     *ghLabel `json:"label"`
}

type ghLabeledTimeline struct {
	Labeled struct {
		Nodes []ghTimelineEvent `json:"nodes"`
	} `json:"labeled"`
	Cross struct {
		Nodes []ghCrossRefEvent `json:"nodes"`
	} `json:"cross"`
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
		Repository map[string]ghLabeledTimeline `json:"repository"`
	} `json:"data"`
}

// labeledSinceIndex maps issue number (as rendered) → label name → the
// newest LABELED_EVENT timestamp the batched timeline call returned.
type labeledSinceIndex map[string]map[string]string

func (ix labeledSinceIndex) at(n, label string) string {
	if ts, ok := ix[n][label]; ok {
		return isoToDisplay(ts)
	}
	return ""
}

// labeledTimelines makes the one batched graphql call for the whole
// batch and reduces each issue's labeled events to the newest timestamp
// per label — lexicographic max of createdAt, the same entry the
// jq `… | last // empty` filter picked from the REST timeline's
// chronological ordering. Any failure (empty batch, gh error, parse
// miss) degrades to a nil index so the rows keep their existing
// fallbacks; a GraphQL errors[] object is treated as such a failure.
func labeledTimelines(e *Env, repo string, numbers []int) labeledSinceIndex {
	if len(numbers) == 0 {
		return nil
	}
	raw, err := GhApp(e, "api", "graphql", "-f", "query="+labeledTimelineQuery(repo, numbers))
	if err != nil {
		return nil
	}
	var resp ghTimelineResp
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil
	}
	if len(resp.Errors) > 0 || resp.Data.Repository == nil {
		return nil
	}
	labeled, _ := reduceTimelines(resp.Data.Repository)
	return labeled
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
func reduceTimelines(repo map[string]ghLabeledTimeline) (labeledSinceIndex, linkedPullIndex) {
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
