package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// reAgentIssueBranch reads the issue number out of the queue's branch
// convention: an agent topic branch is agent-<issue>-<stamp> (#675), so
// agent-7-20261207-221412 closes issue 7. The trailing dash keeps a bare
// "agent-42" from being read as issue 42 with no stamp.
var reAgentIssueBranch = regexp.MustCompile(`^agent-([0-9]+)-`)

// reClosingRef matches every spelling GitHub closes an issue on
// (close/closes/closed, fix/fixes/fixed, resolve/resolves/resolved), so a
// PR whose body already carries a reference to its issue is left untouched
// across passes — the guard is idempotent.
var reClosingRef = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:es|ed)?|resolve[sd]?) #([0-9]+)\b`)

// closingRefListJq lays one open PR per line: number, head branch, author
// login, then the body as a JSON string literal. The @json encoding is what
// lets a multi-line body survive the tab-separated pipeline it travels to
// the edit — a raw body would be truncated at its first newline.
const closingRefListJq = `.[] | "\(.number)\t\(.headRefName // "")\t\(.author.login // "")\t\((.body // "") | @json)"`

func ensurePrClosingRefs(e *Env, repo string) string {
	var b strings.Builder
	prs, err := GhApp(e, "pr", "list", "--repo", repo, "--state", "open", "--limit", "50",
		"--json", "number,headRefName,author,body",
		"--jq", closingRefListJq)
	if err != nil {
		b.WriteString("queue: pr closing refs: WARNING could not list open pull requests — the pass continues\n")
		return b.String()
	}
	if prs == "" {
		return b.String()
	}
	for _, line := range strings.Split(strings.TrimRight(prs, "\n"), "\n") {
		parts := strings.SplitN(line, "\t", 4)
		if parts[0] == "" {
			continue
		}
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
		var body string
		if err := json.Unmarshal([]byte(bodyLiteral), &body); err != nil {
			b.WriteString(fmt.Sprintf("queue: pr closing refs: WARNING PR #%s body is unreadable — skipping\n", parts[0]))
			continue
		}
		issue := match[1]
		if bodyCarriesClosingRef(body, issue) {
			continue
		}
		staged := body
		if strings.TrimSpace(staged) != "" {
			staged += "\n\n"
		}
		staged += "Closes #" + issue
		payloadPath, err := stagePatchPayload("factory-closeref-*.json", staged)
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: pr closing refs: WARNING PR #%s could not stage the body — skipping this pass\n", parts[0]))
			continue
		}
		if _, err := GhApp(e, "api", "repos/"+repo+"/pulls/"+parts[0], "-X", "PATCH", "--input", payloadPath); err != nil {
			b.WriteString(fmt.Sprintf("queue: pr closing refs: WARNING PR #%s could not be edited with Closes #%s — the pass continues\n", parts[0], issue))
			os.Remove(payloadPath)
			continue
		}
		os.Remove(payloadPath)
		b.WriteString(fmt.Sprintf("queue: pr closing refs: appended Closes #%s to PR #%s\n", issue, parts[0]))
	}
	return b.String()
}

// bodyCarriesClosingRef reports whether body already closes issue by way of
// any GitHub keyword spelling — the idempotency gate.
func bodyCarriesClosingRef(body, issue string) bool {
	for _, m := range reClosingRef.FindAllStringSubmatch(body, -1) {
		if m[1] == issue {
			return true
		}
	}
	return false
}

// stagePatchPayload writes a REST PATCH payload — {"body": <staged>} — to
// a temp file for a `gh api --input` edit, the way respondFlip stages its
// issue-body flips. `gh pr edit` never enters the picture: this box's gh
// (2.46) queries the sunset projects-classic GraphQL field on every edit
// and fails before the mutation, while the pull-request PATCH endpoint is
// plain REST the release handles fine.
func stagePatchPayload(pattern, body string) (string, error) {
	payload, err := json.Marshal(struct {
		Body string `json:"body"`
	}{Body: body})
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		os.Remove(path)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}
