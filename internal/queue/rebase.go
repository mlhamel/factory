package queue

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
	prs, err := GhApp(e, "pr", "list", "--repo", repo, "--state", "open", "--limit", "50",
		"--json", "number,headRefName,createdAt,body",
		"--jq", "sort_by(.createdAt)[] | [.number, .headRefName, (.body // \"\")] | @tsv")
	if err != nil {
		b.WriteString("queue: pr rebase: WARNING could not list open pull requests — the pass continues\n")
		return b.String()
	}
	if prs == "" {
		return b.String()
	}
	if _, err := runOut("git", "-C", e.RepoDir, "fetch", "origin"); err != nil {
		b.WriteString("queue: pr rebase: WARNING git fetch origin failed — the pass continues\n")
		return b.String()
	}
	doneIssues, err := GhApp(e, "issue", "list", "--repo", repo, "--label", e.Labels.Done,
		"--state", "open", "--limit", "100", "--json", "number", "--jq", jqWorkingNumbers)
	if err != nil {
		b.WriteString(fmt.Sprintf("queue: pr rebase: WARNING could not list %s issues — the pass continues\n", e.Labels.Done))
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
			b.WriteString(fmt.Sprintf("queue: pr rebase: PR #%s does not close an issue with Closes #N — skipping\n", num))
			continue
		}
		issue := match[1]
		if !doneIssueContains(doneIssues, issue) {
			b.WriteString(fmt.Sprintf("queue: pr rebase: PR #%s issue #%s is not agent-done — skipping\n", num, issue))
			continue
		}
		expected := query("git", "-C", e.RepoDir, "rev-parse", "refs/remotes/origin/"+branch)
		if expected == "" {
			b.WriteString(fmt.Sprintf("queue: pr rebase: WARNING PR #%s head branch %s is not on origin — skipping\n", num, branch))
			continue
		}
		wt, err := os.MkdirTemp(tmpOpencode, "queue-rebase.")
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: pr rebase: WARNING could not create a worktree dir for PR #%s — skipping\n", num))
			continue
		}
		if _, err := runOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", wt, "refs/remotes/origin/"+branch); err != nil {
			b.WriteString(fmt.Sprintf("queue: pr rebase: WARNING could not open a worktree for PR #%s — skipping\n", num))
			os.RemoveAll(wt)
			continue
		}
		if _, err := runOut("git", "-C", wt, "rebase", "origin/"+e.EffectiveDefaultBranch()); err != nil {
			conflicts := query("git", "-C", wt, "diff", "--name-only", "--diff-filter=U")
			conflicts = strings.TrimSuffix(strings.TrimSuffix(strings.ReplaceAll(conflicts, "\n", ","), "\n"), ",")
			if conflicts == "" {
				conflicts = "none reported"
			}
			runOut("git", "-C", wt, "rebase", "--abort")
			cleanupRebaseWorktree(e, wt)
			// #469: the issue stays agent-done so the next pass claims
			// the conflicted PR and hands it to the conflict session —
			// only exhausted conflict attempts park an issue on a human.
			// The sweep repeats each drain pass (1 minute by default),
			// so the second sighting of the same conflict (the PR
			// notice is still the newest PR comment) says nothing new
			// and stays silent.
			prNotice := fmt.Sprintf("The drainer's rebase onto the latest %s hit conflicts in: %s. The conflict session will resolve them and push this branch.", e.EffectiveDefaultBranch(), conflicts)
			if last := strings.TrimSpace(GhQuery(e, "pr", "view", num, "--repo", repo, "--json", "comments", "--jq", `.comments[-1].body // ""`)); last == prNotice {
				b.WriteString(fmt.Sprintf("queue: pr rebase: conflicts rebasing PR #%s (%s) — the PR already carries the conflict notice — skipping the repeat\n", num, branch))
			} else {
				b.WriteString(fmt.Sprintf("queue: pr rebase: conflicts rebasing PR #%s (%s) — issue #%s stays %s for the conflict session: %s\n", num, branch, issue, e.Labels.Done, conflicts))
				GhApp(e, "issue", "comment", issue, "--repo", repo,
					"--body", fmt.Sprintf("The queue drainer tried to rebase %s onto the latest %s and hit conflicts in: %s. The issue keeps its %s label and the next pass opens a conflict session that resolves the conflicts, pushes the branch, and resumes the review — nothing is needed from a human unless the drainer exhausts its conflict attempts.", branch, e.EffectiveDefaultBranch(), conflicts, e.Labels.Done))
				GhApp(e, "pr", "comment", num, "--repo", repo, "--body", prNotice)
			}
			continue
		}
		pushOut, err := runCombined("git", "-C", wt, "push",
			"--force-with-lease=refs/heads/"+branch+":"+expected, "origin", "HEAD:refs/heads/"+branch)
		cleanupRebaseWorktree(e, wt)
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: pr rebase: WARNING --force-with-lease push failed for PR #%s — the branch moved since the fetch (%s) — skipping\n", num, pushOut))
			continue
		}
		b.WriteString(fmt.Sprintf("queue: pr rebase: PR #%s rebased onto the latest %s and pushed with --force-with-lease\n", num, e.EffectiveDefaultBranch()))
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
