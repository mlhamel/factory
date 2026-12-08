package queue

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	jqWorkingNumbers = ".[].number"

	reapBatchLimit    = 100
	reapCommentWindow = 1
)

func Clean(e *Env, args []string) (string, error) {
	mode := "list"
	for _, arg := range args {
		if arg == "--apply" {
			mode = "apply"
			continue
		}
		return "", ArgError("clean", fmt.Sprintf("clean: unknown argument '%s'", arg))
	}
	MigrateLegacy(e)
	if !lookPath("gh") {
		return "", DieError{msg: "gh not installed — install it, then re-run: make gh-app-install"}
	}
	if !executable(e.TokenBin) {
		return "", DieError{msg: fmt.Sprintf("GitHub App helper not found (%s) — re-run: make gh-app-install", e.TokenBin)}
	}
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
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
		stale := e.StaleMinutes
		if stale == "" {
			stale = "120"
		}
		fmt.Fprintf(&b, "queue: clean: %s mode — stale threshold %s min, worktree dir %s\n", mode, stale, e.WorktreeDir)
	}
	out := b.String() + reapStaleIssues(e, repo, mode)
	if mode == "apply" {
		out += pruneOrphanWorktrees(e)
	} else {
		out += listOrphanWorktrees(e)
	}
	return out, nil
}

func reapPgrepPattern(repo, slug, n string) string {
	pattern := fmt.Sprintf("working GitHub issue #%s([^0-9]|$) in %s", n, regexp.QuoteMeta(repo))
	if slug != "" && slug != "default" {
		pattern += "|" + regexp.QuoteMeta(slug) + " #" + n + "([^0-9]|$)"
	}
	return pattern
}

func reapClaimQuery(repo string, numbers []int) string {
	owner, name, _ := strings.Cut(repo, "/")
	issues := make([]string, len(numbers))
	for i, n := range numbers {
		issues[i] = fmt.Sprintf(
			`i%d: issue(number: %d) { labeled: timelineItems(last: %d, itemTypes: [LABELED_EVENT]) { nodes { createdAt label { name } } } comments(last: %d) { nodes { body createdAt } } }`,
			n, n, labeledTimelineWindow, reapCommentWindow)
	}
	return fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { %s } }`,
		strconv.Quote(owner), strconv.Quote(name), strings.Join(issues, " "))
}

type ghClaimComment struct {
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

type ghReapTimeline struct {
	ghLabeledTimeline
	Comments struct {
		Nodes []ghClaimComment `json:"nodes"`
	} `json:"comments"`
}

type ghReapClaimResp struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Data struct {
		Repository map[string]ghReapTimeline `json:"repository"`
	} `json:"data"`
}

func reapClaims(e *Env, repo string, numbers []int) map[int]ghReapTimeline {
	if len(numbers) == 0 {
		return nil
	}
	raw, err := GhApp(e, "api", "graphql", "-f", "query="+reapClaimQuery(repo, numbers))
	if err != nil {
		return nil
	}
	var resp ghReapClaimResp
	if json.Unmarshal([]byte(raw), &resp) != nil {
		return nil
	}
	if len(resp.Errors) > 0 || resp.Data.Repository == nil {
		return nil
	}
	out := make(map[int]ghReapTimeline, len(resp.Data.Repository))
	for alias, issue := range resp.Data.Repository {
		n, perr := strconv.Atoi(strings.TrimPrefix(alias, "i"))
		if perr != nil {
			continue
		}
		out[n] = issue
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func reapClaim(tl ghReapTimeline, now int64, working string) (int64, string, string, bool) {
	if nodes := tl.Comments.Nodes; len(nodes) > 0 {
		if c := nodes[len(nodes)-1]; strings.Contains(c.Body, "Queue drainer picked") && c.CreatedAt != "" {
			if ts, err := time.Parse(time.RFC3339, c.CreatedAt); err == nil {
				return now - ts.Unix(), utcMinute(ts.Unix()), "claim comment since " + utcMinute(ts.Unix()), true
			}
		}
	}
	var labeled int64
	for _, node := range tl.Labeled.Nodes {
		if node.Label == nil || node.Label.Name != working || node.CreatedAt == "" {
			continue
		}
		ts, err := time.Parse(time.RFC3339, node.CreatedAt)
		if err != nil {
			continue
		}
		if ts.Unix() > labeled {
			labeled = ts.Unix()
		}
	}
	if labeled == 0 {
		return 0, "", "", false
	}
	return now - labeled, utcMinute(labeled), "claim labeled since " + utcMinute(labeled), true
}

func reapStaleIssues(e *Env, repo, mode string) string {
	var b strings.Builder
	pgrep := e.Pgrep
	if pgrep == "" {
		pgrep = "pgrep"
	}
	stale := e.StaleMinutes
	if stale == "" {
		stale = "120"
	}
	if !lookPath(pgrep) {
		b.WriteString("queue: reap: pgrep not found — skipping the stuck-claim check\n")
		return b.String()
	}
	if !isAllDigits(stale) {
		fmt.Fprintf(&b, "queue: reap: QUEUE_REAP_STALE_MINUTES is '%s' — skipping the stuck-claim check\n", stale)
		return b.String()
	}
	threshold := int64(0)
	if v, err := strconv.ParseInt(stale, 10, 64); err != nil || v > math.MaxInt64/60 {
		threshold = math.MaxInt64
	} else {
		threshold = v * 60
	}
	issues := GhQuery(e, "issue", "list", "--repo", repo, "--label", e.Labels.Working, "--limit", strconv.Itoa(reapBatchLimit), "--json", "number", "--jq", jqWorkingNumbers)
	now := time.Now().Unix()
	type reapCandidate struct {
		n        string
		age      int64
		since    string
		evidence string
	}
	var candidates []reapCandidate
	var missing []int
	for _, n := range strings.Fields(issues) {
		if !isAllDigits(n) {
			fmt.Fprintf(&b, "queue: reap: skipping non-numeric issue reference '%s' — never reaping blindly\n", n)
			continue
		}
		if _, err := runOut(pgrep, "-f", reapPgrepPattern(repo, e.Slug, n)); err == nil {
			fmt.Fprintf(&b, "queue: reap: issue #%s has a live session — leaving it alone\n", n)
			continue
		}
		c := reapCandidate{n: n}
		if mt := newestLogMtime(e, n); mt != "" {
			mtime, _ := strconv.ParseInt(mt, 10, 64)
			c.age = now - mtime
			c.since = utcMinute(mtime)
			c.evidence = "log quiet since " + c.since
		} else if ni, err := strconv.Atoi(n); err == nil {
			missing = append(missing, ni)
		}
		candidates = append(candidates, c)
	}
	if len(missing) > 0 {
		claims := reapClaims(e, repo, missing)
		if claims == nil {
			fmt.Fprintf(&b, "queue: reap: WARNING graphql claims lookup failed for %d issues, proceeding without claim evidence\n", len(missing))
		}
		for i := range candidates {
			c := &candidates[i]
			if c.evidence != "" {
				continue
			}
			ni, perr := strconv.Atoi(c.n)
			if perr != nil {
				continue
			}
			tl, ok := claims[ni]
			if ok {
				age, since, evidence, resolved := reapClaim(tl, now, e.Labels.Working)
				if resolved {
					c.age, c.since, c.evidence = age, since, evidence
				}
			}
		}
	}
	for _, c := range candidates {
		if c.evidence == "" {
			fmt.Fprintf(&b, "queue: reap: issue #%s has no session log, no claim comment and no %s label event — leaving it alone\n", c.n, e.Labels.Working)
			continue
		}
		if c.age < threshold {
			fmt.Fprintf(&b, "queue: reap: issue #%s quiet %ds (under the stale threshold) — leaving it alone\n", c.n, c.age)
			continue
		}
		if mode == "list" {
			fmt.Fprintf(&b, "queue: reap: issue #%s is stuck (quiet since %s) — --apply would relabel it %s and comment the reap\n", c.n, c.since, e.Labels.NeedsHuman)
			continue
		}
		if !reapIssue(e, repo, c.n, c.evidence) {
			fmt.Fprintf(&b, "queue: reap: WARNING could not relabel issue #%s — leaving it alone; the drain continues\n", c.n)
			continue
		}
		fmt.Fprintf(&b, "queue: reap: issue #%s relabeled %s (quiet since %s) — retry with: factory queue resume %s (or relabel it %s)\n", c.n, e.Labels.NeedsHuman, c.since, c.n, e.Labels.Ready)
	}
	return b.String()
}

func reapIssue(e *Env, repo, n, evidence string) bool {
	if err := RelabelIssue(e, repo, n, e.Labels.NeedsHuman, e.Labels.Working); err != nil {
		return false
	}
	_, err := GhApp(e, "issue", "comment", n, "--repo", repo, "--body", fmt.Sprintf("Queue drainer reap: session gone, %s — retry with factory queue resume %s (or relabel `%s`)", evidence, n, e.Labels.Ready))
	return err == nil
}

func acquireDrainLock(e *Env) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(e.LockFile), 0o755); err != nil {
		return nil, DieError{msg: err.Error()}
	}
	lock, err := os.OpenFile(e.LockFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return nil, DieError{msg: err.Error()}
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, nil
	}
	return lock, nil
}

func newestLogMtime(e *Env, n string) string {
	matches, _ := filepath.Glob(filepath.Join(e.LogDir, "issue-"+n+"-*.log"))
	best := ""
	var bestMod int64
	for _, f := range matches {
		info, err := os.Stat(f)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		mod := info.ModTime().Unix()
		if best == "" || mod > bestMod {
			best = f
			bestMod = mod
		}
	}
	if best == "" {
		return ""
	}
	return strconv.FormatInt(bestMod, 10)
}

func utcMinute(epoch int64) string {
	return time.Unix(epoch, 0).UTC().Format("2006-01-02 15:04 UTC")
}
