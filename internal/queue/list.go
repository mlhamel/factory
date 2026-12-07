package queue

import (
	"fmt"
	"os"
	"strings"
	"time"
)

type DieError struct {
	msg string
}

func (d DieError) Error() string {
	return d.msg
}

func Die(msg string) error {
	return DieError{msg: msg}
}

func Dief(format string, args ...any) error {
	return DieError{msg: fmt.Sprintf(format, args...)}
}

func List(e *Env) (string, error) {
	t := e.startTrace("list")
	defer t.summary()
	step := time.Now()
	if err := checkPrereqs(e); err != nil {
		t.done("prereqs", step)
		return "", err
	}
	t.done("prereqs", step)
	step = time.Now()
	repo := e.Repo
	if repo == "" {
		r, ok := RepoSlug(e)
		if !ok {
			t.done("repo", step)
			return "", DieError{msg: "cannot resolve the repo — set QUEUE_REPO or add an origin remote"}
		}
		repo = r
	}
	t.done("repo", step)
	var b strings.Builder
	fmt.Fprintf(&b, "queue list (%s)\n", repo)
	sections := []struct {
		label, role, emoji string
	}{
		{e.Labels.Working, "working", "🔄"},
		{e.Labels.Ready, "ready", "🟢"},
		{e.Labels.Done, "done", "✅"},
		{e.Labels.NeedsHuman, "human", "❌"},
	}
	for _, section := range sections {
		sectionStart := time.Now()
		b.WriteString(listSection(e, repo, section.label, section.role, section.emoji))
		t.done(section.role, sectionStart)
	}
	if e.Verbose {
		b.WriteString(fmt.Sprintf("list detail: the log path per issue is the newest session log in %s\n", e.LogDir))
	}
	return b.String(), nil
}

func listSection(e *Env, repo, label, role, emoji string) string {
	rows := issuesWithLabel(e, repo, label)
	if rows == "" {
		return fmt.Sprintf("%s (0)\n  none\n", label)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%d)\n", label, strings.Count(rows, "\n")+1)
	for _, line := range strings.Split(rows, "\n") {
		n, title := splitRow(line)
		b.WriteString(listRow(e, repo, label, role, emoji, n, title))
	}
	return b.String()
}

func splitRow(line string) (string, string) {
	if i := strings.IndexByte(line, ' '); i >= 0 {
		return strings.TrimPrefix(line[:i], "#"), line[i+1:]
	}
	return strings.TrimPrefix(line, "#"), line
}

func listRow(e *Env, repo, label, role, emoji, n, title string) string {
	logFile := newestLogInDir(e, n)
	since := workingSince(e, n)
	prog := progressSegment(e, repo, n, role)
	var b strings.Builder
	fmt.Fprintf(&b, "  #%s %s\n", n, title)
	switch role {
	case "working":
		fmt.Fprintf(&b, "    %s since %s · %s · log %s\n", emoji, since, prog, orEmpty(logFile, "-"))
	case "done":
		fmt.Fprintf(&b, "    %s since %s · done %s · %s · log %s\n", emoji, since, doneSince(e, repo, n), prog, orEmpty(logFile, "-"))
	case "human":
		fmt.Fprintf(&b, "    %s since %s · broken %s · %s · log %s\n", emoji, since, brokenSince(e, repo, n), prog, orEmpty(logFile, "-"))
	case "ready":
		fmt.Fprintf(&b, "    %s armed %s · %s · log %s\n", emoji, readySince(e, repo, n), prog, orEmpty(logFile, "-"))
	}
	return b.String()
}

func issuesWithLabel(e *Env, repo, label string) string {
	return GhQuery(e, "issue", "list",
		"--repo", repo, "--label", label, "--limit", "100",
		"--json", "number,title",
		"--jq", jqIssueRows)
}

func linkedPr(e *Env, repo, n string) string {
	return GhQuery(e, "pr", "list",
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
	events := GhQuery(e, "api", "repos/"+repo+"/issues/"+n+"/timeline", "--paginate",
		"--jq", jqBrokenAt(e.Labels.NeedsHuman))
	lines := sortLines(events)
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		return isoToDisplay(lines[len(lines)-1])
	}
	logFile := newestLogInDir(e, n)
	if logFile != "" {
		if info, err := os.Stat(logFile); err == nil {
			e.trace.disk("stat " + logFile)
			return info.ModTime().UTC().Format("2006-01-02 15:04")
		}
	}
	return "unknown"
}

func readySince(e *Env, repo, n string) string {
	events := GhQuery(e, "api", "repos/"+repo+"/issues/"+n+"/timeline", "--paginate",
		"--jq", jqBrokenAt(e.Labels.Ready))
	lines := sortLines(events)
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		return isoToDisplay(lines[len(lines)-1])
	}
	return "unknown"
}
