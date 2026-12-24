package triage

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
)

const TriageDigestMarker = "factory-triage-digest"

const triageDigestTitle = "Triage digest (weekly)"

const triageBodyCap = 4000

func Issues(e *queue.Env, rest []string) (string, error) {
	dry := false
	for _, a := range rest {
		if a == "--dry-run" {
			dry = true
			continue
		}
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
	if dry {
		derr := dryRun(e, repo, say)
		return b.String(), derr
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
		say(theme.Done(e.HUD, "triage: no open "+e.Labels.Triage+" issues — nothing to digest") + "\n")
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
	work := triageWorkdir(e.RepoDir)
	for _, name := range []string{"digest.md", "actions.jsonl", "digest-comment.md"} {
		if err := os.Remove(filepath.Join(work, name)); err != nil && !os.IsNotExist(err) {
			return queue.Die(err.Error())
		}
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return queue.Die(err.Error())
	}
	title := ""
	if e.Slug != "" {
		title = e.Slug + " triage digest"
	}
	prompt := buildTriagePrompt(e, repo, digest, pile, now, work)
	say(theme.Dim(e.HUD, fmt.Sprintf("triage: digest over %d %s issues — session log: %s",
		len(pile), e.Labels.Triage, logFile)) + "\n")
	rc, usage, err := queue.SessionRun(e, e.RepoDir, logFile, title, prompt, queue.EffectiveTimeout(e), e.Progress)
	if err != nil {
		return err
	}
	if rc != 0 {
		if rc == queue.SessionStalledRC {
			return queue.Dief("digest session %s — see %s; re-run factory triage issues to retry", queue.StallReason(e, usage, logFile), logFile)
		}
		return queue.Dief("digest session exited %d — see %s; re-run factory triage issues to retry", rc, logFile)
	}
	return triagePublish(e, repo, digest, work, pile, say)
}

func dryRun(e *queue.Env, repo string, say func(string)) error {
	say(theme.Dim(e.HUD, "triage-dry: dry-run — no session, no GitHub writes") + "\n")
	say(triageScheduleLine(e))
	say(theme.Dim(e.HUD, "triage-dry: due yes — an invocation always runs the pass; the weekly gate is the cron in "+callerPath) + "\n")
	pile, err := triagePile(e, repo)
	if err != nil {
		return err
	}
	if len(pile) == 0 {
		say(theme.Done(e.HUD, "triage-dry: no open "+e.Labels.Triage+" issues — nothing to digest") + "\n")
		say(theme.Done(e.HUD, "triage-dry: ok writes=0 sessions=0") + "\n")
		return nil
	}
	say(theme.Dim(e.HUD, fmt.Sprintf("triage-dry: pile %d open %s issues", len(pile), e.Labels.Triage)) + "\n")
	for _, line := range triageDigestState(e, repo) {
		say(line)
	}
	say(theme.Done(e.HUD, "triage-dry: ok writes=0 sessions=0") + "\n")
	return nil
}

func triageFindAllDigest(e *queue.Env, repo string) []int {
	out := strings.TrimSpace(queue.GhQuery(e, "issue", "list", "--repo", repo, "--state", "open",
		"--search", strconv.Quote(triageDigestTitle)+" in:title", "--limit", "50",
		"--json", "number,title",
		"--jq", `[.[] | select(.title==`+quote(triageDigestTitle)+`)] | map(.number) | .[]`))
	var nums []int
	for _, f := range strings.Fields(out) {
		if n, perr := strconv.Atoi(f); perr == nil && n > 0 {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	return nums
}

type triageDigestMeta struct {
	corrupt bool
	updated string
}

func triageDigestProbe(e *queue.Env, repo string, n int) triageDigestMeta {
	type probeRow struct {
		Corrupt   bool   `json:"corrupt"`
		UpdatedAt string `json:"updatedAt"`
	}
	var row probeRow
	out := strings.TrimSpace(queue.GhQuery(e, "issue", "view", strconv.Itoa(n), "--repo", repo,
		"--json", "body,updatedAt",
		"--jq", `{"corrupt": ((.body|contains(`+quote(TriageDigestMarker)+`)) | not), "updatedAt": .updatedAt}`))
	if err := json.Unmarshal([]byte(out), &row); err != nil {
		return triageDigestMeta{}
	}
	return triageDigestMeta{corrupt: row.Corrupt, updated: row.UpdatedAt}
}

func triageDigestState(e *queue.Env, repo string) []string {
	nums := triageFindAllDigest(e, repo)
	if len(nums) == 0 {
		return []string{theme.Dim(e.HUD, "triage-dry: digest none — the standing issue would be created") + "\n"}
	}
	if len(nums) > 1 {
		parts := make([]string, len(nums))
		for i, n := range nums {
			parts[i] = "#" + strconv.Itoa(n)
		}
		return []string{theme.Blocked(e.HUD,
			"triage-dry: digest-multiple "+strings.Join(parts, " ")+
				" — more than one issue matches the standing digest; resolve before the next pass") + "\n"}
	}
	n := nums[0]
	meta := triageDigestProbe(e, repo, n)
	if meta.corrupt {
		return []string{theme.Blocked(e.HUD,
			fmt.Sprintf("triage-dry: digest-corrupt #%d — the body lost the %s marker; the next real pass would create a duplicate",
				n, TriageDigestMarker)) + "\n"}
	}
	if meta.updated == "" {
		return []string{theme.Dim(e.HUD,
			fmt.Sprintf("triage-dry: digest #%d standing — the pass comment would be posted there", n)) + "\n"}
	}
	return []string{theme.Dim(e.HUD,
		fmt.Sprintf("triage-dry: digest #%d standing (updated %s) — the pass comment would be posted there", n, meta.updated)) + "\n"}
}

func triagePublish(e *queue.Env, repo string, digest int, work string, pile []triageItem, say func(string)) error {
	raw, err := os.ReadFile(filepath.Join(work, "digest.md"))
	if err != nil {
		return queue.Die("the session wrote no digest.md — see the session log; re-run factory triage issues to retry")
	}
	labels := triagePileLabels(pile)
	actions, refused := triageReadActions(work, labels)
	act := triageActEnabled()
	var applied []string
	var execErr error
	if act {
		applied, execErr = applyTriageActions(e, repo, actions, labels)
	}
	burn, burnErr := triageBurnDownStats(e, repo, digest)
	if burnErr != nil {
		say(theme.Blocked(e.HUD, fmt.Sprintf("triage: burn-down section skipped — %v", burnErr)) + "\n")
	}
	burnSection := ""
	if burnErr == nil {
		burnSection = burn.section()
	}
	comment := triageDigestComment(string(raw), burnSection, act, actions, applied, refused, execErr)
	triageWriteStepSummary(e, say, triageRunSummary(string(raw), burnSection, act, actions, applied, refused, execErr))
	commentFile := filepath.Join(work, "digest-comment.md")
	if err := os.WriteFile(commentFile, []byte(comment), 0o644); err != nil {
		return queue.Die(err.Error())
	}
	if _, err := queue.GhApp(e, "issue", "comment", strconv.Itoa(digest),
		"--repo", repo, "--body-file", commentFile); err != nil {
		return err
	}
	if execErr != nil {
		say(theme.Alarm(e.HUD, fmt.Sprintf("triage: %d action(s) applied then stopped — %v (digest still posted to #%d)",
			len(applied), execErr, digest)) + "\n")
		return execErr
	}
	if act {
		say(theme.Done(e.HUD, fmt.Sprintf("triage: digest done — posted to #%d — %d action(s) applied; the next one runs next week",
			digest, len(applied))) + "\n")
	} else {
		say(theme.Done(e.HUD, fmt.Sprintf("triage: digest done (dry run) — posted to #%d — %d action(s) proposed, nothing applied; set QUEUE_TRIAGE_ACT=1 to act",
			digest, len(actions))) + "\n")
	}
	return nil
}

func triageActEnabled() bool {
	return os.Getenv("QUEUE_TRIAGE_ACT") != "0"
}

func triageReadActions(work string, pile map[int][]string) ([]triageAction, []triageRefusal) {
	raw, err := os.ReadFile(filepath.Join(work, "actions.jsonl"))
	if err != nil {
		return nil, nil
	}
	return parseTriageActions(string(raw), pile)
}

func triagePileLabels(pile []triageItem) map[int][]string {
	labels := make(map[int][]string, len(pile))
	for _, it := range pile {
		labels[it.Number] = append([]string(nil), it.Labels...)
	}
	return labels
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
		"Standing home for the weekly triage digest: each week GitHub Actions reads every open `%s` issue, and the session posts one comment here — grouped themes, a ranked shortlist, importance tiers, refinements, duplicate / stale / oversized flags (#289), and a burn-down section (#388) — followed by the actions its JSONL list authorized: labels, comments, edits, splits, and justifying closes.\n\n"+
		"The runner validates everything before any write: targets stay on the `%s` pile, labels stay `duplicate` / `invalid` / `wontfix`, closes are limited to duplicate, invalid and wontfix issues and always carry a justification. Refused lines are listed, never executed; every other decision belongs to @mlhamel. This issue is the digest's delivery place, not a work item, and carries no `%s` label.\n",
		TriageDigestMarker, e.Labels.Triage, e.Labels.Triage, e.Labels.Triage)
}

type triageLabel struct {
	Name string `json:"name"`
}

// triageRow is gh's issue JSON: the digest list rows, plus the state
// the per-issue view fetches and gates on.
type triageRow struct {
	Number    int           `json:"number"`
	Title     string        `json:"title"`
	State     string        `json:"state"`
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
		body := triageTruncate(r.Body, " …[truncated]")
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

func buildTriagePrompt(e *queue.Env, repo string, digest int, pile []triageItem, now time.Time, work string) string {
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
   - priority: **P1** / **P2** / **P3** — P1 = decide this week, P2 = decide soon, P3 = backlog;
   - scope: one sentence on what the issue really asks, plus what is missing or weak about its acceptance criteria — a refinement he can paste when promoting it;
   - recommendation: **promote** / **defer** / **close** / **split**, one line why.
3. "## Flags" — after the themes: duplicates (name the overlapping issues and which to keep), stale issues (long untouched — when the premise is dead, close per the oldest-queue audit rule below), oversized issues (multi-part — propose the split).
4. "## Oldest-queue audit (decide now)" — the 8 oldest untouched issues in the pile, oldest first (or fewer on a small pile). For each, emit one action in actions.jsonl, never a bare recommendation: close (duplicate or wontfix — the close body says where the work lives now: sub-issues, the merged PR or doc, the surviving issue to fold into, or why the premise died), or comment stating exactly what still justifies keeping it open ("still relevant for X", "waiting on Y", re-ranked P3). List one line per audited issue in this section: the action you emitted and the call.
5. "## Housekeeping" — pile size, oldest untouched issue, digest date.

Hard rules — the session's only writes are two files:
- Write the digest Markdown to %s/digest.md. The runner posts that file to #%d with an extra section of its own (Actions applied or Proposed) — do not run any gh issue comment yourself.
- Write the action list to %s/actions.jsonl as one strict JSON object per line, from this whitelist only:
    {"action":"label","issue":N,"label":"duplicate","body":"why you flagged it"}
    {"action":"label","issue":N,"label":"P2","body":"P2 — important, but not this week"}
    {"action":"comment","issue":N,"body":"the note or refined acceptance criteria"}
    {"action":"edit","issue":N,"title":"…","body":"…"}
    {"action":"split","issue":N,"children":[{"title":"…","body":"…"}]}
    {"action":"close","issue":N,"label":"duplicate","body":"Duplicate of #N — keeping #N."}
    {"action":"close","issue":N,"label":"wontfix","body":"Superseded by #N's children — the sub-issues carry the work."}
  (label may also be "invalid", "wontfix" or a priority P1/P2/P3; edit takes a title and/or a body; comment and close need a body; split allows 1 to %d children)
- The runner validates and executes the actions itself, so targets must come from this pile only; labels must be duplicate, invalid, wontfix or a priority P1/P2/P3 (every other label stays human), with exactly one priority label per issue and never a P label on a close; a priority label is that issue's final triage call — the runner clears "%s" with it so the ranked issue leaves this pile; at most %d actions per run; close stays reserved for duplicate, invalid and wontfix issues with the label AND a one-line justification. Violating lines are refused and listed — never executed.
- label = flag without closing (duplicate/invalid/wontfix name the problem; P1/P2/P3 is the priority call — label the P1s you ranked first); comment = leave a triage note or a refinement; edit = tighten a title and/or paste a refined body; split = carve an oversized issue into focused sub-issues; close = final only for duplicate, invalid and wontfix issues.
- Refinement (comment/edit/split) never runs the clarification pass and never resolves ambiguity: where a refined body still faces a material fork or a weak acceptance criterion, name it in the refinement ("unresolved: A vs B — pickup must ask") instead of silently picking a branch. Refined bodies are judged again by the pickup session's clarification pre-flight (#290), so nothing refined here bypasses the ambiguity criteria.
- Consolidation — when an issue's work no longer lives in the issue itself, close it and say where the work went: an issue already carved into sub-issues (the children say "Sub-issue of #N" and carry the substance — the parent adds nothing unique), an exploration whose output already shipped (merged docs/PR, marked agent-done by a human), a stale request whose premise no longer holds. Folding a smaller issue into a broader survivor is NOT wontfix — close it as duplicate of the survivor ("Duplicate of #N — keeping #N."). In every case emit the close action itself — a digest recommendation without the matching action does nothing. The one-line justification in the close body IS the inventory — name the numbers (sub-issues, merged PR or doc, surviving issue). Emit the close in today's actions.jsonl: the queue has no human editor left to approve closes later.
- Make every recommendation in the digest match the actions you emit. Leave actions.jsonl empty (write the file anyway) when nothing should happen.
- No other writes at all: no gh issue comment/edit/close/create, no gh api write, no labels beyond the whitelist. Read-only gh (issue view, gh api repos/...) is fine when context helps.
- Do not touch the checkout: no code changes, no commits, no branches.
- Do not propose changes to the filing rules (#85, #142, #261) — the digest consumes the pile, it never throttles the sources.

Finish with a short reply stating the pile size processed and where the two files were written.
`, repo, digest, now.Format("2006-01-02"), e.Labels.Triage, len(pile),
		mustJSON(pile), work, digest, work, triageChildCap, e.Labels.Triage, triageActionCap)
}
