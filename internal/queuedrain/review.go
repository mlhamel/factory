package queuedrain

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func watermarkValueRe(pr string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`(?m)^  "%s": "([^"]*)",$`, regexp.QuoteMeta(pr)))
}

func watermarkKeyRe(pr string) *regexp.Regexp {
	p := regexp.QuoteMeta(pr)
	return regexp.MustCompile(fmt.Sprintf(`(?m)^  "%s": `, p))
}

func reviewWatermark(path, pr string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if m := watermarkValueRe(pr).FindStringSubmatch(string(data)); m != nil {
		return m[1]
	}
	return ""
}

func reviewAdvance(path, pr, ts string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("review state: %w", err)
	}
	current, _ := os.ReadFile(path)
	text := string(current)
	content := fmt.Sprintf("{\n  %q: %q,\n  \"__sentinel__\": null\n}\n", pr, ts)
	switch {
	case strings.Contains(text, `"__sentinel__"`):
		switch {
		case watermarkKeyRe(pr).MatchString(text):
			content = watermarkAssignRe(pr).ReplaceAllString(text, fmt.Sprintf("%q: %q", pr, ts))
		default:
			insert := fmt.Sprintf("%q: %q,\n  \"__sentinel__\": null", pr, ts)
			content = strings.Replace(text, `"__sentinel__": null`, insert, 1)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return fmt.Errorf("review state: %w", err)
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return fmt.Errorf("review state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("review state: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("review state: %w", err)
	}
	return nil
}

func watermarkAssignRe(pr string) *regexp.Regexp {
	p := regexp.QuoteMeta(pr)
	return regexp.MustCompile(fmt.Sprintf(`"%s": "[^"]*"`, p))
}

const (
	jqReviewRows        = `.[] | [(.submitted_at // ""), "review", (.id|tostring), (.user.login // ""), "", "", (.body // "")] | @tsv`
	jqReviewCommentRows = `.[] | [(.created_at // ""), "review-comment", (.id|tostring), (.user.login // ""), (.path // ""), ((.line // .original_line // 0)|tostring), (.body // "")] | @tsv`
	jqConversationRows  = `.[] | [(.created_at // ""), "conversation", (.id|tostring), (.user.login // ""), "", "", (.body // "")] | @tsv`
)

func prReviewInputs(e *Env, repo, pr string) string {
	var b strings.Builder
	calls := []struct{ path, jq string }{
		{"pulls/" + pr + "/reviews", jqReviewRows},
		{"pulls/" + pr + "/comments", jqReviewCommentRows},
		{"issues/" + pr + "/comments", jqConversationRows},
	}
	for _, call := range calls {
		if out := ghQuery(e, "api", "repos/"+repo+"/"+call.path, "--paginate", "--jq", call.jq); out != "" {
			b.WriteString(out + "\n")
		}
	}
	return b.String()
}

func tsvRow(line string) []string {
	fields := strings.SplitN(line, "\t", 7)
	for len(fields) < 7 {
		fields = append(fields, "")
	}
	return fields
}

func reviewFilterHuman(text, botUser string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		row := tsvRow(line)
		if row[0] == "" || row[3] == botUser {
			continue
		}
		out = append(out, strings.Join(row, "\t"))
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

func reviewPendingRows(text, wm string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		if wm != "" && tsvRow(line)[0] <= wm {
			continue
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

func reviewPending(e *Env, repo, pr string) string {
	wm := reviewWatermark(e.ReviewStateFile, pr)
	return reviewPendingRows(reviewFilterHuman(prReviewInputs(e, repo, pr), e.BotUser), wm)
}

func maxTsField(text string) string {
	m := ""
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		if ts := tsvRow(line)[0]; ts != "" && ts > m {
			m = ts
		}
	}
	return m
}

func tsvUnescape(s string) string {
	s = strings.ReplaceAll(s, `\\`, "\x01")
	s = strings.ReplaceAll(s, `\n`, "\n")
	s = strings.ReplaceAll(s, `\t`, "\t")
	s = strings.ReplaceAll(s, `\r`, "\r")
	s = strings.ReplaceAll(s, `\"`, `"`)
	return strings.ReplaceAll(s, "\x01", `\`)
}

func reviewReadFields(row string) []string {
	f := strings.FieldsFunc(row, func(r rune) bool { return r == '\t' })
	for len(f) < 7 {
		f = append(f, "")
	}
	return f
}

func reviewEntriesText(tsv string) string {
	var b strings.Builder
	for _, row := range strings.Split(tsv, "\n") {
		f := reviewReadFields(row)
		if f[0] == "" {
			continue
		}
		label := f[1]
		switch f[1] {
		case "review":
			label = "review body"
		case "review-comment":
			label = "review thread comment"
		case "conversation":
			label = "PR conversation comment"
		}
		loc := ""
		if f[4] != "" {
			loc = " (file " + f[4] + ")"
			if f[5] != "" && f[5] != "0" {
				loc = " (file " + f[4] + ":" + f[5] + ")"
			}
		}
		fmt.Fprintf(&b, "[%s] %s id=%s by %s%s\n%s\n\n", f[0], label, f[2], f[3], loc, tsvUnescape(f[6]))
	}
	return b.String()
}

func buildReviewPrompt(repo, n, head, closing, entries string) string {
	needsHumanRule := "say so in each reply and in the summary (no Closes #N line was found in the PR body, so there is no closing issue)"
	if closing != "" {
		needsHumanRule = fmt.Sprintf("relabel the PR's closing issue: gh-app-token gh issue edit %s --repo %s --remove-label agent-done --add-label needs-human, and comment there what is missing", closing, repo)
	}
	entries = strings.TrimRight(entries, "\n")
	return fmt.Sprintf(`You are the factory's agent running a review session for pull request #%s in %s. A human left new review input on the pull request the queue drainer's agent opened; address it, push the fixes, and answer.

The checkout is on the PR head branch (%s). Bring it up to date first: git fetch origin && git pull --ff-only origin %s. If that fails because the branch carries local commits, work with the branch as it is.

Human review input:

---
%s
---

Rules for this session:
- Address every comment in the input: fix the code it asks for, commit with normal commit messages, and keep pushing to %s. Never merge the pull request (merging is the human's action) and never force-push.
- Reply to every input entry: for a review thread comment, reply inside its thread with gh-app-token gh api repos/%s/pulls/%s/comments/<id>/replies -f body="your reply" (the id is in the entry header); for a review body or a PR conversation comment, reply with gh-app-token gh pr comment %s --body "...". No comment goes unanswered. Do not try to resolve review threads — resolving is the human's action; note in the PR summary which threads are still open.
- Work only with the input quoted above — it is everything the human added since the last review session; do not go hunting for more.
- A comment that is unclear or out of scope is the human's call, not yours: reply in its thread asking for clarification, then %s. Do not implement a guess, do not silently scope-creep.
- When the addressing is done, post ONE summary comment on the PR (gh-app-token gh pr comment %s --body "..."): what you changed for each comment, what you left alone and why, anything you found on the way. It is a summary, not a dump — never paste the session log.
- Load the planning skill if the fixes are non-trivial; run the project's tests and linter before pushing; never claim done without verifying.
- If you cannot do the work at all (auth failure, missing branch, broken checkout), still reply once to each thread with what failed, then %s, and stop. Do not loop, do not force-push, do not merge.
`, n, repo, head, head, entries, head, repo, n, n, needsHumanRule, n, needsHumanRule)
}

var prClosingLineRe = regexp.MustCompile(`^.*Closes #([0-9][0-9]*).*$`)

func openQueuePrs(e *Env, repo string) (string, error) {
	return ghApp(e, "pr", "list", "--repo", repo, "--state", "open", "--author", e.BotUser, "--limit", "100", "--json", "number", "--jq", ".[].number")
}

func prHeadBranch(e *Env, repo, n string) (string, error) {
	return ghApp(e, "pr", "view", n, "--repo", repo, "--json", "headRefName", "--jq", ".headRefName")
}

func prClosingIssue(e *Env, repo, n string) string {
	body := ghQuery(e, "pr", "view", n, "--repo", repo, "--json", "body", "--jq", ".body")
	for _, line := range strings.Split(body, "\n") {
		if m := prClosingLineRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

func reviewBlocked(e *Env, repo, n, reason string) string {
	var b strings.Builder
	if _, err := ghApp(e, "issue", "edit", n, "--repo", repo, "--remove-label", "agent-done", "--add-label", "needs-human"); err != nil {
		b.WriteString(fmt.Sprintf("queue-drain: review: WARNING could not relabel issue #%s needs-human — the drain continues\n", n))
	}
	ghApp(e, "issue", "comment", n, "--repo", repo, "--body", "Queue drainer: review session failed — "+reason)
	return b.String()
}

func reviewLaunch(e *Env, repo, n, entries string, secs int) (string, int, error) {
	var b strings.Builder
	head, err := prHeadBranch(e, repo, n)
	if err != nil || head == "" {
		b.WriteString(fmt.Sprintf("queue-drain: review: cannot read the head branch of PR #%s — skipping\n", n))
		return b.String(), 1, nil
	}
	closing := prClosingIssue(e, repo, n)
	if _, err := runOut("git", "-C", e.RepoDir, "checkout", head); err != nil {
		b.WriteString(fmt.Sprintf("queue-drain: review: checkout of %s failed — skipping PR #%s\n", head, n))
		return b.String(), 1, nil
	}
	stamp := time.Now().Format("20060102-150405")
	logIssue := n
	if closing != "" {
		logIssue = closing
	}
	logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s-review.log", logIssue, stamp))
	prompt := buildReviewPrompt(repo, n, head, closing, entries)
	if err := reviewAdvance(e.ReviewStateFile, n, maxTsField(entries)); err != nil {
		b.WriteString(fmt.Sprintf("queue-drain: review: could not write the watermark for PR #%s — skipping (the records retry next pass)\n", n))
		if _, err := runOut("git", "-C", e.RepoDir, "checkout", "master"); err != nil {
			b.WriteString("queue-drain: review: could not return to master — the next pass will skip until the tree is clean\n")
		}
		return b.String(), 1, nil
	}
	b.WriteString(fmt.Sprintf("queue-drain: review session for PR #%s — log: %s\n", n, logFile))
	rc, err := sessionRun(e, logFile, prompt, secs)
	if err != nil {
		return b.String(), 0, err
	}
	if _, err := runOut("git", "-C", e.RepoDir, "checkout", "master"); err != nil {
		b.WriteString("queue-drain: review: could not return to master — the next pass will skip until the tree is clean\n")
	}
	if closing != "" {
		b.WriteString(uploadSessionLog(e, repo, closing, logFile, stamp))
	}
	if rc != 0 {
		reason := fmt.Sprintf("the review session exited %d — see %s", rc, logFile)
		if rc == 124 {
			reason = fmt.Sprintf("the review session timed out after %ds — see %s", secs, logFile)
		}
		b.WriteString(fmt.Sprintf("queue-drain: PR #%s review failed: %s\n", n, reason))
		if tail := query("tail", "-n", "20", logFile); tail != "" {
			b.WriteString(tail + "\n")
		}
		if closing != "" {
			b.WriteString(reviewBlocked(e, repo, closing, reason))
		}
	}
	return b.String(), 0, nil
}

func reviewPassOnce(e *Env, repo string, secs int) (string, bool, error) {
	var b strings.Builder
	prs, err := openQueuePrs(e, repo)
	if err != nil {
		b.WriteString("queue-drain: review pass: could not list open queue PRs — skipping the review phase\n")
		return b.String(), false, nil
	}
	for _, n := range strings.Fields(prs) {
		entries := reviewPending(e, repo, n)
		if entries == "" {
			continue
		}
		b.WriteString(fmt.Sprintf("queue-drain: review pass: new human review input on PR #%s — launching a review session\n", n))
		out, rc, err := reviewLaunch(e, repo, n, entries, secs)
		b.WriteString(out)
		if err != nil {
			return b.String(), false, err
		}
		return b.String(), rc == 0, nil
	}
	return b.String(), false, nil
}
