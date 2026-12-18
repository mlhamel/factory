package queue

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// reHandoffMarker reads the handoff declaration out of a PR body: an
// own-line marker of the shape
//
//	Needs-human: <path>
//	Needs-human: <path>@<blob-sha> — free prose after the token is prose
//
// where <path> is the file the human must land on the origin tip and
// <blob-sha> is its blob sha (`git rev-parse <branch>:<path>` — the
// content the handed-off patch must produce). The marker is what the
// #695 watcher enforces: a declaring queue PR carries needs-human until
// its declared handoff is satisfied, a marker-free PR is never touched.
//
// The form follows the producer: `oh-patch` pins the blob whenever the
// file still exists on the feature branch (the add-and-edit case, the
// common handoff), and declares the bare path only when the branch
// deletes the file — no branch blob exists to pin, and the handoff
// lands by the path's absence from the origin tip. A token whose sha is
// not the full 40-hex blob declares nothing: treating it as an
// existence check would silently lift the flag on exactly the handoffs
// the label exists to signal, and a mistyped sha shows up as the label
// the PR never got.
var reHandoffMarker = regexp.MustCompile(`(?im)^Needs-human:[ \t]+(\S+)`)

// reHandoffToken parses one marker token into <path> and an optional
// blob sha — <path>, or <path>@<40-hex>. The path leg excludes `@`, so
// the split on the one `@` is unambiguous, and anything after it that
// is not a full 40-hex blob refuses the whole token (a prose `a@b`
// declares nothing rather than half-parsing). Column-0 anchoring also
// matches a marker inside a fenced block — by design: the producer
// emits raw lines and the sweep would rather enforce a quoted-looking
// marker than miss a real one.
var reHandoffToken = regexp.MustCompile(`^(/?[^\s@]+)@?([0-9a-fA-F]{40})?$`)

// handoffItem is one declared handoff: the file the human must land on
// the origin tip and, when the declaration pins one, the blob sha it
// must land *with*. "" is the deletion case — the file the branch
// removes has no blob to pin, and its handoff lands by absence.
type handoffItem struct {
	path string
	blob string
}

// parseHandoffMarkers collects the handoff items a PR body declares.
// Every marker line counts — a handoff with several human actions
// declares one line each, and the PR is unblocked only when all of them
// land (AND semantics: lifting needs-human while any single action is
// still outstanding would drop the signal mid-flight).
func parseHandoffMarkers(body string) []handoffItem {
	var items []handoffItem
	for _, m := range reHandoffMarker.FindAllStringSubmatch(body, -1) {
		tok := reHandoffToken.FindStringSubmatch(m[1])
		if tok == nil {
			continue
		}
		items = append(items, handoffItem{path: tok[1], blob: tok[2]})
	}
	return items
}

// ensurePrHandoffLabels is the #695 watcher half of the PR handoff
// lifecycle, the label twin of ensurePrClosingRefs: every open queue PR
// whose body declares a human handoff is kept carrying needs-human while
// the handoff is outstanding and relieved of it once it lands. The
// declaration is the session's half (PR-body marker lines; the helper
// oh-patch emits them for the workflow-file case) — neither side alone
// can silently drop the signal, the lesson prompt-only Closes #N kept
// relearning (#675). The sweep never rewrites bodies and never touches a
// PR without a marker, so a human who added needs-human by hand keeps
// full ownership of it.
//
// Consistency with the queue's label state machine is structural: the
// add fires `pull_request: labeled` (needs-human keeps agent-working —
// decision 1) and the removal fires `pull_request: unlabeled`. Since
// #908 there is no per-repo workflow subscribed to those events — the
// #907 Go reconciler re-derives consistency from the state listings on
// the next pass, which is exactly why the sweep may leave a stray
// unlabeled event behind it.
func ensurePrHandoffLabels(e *Env, repo string) string {
	var b strings.Builder
	if e.RepoDir == "" {
		b.WriteString("queue: pr handoff: WARNING no checkout — the handoff labels are skipped this pass\n")
		return b.String()
	}
	ref := "refs/remotes/origin/" + e.EffectiveDefaultBranch()
	prs, err := GhApp(e, "pr", "list", "--repo", repo, "--state", "open", "--limit", "50",
		"--json", "number,headRefName,author,body",
		"--jq", closingRefListJq)
	if err != nil {
		b.WriteString("queue: pr handoff: WARNING could not list open pull requests — the pass continues\n")
		return b.String()
	}
	if prs == "" {
		return b.String()
	}
	for _, line := range strings.Split(strings.TrimRight(prs, "\n"), "\n") {
		parts := strings.SplitN(line, "\t", 4)
		branch, login, bodyLiteral := "", "", ""
		if len(parts) > 1 {
			branch = parts[1]
		}
		if len(parts) > 2 {
			login = parts[2]
		}
		if len(parts) > 3 {
			bodyLiteral = parts[3]
		}
		match := reAgentIssueBranch.FindStringSubmatch(branch)
		// Non-rows (human PRs, agent PRs off-convention branches) are the
		// expected majority — skip them quietly.
		if match == nil || !botUserMatches(login, e.BotUser) {
			continue
		}
		var declared string
		if err := json.Unmarshal([]byte(bodyLiteral), &declared); err != nil {
			b.WriteString(fmt.Sprintf("queue: pr handoff: WARNING PR #%s body is unreadable — skipping\n", parts[0]))
			continue
		}
		items := parseHandoffMarkers(declared)
		if len(items) == 0 {
			continue
		}
		// An empty *declared body* ("" via the @json literal) yields zero
		// items and skips — a declaring PR always has prose. A raw-empty
		// bodyLiteral field is a malformed row and lands on the WARNING
		// above instead.
		present, ok := issueLabels(e, repo, parts[0])
		if !ok {
			b.WriteString(fmt.Sprintf("queue: pr handoff: WARNING PR #%s labels are unreadable — skipping this pass\n", parts[0]))
			continue
		}
		outstanding := handoffOutstanding(e, ref, items, parts[0], &b)
		switch {
		case outstanding != "" && !present[e.Labels.NeedsHuman]:
			if err := RelabelIssue(e, repo, parts[0], e.Labels.NeedsHuman); err != nil {
				b.WriteString(fmt.Sprintf("queue: pr handoff: WARNING PR #%s could not be labelled %s — the pass continues\n", parts[0], e.Labels.NeedsHuman))
				continue
			}
			b.WriteString(fmt.Sprintf("queue: pr handoff: added %s to PR #%s — %s is still outstanding\n", e.Labels.NeedsHuman, parts[0], outstanding))
		case outstanding == "" && present[e.Labels.NeedsHuman]:
			if err := RelabelIssue(e, repo, parts[0], "", e.Labels.NeedsHuman); err != nil {
				b.WriteString(fmt.Sprintf("queue: pr handoff: WARNING PR #%s could not be relieved of %s — the pass continues\n", parts[0], e.Labels.NeedsHuman))
				continue
			}
			b.WriteString(fmt.Sprintf("queue: pr handoff: removed %s from PR #%s — the handoff landed on origin\n", e.Labels.NeedsHuman, parts[0]))
		}
	}
	return b.String()
}

// handoffOutstanding reports the first declared handoff the origin tip
// does not satisfy yet, or "" when every one of them has landed — and
// logs the reason per pass. A pinned declaration (`path@<blob>`) lands
// when the file exists on the origin default branch carrying exactly
// that blob — deliberately strict, so a sha mismatch (the human
// reconciled a moved master, so the applied content diverges from the
// patch) is not a landing and the fallback is a hand removal. A bare
// declaration is a deletion — the only form its producer (`oh-patch`)
// emits for one — and lands by absence: while the path still resolves
// on the origin tip the deletion has not landed, and reading it as
// landed-by-existence would have cleared a hand-applied label before
// any human action.
func handoffOutstanding(e *Env, ref string, items []handoffItem, num string, b *strings.Builder) string {
	for _, item := range items {
		out, err := runOut("git", "-C", e.RepoDir, "rev-parse", ref+":"+item.path)
		if item.blob == "" {
			// Deletion case: landed by absence, so a path the
			// origin tip still resolves keeps the handoff
			// outstanding. A probe failure also reads as absence:
			// a transient `git` error could clear the label one
			// pass early, but the next pass re-adds it and the
			// stray unlabeled event finds no listener anyway —
			// the #907 Go reconciler re-derives the label set
			// from the next state listing.
			if err == nil && strings.TrimSpace(out) != "" {
				b.WriteString(fmt.Sprintf("queue: pr handoff: PR #%s handoff %s is still on origin (the removal has not landed)\n", num, item.path))
				return item.path
			}
			continue
		}
		if err != nil || out == "" {
			b.WriteString(fmt.Sprintf("queue: pr handoff: PR #%s handoff %s is not on origin yet\n", num, item.path))
			return item.path
		}
		if !strings.EqualFold(strings.TrimSpace(out), item.blob) {
			b.WriteString(fmt.Sprintf("queue: pr handoff: PR #%s handoff %s is on origin with different content\n", num, item.path))
			return item.path
		}
	}
	return ""
}
