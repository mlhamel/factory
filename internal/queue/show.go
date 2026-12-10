package queue

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const jqIssueRow = `.title, .state, ([.labels[].name] | join(", "))`

func showLogList(b *strings.Builder, e *Env, n string) {
	matches, _ := filepath.Glob(filepath.Join(e.LogDir, "issue-"+n+"-*.log"))
	var logs []string
	for _, f := range matches {
		if info, err := os.Stat(f); err == nil && info.Mode().IsRegular() {
			logs = append(logs, fmt.Sprintf("%s (%d bytes)", f, info.Size()))
		}
	}
	if len(logs) == 0 {
		fmt.Fprintf(b, "show detail: no session logs for #%s in %s\n", n, e.LogDir)
		return
	}
	sort.Strings(logs)
	fmt.Fprintf(b, "show detail: %s session log(s) for #%s:\n", countWord(len(logs), "log"), n)
	for _, line := range logs {
		b.WriteString("  " + line + "\n")
	}
}

func countWord(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

func Show(e *Env, args []string) (string, error) {
	tree := false
	positional := []string{}
	for _, arg := range args {
		if arg == "--tree" {
			tree = true
			continue
		}
		positional = append(positional, arg)
	}
	n := ""
	if len(positional) == 1 {
		n = positional[0]
	}
	if len(positional) != 1 || !isAllDigits(n) {
		return "", ArgError("show", "show: expected an issue number")
	}
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	repo := e.Repo
	if repo == "" {
		r, ok := RepoSlug(e)
		if !ok {
			return "", DieError{msg: "cannot resolve the repo — set QUEUE_REPO or add an origin remote"}
		}
		repo = r
	}
	num, _ := strconv.Atoi(n)
	if tree {
		return showTree(e, repo, num)
	}
	if _, err := GhApp(e, "issue", "view", n, "--repo", repo, "--json", "number,title,state"); err != nil {
		return "", DieError{msg: fmt.Sprintf("issue #%s not found in %s", n, repo)}
	}
	row := GhQuery(e, "issue", "view", n, "--repo", repo, "--json", "title,state,labels", "--jq", jqIssueRow)
	parts := strings.Split(row, "\n")
	field := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}
	title, state, labels := field(0), field(1), field(2)

	var b strings.Builder
	fmt.Fprintf(&b, "factory queue show #%s (%s)\n\n", n, repo)
	fmt.Fprintf(&b, "#%s %s (%s)\n", n, title, state)
	fmt.Fprintf(&b, "labels: %s\n", labels)

	// One batched graphql snapshot feeds the pr line, the done-since
	// date and the broken-since date (#503): a single-issue render costs
	// exactly one graphql round-trip. When it degrades, warn on Progress
	// and fall back to the REST lookups — there the linked-PR search
	// runs once per render, feeding the pr and done lines alike.
	labeled, pulls, snapErr := showSnapshot(e, repo, []int{num})
	var prRec ghLinkedPr
	var broken string
	if snapErr == nil {
		key := strconv.Itoa(num)
		prRec = pulls[key]
		broken = labeled.at(key, e.Labels.NeedsHuman)
		if broken == "" {
			broken = logMtimeFallback(e, n)
		}
	} else {
		if e.Progress != nil {
			fmt.Fprintf(e.Progress, "queue show: batched graphql failed (%v); REST fallback\n", snapErr)
		}
		prRec = prFromRow(linkedPr(e, repo, n))
	}

	if prRec.URL != "" {
		fmt.Fprintf(&b, "pr: %s (%s, created %s", prRec.URL, prRec.State, isoToDisplay(prRec.CreatedAt))
		if prRec.MergedAt != "" {
			fmt.Fprintf(&b, ", merged %s", isoToDisplay(prRec.MergedAt))
		}
		b.WriteString(")\n")
	}

	fmt.Fprintf(&b, "working since: %s\n", workingSince(e, n))
	if strings.Contains(labels, e.Labels.Done) {
		fmt.Fprintf(&b, "done since: %s\n", doneDisplay(prRec))
	}
	if strings.Contains(labels, e.Labels.NeedsHuman) {
		if snapErr != nil {
			broken = brokenSince(e, repo, n)
		}
		fmt.Fprintf(&b, "broken since: %s\n", broken)
	}

	if e.Verbose {
		showLogList(&b, e, n)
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
		colors := e.HUD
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
