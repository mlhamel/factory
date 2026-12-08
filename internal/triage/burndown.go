package triage

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue"
)

const triageBurnDownToken = "factory-burndown"

var triageBurnDownTokenRe = regexp.MustCompile(
	`<!--\s*` + triageBurnDownToken + ` open=(\d+)(?: net=([+-]?\d+))?(?: date=\d{4}-\d{2}-\d{2})?\s*-->`)

type triageBurnDownSnapshot struct {
	open    int
	net     int
	hasOpen bool
	hasNet  bool
}

type triageBurnDown struct {
	created int
	closed  int
	net     int
	open    int
	date    string
	prev    triageBurnDownSnapshot
}

func triageBurnDownStats(e *queue.Env, repo string, digest int) (triageBurnDown, error) {
	since := time.Now().UTC().AddDate(0, 0, -7).Format("2006-01-02")
	created, err := triageSearchCount(e, repo, "created:>="+since+" is:issue")
	if err != nil {
		return triageBurnDown{}, err
	}
	closed, err := triageSearchCount(e, repo, "closed:>="+since+" is:issue")
	if err != nil {
		return triageBurnDown{}, err
	}
	open, err := triageSearchCount(e, repo, "state:open is:issue")
	if err != nil {
		return triageBurnDown{}, err
	}
	return triageBurnDown{
		created: created,
		closed:  closed,
		net:     created - closed,
		open:    open,
		date:    time.Now().UTC().Format("2006-01-02"),
		prev:    triageBurnDownHistory(e, repo, digest),
	}, nil
}

func triageSearchCount(e *queue.Env, repo, query string) (int, error) {
	out := strings.TrimSpace(queue.GhQuery(e, "search", "issues", query,
		"--repo", repo, "--limit", "1000", "--json", "number", "--jq", "length"))
	n, err := strconv.Atoi(out)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("gh search %q returned %q", query, out)
	}
	if n >= 1000 {
		return 0, fmt.Errorf(
			"gh search %q returned %s — the search API caps at 1000 results, the count would be understated", query, out)
	}
	return n, nil
}

func triageBurnDownHistory(e *queue.Env, repo string, digest int) triageBurnDownSnapshot {
	out := strings.TrimSpace(queue.GhQuery(e, "issue", "view", strconv.Itoa(digest), "--repo", repo,
		"--json", "comments", "--jq", `[.comments[].body] | reverse`))
	var bodies []string
	if json.Unmarshal([]byte(out), &bodies) != nil {
		return triageBurnDownSnapshot{}
	}
	for _, body := range bodies {
		m := triageBurnDownTokenRe.FindStringSubmatch(body)
		if m == nil {
			continue
		}
		open, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		s := triageBurnDownSnapshot{open: open, hasOpen: true}
		if net, perr := strconv.Atoi(m[2]); m[2] != "" && perr == nil {
			s.net, s.hasNet = net, true
		}
		return s
	}
	return triageBurnDownSnapshot{}
}

func (b triageBurnDown) section() string {
	var s strings.Builder
	s.WriteString("## Burn-down (last 7 days)\n\n")
	fmt.Fprintf(&s, "- Created: %d · Closed: %d · Net: %+d\n", b.created, b.closed, b.net)
	if b.prev.hasOpen {
		fmt.Fprintf(&s, "- Open issues: %d → %d (%+d since last week)\n", b.prev.open, b.open, b.open-b.prev.open)
	} else {
		fmt.Fprintf(&s, "- Open issues: %d (no prior snapshot — the trend starts this week)\n", b.open)
	}
	if b.net <= 0 {
		s.WriteString("- Verdict: **burn-down** — net ≤ 0: at least as many issues were closed as created this week.\n")
	} else {
		s.WriteString("- Verdict: **backlog growth** — net > 0: more issues were created than closed this week.\n")
		if b.prev.hasNet && b.prev.net > 0 {
			s.WriteString("- Two consecutive growth weeks — the backlog is compounding; prioritize closures or splits this week.\n")
		}
	}
	fmt.Fprintf(&s, "\n<!-- %s open=%d net=%d date=%s -->\n", triageBurnDownToken, b.open, b.net, b.date)
	return s.String()
}
