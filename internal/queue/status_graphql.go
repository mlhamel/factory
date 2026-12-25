package queue

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/labelstate"
)

const (
	statusWorkingWindow = 10
	statusTrackerWindow = 10
	statusPullWindow    = 100
	statusReviewWindow  = 50
	statusCommentWindow = 50
	statusClosingWindow = 5
)

// statusOverviewQuery builds one batched graphql document carrying the
// ready/working/blocked/gates counts (the #1109 aliases), the
// working-issue bodies, the open
// #1039 tracker parents — each with the comment ledger and one-level
// sub-issue page the team render maps off, inline so the whole
// snapshot stays one round-trip — and every open pull request with its
// review threads and conversation — one gh round-trip for the whole
// status instead of the per-PR REST fan-out.
func statusOverviewQuery(repo string, labels Labels) string {
	owner, name, _ := strings.Cut(repo, "/")
	return fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { ready: issues(labels: [%s], states: [OPEN]) { totalCount } %s workingTasks: issues(labels: [%s], states: [OPEN], first: %d) { totalCount nodes { number body } } trackers: issues(labels: [%s], states: [OPEN], first: %d) { totalCount nodes { number comments(last: %d) { nodes { body } } subIssues(first: %d) { totalCount nodes { number title state body labels(first: %d) { nodes { name } } } } } } pullRequests(first: %d, states: [OPEN]) { nodes { number body author { login } reviews(last: %d) { nodes { databaseId submittedAt body author { login } comments(last: %d) { nodes { databaseId createdAt body path line originalLine author { login } } } } } comments(last: %d) { nodes { databaseId createdAt body author { login } } } closingIssuesReferences(first: %d) { nodes { number body } } } %s } } }`,
		strconv.Quote(owner), strconv.Quote(name),
		strconv.Quote(labels.Ready), statusGateAliases(labels),
		strconv.Quote(labels.Working), statusWorkingWindow,
		strconv.Quote(string(labelstate.LabelTracker)), statusTrackerWindow,
		statusCommentWindow, trackerChildrenWindow, trackerLabelWindow,
		statusPullWindow, statusReviewWindow, statusReviewWindow,
		statusCommentWindow, statusClosingWindow,
		statusConflictAliases(labels),
	)
}

// statusGateAliases emits the two count aliases the #1109 state split
// needs: `blocked:` measures the agent-blocked rows — open blocked-by
// edges, parked and never claimable — and `gates:` the
// human-verification rows, the owner's wait. #1109 re-pointed
// `blocked:`; it measured needs-human, so the parked work and the
// owner's wait conflated under one number. Each alias is emitted only
// when its label is set — a partially customised env keeps a valid
// document, and a fixture without an absorbed key unmarshals as zero,
// so absence is silent.
func statusGateAliases(labels Labels) string {
	var out []string
	for _, alias := range []struct {
		alias, label string
	}{
		{"blocked", labels.Blocked},
		{"gates", string(labelstate.LabelHumanVerification)},
	} {
		if alias.label == "" {
			continue
		}
		out = append(out, fmt.Sprintf(
			"%s: issues(labels: [%s], states: [OPEN]) { totalCount }",
			alias.alias, strconv.Quote(alias.label)))
	}
	return strings.Join(out, " ")
}

// statusConflictAliases appends one alias per ready+outranker label
// pair the reconcile ladder resolves. GitHub's issues(labels: [...])
// filter is AND, so each measures ready-flagged open issues a pass
// never claims: needs-human and agent-blocked outrank ready.
// Needs-triage no longer does (#989) — ready outranks the triage reset
// and the next pass heals the pair to ready — but the alias keeps
// counting the drift as observed, before the pass heals it. Aliases
// are emitted only for non-empty labels — a
// partially customised env keeps a valid document — and a fixture
// without an absorbed key unmarshals as zero, so absence is silent.
func statusConflictAliases(labels Labels) string {
	pairs := []struct {
		alias string
		label string
	}{
		{"conflictTriage", labels.Triage},
		{"conflictHuman", labels.NeedsHuman},
		{"conflictBlocked", labels.Blocked},
	}
	var out []string
	for _, p := range pairs {
		if labels.Ready == "" || p.label == "" {
			continue
		}
		out = append(out, fmt.Sprintf(
			"%s: issues(labels: [%s, %s], states: [OPEN]) { totalCount }",
			p.alias, strconv.Quote(labels.Ready), strconv.Quote(p.label)))
	}
	return strings.Join(out, " ")
}

type statusOverviewResp struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Data struct {
		Repository *statusGqlRepository `json:"repository"`
	} `json:"data"`
}

type statusGqlRepository struct {
	Ready struct {
		TotalCount int `json:"totalCount"`
	} `json:"ready"`
	Blocked struct {
		TotalCount int `json:"totalCount"`
	} `json:"blocked"`
	Gates struct {
		TotalCount int `json:"totalCount"`
	} `json:"gates"`
	WorkingTasks struct {
		TotalCount int `json:"totalCount"`
		Nodes      []struct {
			Number int    `json:"number"`
			Body   string `json:"body"`
		} `json:"nodes"`
	} `json:"workingTasks"`
	Trackers struct {
		TotalCount int `json:"totalCount"`
		Nodes      []struct {
			Number int `json:"number"`
			// #1134: the ledger (the verdict + teamplan fences) and the
			// one-level sub-issue page ride the same node, inline — the
			// team view maps off them with zero extra gh calls. The
			// node's `subIssues` key is the flat totalCount + nodes page
			// itself, NOT list.go's issue-node wrapper (whose `subIssues`
			// sits one level deeper) — typing it as that wrapper decoded
			// the real page into a struct with no matching keys. A
			// fixture without either rider decodes zero and the tracker
			// keeps its plain render.
			Comments struct {
				Nodes []reconComment `json:"nodes"`
			} `json:"comments"`
			SubIssues struct {
				TotalCount int          `json:"totalCount"`
				Nodes      []ghSubState `json:"nodes"`
			} `json:"subIssues"`
		} `json:"nodes"`
	} `json:"trackers"`
	ConflictTriage struct {
		TotalCount int `json:"totalCount"`
	} `json:"conflictTriage"`
	ConflictHuman struct {
		TotalCount int `json:"totalCount"`
	} `json:"conflictHuman"`
	ConflictBlocked struct {
		TotalCount int `json:"totalCount"`
	} `json:"conflictBlocked"`
	PullRequests struct {
		Nodes []statusGqlPull `json:"nodes"`
	} `json:"pullRequests"`
}

type statusGqlLogin struct {
	Login string `json:"login"`
}

type statusGqlReviewComment struct {
	DatabaseId   int            `json:"databaseId"`
	CreatedAt    string         `json:"createdAt"`
	Body         string         `json:"body"`
	Path         string         `json:"path"`
	Line         *int           `json:"line"`
	OriginalLine *int           `json:"originalLine"`
	Author       statusGqlLogin `json:"author"`
}

type statusGqlReview struct {
	DatabaseId  int            `json:"databaseId"`
	SubmittedAt string         `json:"submittedAt"`
	Body        string         `json:"body"`
	Author      statusGqlLogin `json:"author"`
	Comments    struct {
		Nodes []statusGqlReviewComment `json:"nodes"`
	} `json:"comments"`
}

type statusGqlIssueComment struct {
	DatabaseId int            `json:"databaseId"`
	CreatedAt  string         `json:"createdAt"`
	Body       string         `json:"body"`
	Author     statusGqlLogin `json:"author"`
}

type statusGqlIssueRef struct {
	Number int    `json:"number"`
	Body   string `json:"body"`
}

type statusGqlPull struct {
	Number  int            `json:"number"`
	Body    string         `json:"body"`
	Author  statusGqlLogin `json:"author"`
	Reviews struct {
		Nodes []statusGqlReview `json:"nodes"`
	} `json:"reviews"`
	Comments struct {
		Nodes []statusGqlIssueComment `json:"nodes"`
	} `json:"comments"`
	ClosingIssuesReferences struct {
		Nodes []statusGqlIssueRef `json:"nodes"`
	} `json:"closingIssuesReferences"`
}

type statusTask struct {
	number string
	body   string
}

type statusClosing struct {
	number string
	body   string
}

type statusPr struct {
	number  string
	author  string
	body    string
	rows    string
	closing []statusClosing
}

type statusSnapshot struct {
	ready        int
	working      int
	blocked      int
	gates        int
	conflict     int
	workingTasks []statusTask
	trackers     []statusTask
	// trackerKids keys the #1134 team data by tracker number: the
	// inline ledger and one-level page the tracker's status line maps
	// off. A tracker with no entry (or a zero entry) keeps the plain
	// marker.
	trackerKids map[int]trackerChildren
	prs         []statusPr
}

func fetchStatusSnapshot(e *Env, repo string, labels Labels) *statusSnapshot {
	out, err := GhApp(e, "api", "graphql", "-f", "query="+statusOverviewQuery(repo, labels))
	if err != nil {
		return nil
	}
	var resp statusOverviewResp
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		return nil
	}
	if len(resp.Errors) > 0 || resp.Data.Repository == nil {
		return nil
	}
	return statusSnapshotFrom(e, &resp)
}

func statusSnapshotFrom(e *Env, resp *statusOverviewResp) *statusSnapshot {
	repo := resp.Data.Repository
	snap := &statusSnapshot{
		ready:       repo.Ready.TotalCount,
		blocked:     repo.Blocked.TotalCount,
		gates:       repo.Gates.TotalCount,
		working:     repo.WorkingTasks.TotalCount,
		conflict:    repo.ConflictTriage.TotalCount + repo.ConflictHuman.TotalCount + repo.ConflictBlocked.TotalCount,
		trackerKids: map[int]trackerChildren{},
	}
	for _, n := range repo.WorkingTasks.Nodes {
		snap.workingTasks = append(snap.workingTasks, statusTask{
			number: strconv.Itoa(n.Number),
			body:   n.Body,
		})
	}
	for _, n := range repo.Trackers.Nodes {
		snap.trackers = append(snap.trackers, statusTask{
			number: strconv.Itoa(n.Number),
		})
		// #1134: both riders land in the kid entry — an empty ledger
		// or childless page decodes zero and the plain marker stays;
		// only an eligible fence pair turns the line into a team.
		snap.trackerKids[n.Number] = trackerChildren{
			closed:   closedSubIssues(n.SubIssues.Nodes),
			total:    n.SubIssues.TotalCount,
			nodes:    n.SubIssues.Nodes,
			comments: n.Comments.Nodes,
		}
	}
	for _, pr := range repo.PullRequests.Nodes {
		if !botUserMatches(pr.Author.Login, e.BotUser) {
			continue
		}
		snap.prs = append(snap.prs, statusPr{
			number:  strconv.Itoa(pr.Number),
			author:  pr.Author.Login,
			body:    pr.Body,
			rows:    reviewRowsTsv(pr),
			closing: statusClosingFrom(pr.ClosingIssuesReferences.Nodes),
		})
	}
	return snap
}

func statusClosingFrom(nodes []statusGqlIssueRef) []statusClosing {
	closing := make([]statusClosing, 0, len(nodes))
	for _, n := range nodes {
		closing = append(closing, statusClosing{
			number: strconv.Itoa(n.Number),
			body:   n.Body,
		})
	}
	return closing
}

// statusLabelsUsable guards the batched fetch: the overview query
// filters issues by all three queue labels, so an unset label keeps
// the REST fallback. The tracker label is the fixed #1039 constant
// (labelstate.LabelTracker), so it never gates.
func statusLabelsUsable(labels Labels) bool {
	return labels.Ready != "" && labels.Working != "" && labels.NeedsHuman != ""
}

// prStatusStateFromReview renders the watermark state: input is the
// escaped TSV row stream — jq output under the REST path, hydrated in
// Go from the snapshot — inputErr the prReviewInputsErr failure ("?").
func prStatusStateFromReview(e *Env, n int, input string, inputErr error) string {
	if inputErr != nil {
		return "?"
	}
	wm := reviewWatermark(e.ReviewStateFile, strconv.Itoa(n))
	if pending := reviewPendingRows(reviewFilterHuman(input, e.BotUser), wm); pending != "" {
		k := strings.Count(strings.TrimRight(pending, "\n"), "\n") + 1
		if k == 1 {
			return "1 new human comment, handled at the next pass"
		}
		return fmt.Sprintf("%d new human comments, handled at the next pass", k)
	}
	if clock := lastReviewClock(e, strconv.Itoa(n)); clock != "" {
		return "caught up (last review session " + clock + ")"
	}
	return "caught up"
}

func prStatusStateFromSnap(e *Env, repo string, pr statusPr) string {
	n, _ := strconv.Atoi(pr.number)
	if reviewRunning(e, repo, n) {
		return "review in progress"
	}
	return prStatusStateFromReview(e, n, pr.rows, nil)
}

func prStatusLineFromSnap(e *Env, repo string, pr statusPr) string {
	n, _ := strconv.Atoi(pr.number)
	prefix := fmt.Sprintf("queue: PR #%d — ", n)
	state := prStatusStateFromSnap(e, repo, pr)
	if seg := closingProgressText(e, pr); seg != "" {
		state += " · " + seg
	}
	return prefix + state
}

// closingProgressText mirrors linkedIssueProgress from data already in
// hand: the "Closes #N" scan of the PR body (jqClosesIssue semantics)
// selects the closing issue whose body feeds the checkbox ladder via
// progressText — empty when the body names nothing the snapshot has.
func closingProgressText(e *Env, pr statusPr) string {
	n := goClosesIssue(pr.body)
	if n <= 0 {
		return ""
	}
	ref := strconv.Itoa(n)
	for _, c := range pr.closing {
		if c.number == ref {
			checked, total, ok := checkboxCounts(c.body)
			return progressText(e, pr.number, "", checked, total, ok)
		}
	}
	return ""
}

var closesIssueRe = regexp.MustCompile(`(?i)(?:closes|fixes|resolves) #([0-9]+)`)

func goClosesIssue(body string) int {
	m := closesIssueRe.FindStringSubmatch(body)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

var tsvEscaper = strings.NewReplacer(
	`\`, `\\`,
	"\n", `\n`,
	"\t", `\t`,
	"\r", `\r`,
)

func tsvLine(fields ...string) string {
	escaped := make([]string, len(fields))
	for i, field := range fields {
		escaped[i] = tsvEscaper.Replace(field)
	}
	return strings.Join(escaped, "\t")
}

func appendJqBlock(b *strings.Builder, lines []string) {
	if len(lines) == 0 {
		return
	}
	b.WriteString(strings.Join(lines, "\n") + "\n")
}

func reviewRowsTsv(pr statusGqlPull) string {
	var reviews, reviewComments, conversation []string
	for _, r := range pr.Reviews.Nodes {
		reviews = append(reviews, tsvLine(
			r.SubmittedAt, "review", strconv.Itoa(r.DatabaseId),
			r.Author.Login, "", "", r.Body,
		))
	}
	for _, r := range pr.Reviews.Nodes {
		for _, c := range r.Comments.Nodes {
			reviewComments = append(reviewComments, tsvLine(
				c.CreatedAt, "review-comment", strconv.Itoa(c.DatabaseId),
				c.Author.Login, c.Path, reviewCommentLine(c), c.Body,
			))
		}
	}
	for _, c := range pr.Comments.Nodes {
		conversation = append(conversation, tsvLine(
			c.CreatedAt, "conversation", strconv.Itoa(c.DatabaseId),
			c.Author.Login, "", "", c.Body,
		))
	}
	var b strings.Builder
	appendJqBlock(&b, reviews)
	appendJqBlock(&b, reviewComments)
	appendJqBlock(&b, conversation)
	return b.String()
}

func reviewCommentLine(c statusGqlReviewComment) string {
	switch {
	case c.Line != nil:
		return strconv.Itoa(*c.Line)
	case c.OriginalLine != nil:
		return strconv.Itoa(*c.OriginalLine)
	default:
		return "0"
	}
}
