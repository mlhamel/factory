package queue

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/theme"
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
	raw := false
	positional := []string{}
	for _, arg := range args {
		if arg == "--tree" {
			tree = true
			continue
		}
		if arg == "--raw" {
			raw = true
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
	fmt.Fprintf(&b, "factory show #%s (%s)\n\n", n, repo)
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

	tailN := showTailEvents
	if e.Verbose {
		tailN = showTailEventsVerbose
	}
	if raw {
		writeRawTail(&b, data, tailN, e.HUD)
	} else {
		writeRenderedTail(&b, data, tailN, e.HUD)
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

// showTailEvents bounds the report's tail: the last n rendered entries
// — one per log event, not per raw line — so a long session still ends
// in a report (#761). showTailEventsVerbose is the wider window
// --verbose buys.
const (
	showTailEvents        = 15
	showTailEventsVerbose = 40
)

// showTailEventLines caps one rendered event's block in the tail: an
// event's first lines stay and the rest fold into a `… (+n lines)`
// marker, so a long multi-line text event trims to its gist — the full
// text remains in the log file (`factory logs` and --raw show it).
const showTailEventLines = 3

// writeRenderedTail appends the rendered log tail to the report: the
// last n entries from renderedTail, each physical line under the
// report's two-space indent and through the shared log colorizer, so
// a rendered event's `HH:MM:SS LEVEL` head and a plain line's error or
// pass keywords keep the palette they get in `factory logs`.
func writeRenderedTail(b *strings.Builder, data []byte, n int, colors theme.Palette) {
	entries := renderedTail(data, n)
	if len(entries) == 0 {
		return
	}
	fmt.Fprintf(b, "last %d events:\n", n)
	for _, entry := range entries {
		for _, line := range entry {
			fmt.Fprintf(b, "  %s\n", colorizeLogLine(line, colors))
		}
	}
}

// writeRawTail is the --raw escape hatch (mirroring `factory logs
// --raw`): the verbatim tail of the log, byte-for-byte the tail the
// report had before the rendered view (#761).
func writeRawTail(b *strings.Builder, data []byte, n int, colors theme.Palette) {
	tailOut := strings.TrimRight(string(tailWindow(data, n)), "\n")
	if tailOut == "" {
		return
	}
	fmt.Fprintf(b, "last %d lines:\n", n)
	for _, line := range strings.Split(tailOut, "\n") {
		fmt.Fprintf(b, "  %s\n", strings.Trim(colorizeLogLine(line, colors), " \t"))
	}
}

// renderedTail walks the log's physical lines through the shared event
// renderer (logrender.go — the same one `factory logs` pipes through)
// and keeps the last n entries, one per event. A line that renders
// becomes its event's block (capped, see showTailEventLines); a line
// that does not degrades to a short placeholder — tailEntry keeps the
// report a report without ever dumping raw JSON. Blank lines are not
// entries.
func renderedTail(data []byte, n int) [][]string {
	var entries [][]string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		entry := tailEntry(line)
		if entry == nil {
			continue
		}
		entries = append(entries, entry)
	}
	if len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	return entries
}

// tailEntry renders one physical log line for the tail. Known events
// come back as their rendered block, folded to the first
// showTailEventLines lines plus a `… (+n more lines)` marker. Anything
// else stays short: JSON-shaped lines (truncated writes, tool echoes,
// unknown types) become a byte-count placeholder, plain-text lines
// keep a one-line, 100-rune head so drainer failure reasons stay
// visible; blank lines return no entry.
func tailEntry(line string) []string {
	if rendered, ok := renderLogEvent(line); ok {
		block := strings.Split(rendered, "\n")
		if len(block) > showTailEventLines {
			block = append(block[:showTailEventLines:showTailEventLines],
				fmt.Sprintf("… (+%d more lines)", len(block)-showTailEventLines))
		}
		return block
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil
	}
	// Producer lines are JSON objects, so a leading brace means the
	// line is log JSON that failed to render — not prose to show.
	if strings.HasPrefix(trimmed, "{") {
		return []string{fmt.Sprintf("(unrendered JSON, %d bytes)", len(line))}
	}
	return []string{truncLogValue(oneLine(trimmed))}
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
