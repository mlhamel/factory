package queuedrain

import (
	"fmt"
	"os"
	"strings"
)

type dieError struct {
	msg string
}

func (d dieError) Error() string {
	return d.msg
}

func List(e *Env) (string, error) {
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	repo := e.Repo
	if repo == "" {
		r, ok := repoSlug(e)
		if !ok {
			return "", dieError{msg: "cannot resolve the repo — set QUEUE_DRAIN_REPO or add an origin remote"}
		}
		repo = r
	}
	var b strings.Builder
	fmt.Fprintf(&b, "queue-drain list (%s)\n", repo)
	b.WriteString(listSection(e, repo, "agent-working", "🔄"))
	b.WriteString(listSection(e, repo, "agent-done", "✅"))
	b.WriteString(listSection(e, repo, "needs-human", "❌"))
	return b.String(), nil
}

func listSection(e *Env, repo, label, emoji string) string {
	rows := issuesWithLabel(e, repo, label)
	if rows == "" {
		return fmt.Sprintf("%s (0)\n  none\n", label)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%d)\n", label, strings.Count(rows, "\n")+1)
	for _, line := range strings.Split(rows, "\n") {
		n, title := splitRow(line)
		b.WriteString(listRow(e, repo, label, emoji, n, title))
	}
	return b.String()
}

func splitRow(line string) (string, string) {
	if i := strings.IndexByte(line, ' '); i >= 0 {
		return strings.TrimPrefix(line[:i], "#"), line[i+1:]
	}
	return strings.TrimPrefix(line, "#"), line
}

func listRow(e *Env, repo, label, emoji, n, title string) string {
	logFile := newestLogInDir(e, n)
	since := workingSince(e, n)
	var b strings.Builder
	fmt.Fprintf(&b, "  #%s %s\n", n, title)
	switch label {
	case "agent-working":
		fmt.Fprintf(&b, "    %s since %s · log %s\n", emoji, since, orEmpty(logFile, "-"))
	case "agent-done":
		fmt.Fprintf(&b, "    %s since %s · done %s · log %s\n", emoji, since, doneSince(e, repo, n), orEmpty(logFile, "-"))
	case "needs-human":
		fmt.Fprintf(&b, "    %s since %s · broken %s · log %s\n", emoji, since, brokenSince(e, repo, n), orEmpty(logFile, "-"))
	}
	return b.String()
}

func issuesWithLabel(e *Env, repo, label string) string {
	return ghQuery(e, "issue", "list",
		"--repo", repo, "--label", label, "--limit", "100",
		"--json", "number,title",
		"--jq", jqIssueRows)
}

func linkedPr(e *Env, repo, n string) string {
	return ghQuery(e, "pr", "list",
		"--repo", repo,
		"--search", "Closes #"+n,
		"--state", "all", "--limit", "10",
		"--json", "url,state,createdAt,mergedAt",
		"--jq", jqLinkedPr)
}

func workingSince(e *Env, n string) string {
	logFile := newestLogInDir(e, n)
	if logFile == "" {
		return "unknown"
	}
	return stampToDisplay(logStamp(logFile))
}

func doneSince(e *Env, repo, n string) string {
	pr := linkedPr(e, repo, n)
	if pr == "" {
		return "unknown"
	}
	fields := strings.Split(pr, "\n")
	created := ""
	if len(fields) >= 3 {
		created = fields[2]
	}
	if created == "" {
		return "unknown"
	}
	return isoToDisplay(created)
}

func brokenSince(e *Env, repo, n string) string {
	events := ghQuery(e, "api", "repos/"+repo+"/issues/"+n+"/timeline", "--paginate",
		"--jq", jqBrokenAt)
	lines := sortLines(events)
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		return isoToDisplay(lines[len(lines)-1])
	}
	logFile := newestLogInDir(e, n)
	if logFile != "" {
		if info, err := os.Stat(logFile); err == nil {
			return info.ModTime().UTC().Format("2006-01-02 15:04")
		}
	}
	return "unknown"
}
