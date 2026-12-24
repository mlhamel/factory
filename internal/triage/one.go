package triage

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
)

// issueVerdictRe digs the verdict out of the evaluation the per-issue
// session writes: the search runs from the bottom (the last match
// wins), so a quoted "verdict:" higher up in the body cannot outrank
// the final line the file contract pins.
var issueVerdictRe = regexp.MustCompile(`(?im)^verdict:\s*(.+)$`)

// One runs the per-issue triage (issue #793) — the weekly digest
// narrowed to a single item, minus the ranking. One headless session
// scoped to that issue writes one evaluation; the runner posts it as
// one comment on the issue and prints the verdict line. Proposes
// only: nothing is labeled, closed, edited or comment-acted besides
// this comment, and everything works regardless of the issue's labels
// — a closed issue is refused instead.
func One(e *queue.Env, n int, rest []string) (string, error) {
	for _, a := range rest {
		return "", queue.ArgError("triage", fmt.Sprintf("triage %d: unknown argument %q", n, a))
	}
	repo, ok := queue.RepoSlug(e)
	if !ok {
		return "", queue.Die("cannot determine the repo — set QUEUE_REPO=owner/repo")
	}

	out, err := queue.GhApp(e, "issue", "view", strconv.Itoa(n), "--repo", repo,
		"--json", "number,title,state,labels,createdAt,updatedAt,body")
	if err != nil {
		return "", err
	}
	var row triageRow
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &row); err != nil {
		return "", queue.Dief("cannot parse the fields of issue #%d: %s", n, err)
	}
	if row.State != "OPEN" {
		return "", queue.Dief("issue #%d is %s — per-issue triage works on open issues only", n, row.State)
	}

	now := time.Now()
	logFile := filepath.Join(e.LogDir, "triage-issue-"+strconv.Itoa(n)+"-"+now.Format("20060102-150405")+".log")
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return "", queue.Die(err.Error())
	}
	work := triageWorkdir(e.RepoDir)
	if err := os.MkdirAll(work, 0o755); err != nil {
		return "", queue.Die(err.Error())
	}
	evalPath := filepath.Join(work, fmt.Sprintf("issue-%d.md", n))
	// A stale evaluation from an earlier run must not survive as this
	// run's output — the parse reads whatever the file holds.
	if err := os.Remove(evalPath); err != nil && !os.IsNotExist(err) {
		return "", queue.Die(err.Error())
	}

	prompt := buildOnePrompt(e, repo, oneItem(row), now, evalPath)
	title := ""
	if e.Slug != "" {
		title = e.Slug + " triage #" + strconv.Itoa(n)
	}
	var b strings.Builder
	say := func(s string) {
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}
	say(theme.Dim(e.HUD, fmt.Sprintf("triage: evaluating #%d — session log: %s", n, logFile)) + "\n")
	rc, usage, err := queue.SessionRun(e, e.RepoDir, logFile, title, prompt, queue.EffectiveTimeout(e), e.Progress)
	if err != nil {
		return "", err
	}
	if rc != 0 {
		if rc == queue.SessionStalledRC {
			return "", queue.Dief("triage session %s — see %s; re-run factory triage %d to retry", queue.StallReason(e, usage, logFile), logFile, n)
		}
		return "", queue.Dief("triage session exited %d — see %s; re-run factory triage %d to retry", rc, logFile, n)
	}

	raw, err := os.ReadFile(evalPath)
	if err != nil {
		return "", queue.Die(fmt.Sprintf("the session wrote no %s — see the session log; re-run factory triage %d to retry", evalPath, n))
	}
	verdict := issueVerdict(string(raw))
	if verdict == "" {
		return "", queue.Die(fmt.Sprintf("the evaluation %s has no final verdict: line — see the session log; re-run factory triage %d to retry", evalPath, n))
	}
	if _, err := queue.GhApp(e, "issue", "comment", strconv.Itoa(n),
		"--repo", repo, "--body-file", evalPath); err != nil {
		return "", err
	}
	say(theme.Done(e.HUD, fmt.Sprintf("triage: done — posted to #%d — verdict: %s", n, verdict)) + "\n")
	return b.String(), nil
}

// oneItem converts the gh view row into the same shape a digest pile
// entry carries, so the per-issue prompt embeds an issue exactly as
// the weekly digest would present it.
func oneItem(row triageRow) triageItem {
	labels := make([]string, 0, len(row.Labels))
	for _, l := range row.Labels {
		labels = append(labels, l.Name)
	}
	return triageItem{Number: row.Number, Title: row.Title,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Labels: labels,
		Body: triageTruncate(row.Body, " …[truncated]")}
}

func buildOnePrompt(e *queue.Env, repo string, item triageItem, now time.Time, evalPath string) string {
	return fmt.Sprintf(`You are the factory's agent running the per-issue triage for %s.

Today is %s. Your whole scope is one issue — the weekly digest
narrowed to a single item, minus the ranking. Here it is as JSON
(number, title, createdAt, updatedAt, labels, body; a body ending in
"…[truncated]" was cut for space):

---
%s
---

Write the evaluation as Markdown with exactly these sections, in this
order:

1. "## <refined title>" — the tightened title first, then the
   importance tier **high** / **medium** / **low** with a one-line
   justification grounded in impact, effort, and goal-fit (this repo
   is Mathieu's personal agent factory: goal-fit means less manual
   triage and review work, better automation quality, no new cost or
   noise), and the priority: **P1** / **P2** / **P3** — P1 = decide
   this week, P2 = decide soon, P3 = backlog.
2. "## Scope" — one sentence on what the issue really asks, plus what
   is missing or weak about its acceptance criteria — a refinement he
   can paste when promoting the issue. Where the refined body still
   faces a material fork or a weak acceptance criterion, name it
   ("unresolved: A vs B — pickup must ask") instead of silently
   picking a branch.
3. "## Flags" — duplicates (name the overlapping issue and which to
   keep), stale (long untouched — is the premise still alive?),
   oversized (multi-part — propose the split), and blockers (name the
   concrete thing standing in the way — a dependency, a decision, an
   environment; write none when the path is clear).
4. "## Recommendation" — exactly one call, one line why: **ready to
   drain** (a pickup can take it as-is), **needs-human** (name the
   decision Mathieu must make), **split first** (carve the multi-part
   body — name the children), or **close** (duplicate or the premise
   is dead — name which # or why).

Hard rules — the session's only write is one file:
- Write the evaluation Markdown to %s. End the file with a final line
  of the form "verdict: <one short line>" — the verdict restates the
  recommendation ("ready to drain", "needs-human: …", "split first —
  …", "close — …"). The runner parses that line, posts the file as a
  comment on #%d and prints the verdict. Do not run any gh issue
  comment yourself.
- Propose only: no writes to GitHub at all — no gh issue
  comment/edit/close/create, no gh api write, no labels, and no
  actions.jsonl (the digest's action list does not exist here: this
  comment is the proposal, nothing is applied). Read-only gh (issue
  view, gh api repos/…) is fine when context helps — duplicates often
  live nearby.
- Judge the request, not the drainer: queue-state labels
  (needs-triage, needs-human, agent-working, agent-done) say where
  the issue sits in the pipeline and mean nothing about the request —
  evaluate the content the same under every label.
- Do not touch the checkout: no code changes, no commits, no branches.
- Do not propose changes to the filing rules (#85, #142, #261) — the
  digest consumes the pile, it never throttles the sources.

Finish with a short reply stating the issue evaluated and the one
file it was written to.
`, repo, now.Format("2006-01-02"), mustJSON(item), evalPath, item.Number)
}

// issueVerdict returns the file's final verdict text, empty when the
// contract line is missing.
func issueVerdict(md string) string {
	matches := issueVerdictRe.FindAllStringSubmatch(md, -1)
	if len(matches) == 0 {
		return ""
	}
	return strings.TrimSpace(matches[len(matches)-1][1])
}
