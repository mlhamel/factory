package queuedrain

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const jqIssueRow = `.title, .state, ([.labels[].name] | join(", "))`

func Show(e *Env, args []string) (string, error) {
	n := ""
	if len(args) == 1 {
		n = args[0]
	}
	if len(args) != 1 || !isAllDigits(n) {
		return "", ArgError("show", "show: expected an issue number")
	}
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
	if _, err := ghApp(e, "issue", "view", n, "--repo", repo, "--json", "number,title,state"); err != nil {
		return "", dieError{msg: fmt.Sprintf("issue #%s not found in %s", n, repo)}
	}
	row := ghQuery(e, "issue", "view", n, "--repo", repo, "--json", "title,state,labels", "--jq", jqIssueRow)
	parts := strings.Split(row, "\n")
	field := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}
	title, state, labels := field(0), field(1), field(2)

	var b strings.Builder
	fmt.Fprintf(&b, "factory queue-drain show #%s (%s)\n\n", n, repo)
	fmt.Fprintf(&b, "#%s %s (%s)\n", n, title, state)
	fmt.Fprintf(&b, "labels: %s\n", labels)

	if pr := linkedPr(e, repo, n); pr != "" {
		prParts := strings.Split(pr, "\n")
		prField := func(i int) string {
			if i < len(prParts) {
				return prParts[i]
			}
			return ""
		}
		fmt.Fprintf(&b, "pr: %s (%s, created %s", prField(0), prField(1), isoToDisplay(prField(2)))
		if prMerged := prField(3); prMerged != "" {
			fmt.Fprintf(&b, ", merged %s", isoToDisplay(prMerged))
		}
		b.WriteString(")\n")
	}

	fmt.Fprintf(&b, "working since: %s\n", workingSince(e, n))
	if strings.Contains(labels, e.Labels.Done) {
		fmt.Fprintf(&b, "done since: %s\n", doneSince(e, repo, n))
	}
	if strings.Contains(labels, e.Labels.NeedsHuman) {
		fmt.Fprintf(&b, "broken since: %s\n", brokenSince(e, repo, n))
	}

	logFile := newestLogInDir(e, n)
	if logFile == "" {
		b.WriteString("log: none yet\n")
		return b.String(), nil
	}
	data, readErr := os.ReadFile(logFile)
	lineCount := ""
	if readErr == nil {
		lineCount = strconv.Itoa(bytes.Count(data, []byte("\n")))
	}
	fmt.Fprintf(&b, "log: %s (%s lines)\n", logFile, lineCount)

	tailOut := strings.TrimRight(string(tailWindow(data, 15)), "\n")
	if tailOut != "" {
		b.WriteString("last 15 lines:\n")
		colors := logColorsFor(os.Stdout)
		for _, line := range strings.Split(tailOut, "\n") {
			fmt.Fprintf(&b, "  %s\n", strings.Trim(colorizeLogLine(line, colors), " \t"))
		}
	}
	return b.String(), nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func tailWindow(data []byte, n int) []byte {
	records := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		records++
	}
	skip := records - n
	if skip < 0 {
		skip = 0
	}
	pos := 0
	for i := 0; i < skip; i++ {
		j := bytes.IndexByte(data[pos:], '\n')
		if j < 0 {
			break
		}
		pos += j + 1
	}
	return data[pos:]
}
