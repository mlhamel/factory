package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/spinner"
)

// The show tree renders an issue's parent/child (sub-issue) graph as
// plain text: one line per node with number, truncated title, state,
// queue labels, the body's blockers and the parent's closed-children
// progress, indented under box-drawing branches and ordered by
// dependency. The graph is fetched in waves of batched graphql (the
// list/show pattern): every wave asks each aliased issue for one level
// of sub-issues, and traversal stops when a wave discovers no new
// children. The per-node sub-issue window is showTreeSubIssuesWindow —
// this repo's graphs sit far below it; anything deeper renders the
// first window of children.

// showTreeSubIssuesWindow is the first-page bound the wave query picks
// for subIssues — graphql refuses the connection without one.
const showTreeSubIssuesWindow = 50

// treeIssue is the graphql issue selection the tree waves decode:
// the node fields the renderer needs plus one level of sub-issues.
type treeIssue struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	Labels    struct {
		Nodes []ghLabel `json:"nodes"`
	} `json:"labels"`
	SubIssues struct {
		TotalCount int         `json:"totalCount"`
		Nodes      []treeIssue `json:"nodes"`
	} `json:"subIssues"`
}

// treeNode is the fetched graph's render model: a decoded issue with
// its body's blockers parsed and its children ordered by dependency.
type treeNode struct {
	Number    int
	Title     string
	State     string
	Labels    []string
	BlockedBy []int
	Children  []treeNode
}

// ghTreeResp mirrors ghTimelineResp: the batched document's wrapper,
// degraded loudly — errors[] surface, a missing repository is an error.
type ghTreeResp struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Data struct {
		Repository map[string]treeIssue `json:"repository"`
	} `json:"data"`
}

// showTreeQuery builds one batched graphql document over an aliased
// issue per wave number, each carrying one level of sub-issues with
// the node fields the next wave and the renderer need.
func showTreeQuery(repo string, numbers []int) string {
	owner, name, _ := strings.Cut(repo, "/")
	issues := make([]string, len(numbers))
	for i, n := range numbers {
		issues[i] = fmt.Sprintf(
			`i%d: issue(number: %d) { number title state body createdAt labels(first: 20) { nodes { name } } subIssues(first: %d) { totalCount nodes { number title state body createdAt labels(first: 20) { nodes { name } } } } }`,
			n, n, showTreeSubIssuesWindow)
	}
	return fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { %s } }`,
		strconv.Quote(owner), strconv.Quote(name), strings.Join(issues, " "))
}

// fetchTreeWave issues show's one wave-graphql call and returns the
// fetched issues in wave order — the same loud-degrade contract as
// showSnapshot (#503): gh errors, unparseable bodies, graphql errors[]
// and a missing alias all surface as errors.
func fetchTreeWave(e *Env, repo string, numbers []int) ([]treeIssue, error) {
	raw, err := GhApp(e, "api", "graphql", "-f", "query="+showTreeQuery(repo, numbers))
	if err != nil {
		return nil, err
	}
	var resp ghTreeResp
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, gqlErr := range resp.Errors {
			msgs[i] = gqlErr.Message
		}
		return nil, fmt.Errorf("graphql errors[]: %s", strings.Join(msgs, "; "))
	}
	if resp.Data.Repository == nil {
		return nil, errors.New("graphql response has no repository")
	}
	ordered := make([]treeIssue, 0, len(numbers))
	for _, n := range numbers {
		iss, ok := resp.Data.Repository["i"+strconv.Itoa(n)]
		if !ok {
			return nil, fmt.Errorf("issue #%d missing from the tree response", n)
		}
		ordered = append(ordered, iss)
	}
	return ordered, nil
}

// fetchIssueTree walks the sub-issue graph breadth-first: wave one
// fetches the root with its children, every later wave fetches the
// children freshly discovered by the previous one, and traversal stops
// on the first childless wave — already-visited numbers are never
// re-fetched, which also makes a (githubly impossible) cycle finite.
func fetchIssueTree(e *Env, repo string, root int) (treeNode, error) {
	byNumber := map[int]treeIssue{}
	wave := []int{root}
	for len(wave) > 0 {
		fetched, err := fetchTreeWave(e, repo, wave)
		if err != nil {
			return treeNode{}, err
		}
		next := []int{}
		for _, iss := range fetched {
			byNumber[iss.Number] = iss
			for _, child := range iss.SubIssues.Nodes {
				if _, seen := byNumber[child.Number]; !seen {
					next = append(next, child.Number)
				}
			}
		}
		wave = next
	}
	rootIss, ok := byNumber[root]
	if !ok {
		return treeNode{}, fmt.Errorf("issue #%d missing from the tree response", root)
	}
	return assembleTree(byNumber, rootIss), nil
}

// assembleTree rebuilds the render model from the waves' decoded
// issues: the authoritative detail of a child is the wave that queried
// it (the copy embedded in its parent predates that wave), the body's
// blockers go through the one shared parser, and siblings land in
// dependency order.
func assembleTree(byNumber map[int]treeIssue, iss treeIssue) treeNode {
	node := treeNode{
		Number:    iss.Number,
		Title:     iss.Title,
		State:     iss.State,
		Labels:    treeLabelNames(iss.Labels.Nodes),
		BlockedBy: ParseBlockedBy(iss.Body),
	}
	for _, waveChild := range iss.SubIssues.Nodes {
		full, ok := byNumber[waveChild.Number]
		if !ok {
			full = waveChild
		}
		node.Children = append(node.Children, assembleTree(byNumber, full))
	}
	node.Children = orderTreeChildren(node.Children)
	return node
}

// orderTreeChildren sorts siblings dependency-first: every sibling a
// child is blocked by renders before it, and children whose blockers
// are ready (or absent — external or closed issues stay uncounted)
// keep their sub-issue (creation) order. A dependency cycle — unrecallable
// from github data, but a hand-edited body can produce one — falls back
// to creation order for the whole loop it contains.
func orderTreeChildren(children []treeNode) []treeNode {
	if len(children) < 2 {
		return children
	}
	pos := make(map[int]int, len(children))
	for i, c := range children {
		pos[c.Number] = i
	}
	indegree := make([]int, len(children))
	succ := make([][]int, len(children))
	for i, c := range children {
		for _, blocked := range c.BlockedBy {
			if j, ok := pos[blocked]; ok && j != i {
				succ[j] = append(succ[j], i)
				indegree[i]++
			}
		}
	}
	out := make([]treeNode, 0, len(children))
	emitted := make([]bool, len(children))
	for len(out) < len(children) {
		pick := -1
		for i := range children {
			if !emitted[i] && indegree[i] == 0 {
				pick = i
				break
			}
		}
		if pick < 0 {
			for i := range children {
				if !emitted[i] {
					out = append(out, children[i])
				}
			}
			break
		}
		emitted[pick] = true
		out = append(out, children[pick])
		for _, j := range succ[pick] {
			indegree[j]--
		}
	}
	return out
}

// treeMeta is the bottom-up data a node's line renders: the parent's
// closed-children counter and whether the node's whole subtree — the
// node itself plus every descendant — is closed.
type treeMeta struct {
	closedChildren int
	totalChildren  int
	closedSubtree  bool
}

func treeMetaOf(node treeNode) treeMeta {
	m := treeMeta{closedSubtree: true}
	for _, child := range node.Children {
		childMeta := treeMetaOf(child)
		m.totalChildren++
		if strings.EqualFold(child.State, "CLOSED") {
			m.closedChildren++
		}
		m.closedSubtree = m.closedSubtree && childMeta.closedSubtree
	}
	m.closedSubtree = m.closedSubtree && strings.EqualFold(node.State, "CLOSED")
	return m
}

// showTree renders the --tree variant of queue show: the header line,
// then the root's sub-issue tree, with the spinner up for the graphql
// waves — inert (no bytes, TTY-gated) when the sink is not a terminal.
func showTree(e *Env, repo string, num int) (string, error) {
	sp := spinner.Start("querying sub-issues")
	root, err := fetchIssueTree(e, repo, num)
	sp.Stop()
	if err != nil {
		return "", DieError{msg: fmt.Sprintf("issue #%d tree is not fetchable: %v", num, err)}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "factory show #%d (%s) sub-issue tree\n", num, repo)
	renderTree(&b, e, root)
	return b.String(), nil
}

const treeTitleRunes = 48

func truncateTitle(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= treeTitleRunes {
		return string(runes)
	}
	return string(runes[:treeTitleRunes]) + "…"
}

// renderTree draws the subtree under root: the root's line unindented,
// descendants under ├─/└─ branches, │ carrying the vertical rail
// through an unfinished parent.
func renderTree(b *strings.Builder, e *Env, root treeNode) {
	b.WriteString(strings.TrimRight(treeLine(e, root, treeMetaOf(root), ""), " ") + "\n")
	for i, child := range root.Children {
		writeNode(b, e, child, "", i == len(root.Children)-1)
	}
}

// writeNode draws one node under its ancestors' rails: its line gets
// ├─/└─ by position, its children inherit the rail extended with │
// when this node has trailing siblings.
func writeNode(b *strings.Builder, e *Env, node treeNode, rail string, last bool) {
	branch := "├─ "
	if last {
		branch = "└─ "
	}
	b.WriteString(strings.TrimRight(treeLine(e, node, treeMetaOf(node), rail+branch), " ") + "\n")
	childRail := rail + "│  "
	if last {
		childRail = rail + "   "
	}
	for i, child := range node.Children {
		writeNode(b, e, child, childRail, i == len(node.Children)-1)
	}
}

// treeLine composes one node's render line: number, truncated title,
// state, queue labels, the body's blockers, the parent progress and
// the done marker, joined by " · ". The palette wraps whole segments
// — the plain form is byte-identical when colors are off.
func treeLine(e *Env, node treeNode, m treeMeta, branch string) string {
	head := branch + treeCore(node)
	if labels := treeQueueLabels(e, node); labels != "" {
		head += " " + e.HUD.Brique + "[" + labels + "]" + e.HUD.Reset
	}
	segs := []string{head}
	// #1109: the gate's own lens — an open gate node is the owner's
	// wait, not the drainer's, and it carries its own brique seg.
	if strings.EqualFold(node.State, "OPEN") && treeHasGate(node) {
		segs = append(segs, e.HUD.Brique+"gate · waiting on owner"+e.HUD.Reset)
	}
	if len(node.BlockedBy) > 0 {
		segs = append(segs, e.HUD.Brique+"blocked by "+treeBlockedBy(node.BlockedBy)+e.HUD.Reset)
	}
	if m.totalChildren > 0 {
		segs = append(segs, e.HUD.Fer+fmt.Sprintf("children %d/%d closed", m.closedChildren, m.totalChildren)+e.HUD.Reset)
	}
	// #1109: a tracker parent with open children is waiting on its
	// children agents — the same cuivre wait the list suffices its
	// marker with; a fully closed page renders the progress alone.
	if strings.EqualFold(node.State, "OPEN") && treeHasTracker(node) && m.totalChildren > m.closedChildren {
		segs = append(segs, e.HUD.Cuivre+"waiting on children"+e.HUD.Reset)
	}
	if m.closedSubtree {
		segs = append(segs, e.HUD.Accent+"done"+e.HUD.Reset)
	}
	return strings.Join(segs, " · ")
}

// treeCore is the unlabeled head of a line: "#612 fix the clock (open)".
// A closed state dims the whole head — open leaves it plain.
func treeCore(node treeNode) string {
	head := fmt.Sprintf("#%d %s", node.Number, truncateTitle(node.Title))
	if node.State == "" {
		return head
	}
	state := strings.ToLower(node.State)
	return head + " (" + state + ")"
}

func treeLabelNames(l []ghLabel) []string {
	names := make([]string, 0, len(l))
	for _, label := range l {
		names = append(names, label.Name)
	}
	return names
}

// treeBlockedBy renders the blocker list "#612, #613" — every body
// blocker in ascending order, siblings and external issues alike.
func treeBlockedBy(blockers []int) string {
	parts := make([]string, len(blockers))
	for i, n := range blockers {
		parts[i] = "#" + strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

// treeQueueLabels keeps the queue labels (the five the queue drives
// state off) in label order and drops the noise; none present means
// no bracketed segment. A #1042 open tracker parent reads its tracker
// marker alone — the #1039 parent lane carries no agent state label,
// and the render mirrors that: whatever mislabels the reconcile pass
// is still healing stay hidden behind the marker. A closed node keeps
// the label scan — tracker never survives closed (#1036), so a mark
// there is residue the closed rendering already handles as before.
func treeQueueLabels(e *Env, node treeNode) string {
	if strings.EqualFold(node.State, "OPEN") && treeHasTracker(node) {
		return string(labelstate.LabelTracker)
	}
	want := map[string]bool{
		e.Labels.Working:    true,
		e.Labels.Ready:      true,
		e.Labels.Done:       true,
		e.Labels.NeedsHuman: true,
		e.Labels.Triage:     true,
	}
	kept := make([]string, 0, len(node.Labels))
	for _, label := range node.Labels {
		if want[strings.ToLower(label)] {
			kept = append(kept, label)
		}
	}
	return strings.Join(kept, ", ")
}

// treeHasTracker reports whether the node carries the #1039 tracker
// label: an open parent tracking its sub-issues, never queue work.
func treeHasTracker(node treeNode) bool {
	for _, label := range node.Labels {
		if strings.EqualFold(label, string(labelstate.LabelTracker)) {
			return true
		}
	}
	return false
}

// treeHasGate reports whether the node carries the #1106 gate label: a
// verification gate holding the issue for its owner, never drainer
// work — the match is case-insensitive like the trackers'.
func treeHasGate(node treeNode) bool {
	for _, label := range node.Labels {
		if strings.EqualFold(label, string(labelstate.LabelHumanVerification)) {
			return true
		}
	}
	return false
}
