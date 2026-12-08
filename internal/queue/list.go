package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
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

const listGHConcurrency = 8

type ghLabel struct {
	Name string `json:"name"`
}

type ghIssue struct {
	Number int       `json:"number"`
	Title  string    `json:"title"`
	Labels []ghLabel `json:"labels"`
	Body   string    `json:"body"`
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
	e.logIndex().build(e)
	sections := []struct {
		label, role, emoji string
	}{
		{e.Labels.Working, "working", "🔄"},
		{e.Labels.Ready, "ready", "🟢"},
		{e.Labels.Done, "done", "✅"},
		{e.Labels.NeedsHuman, "human", "❌"},
	}
	issues := issuesWithLabels(e, repo)
	sectionRows := make([][]ghIssue, len(sections))
	for _, issue := range issues {
		matched := map[int]bool{}
		for _, label := range issue.Labels {
			for si := range sections {
				if sections[si].label == label.Name && !matched[si] {
					matched[si] = true
					sectionRows[si] = append(sectionRows[si], issue)
				}
			}
		}
	}
	rows := make([][]string, len(sectionRows))
	type rowJob struct {
		section, row int
		issue        ghIssue
	}
	var jobs []rowJob
	for si, sr := range sectionRows {
		rows[si] = make([]string, len(sr))
		for ri, issue := range sr {
			jobs = append(jobs, rowJob{section: si, row: ri, issue: issue})
		}
	}
	g := new(errgroup.Group)
	g.SetLimit(listGHConcurrency)
	for _, j := range jobs {
		g.Go(func() error {
			rows[j.section][j.row] = listRow(e, repo, sections[j.section].role, sections[j.section].emoji, j.issue)
			return nil
		})
	}
	_ = g.Wait()
	var b strings.Builder
	fmt.Fprintf(&b, "queue list (%s)\n", repo)
	for si, section := range sections {
		sectionStart := time.Now()
		if len(rows[si]) == 0 {
			b.WriteString(fmt.Sprintf("%s (0)\n  none\n", section.label))
		} else {
			fmt.Fprintf(&b, "%s (%d)\n", section.label, len(rows[si]))
			for _, row := range rows[si] {
				b.WriteString(row)
			}
		}
		t.done(section.role, sectionStart)
	}
	if e.Verbose {
		b.WriteString(fmt.Sprintf("list detail: the log path per issue is the newest session log in %s\n", e.LogDir))
	}
	return b.String(), nil
}

func listRow(e *Env, repo, role, emoji string, issue ghIssue) string {
	n := strconv.Itoa(issue.Number)
	logFile := newestLogInDir(e, n)
	since := workingSince(e, n)
	checked, total, ok := checkboxCounts(issue.Body)
	prog := progressText(e, n, role, checked, total, ok)
	var b strings.Builder
	fmt.Fprintf(&b, "  #%s %s\n", n, issue.Title)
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

// issuesWithLabels fetches every open issue once (numbers, titles,
// labels and bodies in one gh call) and bucket them per label; the
// list render never reaches back out to gh for section membership.
func issuesWithLabels(e *Env, repo string) []ghIssue {
	raw := GhQuery(e, "issue", "list",
		"--repo", repo, "--state", "open",
		"--limit", "1000",
		"--json", "number,title,labels,body")
	var rows []ghIssue
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	seen := map[int]bool{}
	issues := make([]ghIssue, 0, len(rows))
	for _, row := range rows {
		if row.Number <= 0 || seen[row.Number] {
			continue
		}
		seen[row.Number] = true
		issues = append(issues, row)
	}
	return issues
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
