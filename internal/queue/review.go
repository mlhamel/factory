package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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

// The conflicts watermark value dialect (issue #328): the value keyed
// "<pr>#:<sha>" carries the attempts-finished count next to the head
// sha. A bare sha is a first attempt in flight (or settled resolved, or
// one lost after a crash); "<sha>@<k>" says k sessions finished without
// merging and the next tick relaunches attempt k+1 while that stays
// below the max; "<sha>@<k>!" is exhausted — pinned, never launched
// again and flagged needs-human exactly once.
func parseConflictWatermark(val string) (sha string, done int, exhausted bool) {
	i := strings.IndexByte(val, '@')
	if i < 0 {
		return val, 0, false
	}
	sha = val[:i]
	tag := val[i+1:]
	if strings.HasSuffix(tag, "!") {
		exhausted = true
		tag = tag[:len(tag)-1]
	}
	// A malformed or non-positive count ("@0", "@-3", "@x") keeps
	// done == 0: the relaunch gate then treats the entry like the raw
	// in-flight sha (skipped, never relaunched).
	if n, err := strconv.Atoi(tag); err == nil && n > 0 {
		done = n
	}
	return sha, done, exhausted
}

// The unknown-sighting marker rides the same dialect (issue #478):
// GitHub's UNKNOWN merge state is a transient read — healthy PRs flip
// through it while the server recomputes the merge state — so the
// respond pass claims a head after unknownClaimThreshold passes on
// the same sha have read UNKNOWN. The count only accumulates: a
// verdict-bearing read in between does not clear it, and a confirming
// DIRTY/BEHIND read ends the wait by launching. While there is no
// claim history on the head, each pass below the threshold records
// the marker "unknown:<n>" on the ordinary "<pr>#:<sha>" key instead
// of launching. The marker never consumes attempts: the claim
// replaces it wholesale, and a recorded claim keeps the watermark
// rules as-is on an UNKNOWN head — exhausted, in-flight and capped
// heads stay skipped, a relaunchable "<sha>@<k>" launches (attempt
// k+1, counts untouched).
const unknownClaimThreshold = 3

var unknownMarkerRe = regexp.MustCompile(`^unknown:([1-9][0-9]*)$`)

// unknownSightings reports how many UNKNOWN passes a marker value
// already counted — 0 when val holds anything else, so callers use it
// to tell markers apart from real watermark values.
func unknownSightings(val string) int {
	m := unknownMarkerRe.FindStringSubmatch(val)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// gcHeadsLimit bounds the open-PR read backing the survival rule —
// one page, so a response that fills it may be truncated and the
// pass refuses to judge any key dead from it.
const gcHeadsLimit = 1000

// gcClaims retires dead "<pr>#:<sha>" claims from one signal's ledger
// on every drain pass: reviewAdvance only appends,
// so merged PRs and moved heads would render in `queue status`
// forever — the phantom `conflicts —` lines this pass retires. A key
// survives exactly when its PR is still open AND its live headRefOid
// equals the recorded sha: in-flight, relaunch-cap and
// UNKNOWN-sighting values on live heads stay intact, as do the
// sentinel and keys that do not parse as "<digits>#:<rest>". The
// dedicated "pr list --state open" truth source is separate from
// rebaseOpenPrs' capped list; gh is skipped while the ledger holds
// no "<pr>#" keys, and every failure — unreadable or unparseable
// ledger, gh error, a page that fills gcHeadsLimit — fails open,
// leaving the file byte-identical and nothing reported. A drop
// rewrites the file atomically (the reviewAdvance tmp+rename shape),
// kept keys sorted, values verbatim, "__sentinel__": null last.
func gcClaims(e *Env, repo, path, gcNoun string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var raw map[string]string
	if json.Unmarshal(data, &raw) != nil {
		return ""
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		pr, _, ok := strings.Cut(key, "#:")
		if key == "__sentinel__" || !ok {
			continue
		}
		if _, perr := strconv.Atoi(pr); perr != nil {
			continue
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return ""
	}
	out, err := GhApp(e, "pr", "list", "--repo", repo, "--state", "open",
		"--limit", strconv.Itoa(gcHeadsLimit), "--json", "number,headRefOid")
	if err != nil {
		return ""
	}
	var heads []struct {
		Number     int    `json:"number"`
		HeadRefOid string `json:"headRefOid"`
	}
	if json.Unmarshal([]byte(out), &heads) != nil {
		return ""
	}
	if len(heads) >= gcHeadsLimit {
		return ""
	}
	live := make(map[string]string, len(heads))
	for _, h := range heads {
		live[strconv.Itoa(h.Number)] = h.HeadRefOid
	}
	dropped := 0
	for _, key := range keys {
		pr, sha, _ := strings.Cut(key, "#:")
		if live[pr] == sha {
			continue
		}
		delete(raw, key)
		dropped++
	}
	if dropped == 0 {
		return ""
	}
	kept := make([]string, 0, len(raw))
	for key := range raw {
		if key == "__sentinel__" {
			continue
		}
		kept = append(kept, key)
	}
	sort.Strings(kept)
	var b strings.Builder
	b.WriteString("{\n")
	for _, key := range kept {
		fmt.Fprintf(&b, "  %q: %q,\n", key, raw[key])
	}
	b.WriteString("  \"__sentinel__\": null\n}\n")
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return ""
	}
	if _, werr := tmp.WriteString(b.String()); werr != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return ""
	}
	if cerr := tmp.Close(); cerr != nil {
		os.Remove(tmp.Name())
		return ""
	}
	if rerr := os.Rename(tmp.Name(), path); rerr != nil {
		os.Remove(tmp.Name())
		return ""
	}
	return fmt.Sprintf("queue: %s: dropped %d stale claim key(s) — PRs merged or heads moved on\n", gcNoun, dropped)
}

// gcConflictsClaims retires the conflicts ledger's dead claims.
func gcConflictsClaims(e *Env, repo string) string {
	return gcClaims(e, repo, e.ConflictsStateFile, "conflicts gc")
}

// gcCIFixClaims retires the CI-fix ledger's dead claims (ci-state.json,
// #709) — the same reviewAdvance-append shape, the same retirement, so
// settled or exhausted CI claims never outlive the head they record.
func gcCIFixClaims(e *Env, repo string) string {
	return gcClaims(e, repo, e.CIStateFile, "CI-fix gc")
}

// Fresh caps for the per-PR review-inputs fetch (#502), superseding the
// REST pagination caps of #496/#497. Worst case the traversal visits
// 50 review + 50×50 thread-comment + 50 conversation = 2600 objects
// per pull request.
const (
	prReviewReviews      = 50
	prReviewThreads      = 50
	prReviewThreadCmts   = 50
	prReviewConversation = 50
)

// prReviewInputsQuery fetches one pull request's reviews, review-thread
// comments and conversation comments in a single graphql document — one
// gh round-trip per PR instead of three paginated REST calls. Inline
// comments not attached to a review live on reviewThreads, so thread
// comments — not reviews' nested comments — are the comment source.
func prReviewInputsQuery(repo, pr string) string {
	owner, name, _ := strings.Cut(repo, "/")
	return fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { pullRequest(number: %s) { reviews(last: %d) { nodes { databaseId submittedAt body author { login } } } reviewThreads(last: %d) { nodes { comments(last: %d) { nodes { databaseId createdAt body path line originalLine author { login } } } } } comments(last: %d) { nodes { databaseId createdAt body author { login } } } } } }`,
		strconv.Quote(owner), strconv.Quote(name), pr,
		prReviewReviews, prReviewThreads, prReviewThreadCmts, prReviewConversation,
	)
}

type prReviewGqlResp struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Data struct {
		Repository *struct {
			PullRequest *prReviewGqlPull `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
}

type prReviewGqlReview struct {
	DatabaseId  int            `json:"databaseId"`
	SubmittedAt string         `json:"submittedAt"`
	Body        string         `json:"body"`
	Author      statusGqlLogin `json:"author"`
}

type prReviewGqlThread struct {
	Comments struct {
		Nodes []statusGqlReviewComment `json:"nodes"`
	} `json:"comments"`
}

type prReviewGqlPull struct {
	Reviews struct {
		Nodes []prReviewGqlReview `json:"nodes"`
	} `json:"reviews"`
	ReviewThreads struct {
		Nodes []prReviewGqlThread `json:"nodes"`
	} `json:"reviewThreads"`
	Comments struct {
		Nodes []statusGqlIssueComment `json:"nodes"`
	} `json:"comments"`
}

func prReviewInputs(e *Env, repo, pr string) string {
	out, _ := prReviewInputsErr(e, repo, pr)
	return out
}

func prReviewInputsErr(e *Env, repo, pr string) (string, error) {
	out, err := GhApp(e, "api", "graphql", "-f", "query="+prReviewInputsQuery(repo, pr))
	if err != nil {
		return "", err
	}
	var resp prReviewGqlResp
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		return "", err
	}
	if len(resp.Errors) > 0 || resp.Data.Repository == nil || resp.Data.Repository.PullRequest == nil {
		if len(resp.Errors) > 0 {
			return "", fmt.Errorf("pr review inputs: %s", resp.Errors[0].Message)
		}
		return "", fmt.Errorf("pr review inputs: no pull request %s in %s", pr, repo)
	}
	return prReviewTsv(resp.Data.Repository.PullRequest), nil
}

// prReviewTsv hydrates the graphql response into the same escaped TSV
// stream the REST jq filters produced: reviews, then review comments,
// then conversation, one block per non-empty kind.
func prReviewTsv(pr *prReviewGqlPull) string {
	var reviews, reviewComments, conversation []string
	for _, r := range pr.Reviews.Nodes {
		reviews = append(reviews, tsvLine(
			r.SubmittedAt, "review", strconv.Itoa(r.DatabaseId),
			r.Author.Login, "", "", r.Body,
		))
	}
	for _, t := range pr.ReviewThreads.Nodes {
		for _, c := range t.Comments.Nodes {
			reviewComments = append(reviewComments, tsvLine(
				c.CreatedAt, "review-comment", strconv.Itoa(c.DatabaseId),
				c.Author.Login, c.Path, reviewCommentLine(c), c.Body,
			))
		}
	}
	for _, c := range pr.Comments.Nodes {
		conversation = append(conversation, tsvLine(
			c.CreatedAt, "conversation", strconv.Itoa(c.DatabaseId),
			c.Author.Login, "", "", c.Body,
		))
	}
	var b strings.Builder
	appendJqBlock(&b, reviews)
	appendJqBlock(&b, reviewComments)
	appendJqBlock(&b, conversation)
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
		if row[0] == "" || botUserMatches(row[3], botUser) {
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

// reviewPromptTemplate is buildReviewPrompt's skeleton: the review
// session prompt with one named hole per injected value. The const is
// also the review prompt family's prompt_digest input — the skeleton
// hashes stable across issues and runs, unlike any rendered prompt,
// whose entries and rules embed per-issue text (#1198).
const reviewPromptTemplate = `You are the factory's agent running a review session for pull request #{{PR}} in {{REPO}}. A human left new review input on the pull request the queue drainer's agent opened; address it, push the fixes, and answer.

The checkout is on the PR head branch ({{HEAD}}). Bring it up to date first: git fetch origin && git pull --ff-only origin {{HEAD}}. If that fails because the branch carries local commits, work with the branch as it is.

Human review input:

---
{{ENTRIES}}
---

Rules for this session:
- Address every comment in the input: fix the code it asks for, commit with normal commit messages, and keep pushing to {{HEAD}}. Never merge the pull request (merging is the human's action) and never force-push.
- Reply to every input entry: for a review thread comment, reply inside its thread with gh-app-token gh api repos/{{REPO}}/pulls/{{PR}}/comments/<id>/replies -f body="your reply" (the id is in the entry header); for a review body or a PR conversation comment, reply with gh-app-token gh pr comment {{PR}} --body "...". No comment goes unanswered. Do not try to resolve review threads — resolving is the human's action; note in the PR summary which threads are still open.
- Work only with the input quoted above — it is everything the human added since the last review session; do not go hunting for more.
- A comment that is unclear or out of scope is the human's call, not yours: reply in its thread asking for clarification, then {{NEEDS_HUMAN_RULE}}. Do not implement a guess, do not silently scope-creep.
- When the addressing is done, post ONE summary comment on the PR (gh-app-token gh pr comment {{PR}} --body "..."): what you changed for each comment, what you left alone and why, anything you found on the way. It is a summary, not a dump — never paste the session log.
- Load the planning skill if the fixes are non-trivial; run the repo's documented test subset and linter before pushing (the full suite is CI's gate); never claim done without verifying.
- If you cannot do the work at all (auth failure, missing branch, broken checkout), still reply once to each thread with what failed, then {{NEEDS_HUMAN_RULE}}, and stop. Do not loop, do not force-push, do not merge.
`

// reviewPromptDigest fingerprints the review prompt skeleton: one
// value per binary until the template is edited, recorded on every
// review-family prompt so two runs' prompt identities are comparable
// (#1198).
var reviewPromptDigest = promptDigestOf(reviewPromptTemplate)

func buildReviewPrompt(e *Env, repo, n, head, closing, entries string) string {
	needsHumanRule := "say so in each reply and in the summary (no Closes #N line was found in the PR body, so there is no closing issue)"
	if closing != "" {
		needsHumanRule = fmt.Sprintf("relabel the PR's closing issue: gh-app-token gh issue edit %s --repo %s --remove-label %s --add-label %s, and comment there what is missing", closing, repo, e.Labels.Done, e.Labels.NeedsHuman)
	}
	entries = strings.TrimRight(entries, "\n")
	// One replacer pass: substituted text is never re-scanned, so
	// entries carrying a hole-looking string stay literal — the same
	// property buildPrompt's {{BODY}} replacement relies on.
	return strings.NewReplacer(
		"{{PR}}", n,
		"{{REPO}}", repo,
		"{{HEAD}}", head,
		"{{ENTRIES}}", entries,
		"{{NEEDS_HUMAN_RULE}}", needsHumanRule,
	).Replace(reviewPromptTemplate)
}

var prClosingLineRe = regexp.MustCompile(`^.*Closes #([0-9][0-9]*).*$`)

// openQueuePrs lists every open PR and keeps the ones authored by the
// bot identity family (see botUserMatches). The gate is applied in Go:
// `gh pr list --author` demands one exact login while the identity
// renders differently per surface, and the stale default blinded the
// whole watcher (#469).
func openQueuePrs(e *Env, repo string) (string, error) {
	rows, err := GhApp(e, "pr", "list", "--repo", repo, "--state", "open", "--limit", "100",
		"--json", "number,author", "--jq", `.[] | "\(.number)\t\(.author.login)"`)
	if err != nil {
		return "", err
	}
	var nums []string
	for _, line := range strings.Split(rows, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 2 || parts[0] == "" {
			continue
		}
		if botUserMatches(parts[1], e.BotUser) {
			nums = append(nums, parts[0])
		}
	}
	return strings.Join(nums, "\n"), nil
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

func reviewBlocked(e *Env, repo, n, label, reason, note string) string {
	var b strings.Builder
	if err := RelabelIssue(e, repo, n, e.Labels.NeedsHuman, e.Labels.Done); err != nil {
		b.WriteString(fmt.Sprintf("queue: review: WARNING could not relabel issue #%s %s — the drain continues\n", n, e.Labels.NeedsHuman))
	}
	body := "Queue drainer: " + label + " session failed — " + reason
	if note != "" {
		// #1064: the comment cites the pass's attached artifact when
		// the attach returned one.
		body += "\n\n" + note
	}
	GhApp(e, "issue", "comment", n, "--repo", repo, "--body", body)
	return b.String()
}

type reviewTask struct {
	slot    *os.File
	dir     string
	n       string
	closing string
	kind    string
	sha     string
	// attempts is the conflicts-relaunch count finished before this
	// launch (0 = first attempt) — it drives the relaunch announce
	// and the exhausted pin.
	attempts int
	title    string
	prompt   string
	// promptDigest is the prompt family's template digest the launch
	// rendered (#1198); empty for the conflict/CI families, whose
	// builders are outside the template list the cost record
	// fingerprints.
	promptDigest string
	stamp        string
	logFile      string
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
// review prompt from the queued entries, claims the review watermark
// once the checkout succeeded and, on a claimed launch, announces the
// session like a conflicts launch (#406).
func prepareReviewLaunch(e *Env, repo, n, entries string, advanceWM bool, dir string) (*reviewTask, string, error) {
	prompt := func(head, closing string) string {
		return buildReviewPrompt(e, repo, n, head, closing, reviewEntriesText(entries))
	}
	var wm *launchWatermark
	if advanceWM {
		wm = &launchWatermark{file: e.ReviewStateFile, key: n, val: maxTsField(entries)}
	}
	t, out, err := prepareLaunch(e, repo, n, "review", reviewPromptDigest, prompt, wm, dir)
	if t != nil {
		out += announceLaunch(e, repo, t)
	}
	return t, out, err
}

// prepareLaunch prepares one signal session — review, conflicts or
// ci: it resolves the PR head branch and closing issue first because
// both feeds the prompt, adds the worktree and, only once the checkout
// succeeded, claims the signal's watermark so a failed checkout never
// silently swallows the signal (it retries next pass). promptDigest
// is the prompt family's template digest stamped on the task and
// recorded with its cost record (#1198).
func prepareLaunch(e *Env, repo, n, kind, promptDigest string, prompt func(head, closing string) string, wm *launchWatermark, dir string) (*reviewTask, string, error) {
	// Sandbox validation before the watermark claim and the label flip
	// (#254 precedent): a bad QUEUE_SANDBOX must die here, loudly and
	// without claiming, not orphan a claimed signal whose session can
	// never start. SessionRun validates again right before exec.
	if err := sandboxValidate(e.Sandbox); err != nil {
		return nil, "", err
	}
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
		var dirty *dirtyWorktreeError
		if errors.As(err, &dirty) {
			dirty.snapshot = snapshotDirtyWorktree(e, dir, logIssue)
			b.WriteString(fmt.Sprintf("%s slot worktree %s holds uncommitted work — refusing to wipe it, skipping PR #%s\n", signalPrefix(kind), dir, n))
			if dirty.snapshot != "" {
				b.WriteString(fmt.Sprintf("%s uncommitted-work snapshot: %s\n", signalPrefix(kind), dirty.snapshot))
			}
			return nil, b.String(), nil
		}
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
		slot:         nil,
		dir:          dir,
		n:            n,
		closing:      closing,
		kind:         kind,
		title:        sessionTitle(e, n, kind),
		prompt:       prompt(head, closing),
		promptDigest: promptDigest,
		stamp:        stamp,
		logFile:      logFile,
	}, b.String(), nil
}

func runReviewTask(e *Env, repo string, t *reviewTask, secs int, say func(string), stream io.Writer) error {
	if t.slot != nil {
		defer t.slot.Close()
	}
	label := sessionLabel(t.kind)
	say(fmt.Sprintf("queue: %s session for PR #%s — log: %s\n", label, t.n, t.logFile))
	markSlot(t.slot, fmt.Sprintf("#%s (%s)", t.n, label))
	start := time.Now()
	rc, usage, err := SessionRun(e, t.dir, t.logFile, t.title, t.prompt, secs, stream)
	if err != nil {
		// #1064: a pass that never ran still leaves its durable
		// transcript on the closing issue when there is one — the log
		// when the launcher wrote anything, a bounded diagnostic
		// bundle when it did not. PR-only tasks have no issue to
		// attach to; the say line is their record.
		if t.closing != "" {
			attachPassArtifact(e, repo, t.closing, t.logFile, "startup-error", t.stamp, passDiag{
				Exit: err.Error(),
			}, say)
		}
		return err
	}
	kind := t.kind
	if kind == "" {
		kind = "review"
	}
	outcome := "done"
	reason := ""
	switch {
	case rc == 124:
		outcome = "timeout"
		reason = fmt.Sprintf("timed out after %ds — see %s", secs, t.logFile)
	case rc == SessionStalledRC:
		outcome = "stalled"
		reason = StallReason(e, usage, t.logFile) + " — see " + t.logFile
	case rc != 0:
		outcome = "error"
		reason = fmt.Sprintf("session exited %d — see %s", rc, t.logFile)
	}
	// #1066: one wall-clock figure feeds both the cost record and the
	// provenance block row — the PR body's duration always agrees
	// with costs.jsonl.
	duration := costSeconds(time.Since(start).Seconds())
	recordCost(e, costRecord{
		Time:          time.Now().UTC().Format(time.RFC3339),
		Repo:          repo,
		Issue:         t.n,
		Kind:          kind,
		Model:         e.Model,
		ModelID:       usage.modelID,
		ModelDigest:   usage.modelDigest,
		PromptDigest:  t.promptDigest,
		SessionDigest: usage.sessionDigest,
		PayloadDigest: usage.payloadDigest,
		TokensIn:      usage.tokensIn,
		TokensOut:     usage.tokensOut,
		DurationS:     duration,
		Outcome:       outcome,
		Reason:        reason,
	}, say)
	// #1066: every review-family session (respond, conflicts, ci,
	// cmd_review, review) stamps its provenance on the PR it worked:
	// the label pair and the body's session row. Best-effort — a
	// refusal warns and the drain continues; the outcome above is
	// already recorded and never re-decided here.
	if n, err := strconv.Atoi(t.n); err == nil && n > 0 {
		tagSessionProvenance(e, repo, n, provenanceSessionFor(e, t.stamp, duration, usage), say)
	}
	var att passArtifact
	if t.closing != "" {
		// #1064: the pass's transcript lands on the closing issue
		// named with its outcome — the session log when the runner
		// wrote output, a bounded diagnostic bundle when it did not —
		// and the failure comment cites the artifact. Best-effort: a
		// refused attach warns and the drain continues.
		att = attachPassArtifact(e, repo, t.closing, t.logFile, outcome, t.stamp, passDiag{
			Exit: fmt.Sprintf("exit %d", rc),
		}, say)
	}
	if err := removeWorktreeForTask(e, t.dir); err != nil {
		say(fmt.Sprintf("queue: worktrees: WARNING could not remove %s (%s) — the next pass will prune it\n", t.dir, err))
	}
	if rc != 0 {
		if t.kind == "conflicts" && t.closing != "" && t.attempts > 0 {
			// A relaunched attempt that failed hard pins the head
			// exhausted — counting this failed attempt — so no
			// later tick relaunches this sha even below the max: a
			// crashed session is terminal, and the failure path
			// below reports the hard failure reviewBlocked on the
			// closing issue (restoring the done label, unlike a
			// clean-exit exhaustion, which flags needs-human).
			if err := reviewAdvance(e.ConflictsStateFile, t.n+"#:"+t.sha,
				fmt.Sprintf("%s@%d!", t.sha, t.attempts+1)); err != nil {
				say(fmt.Sprintf("queue: conflict: WARNING could not pin the exhausted watermark for PR #%s — the drain continues\n", t.n))
			}
		}
		if t.kind == "ci" && t.attempts > 0 {
			// Same rule for a relaunched CI-fix attempt (#1017):
			// failed hard terminal — pin the head exhausted on the
			// ci watermark, counting this failed attempt. A failed
			// first attempt stays at the bare sha on purpose: the
			// dead-session probe grants it the one retry, so a
			// session dying before it could push or comment never
			// consumes the whole budget.
			if err := reviewAdvance(e.CIStateFile, t.n+"#:"+t.sha,
				fmt.Sprintf("%s@%d!", t.sha, t.attempts+1)); err != nil {
				say(fmt.Sprintf("queue: CI-fix: WARNING could not pin the exhausted watermark for PR #%s — the drain continues\n", t.n))
			}
		}
		reason := fmt.Sprintf("the %s session exited %d — see %s", label, rc, t.logFile)
		if rc == 124 {
			reason = fmt.Sprintf("the %s session timed out after %ds — see %s", label, secs, t.logFile)
		}
		if rc == SessionStalledRC {
			reason = fmt.Sprintf("the %s session %s — see %s", label, StallReason(e, usage, t.logFile), t.logFile)
		}
		say(fmt.Sprintf("queue: PR #%s %s failed: %s\n", t.n, label, reason))
		if tail := query("tail", "-n", "20", t.logFile); tail != "" {
			say(tail + "\n")
		}
		if t.closing != "" {
			if t.kind == "conflicts" || t.kind == "review" {
				say(relabelLaunchIssue(e, repo, t.kind, t.closing, e.Labels.Done, e.Labels.Working))
			}
			say(reviewBlocked(e, repo, t.closing, label, reason, artifactNote(att)))
		}
	} else {
		// The settle rides the closing issue for the usage report,
		// the labels and the needs-human escalation — but the ci
		// attempt-advance must never depend on the closing issue:
		// an advance skipped here leaves the head at a stale
		// watermark that every later tick relaunches (#1017).
		if t.kind == "ci" || t.closing != "" {
			say(settleSignalTask(e, repo, t))
		}
	}
	return nil
}

// relabelLaunchIssue swaps one direction of the launch lifecycle on
// the closing issue — launch: done→working (and, recovering a former
// needs-human closing issue, a stale needs-human label leaves the
// issue with the remnant done label it replaced — issue #478),
// restore: working→done, exhausted: working→needs-human — and warns
// on failure: the labels are passed as add/Remove so all directions
// share one implementation. RelabelIssue fires the removals only for
// labels the issue actually carries, so a needs-human removal on a
// healthy done-labeled issue is a no-op, not an abort. The kind
// flavors the warning.
//
// No churn on repeated signals (#709): the swap is skipped when a
// labels read shows the issue already sits at the swap's target — add
// label present and none of the removals carried — so a second launch
// (the same or another kind, e.g. ci after conflicts) on an issue
// already working and a restore onto an issue already done fire no
// edit at all. A labels read that fails keeps the #405 degradation:
// the edit runs anyway, drop-and-add — no removals fired, the add
// (invariant-bearing) still lands, no retry.
func relabelLaunchIssue(e *Env, repo, kind, closing, add string, remove ...string) string {
	if present, ok := issueLabels(e, repo, closing); ok {
		atTarget := add != "" && present[add]
		for _, r := range remove {
			// The r != "" && r != add exclusions mirror RelabelIssue's
			// so the at-target check can never be stricter than the
			// edit it gates — an issue carrying only the add label is
			// already at target even if a future direction passed add
			// inside remove.
			if r != "" && r != add && present[r] {
				atTarget = false
			}
		}
		if atTarget {
			return ""
		}
	}
	if err := RelabelIssue(e, repo, closing, add, remove...); err != nil {
		return fmt.Sprintf("%s WARNING could not relabel issue #%s to %s — the drain continues\n", signalPrefix(kind), closing, add)
	}
	return ""
}

// announceLaunch makes a signal launch visible: a terse comment on
// the PR itself and — when the PR closes an issue — the closing-issue
// label swap to agent-working, so no other pass touches the issue
// while the session runs (rebaseOpenPrs skips it for the same reason,
// and a stale working label makes a dead session re-epable). The swap
// drops the done label and, recovering a former needs-human closing
// issue (#478), any stale needs-human a previous exhausted head left
// behind — the new head launches without a manual relabel.
// Conflicts and review sessions both announce on the PR (#406); CI
// fixes stay silent there — their prompts forbid force-pushes and
// relabels — but since #709 a CI-fix launch rides the same
// closing-issue lifecycle as the other kinds: the issue goes working
// while the rework session runs, and the PR comment remains the only
// per-kind difference. The swap is skipped when the issue already
// carries the target label (relabelLaunchIssue's #709 no-churn
// guard), so a ci signal right after a conflicts launch fires no edit.
// It runs after the watermark claim inside the launch preparation, so
// a failed checkout announces nothing and a success announces exactly
// once per launch. Every step is best-effort — the launch never fails
// on a failed announce.
func announceLaunch(e *Env, repo string, t *reviewTask) string {
	prefix := signalPrefix(t.kind)
	var b strings.Builder
	if t.kind == "conflicts" || t.kind == "review" {
		var body string
		if t.kind == "review" {
			body = fmt.Sprintf("%s drainer is on it — addressing the human review feedback on this PR.", prefix)
		} else {
			body = fmt.Sprintf("%s drainer is on it — resolving with master and pushing the merge to the branch (session for commit %s).", prefix, t.sha)
			if t.attempts > 0 {
				// A relaunched attempt makes its re-run visible on the PR.
				body = fmt.Sprintf("%s drainer is on it — resolving with master and pushing the merge to the branch (session for commit %s, attempt %d of %d).", prefix, t.sha, t.attempts+1, e.conflictMaxAttempts())
			}
		}
		if _, err := GhApp(e, "pr", "comment", t.n, "--repo", repo, "--body", body); err != nil {
			b.WriteString(fmt.Sprintf("%s WARNING could not comment on PR #%s — the drain continues\n", prefix, t.n))
		}
	}
	if t.closing != "" {
		b.WriteString(relabelLaunchIssue(e, repo, t.kind, t.closing, e.Labels.Working, e.Labels.Done, e.Labels.NeedsHuman))
	}
	return b.String()
}

// settleSignalTask closes the loop of a settled signal session: the
// fresh tokens/usage report for the session goes on the closing issue
// as a drainer comment — per-session usage visibility for every kind
// (#327; #323 first covered the conflicts kind only) — and, conflicts
// only, the launch label swap is restored so the issue becomes
// signalable again. The conflicts settle keeps the bounded relaunch:
// if the session still left the PR conflicted the attempt count
// advances; once it reaches the max (QUEUE_CONFLICT_MAX_ATTEMPTS) the
// head is pinned exhausted — one needs-human comment, the working
// label swaps to needs-human and no later tick launches this sha
// again; otherwise the relaunchable count is recorded and the working
// label is restored to the done label. The ci settle (#1017) rides the
// same cycle on the ci watermark (QUEUE_CI_MAX_ATTEMPTS, the pin at
// the settling max carrying its own needs-human comment): the attempt
// advance runs even when the closing issue went missing, since a
// skipped advance would leave the head at a stale watermark — and the
// usage report and the labels stay closing-issue work. Review sessions
// just restore the working label to the done label when their rework
// concludes (#709 brings the ci kind into the same cycle: the issue
// goes back to done the moment the session ends, and a still-failing
// head relaunches on its next sha — the label tracks the session, not
// CI's status). Both steps are best-effort — a failure in either never
// blocks the other or the drain.
func settleSignalTask(e *Env, repo string, t *reviewTask) string {
	var b strings.Builder
	if t.closing != "" {
		b.WriteString(postSettledUsage(e, repo, t))
	}
	if t.kind == "ci" {
		// The ci rework cycle (#709, #1017): like conflicts, a
		// settled attempt advances the count — done = attempts+1 —
		// and reaching QUEUE_CI_MAX_ATTEMPTS pins the head
		// exhausted with one needs-human comment. The advance runs
		// before the closing gate: a session whose closing issue
		// went missing must still leave the watermark truthful, or
		// the head relaunches forever.
		done := t.attempts + 1
		max := e.ciMaxAttempts()
		if done >= max {
			if err := reviewAdvance(e.CIStateFile, t.n+"#:"+t.sha,
				fmt.Sprintf("%s@%d!", t.sha, done)); err != nil {
				b.WriteString(fmt.Sprintf("queue: CI-fix: WARNING could not pin the exhausted watermark for PR #%s — the drain continues\n", t.n))
			}
			if t.closing != "" {
				body := fmt.Sprintf("Queue drainer: CI-fix session for commit %s finished without settling the failing checks — %d attempts exhausted (QUEUE_CI_MAX_ATTEMPTS=%d); a human needs to look at the checks.", t.sha, done, max)
				if _, err := GhApp(e, "issue", "comment", t.closing, "--repo", repo, "--body", body); err != nil {
					b.WriteString(fmt.Sprintf("queue: CI-fix: WARNING could not comment on issue #%s — the drain continues\n", t.closing))
				}
				b.WriteString(relabelLaunchIssue(e, repo, t.kind, t.closing, e.Labels.NeedsHuman, e.Labels.Working))
			}
			return b.String()
		}
		if err := reviewAdvance(e.CIStateFile, t.n+"#:"+t.sha,
			fmt.Sprintf("%s@%d", t.sha, done)); err != nil {
			b.WriteString(fmt.Sprintf("queue: CI-fix: WARNING could not record the attempt watermark for PR #%s — the drain continues\n", t.n))
		}
		if t.closing == "" {
			return b.String()
		}
		return b.String() + relabelLaunchIssue(e, repo, t.kind, t.closing, e.Labels.Done, e.Labels.Working)
	}
	if t.closing == "" {
		return b.String()
	}
	if t.kind == "conflicts" {
		done := t.attempts + 1
		max := e.conflictMaxAttempts()
		if done >= max {
			if err := reviewAdvance(e.ConflictsStateFile, t.n+"#:"+t.sha,
				fmt.Sprintf("%s@%d!", t.sha, done)); err != nil {
				b.WriteString(fmt.Sprintf("queue: conflict: WARNING could not pin the exhausted watermark for PR #%s — the drain continues\n", t.n))
			}
			body := fmt.Sprintf("Queue drainer: conflict session for commit %s finished without resolving the conflict — %d attempts exhausted (QUEUE_CONFLICT_MAX_ATTEMPTS=%d); a human needs to rebase the branch with master.", t.sha, done, max)
			if _, err := GhApp(e, "issue", "comment", t.closing, "--repo", repo, "--body", body); err != nil {
				b.WriteString(fmt.Sprintf("queue: conflict: WARNING could not comment on issue #%s — the drain continues\n", t.closing))
			}
			return b.String() + relabelLaunchIssue(e, repo, t.kind, t.closing, e.Labels.NeedsHuman, e.Labels.Working)
		}
		if err := reviewAdvance(e.ConflictsStateFile, t.n+"#:"+t.sha,
			fmt.Sprintf("%s@%d", t.sha, done)); err != nil {
			b.WriteString(fmt.Sprintf("queue: conflict: WARNING could not record the attempt watermark for PR #%s — the drain continues\n", t.n))
		}
		return b.String() + relabelLaunchIssue(e, repo, t.kind, t.closing, e.Labels.Done, e.Labels.Working)
	}
	if t.kind == "review" {
		b.WriteString(relabelLaunchIssue(e, repo, t.kind, t.closing, e.Labels.Done, e.Labels.Working))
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
		slot, dir, err := takeRespondSlot(e)
		if err != nil {
			return nil, b.String(), err
		}
		if slot == nil {
			b.WriteString(fmt.Sprintf("queue: review: the respond slot is busy — PR #%s retries on the next pass\n", n))
			return nil, b.String(), nil
		}
		t, out, err := prepareReviewLaunch(e, repo, n, entries, true, dir)
		b.WriteString(out)
		if err != nil || t == nil {
			slot.Close()
			return nil, b.String(), err
		}
		if e.Verbose {
			b.WriteString(fmt.Sprintf("queue: review pass: %s session for PR #%s took the respond slot — worktree %s · log %s\n", t.kind, n, dir, t.logFile))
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
