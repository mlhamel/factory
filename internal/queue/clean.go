package queue

import (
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

func jqWorkingAt(label string) string {
	return `.[] | select(.event == "labeled" and .label.name == ` + strconv.Quote(label) + `) | (.created_at | fromdateiso8601)`
}

const (
	jqWorkingNumbers = ".[].number"
	jqClaimAge       = `[.comments[] | select(.body | contains("Queue drainer picked")) | .createdAt] | if length == 0 then -1 else (now - (.[length - 1] | fromdateiso8601)) | floor end`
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
	issues := GhQuery(e, "issue", "list", "--repo", repo, "--label", e.Labels.Working, "--limit", "100", "--json", "number", "--jq", jqWorkingNumbers)
	now := time.Now().Unix()
	for _, n := range strings.Fields(issues) {
		if !isAllDigits(n) {
			fmt.Fprintf(&b, "queue: reap: skipping non-numeric issue reference '%s' — never reaping blindly\n", n)
			continue
		}
		if _, err := runOut(pgrep, "-f", reapPgrepPattern(repo, e.Slug, n)); err == nil {
			fmt.Fprintf(&b, "queue: reap: issue #%s has a live session — leaving it alone\n", n)
			continue
		}
		var age int64
		var since string
		var evidence string
		if mt := newestLogMtime(e, n); mt != "" {
			mtime, _ := strconv.ParseInt(mt, 10, 64)
			age = now - mtime
			since = utcMinute(mtime)
			evidence = "log quiet since " + since
		} else {
			raw := claimAge(e, repo, n)
			switch {
			case raw == "-1":
				lt := workingLabelAge(e, repo, n)
				if !isAllDigits(lt) {
					fmt.Fprintf(&b, "queue: reap: issue #%s has no session log, no claim comment and no %s label event — leaving it alone\n", n, e.Labels.Working)
					continue
				}
				labeled, _ := strconv.ParseInt(lt, 10, 64)
				age = now - labeled
				since = utcMinute(labeled)
				evidence = "claim labeled since " + since
			case !isAllDigits(raw):
				fmt.Fprintf(&b, "queue: reap: issue #%s's claim age is unresolvable — leaving it alone\n", n)
				continue
			default:
				v, _ := strconv.ParseInt(raw, 10, 64)
				age = v
				since = utcMinute(now - v)
				evidence = "claim comment since " + since
			}
		}
		if age < threshold {
			fmt.Fprintf(&b, "queue: reap: issue #%s quiet %ds (under the stale threshold) — leaving it alone\n", n, age)
			continue
		}
		if mode == "list" {
			fmt.Fprintf(&b, "queue: reap: issue #%s is stuck (quiet since %s) — --apply would relabel it %s and comment the reap\n", n, since, e.Labels.NeedsHuman)
			continue
		}
		if !reapIssue(e, repo, n, evidence) {
			fmt.Fprintf(&b, "queue: reap: WARNING could not relabel issue #%s — leaving it alone; the drain continues\n", n)
			continue
		}
		fmt.Fprintf(&b, "queue: reap: issue #%s relabeled %s (quiet since %s) — retry with: factory queue resume %s (or relabel it %s)\n", n, e.Labels.NeedsHuman, since, n, e.Labels.Ready)
	}
	return b.String()
}

func reapIssue(e *Env, repo, n, evidence string) bool {
	if _, err := GhApp(e, "issue", "edit", n, "--repo", repo, "--remove-label", e.Labels.Working, "--add-label", e.Labels.NeedsHuman); err != nil {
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

func claimAge(e *Env, repo, n string) string {
	out, err := GhApp(e, "issue", "view", n, "--repo", repo, "--json", "comments", "--jq", jqClaimAge)
	if err != nil {
		return "-1"
	}
	return out
}

func workingLabelAge(e *Env, repo, n string) string {
	out, _ := GhApp(e, "api", fmt.Sprintf("repos/%s/issues/%s/events", repo, n), "--paginate", "--jq", jqWorkingAt(e.Labels.Working))
	best := ""
	var bestV int64
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !isAllDigits(line) {
			continue
		}
		v, err := strconv.ParseInt(line, 10, 64)
		if err != nil {
			continue
		}
		if best == "" || v > bestV {
			best = strconv.FormatInt(v, 10)
			bestV = v
		}
	}
	return best
}

func utcMinute(epoch int64) string {
	return time.Unix(epoch, 0).UTC().Format("2006-01-02 15:04 UTC")
}
