package queue

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TriageDigestMarker is the hidden HTML comment anchoring the standing
// digest issue: the weekly pass finds its delivery place by searching
// open issues for this marker in the body, so a wiped state file never
// spawns a second digest home.
const TriageDigestMarker = "factory-triage-digest"

// triageInterval is the digest cadence: the pass runs on demand with
// the drain pass (and manually via `queue triage`) but only acts once
// a week — every 5-minute pass hits the gate first.
const triageInterval = 7 * 24 * time.Hour

// triageDigestTitle is the standing digest issue's title; the body
// carries TriageDigestMarker.
const triageDigestTitle = "Triage digest (weekly)"

// triageBodyCap caps one issue's body in the pile handed to the
// digest session, so a runaway filing cannot blow up the prompt.
const triageBodyCap = 4000

// triageState records the pass watermarks: the digest issue number (a
// verified hint for when search indexing lags a fresh issue — the
// marker search stays authoritative) and the last clean run, gating
// the next one a week later.
type triageState struct {
	LastRunAt   string `json:"lastRunAt"`
	DigestIssue int    `json:"digestIssue"`
	PileSize    int    `json:"pileSize"`
}

func loadTriageState(path string) triageState {
	var s triageState
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func (s triageState) lastRun() time.Time {
	t, err := time.Parse(time.RFC3339, s.LastRunAt)
	if err != nil {
		return time.Time{}
	}
	return t
}

func writeTriageState(path string, s triageState) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// Triage runs the triage digest pass on demand: the same weekly gate,
// `--force` opens it early; every other argument is an error.
func Triage(e *Env, rest []string) (string, error) {
	force := false
	for _, a := range rest {
		if a != "--force" {
			return "", ArgError("triage", fmt.Sprintf("unknown argument %q (flags: --force)", a))
		}
		force = true
	}
	repo, ok := repoSlug(e)
	if !ok {
		return "", dieError{msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
	}
	if e.TriageStateFile == "" {
		return "", dieError{msg: "triage is not configured — no triage-state.json path (QUEUE_TRIAGE_STATE_FILE)"}
	}
	var b strings.Builder
	say := func(s string) {
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}
	_, err := triagePass(e, repo, say, force, true)
	return b.String(), err
}

// triagePass is the weekly-gated digest: most passes it only reports
// the gate (verbose only — a fresh state file makes this a no-op 5
// minutes apart). When the gate opens it gathers the needs-triage
// pile, launches one digest session, and claims the watermark only on
// a clean exit so a failed session retries next pass. The bool says
// whether a session went out — a drain pass stops after it.
func triagePass(e *Env, repo string, say func(string), force, verbose bool) (bool, error) {
	if e.TriageStateFile == "" {
		return false, nil
	}
	now := time.Now()
	st := loadTriageState(e.TriageStateFile)
	if last := st.lastRun(); !force && !last.IsZero() && now.Sub(last) < triageInterval {
		if verbose {
			say(fmt.Sprintf("queue: triage: last digest ran %s ago — the next one is due %s (use --force to run now)\n",
				triageAgo(now.Sub(last)), last.Add(triageInterval).Format("2006-01-02")))
		}
		return false, nil
	}

	pile, err := triagePile(e, repo)
	if err != nil {
		return false, err
	}
	if len(pile) == 0 {
		say("queue: triage: no open " + e.Labels.Triage + " issues — nothing to digest\n")
		st = triageState{LastRunAt: now.Format(time.RFC3339), DigestIssue: st.DigestIssue, PileSize: 0}
		return false, writeTriageState(e.TriageStateFile, st)
	}

	digest, err := triageEnsureDigestIssue(e, repo, st, now)
	if err != nil {
		return false, err
	}

	logFile := filepath.Join(e.LogDir, "triage-"+now.Format("20060102-150405")+".log")
	title := ""
	if e.Slug != "" {
		title = e.Slug + " triage digest"
	}
	prompt := buildTriagePrompt(e, repo, digest, pile, now)
	say(fmt.Sprintf("queue: triage: weekly digest over %d %s issues — session log: %s\n",
		len(pile), e.Labels.Triage, logFile))
	rc, err := sessionRun(e, e.RepoDir, logFile, title, prompt, effectiveTimeout(e), nil)
	if err != nil {
		return true, err
	}
	if rc != 0 {
		say(fmt.Sprintf("queue: triage: digest session exited %d — not recorded, the next pass retries — see %s\n", rc, logFile))
		return true, nil
	}
	st = triageState{LastRunAt: now.Format(time.RFC3339), DigestIssue: digest, PileSize: len(pile)}
	if err := writeTriageState(e.TriageStateFile, st); err != nil {
		return true, err
	}
	say(fmt.Sprintf("queue: triage: digest done — recorded, the next one is due %s; the digest is on #%d\n",
		now.Add(triageInterval).Format("2006-01-02"), digest))
	return true, nil
}

// triageAgo renders a duration for the skip line: under an hour,
// whole hours up to two days, then whole days.
func triageAgo(d time.Duration) string {
	switch h := d.Hours(); {
	case h < 1:
		return "under an hour"
	case h < 48:
		return fmt.Sprintf("%dh", int(h))
	default:
		return fmt.Sprintf("%dd", int(h/24))
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// triageEnsureDigestIssue finds the standing digest issue by exact
// title (double-checked against the body marker; a plain word search
// would also hit this task issue itself) and creates the issue when no
// such home exists yet. When the search comes up empty it falls back
// to one direct verification of the remembered number — GitHub search
// can lag a freshly created issue — and anything unverified falls
// through to the create.
func triageEnsureDigestIssue(e *Env, repo string, st triageState, now time.Time) (int, error) {
	out := strings.TrimSpace(ghQuery(e, "issue", "list", "--repo", repo, "--state", "open",
		// Quote() renders the title as a GitHub search phrase: the
		// argument reaches gh via exec, so these quotes are search
		// syntax, not shell escaping.
		"--search", strconv.Quote(triageDigestTitle)+" in:title", "--limit", "50",
		"--json", "number,title,body",
		"--jq", `[.[] | select(.title==`+quote(triageDigestTitle)+` and (.body|contains(`+quote(TriageDigestMarker)+`)))][0].number // empty`))
	if n, perr := strconv.Atoi(out); perr == nil && n > 0 {
		return n, nil
	}
	if st.DigestIssue > 0 {
		if n, ok := triageVerifyDigestIssue(e, repo, st.DigestIssue); ok {
			return n, nil
		}
	}
	out, err := ghApp(e, "issue", "create", "--repo", repo, "--title", triageDigestTitle,
		"--body", triageDigestBody(e))
	if err != nil {
		return 0, err
	}
	url := strings.TrimSpace(out)
	num := url[strings.LastIndex(url, "/")+1:]
	n, perr := strconv.Atoi(num)
	if perr != nil || n <= 0 {
		return 0, dieError{msg: fmt.Sprintf("cannot parse the new digest issue from %q", url)}
	}
	return n, nil
}

// triageVerifyDigestIssue checks the remembered digest issue directly:
// still open, exact title, marker in the body — the same triple the
// search path guarantees, without depending on search indexing. Any
// failure (gone, closed, renamed, stripped marker) is a miss.
func triageVerifyDigestIssue(e *Env, repo string, n int) (int, bool) {
	out, err := ghApp(e, "issue", "view", fmt.Sprintf("%d", n), "--repo", repo,
		"--json", "number,title,state,body")
	if err != nil {
		return 0, false
	}
	var row struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		State  string `json:"state"`
		Body   string `json:"body"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &row) != nil {
		return 0, false
	}
	if row.State != "OPEN" || row.Title != triageDigestTitle || !strings.Contains(row.Body, TriageDigestMarker) {
		return 0, false
	}
	return row.Number, true
}

func triageDigestBody(e *Env) string {
	return fmt.Sprintf("<!-- %s -->\n"+
		"Standing home for the weekly triage digest: each week the queue drainer reads every open `%s` issue and posts one comment here — grouped themes, a ranked shortlist to decide now, an importance tier per item, refinements, and duplicate / stale / oversized flags (#289).\n\n"+
		"This issue is the digest's delivery place, not a work item, and carries no `%s` label. The digest proposes only: decisions, labels, and closes belong to @mlhamel.\n",
		TriageDigestMarker, e.Labels.Triage, e.Labels.Triage)
}

// triageLabel and triageRow mirror what `gh issue list --json` emits.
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

// triageItem is the pile entry the digest session sees: number, title,
// age data, plain label names, and the (capped) body.
type triageItem struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	Labels    []string `json:"labels"`
	Body      string   `json:"body"`
}

// triagePile gathers every open needs-triage issue for the digest.
func triagePile(e *Env, repo string) ([]triageItem, error) {
	out, err := ghApp(e, "issue", "list", "--repo", repo, "--state", "open",
		"--label", e.Labels.Triage, "--limit", "200", "--json",
		"number,title,createdAt,updatedAt,labels,body")
	if err != nil {
		return nil, err
	}
	var rows []triageRow
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rows); err != nil {
		return nil, dieError{msg: "cannot parse the needs-triage pile: " + err.Error()}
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

// mustJSON renders the pile for the prompt; a marshal failure (which
// cannot happen for triageItem) degrades to a debug print.
func mustJSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func buildTriagePrompt(e *Env, repo string, digest int, pile []triageItem, now time.Time) string {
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
