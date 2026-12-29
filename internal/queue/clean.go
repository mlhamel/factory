package queue

import (
	"encoding/json"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/sandbox"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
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
		stale := e.StaleMinutes
		if stale == "" {
			stale = "120"
		}
		fmt.Fprintf(&b, "queue: clean: %s mode — stale threshold %s min, worktree dir %s\n", mode, stale, e.WorktreeDir)
	}
	out := b.String() + reapStaleIssues(e, repo, mode)
	out += reapUnrecordedLogs(e, repo, mode)
	if mode == "apply" {
		out += sandbox.PruneOrphanWorktrees(e)
	} else {
		out += sandbox.ListOrphanWorktrees(e)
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
		fmt.Fprintf(&b, "queue: reap: issue #%s relabeled %s (quiet since %s) — retry with: factory resume %s (or relabel it %s)\n", c.n, e.Labels.NeedsHuman, c.since, c.n, e.Labels.Ready)
	}
	return b.String()
}

func reapIssue(e *Env, repo, n, evidence string) bool {
	if err := RelabelIssue(e, repo, n, e.Labels.NeedsHuman, e.Labels.Working); err != nil {
		return false
	}
	_, err := GhApp(e, "issue", "comment", n, "--repo", repo, "--body", fmt.Sprintf("Queue drainer reap: session gone, %s — retry with factory resume %s (or relabel `%s`)", evidence, n, e.Labels.Ready))
	return err == nil
}

// reapUnrecordedLogs is the session-log half of the clean promise
// (#992): a log whose issue has a costs record stamped at or after the
// log's start already ended and shows nothing running — but a session
// that died before recording anything leaves its log behind forever.
// Once a log has been quiet for the QUEUE_REAP_STALE_MINUTES window
// (the stuck-claim reap's own threshold, default 120 minutes) its
// session is dead beyond doubt: list mode prints what --apply would
// remove, --apply first records an "interrupted" pass — the outcome is
// not silently lost from the aggregates — then deletes the log. Never
// reaped: a log whose name does not parse as a session stamp, a log a
// record already covers, or any log of an issue with a live session
// (pgrep). No costs file, no session logs, a missing pgrep or a
// garbage threshold all skip the whole sweep in silence — the
// stuck-claim reap already reports the belt and knob gaps, and this
// one never deletes a log it could not honestly record.
func reapUnrecordedLogs(e *Env, repo, mode string) string {
	if e.CostFile == "" {
		return ""
	}
	logs := statsSessionLogs(e.LogDir)
	if len(logs) == 0 {
		return ""
	}
	pgrep := e.Pgrep
	if pgrep == "" {
		pgrep = "pgrep"
	}
	if !lookPath(pgrep) {
		return ""
	}
	stale := e.StaleMinutes
	if stale == "" {
		stale = "120"
	}
	if !isAllDigits(stale) {
		return ""
	}
	var b strings.Builder
	threshold := int64(0)
	if v, err := strconv.ParseInt(stale, 10, 64); err != nil || v > math.MaxInt64/60 {
		threshold = math.MaxInt64
	} else {
		threshold = v * 60
	}
	now := statusNow().Unix()
	idx := statsCostRecordsIndex([]statsSource{{dir: repo, path: e.CostFile, logs: e.LogDir}})
	perIssue := map[string][]string{}
	var issues []string
	for _, path := range logs {
		n, ok := logIssueNumber(filepath.Base(path))
		if !ok {
			continue // passLogName already guaranteed the issue shape
		}
		digits := strconv.Itoa(n)
		if _, seen := perIssue[digits]; !seen {
			issues = append(issues, digits)
		}
		perIssue[digits] = append(perIssue[digits], path)
	}
	for _, digits := range issues {
		if _, err := runOut(pgrep, "-f", reapPgrepPattern(repo, e.Slug, digits)); err == nil {
			fmt.Fprintf(&b, "queue: reap: issue #%s has a live session — leaving its log alone\n", digits)
			continue
		}
		for _, path := range perIssue[digits] {
			base := filepath.Base(path)
			stamp := logStamp(path)
			var start time.Time
			parsed := false
			if stampPattern.MatchString(stamp) {
				if t, terr := time.ParseInLocation("20060102-150405", stamp, stampZone); terr == nil {
					start, parsed = t, true
				}
			}
			if !parsed {
				fmt.Fprintf(&b, "queue: reap: skipping %s — the name does not parse as a session stamp\n", base)
				continue
			}
			if _, done := statsTerminalRecord(idx.records(repo, digits), start); done {
				continue // the session's outcome is already on the costs file
			}
			info, serr := os.Stat(path)
			if serr != nil || !info.Mode().IsRegular() {
				continue // an unreadable log is not judged
			}
			mtime := info.ModTime().Unix()
			if age := now - mtime; age < threshold {
				fmt.Fprintf(&b, "queue: reap: issue #%s log quiet %ds (under the stale threshold) — leaving it alone\n", digits, age)
				continue
			}
			since := utcMinute(mtime)
			if mode == "list" {
				fmt.Fprintf(&b, "queue: reap: removing %s would lose the pass of issue #%s — --apply records an interrupted pass first (quiet since %s)\n", base, digits, since)
				continue
			}
			rec := costRecord{
				Time:    statusNow().UTC().Format(time.RFC3339),
				Repo:    repo,
				Issue:   digits,
				Kind:    "pass",
				Outcome: "interrupted",
				Reason:  fmt.Sprintf("session log %s found dead and unrecorded by factory clean", base),
			}
			if aerr := appendCost(e, rec); aerr != nil {
				fmt.Fprintf(&b, "queue: reap: WARNING could not record the interrupted pass for #%s (%v) — keeping the log\n", digits, aerr)
				continue
			}
			if cur, cerr := os.Stat(path); cerr != nil || cur.ModTime().Unix() != mtime {
				fmt.Fprintf(&b, "queue: reap: %s changed since the scan — leaving it alone\n", base)
				continue
			}
			if rerr := os.Remove(path); rerr != nil {
				fmt.Fprintf(&b, "queue: reap: WARNING could not remove %s (%v)\n", path, rerr)
				continue
			}
			fmt.Fprintf(&b, "queue: reap: removed unrecorded log %s (quiet since %s) — recorded an interrupted pass for #%s\n", base, since, digits)
		}
	}
	return b.String()
}

func acquireDrainLock(e *Env) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(e.LockFile), 0o755); err != nil {
		return nil, DieError{Msg: err.Error()}
	}
	lock, err := os.OpenFile(e.LockFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return nil, DieError{Msg: err.Error()}
	}
	if err := flockExclusiveNB(lock); err != nil {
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
