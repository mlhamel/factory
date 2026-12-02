package queuedrain

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var reClosesIssue = regexp.MustCompile(`Closes #([0-9]+)`)

func rebaseOpenPrs(e *Env, repo string) string {
	var b strings.Builder
	prs, err := ghApp(e, "pr", "list", "--repo", repo, "--state", "open", "--limit", "50",
		"--json", "number,headRefName,createdAt,body",
		"--jq", "sort_by(.createdAt)[] | [.number, .headRefName, (.body // \"\")] | @tsv")
	if err != nil {
		b.WriteString("queue-drain: pr rebase: WARNING could not list open pull requests — the pass continues\n")
		return b.String()
	}
	if prs == "" {
		return b.String()
	}
	if _, err := runOut("git", "-C", e.RepoDir, "fetch", "origin"); err != nil {
		b.WriteString("queue-drain: pr rebase: WARNING git fetch origin failed — the pass continues\n")
		return b.String()
	}
	doneIssues, err := ghApp(e, "issue", "list", "--repo", repo, "--label", "agent-done",
		"--state", "open", "--limit", "100", "--json", "number", "--jq", jqWorkingNumbers)
	if err != nil {
		b.WriteString("queue-drain: pr rebase: WARNING could not list agent-done issues — the pass continues\n")
		return b.String()
	}
	tmpOpencode := filepath.Join(os.TempDir(), "opencode")
	os.MkdirAll(tmpOpencode, 0o755)
	for _, line := range strings.Split(prs, "\n") {
		parts := strings.Split(line, "\t")
		num, branch, body := parts[0], "", ""
		if len(parts) > 1 {
			branch = parts[1]
		}
		if len(parts) > 2 {
			body = parts[2]
		}
		if num == "" {
			continue
		}
		match := reClosesIssue.FindStringSubmatch(body)
		if match == nil {
			b.WriteString(fmt.Sprintf("queue-drain: pr rebase: PR #%s does not close an issue with Closes #N — skipping\n", num))
			continue
		}
		issue := match[1]
		if !doneIssueContains(doneIssues, issue) {
			b.WriteString(fmt.Sprintf("queue-drain: pr rebase: PR #%s issue #%s is not agent-done — skipping\n", num, issue))
			continue
		}
		expected := query("git", "-C", e.RepoDir, "rev-parse", "refs/remotes/origin/"+branch)
		if expected == "" {
			b.WriteString(fmt.Sprintf("queue-drain: pr rebase: WARNING PR #%s head branch %s is not on origin — skipping\n", num, branch))
			continue
		}
		wt, err := os.MkdirTemp(tmpOpencode, "queue-rebase.")
		if err != nil {
			b.WriteString(fmt.Sprintf("queue-drain: pr rebase: WARNING could not create a worktree dir for PR #%s — skipping\n", num))
			continue
		}
		if _, err := runOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", wt, "refs/remotes/origin/"+branch); err != nil {
			b.WriteString(fmt.Sprintf("queue-drain: pr rebase: WARNING could not open a worktree for PR #%s — skipping\n", num))
			os.RemoveAll(wt)
			continue
		}
		if _, err := runOut("git", "-C", wt, "rebase", "origin/master"); err != nil {
			conflicts := query("git", "-C", wt, "diff", "--name-only", "--diff-filter=U")
			conflicts = strings.TrimSuffix(strings.TrimSuffix(strings.ReplaceAll(conflicts, "\n", ","), "\n"), ",")
			if conflicts == "" {
				conflicts = "none reported"
			}
			runOut("git", "-C", wt, "rebase", "--abort")
			cleanupRebaseWorktree(e, wt)
			b.WriteString(fmt.Sprintf("queue-drain: pr rebase: conflicts rebasing PR #%s (%s) — handing issue #%s to needs-human: %s\n", num, branch, issue, conflicts))
			ghApp(e, "issue", "comment", issue, "--repo", repo,
				"--body", fmt.Sprintf("The queue drainer tried to rebase %s onto the latest master and hit conflicts in: %s. The issue is now labeled needs-human — rebase the branch by hand, resolve the conflicts, and re-run the tests before reopening the review.", branch, conflicts))
			ghApp(e, "pr", "comment", num, "--repo", repo,
				"--body", fmt.Sprintf("The drainer's rebase onto the latest master hit conflicts in: %s. The linked issue was relabeled needs-human.", conflicts))
			if _, err := ghApp(e, "issue", "edit", issue, "--repo", repo, "--remove-label", "agent-done", "--add-label", "needs-human"); err != nil {
				b.WriteString(fmt.Sprintf("queue-drain: pr rebase: WARNING could not relabel issue #%s to needs-human — the pass continues\n", issue))
			}
			continue
		}
		pushOut, err := runCombined("git", "-C", wt, "push",
			"--force-with-lease=refs/heads/"+branch+":"+expected, "origin", "HEAD:refs/heads/"+branch)
		cleanupRebaseWorktree(e, wt)
		if err != nil {
			b.WriteString(fmt.Sprintf("queue-drain: pr rebase: WARNING --force-with-lease push failed for PR #%s — the branch moved since the fetch (%s) — skipping\n", num, pushOut))
			continue
		}
		b.WriteString(fmt.Sprintf("queue-drain: pr rebase: PR #%s rebased onto the latest master and pushed with --force-with-lease\n", num))
	}
	return b.String()
}

func doneIssueContains(doneIssues, issue string) bool {
	for _, line := range strings.Split(doneIssues, "\n") {
		if line == issue {
			return true
		}
	}
	return false
}

func cleanupRebaseWorktree(e *Env, wt string) {
	runOut("git", "-C", e.RepoDir, "worktree", "remove", "--force", wt)
	os.RemoveAll(wt)
	runOut("git", "-C", e.RepoDir, "worktree", "prune")
}
