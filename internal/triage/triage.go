package triage

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue"
)

const TriageDigestMarker = "factory-triage-digest"

const triageDigestTitle = "Triage digest (weekly)"

const triageBodyCap = 4000

func Issues(e *queue.Env, rest []string) (string, error) {
	for _, a := range rest {
		return "", queue.ArgError("triage", fmt.Sprintf("triage issues: unknown argument %q", a))
	}
	repo, ok := queue.RepoSlug(e)
	if !ok {
		return "", queue.Die("cannot determine the repo — set QUEUE_REPO=owner/repo")
	}
	var b strings.Builder
	say := func(s string) {
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}
	err := pass(e, repo, say)
	return b.String(), err
}

func pass(e *queue.Env, repo string, say func(string)) error {
	now := time.Now()

	pile, err := triagePile(e, repo)
	if err != nil {
		return err
	}
	if len(pile) == 0 {
		say("triage: no open " + e.Labels.Triage + " issues — nothing to digest\n")
		return nil
	}

	digest, err := triageEnsureDigestIssue(e, repo)
	if err != nil {
		return err
	}

	logFile := filepath.Join(e.LogDir, "triage-"+now.Format("20060102-150405")+".log")
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return queue.Die(err.Error())
	}
	title := ""
	if e.Slug != "" {
		title = e.Slug + " triage digest"
	}
	prompt := buildTriagePrompt(e, repo, digest, pile, now)
	say(fmt.Sprintf("triage: digest over %d %s issues — session log: %s\n",
		len(pile), e.Labels.Triage, logFile))
	rc, err := queue.SessionRun(e, e.RepoDir, logFile, title, prompt, queue.EffectiveTimeout(e), nil)
	if err != nil {
		return err
	}
	if rc != 0 {
		return queue.Dief("digest session exited %d — see %s; re-run factory triage issues to retry", rc, logFile)
	}
	say(fmt.Sprintf("triage: digest done — posted to #%d; the next one runs next week\n", digest))
	return nil
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func triageEnsureDigestIssue(e *queue.Env, repo string) (int, error) {
	out := strings.TrimSpace(queue.GhQuery(e, "issue", "list", "--repo", repo, "--state", "open",
		"--search", strconv.Quote(triageDigestTitle)+" in:title", "--limit", "50",
		"--json", "number,title,body",
		"--jq", `[.[] | select(.title==`+quote(triageDigestTitle)+` and (.body|contains(`+quote(TriageDigestMarker)+`)))][0].number // empty`))
	if n, perr := strconv.Atoi(out); perr == nil && n > 0 {
		return n, nil
	}
	out, err := queue.GhApp(e, "issue", "create", "--repo", repo, "--title", triageDigestTitle,
		"--body", triageDigestBody(e))
	if err != nil {
		return 0, err
	}
	url := strings.TrimSpace(out)
	num := url[strings.LastIndex(url, "/")+1:]
	n, perr := strconv.Atoi(num)
	if perr != nil || n <= 0 {
		return 0, queue.Dief("cannot parse the new digest issue from %q", url)
	}
	return n, nil
}

func triageDigestBody(e *queue.Env) string {
	return fmt.Sprintf("<!-- %s -->\n"+
		"Standing home for the weekly triage digest: each week GitHub Actions reads every open `%s` issue and posts one comment here — grouped themes, a ranked shortlist to decide now, an importance tier per item, refinements, and duplicate / stale / oversized flags (#289).\n\n"+
		"This issue is the digest's delivery place, not a work item, and carries no `%s` label. The digest proposes only: decisions, labels, and closes belong to @mlhamel.\n",
		TriageDigestMarker, e.Labels.Triage, e.Labels.Triage)
}

type triageLabel struct {
	Name string `json:"name"`
}

type triageRow struct {
	Number    int           `json:"number"`
	Title     string        `json:"title"`
	CreatedAt string        `json:"createdAt"`
	UpdatedAt string        `json:"updatedAt"`
	Labels    []triageLabel `json:"labels"`
	Body      string        `json:"body"`
}

type triageItem struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	Labels    []string `json:"labels"`
	Body      string   `json:"body"`
}

func triagePile(e *queue.Env, repo string) ([]triageItem, error) {
	out, err := queue.GhApp(e, "issue", "list", "--repo", repo, "--state", "open",
		"--label", e.Labels.Triage, "--limit", "200", "--json",
		"number,title,createdAt,updatedAt,labels,body")
	if err != nil {
		return nil, err
	}
	var rows []triageRow
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rows); err != nil {
		return nil, queue.Dief("cannot parse the needs-triage pile: %s", err)
	}
	items := make([]triageItem, 0, len(rows))
	for _, r := range rows {
		labels := make([]string, 0, len(r.Labels))
		for _, l := range r.Labels {
			labels = append(labels, l.Name)
		}
		body := r.Body
		if len(body) > triageBodyCap {
			body = body[:triageBodyCap] + " …[truncated]"
		}
		items = append(items, triageItem{Number: r.Number, Title: r.Title,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Labels: labels, Body: body})
	}
	return items, nil
}

func mustJSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func buildTriagePrompt(e *queue.Env, repo string, digest int, pile []triageItem, now time.Time) string {
	return fmt.Sprintf(`You are the factory's agent running the weekly triage digest for %s.

The standing digest issue is #%d. Today is %s. Below is the complete open pile of "%s" issues — %d in total, as JSON (number, title, createdAt, updatedAt, labels, body; a body ending in "…[truncated]" was cut for space).

---
%s
---

Build the digest as Markdown with exactly these sections, in this order:

1. "## Ranked shortlist (decide now)" — the top ~5 issues Mathieu should decide this week, ordered by importance. One line each: "#N <short title> — <tier> — the decision to make".
2. "## By theme" — group EVERY issue in the pile under theme headings (a short theme name plus one line on what ties them together). Under each theme, one entry per issue:
   - "#N <refined title>" — the tightened title first;
   - tier **high** / **medium** / **low** with a one-line justification grounded in impact, effort, and goal-fit (this repo is Mathieu's personal agent factory: goal-fit means less manual triage and review work, better automation quality, no new cost or noise);
   - scope: one sentence on what the issue really asks, plus what is missing or weak about its acceptance criteria — a refinement he can paste when promoting it;
   - recommendation: **promote** / **defer** / **close** / **split**, one line why.
3. "## Flags" — after the themes: duplicates (name the overlapping issues and which to keep), stale issues (long untouched, likely no longer relevant — propose close with why), oversized issues (multi-part — propose the split).
4. "## Housekeeping" — pile size, oldest untouched issue, digest date.

Hard rules — the digest proposes only:
- The ONLY write you may make is the single digest comment: gh-app-token gh issue comment %d --repo %s --body-file <digest file>. Do not edit or delete earlier digest comments; each weekly digest is a fresh comment.
- Do not label, close, reopen, or edit any issue — in the pile or out of it. Do not comment on any of them. Do not create other issues or PRs. Importance tiers are prose, never labels: Mathieu owns labels.
- Do not touch the checkout: no code changes, no commits, no branches.
- Do not propose changes to the filing rules (#85, #142, #261) — the digest consumes the pile, it never throttles the sources.

Finish with a short reply stating the pile size processed and the digest issue URL.
`, repo, digest, now.Format("2006-01-02"), e.Labels.Triage, len(pile),
		mustJSON(pile), digest, repo)
}
