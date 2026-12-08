package queue

import (
	"fmt"
	"io"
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
	out, _ := prReviewInputsErr(e, repo, pr)
	return out
}

func prReviewInputsErr(e *Env, repo, pr string) (string, error) {
	var b strings.Builder
	calls := []struct{ path, jq string }{
		{"pulls/" + pr + "/reviews", jqReviewRows},
		{"pulls/" + pr + "/comments", jqReviewCommentRows},
		{"issues/" + pr + "/comments", jqConversationRows},
	}
	for _, call := range calls {
		out, err := GhApp(e, "api", "repos/"+repo+"/"+call.path, "--paginate", "--jq", call.jq)
		if err != nil {
			return "", err
		}
		if out != "" {
			b.WriteString(out + "\n")
		}
	}
	return b.String(), nil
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
	f := strings.SplitN(row, "\t", 7)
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

func buildReviewPrompt(e *Env, repo, n, head, closing, entries string) string {
	needsHumanRule := "say so in each reply and in the summary (no Closes #N line was found in the PR body, so there is no closing issue)"
	if closing != "" {
		needsHumanRule = fmt.Sprintf("relabel the PR's closing issue: gh-app-token gh issue edit %s --repo %s --remove-label %s --add-label %s, and comment there what is missing", closing, repo, e.Labels.Done, e.Labels.NeedsHuman)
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
- Load the planning skill if the fixes are non-trivial; run the repo's documented test subset and linter before pushing (the full suite is CI's gate); never claim done without verifying.
- If you cannot do the work at all (auth failure, missing branch, broken checkout), still reply once to each thread with what failed, then %s, and stop. Do not loop, do not force-push, do not merge.
`, n, repo, head, head, entries, head, repo, n, n, needsHumanRule, n, needsHumanRule)
}

var prClosingLineRe = regexp.MustCompile(`^.*Closes #([0-9][0-9]*).*$`)

func openQueuePrs(e *Env, repo string) (string, error) {
	return GhApp(e, "pr", "list", "--repo", repo, "--state", "open", "--author", e.BotUser, "--limit", "100", "--json", "number", "--jq", ".[].number")
}

func prHeadBranch(e *Env, repo, n string) (string, error) {
	return GhApp(e, "pr", "view", n, "--repo", repo, "--json", "headRefName", "--jq", ".headRefName")
}

func prClosingIssue(e *Env, repo, n string) string {
	body := GhQuery(e, "pr", "view", n, "--repo", repo, "--json", "body", "--jq", ".body")
	for _, line := range strings.Split(body, "\n") {
		if m := prClosingLineRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

func reviewBlocked(e *Env, repo, n, label, reason string) string {
	var b strings.Builder
	if err := RelabelIssue(e, repo, n, e.Labels.NeedsHuman, e.Labels.Done); err != nil {
		b.WriteString(fmt.Sprintf("queue: review: WARNING could not relabel issue #%s %s — the drain continues\n", n, e.Labels.NeedsHuman))
	}
	GhApp(e, "issue", "comment", n, "--repo", repo, "--body", "Queue drainer: "+label+" session failed — "+reason)
	return b.String()
}

type reviewTask struct {
	slot    *os.File
	dir     string
	n       string
	closing string
	kind    string
	sha     string
	title   string
	prompt  string
	stamp   string
	logFile string
}

func takeAnySlot(e *Env) (*os.File, int, error) {
	taker := &slotTaker{e: e, max: e.effectiveMaxParallel(), busy: map[int]bool{}}
	return taker.take()
}

// launchWatermark names the watermark a successful launch claims: the
// state file, the key inside it and the value to record. The review
// signal keys the PR number with the latest review timestamp; the
// conflicts and CI signals key "<pr>#:<head sha>".
type launchWatermark struct {
	file string
	key  string
	val  string
}

// signalPrefix renders the per-kind say-line prefix of the launch
// messages.
func signalPrefix(kind string) string {
	switch kind {
	case "conflicts":
		return "queue: conflict:"
	case "ci":
		return "queue: CI-fix:"
	default:
		return "queue: review:"
	}
}

// sessionLabel renders the human name of a signal kind — conflict,
// CI-fix, review — shared by the run banner and the settle comment.
func sessionLabel(kind string) string {
	switch kind {
	case "conflicts":
		return "conflict"
	case "ci":
		return "CI-fix"
	default:
		return "review"
	}
}

// prepareReviewLaunch prepares one review session: it renders the
// review prompt from the queued entries and claims the review
// watermark once the checkout succeeded.
func prepareReviewLaunch(e *Env, repo, n, entries string, advanceWM bool, dir string) (*reviewTask, string, error) {
	prompt := func(head, closing string) string {
		return buildReviewPrompt(e, repo, n, head, closing, reviewEntriesText(entries))
	}
	var wm *launchWatermark
	if advanceWM {
		wm = &launchWatermark{file: e.ReviewStateFile, key: n, val: maxTsField(entries)}
	}
	return prepareLaunch(e, repo, n, "review", prompt, wm, dir)
}

// prepareLaunch prepares one signal session — review, conflicts or
// ci: it resolves the PR head branch and closing issue first because
// both feeds the prompt, adds the worktree and, only once the checkout
// succeeded, claims the signal's watermark so a failed checkout never
// silently swallows the signal (it retries next pass).
func prepareLaunch(e *Env, repo, n, kind string, prompt func(head, closing string) string, wm *launchWatermark, dir string) (*reviewTask, string, error) {
	var b strings.Builder
	head, err := prHeadBranch(e, repo, n)
	if err != nil || head == "" {
		b.WriteString(fmt.Sprintf("%s cannot read the head branch of PR #%s — skipping\n", signalPrefix(kind), n))
		return nil, b.String(), nil
	}
	closing := prClosingIssue(e, repo, n)
	logIssue := n
	if closing != "" {
		logIssue = closing
	}
	stamp := time.Now().Format("20060102-150405")
	logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s-%s.log", logIssue, stamp, kind))
	if err := reviewWorktreeAdd(e, dir, head); err != nil {
		b.WriteString(fmt.Sprintf("%s checkout of %s failed — skipping PR #%s\n", signalPrefix(kind), head, n))
		return nil, b.String(), nil
	}
	if wm != nil {
		if err := reviewAdvance(wm.file, wm.key, wm.val); err != nil {
			if err := removeSessionWorktree(e, dir); err != nil {
				b.WriteString(fmt.Sprintf("queue: worktrees: WARNING could not remove %s (%s) — the next pass will prune it\n", dir, err))
			}
			if kind == "review" {
				b.WriteString(fmt.Sprintf("queue: review: could not write the watermark for PR #%s — skipping (the records retry next pass)\n", n))
			} else {
				b.WriteString(fmt.Sprintf("%s could not write the watermark for PR #%s — skipping (the signal retries next pass)\n", signalPrefix(kind), n))
			}
			return nil, b.String(), nil
		}
	}
	return &reviewTask{
		slot:    nil,
		dir:     dir,
		n:       n,
		closing: closing,
		kind:    kind,
		title:   sessionTitle(e, n, kind),
		prompt:  prompt(head, closing),
		stamp:   stamp,
		logFile: logFile,
	}, b.String(), nil
}

func runReviewTask(e *Env, repo string, t *reviewTask, secs int, say func(string), stream io.Writer) error {
	if t.slot != nil {
		defer t.slot.Close()
	}
	label := sessionLabel(t.kind)
	say(fmt.Sprintf("queue: %s session for PR #%s — log: %s\n", label, t.n, t.logFile))
	rc, err := SessionRun(e, t.dir, t.logFile, t.title, t.prompt, secs, stream)
	if err != nil {
		return err
	}
	if t.closing != "" {
		say(uploadSessionLog(e, repo, t.closing, t.logFile, t.stamp))
	}
	if err := removeWorktreeForTask(e, t.dir); err != nil {
		say(fmt.Sprintf("queue: worktrees: WARNING could not remove %s (%s) — the next pass will prune it\n", t.dir, err))
	}
	if rc != 0 {
		reason := fmt.Sprintf("the %s session exited %d — see %s", label, rc, t.logFile)
		if rc == 124 {
			reason = fmt.Sprintf("the %s session timed out after %ds — see %s", label, secs, t.logFile)
		}
		say(fmt.Sprintf("queue: PR #%s %s failed: %s\n", t.n, label, reason))
		if tail := query("tail", "-n", "20", t.logFile); tail != "" {
			say(tail + "\n")
		}
		if t.closing != "" {
			if t.kind == "conflicts" {
				say(relabelConflictIssue(e, repo, t.closing, e.Labels.Working, e.Labels.Done))
			}
			say(reviewBlocked(e, repo, t.closing, label, reason))
		}
	} else if t.closing != "" {
		say(settleSignalTask(e, repo, t))
	}
	return nil
}

// relabelConflictIssue swaps one direction of the conflict lifecycle
// on the closing issue — launch: done→working, restore: working→done —
// and warns on failure: the labels are passed as remove/add so both
// directions share one implementation.
func relabelConflictIssue(e *Env, repo, closing, remove, add string) string {
	if err := RelabelIssue(e, repo, closing, add, remove); err != nil {
		return fmt.Sprintf("queue: conflict: WARNING could not relabel issue #%s to %s — the drain continues\n", closing, add)
	}
	return ""
}

// announceLaunch makes a conflict launch visible: a terse comment on
// the PR itself and — when the PR closes an issue — the closing-issue
// label swap agent-done → agent-working, so no other pass touches the
// issue while the session runs (rebaseOpenPrs skips it for the same
// reason). It runs after the watermark claim inside prepareLaunch, so
// a failed checkout announces nothing and a success announces exactly
// once per head sha. Every step is best-effort — the launch never
// fails on a failed announce.
func announceLaunch(e *Env, repo string, t *reviewTask) string {
	if t.kind != "conflicts" {
		return ""
	}
	var b strings.Builder
	body := fmt.Sprintf("queue: conflict: drainer is on it — resolving with master and force-pushing the branch (session for commit %s).", t.sha)
	if _, err := GhApp(e, "pr", "comment", t.n, "--repo", repo, "--body", body); err != nil {
		b.WriteString(fmt.Sprintf("queue: conflict: WARNING could not comment on PR #%s — the drain continues\n", t.n))
	}
	if t.closing != "" {
		b.WriteString(relabelConflictIssue(e, repo, t.closing, e.Labels.Done, e.Labels.Working))
	}
	return b.String()
}

// settleSignalTask closes the loop of a settled signal session: the
// fresh tokens/usage report for the session goes on the closing issue
// as a drainer comment — per-session usage visibility for every kind
// (#327; #323 first covered the conflicts kind only) — and, conflicts
// only, the launch label swap is restored (the working label back to
// the done label) so the issue becomes signalable again. Both steps
// are best-effort — a failure in either never blocks the other or the
// drain.
func settleSignalTask(e *Env, repo string, t *reviewTask) string {
	var b strings.Builder
	b.WriteString(postSettledUsage(e, repo, t))
	if t.kind == "conflicts" {
		b.WriteString(relabelConflictIssue(e, repo, t.closing, e.Labels.Working, e.Labels.Done))
	}
	return b.String()
}

// postSettledUsage posts one settled session's token/usage report on
// the closing issue: a fresh, title-scoped oc-tokens run from the
// drainer's checkout (read-only, WAL-aware), fenced, worded per kind.
// An empty scoped report (missing DB, no matching rows) comments
// nothing; the report and the post are both best-effort — a failed run
// warns and the drain continues.
func postSettledUsage(e *Env, repo string, t *reviewTask) string {
	var b strings.Builder
	report, warn := tokenUsageReport(e, t)
	if warn != "" {
		b.WriteString(warn)
	}
	if report != "" {
		body := fmt.Sprintf("Queue drainer: %s finished clean — usage:\n\n%s", usageSubject(t), report)
		if _, err := GhApp(e, "issue", "comment", t.closing, "--repo", repo, "--body", body); err != nil {
			b.WriteString(fmt.Sprintf("%s WARNING could not post the usage report on issue #%s — the drain continues\n", signalPrefix(t.kind), t.closing))
		}
	}
	return b.String()
}

// tokenUsageReport scopes the opencode token/usage report to the
// session's own title by running opencode/bin/oc-tokens from the
// drainer's checkout (read-only, WAL-aware) and fences the result. A
// failed run warns; an empty scoped report (missing DB, no matching
// rows) yields no comment block.
func tokenUsageReport(e *Env, t *reviewTask) (string, string) {
	script := filepath.Join(e.RepoDir, "opencode", "bin", "oc-tokens")
	out, err := runOut(script, "--title", t.title)
	if err != nil {
		return "", fmt.Sprintf("%s WARNING the oc-tokens usage report failed (%v) — the drain continues\n", signalPrefix(t.kind), err)
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "", ""
	}
	return fmt.Sprintf("```\n%s\n```", out), ""
}

// usageSubject renders the settle comment's per-kind subject: the
// conflict kind anchors on the relaunched head sha; the other kinds on
// their session log PR.
func usageSubject(t *reviewTask) string {
	if t.kind == "conflicts" {
		return fmt.Sprintf("conflict session for commit %s", t.sha)
	}
	return fmt.Sprintf("%s session for PR #%s", sessionLabel(t.kind), t.n)
}

func reviewPrepare(e *Env, repo string) (*reviewTask, string, error) {
	var b strings.Builder
	prs, err := openQueuePrs(e, repo)
	if err != nil {
		b.WriteString("queue: review pass: could not list open queue PRs — skipping the review phase\n")
		return nil, b.String(), nil
	}
	for _, n := range strings.Fields(prs) {
		entries := reviewPending(e, repo, n)
		if entries == "" {
			if e.Verbose {
				b.WriteString(fmt.Sprintf("queue: review pass: PR #%s — no new human review input\n", n))
			}
			continue
		}
		b.WriteString(fmt.Sprintf("queue: review pass: new human review input on PR #%s — launching a review session\n", n))
		slot, idx, err := takeAnySlot(e)
		if err != nil {
			return nil, b.String(), err
		}
		if slot == nil {
			b.WriteString(fmt.Sprintf("queue: review: no free slot for PR #%s — the next pass retries\n", n))
			return nil, b.String(), nil
		}
		dir := e.slotWorktreePath(idx)
		t, out, err := prepareReviewLaunch(e, repo, n, entries, true, dir)
		b.WriteString(out)
		if err != nil || t == nil {
			slot.Close()
			return nil, b.String(), err
		}
		if e.Verbose {
			b.WriteString(fmt.Sprintf("queue: review pass: %s session for PR #%s took slot %d — worktree %s · log %s\n", t.kind, n, idx, dir, t.logFile))
		}
		t.slot = slot
		return t, b.String(), nil
	}
	if e.Verbose {
		if len(strings.Fields(prs)) == 0 {
			b.WriteString("queue: review pass: no open queue PRs to check\n")
		} else {
			b.WriteString("queue: review pass: checked every open queue PR — no new human review input\n")
		}
	}
	return nil, b.String(), nil
}

func reviewPassOnce(e *Env, repo string, secs int) (string, bool, error) {
	var b strings.Builder
	say := func(s string) {
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}
	t, out, err := reviewPrepare(e, repo)
	say(out)
	if err != nil || t == nil {
		return b.String(), false, err
	}
	err = runReviewTask(e, repo, t, secs, say, nil)
	return b.String(), err == nil, err
}
