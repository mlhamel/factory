package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Stamp inside the "## Note for the retry" heading: UTC, minute precision.
const resumeNoteStamp = "2006-01-02 15:04 UTC"

// The marker comment the drain prompt tells a blocked session to post,
// and the heading the fold produces. The fold is idempotent: a body
// that already carries the heading is not folded twice.
const (
	clarificationMarker = "**Question for the human:**"
	foldHeading         = "## Clarifications (folded from the comment thread)"
)

// jqClarComments renders every comment as one TSV row (author, body);
// @tsv escapes newlines and tabs inside the body so rows stay one line.
const jqClarifications = `[.comments[] | [(.author.login // ""), (.body // "")] | @tsv] | .[]`

// Resume relabels an open `needs-human` issue back to `agent-ready` and,
// with a message, appends a dated operator note to the END of the issue
// body. Before relabeling it also folds the comment thread: every
// answered clarification round — a `**Question for the human:**`
// comment followed by replies the drainer did not author — becomes a
// `## Clarifications` section at the end of the body. The fold and the
// note go in the body because the prompt builder feeds a retry session
// the body — comments never reach the run. Pure GitHub-side: no lock,
// no checkout, no git state.
func Resume(e *Env, args []string) (string, error) {
	dryRun := false
	var rest []string
	for _, arg := range args {
		if arg == "--dry-run" {
			dryRun = true
			continue
		}
		rest = append(rest, arg)
	}
	if len(rest) < 1 || !isPRNumber(rest[0]) {
		return "", ArgError("resume", "resume: expected an issue number")
	}
	n := rest[0]
	message := strings.TrimSpace(strings.Join(rest[1:], " "))

	if err := checkGhPrereqs(e, "issue artifacts need"); err != nil {
		return "", err
	}
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
	}
	if !dryRun {
		if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
			return "", DieError{msg: err.Error()}
		}
	}

	var b strings.Builder
	payload, err := ghFatal(e, "issue", "view", n, "--repo", repo,
		"--json", "state,title,labels,body",
		"--jq", `[.state, (.title // ""), ([.labels[].name] | join(",")), (.body // "")] | @tsv`)
	if err != nil {
		return "", err
	}
	// Real `gh --jq` prints @tsv strings raw; the test stub's plain jq
	// JSON-encodes them (quotes, literal \t/\n). Normalize to the raw
	// shape, then unescape the @tsv escapes, before splitting.
	p := strings.TrimPrefix(strings.TrimRight(payload, "\n"), "\"")
	fields := strings.SplitN(tsvUnescape(strings.TrimSuffix(p, "\"")), "\t", 4)
	if len(fields) < 4 {
		return "", DieError{msg: fmt.Sprintf("resume: issue #%s: gh returned no body", n)}
	}
	state := fields[0]
	labels := tsvUnescape(fields[2])
	body := tsvUnescape(fields[3])

	hasLabel := func(want string) bool {
		for _, l := range strings.Split(labels, ",") {
			if l == want {
				return true
			}
		}
		return false
	}
	// Real gh exports state as "OPEN"/"CLOSED"; fold the case — the
	// message below would otherwise fire for every open issue.
	if !strings.EqualFold(state, "open") {
		return "", DieError{msg: fmt.Sprintf("resume: issue #%s is %s — only an open issue labeled %s can be resumed", n, state, e.Labels.NeedsHuman)}
	}
	switch {
	case hasLabel(e.Labels.Ready):
		return "", DieError{msg: fmt.Sprintf("resume: issue #%s is already armed (labeled %s) — nothing to resume", n, e.Labels.Ready)}
	case hasLabel(e.Labels.Working):
		return "", DieError{msg: fmt.Sprintf("resume: issue #%s is labeled %s — a live child is working it, do not resume", n, e.Labels.Working)}
	case hasLabel(e.Labels.Done):
		return "", DieError{msg: fmt.Sprintf("resume: issue #%s is labeled %s — it is done, not blocked", n, e.Labels.Done)}
	case !hasLabel(e.Labels.NeedsHuman):
		return "", DieError{msg: fmt.Sprintf("resume: issue #%s is not labeled %s — nothing to resume", n, e.Labels.NeedsHuman)}
	}

	now := time.Now().UTC()
	// Fold answered clarification Q&A into the body unless it was
	// folded already (resume after a second block), and never let a
	// thread-read failure block the relabel — GhApp traced the call.
	fold := ""
	if !strings.Contains(body, foldHeading) {
		if f, err := foldClarifications(e, repo, n, now.Format(resumeNoteStamp)); err == nil {
			fold = f
		}
	}
	note := ""
	if message != "" {
		note = fmt.Sprintf("## Note for the retry (%s, operator)\n%s", now.Format(resumeNoteStamp), message)
	}

	if dryRun {
		b.WriteString(fmt.Sprintf("queue: issue #%s: would relabel %s → %s\n", n, e.Labels.NeedsHuman, e.Labels.Ready))
		if fold != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: would append the folded clarification Q&A to the end of the body:\n", n))
			for _, line := range strings.Split(strings.TrimSuffix(fold, "\n"), "\n") {
				b.WriteString("+" + line + "\n")
			}
		}
		if note != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: would append to the end of the body:\n", n))
			for _, line := range strings.Split(note, "\n") {
				b.WriteString("+" + line + "\n")
			}
		} else if fold == "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: no message given — the body would stay as is\n", n))
		}
		b.WriteString("queue: dry-run — nothing done\n")
		return b.String(), nil
	}

	stamp := time.Now().Format("20060102-150405")
	if err := RelabelIssue(e, repo, n, e.Labels.Ready, e.Labels.NeedsHuman); err != nil {
		return "", err
	}
	// #919: the explicit re-arm clears the unproductive tally — the
	// next pass claims the issue with a fresh count. The drop shares
	// the state file's unlocked read-modify-write (see
	// readUnproductive in unproductive.go): a tally interleaved with a
	// live drain pass can be lost — accepted at one-pass scale for V1.
	unproductiveDrop(e, n)
	b.WriteString(fmt.Sprintf("queue: issue #%s: relabeled %s → %s\n", n, e.Labels.NeedsHuman, e.Labels.Ready))

	newBody := body
	if fold != "" {
		newBody = appendNoteToBody(newBody, fold)
	}
	if note != "" {
		newBody = appendNoteToBody(newBody, note)
	}
	if newBody != body {
		tmp, err := os.CreateTemp("", "factory-resume-*.md")
		if err != nil {
			return b.String(), DieError{msg: err.Error()}
		}
		bodyPath := tmp.Name()
		_, writeErr := tmp.WriteString(newBody)
		if closeErr := tmp.Close(); closeErr != nil && writeErr == nil {
			writeErr = closeErr
		}
		if writeErr != nil {
			os.Remove(bodyPath)
			return b.String(), DieError{msg: writeErr.Error()}
		}
		if _, err := ghFatal(e, "issue", "edit", n, "--repo", repo, "--body-file", bodyPath); err != nil {
			os.Remove(bodyPath)
			return b.String(), err
		}
		os.Remove(bodyPath)
		if fold != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: appended the folded clarification Q&A to the end of the body\n", n))
		}
		if note != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: appended the operator note to the end of the body\n", n))
		}
	} else {
		b.WriteString(fmt.Sprintf("queue: issue #%s: no message given — the body stays as is\n", n))
	}

	details := fmt.Sprintf("relabeled %s → %s", e.Labels.NeedsHuman, e.Labels.Ready)
	switch {
	case fold != "" && note != "":
		details += "; folded the answered clarification Q&A into the body; retry note appended to the body"
	case fold != "":
		details += "; folded the answered clarification Q&A into the body"
	case note != "":
		details += "; retry note appended to the body"
	default:
		details += "; no retry note (no message given)"
	}
	audit := "Queue drainer: operator resumed this issue — " + details + "."
	if _, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", audit); err != nil {
		return b.String(), err
	}
	b.WriteString(fmt.Sprintf("queue: issue #%s: audit comment posted\n", n))

	logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s-resume.log", n, stamp))
	if err := os.WriteFile(logFile, []byte(b.String()), 0o644); err != nil {
		b.WriteString(fmt.Sprintf("queue: WARNING could not write %s (%s)\n", logFile, err))
	}
	return b.String(), nil
}

// appendNoteToBody adds note after exactly one blank line, keeping
// every byte of body.
func appendNoteToBody(body, note string) string {
	if body == "" {
		return note
	}
	sep := "\n"
	if !strings.HasSuffix(body, "\n") {
		sep = "\n\n"
	}
	return body + sep + note
}

// clarRound is one question round: the drainer's marker comment plus
// every reply after it that the drainer did not author.
type clarRound struct {
	question string
	answers  []string
}

// foldClarifications reads the comment thread and builds a
// `## Clarifications` section from every ANSWERED round: a
// `**Question for the human:**` comment followed by one or more
// replies that the drainer did not author. Unanswered rounds stay out
// — the retry session asks again (the prompt pre-flight does the same
// triage). Returns "" when the thread has nothing to fold.
func foldClarifications(e *Env, repo, n, stamp string) (string, error) {
	payload, err := GhApp(e, "issue", "view", n, "--repo", repo,
		"--json", "comments", "--jq", jqClarifications)
	if err != nil {
		return "", err
	}
	var rounds []clarRound
	for _, line := range strings.Split(strings.TrimRight(payload, "\n"), "\n") {
		// Trim terminators only: a @tsv row may legitimately start
		// with a tab (empty author login) or answer text, and
		// TrimSpace would eat into it.
		line = strings.Trim(line, "\r\n")
		if line == "" {
			continue
		}
		// Real gh prints the @tsv rows raw; the test stub's plain jq
		// JSON-encodes each one — strip the quotes, then unescape.
		author, body, ok := parseCommentRow(line)
		if !ok {
			continue
		}
		switch {
		case strings.Contains(body, clarificationMarker):
			rounds = append(rounds, clarRound{question: body})
		case len(rounds) > 0 && !isDrainerComment(author, body):
			rounds[len(rounds)-1].answers = append(rounds[len(rounds)-1].answers, body)
		}
	}
	var answered []clarRound
	for _, r := range rounds {
		if len(r.answers) > 0 {
			answered = append(answered, r)
		}
	}
	if len(answered) == 0 {
		return "", nil
	}
	return clarificationSection(stamp, answered), nil
}

// parseCommentRow splits one TSV comment row into author and body.
// Real gh prints the @tsv rows raw; the test stub's plain jq encodes
// each row as a JSON string — a fully quoted row is decoded first,
// then tsvUnescape handles the @tsv escapes (newlines, tabs, quotes)
// either way. GitHub logins never start with a quote, so a leading
// quote unambiguously marks the stub's JSON form.
func parseCommentRow(line string) (author, body string, ok bool) {
	row := line
	if strings.HasPrefix(line, "\"") {
		if u, err := strconv.Unquote(line); err == nil {
			row = u
		}
	}
	f := strings.SplitN(tsvUnescape(row), "\t", 2)
	if len(f) < 2 {
		return "", "", false
	}
	return f[0], f[1], true
}

// isDrainerComment reports whether the drainer itself (or any GitHub
// bot) authored the comment — those are never operator answers.
func isDrainerComment(author, body string) bool {
	return strings.HasPrefix(body, "Queue drainer") || strings.HasSuffix(author, "[bot]")
}

// clarificationSection renders the fold: each answered round as the
// verbatim question and replies, quoted so they cannot read as
// instructions to the retry session.
func clarificationSection(stamp string, rounds []clarRound) string {
	var b strings.Builder
	b.WriteString(foldHeading + "\n\n")
	for i, r := range rounds {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(fmt.Sprintf("**Asked (round %d):**\n\n", i+1))
		b.WriteString(quoteForBody(r.question))
		b.WriteString("\n**Reply:**\n\n")
		for j, a := range r.answers {
			if j > 0 {
				b.WriteString("\n")
			}
			b.WriteString(quoteForBody(a))
		}
	}
	section := strings.TrimRight(b.String(), "\n")
	return section + "\n\n_Folded " + stamp + " by the queue drainer._"
}

// quoteForBody prefixes every line with "> ", keeping empty lines as
// a bare ">" so blank lines inside a quoted comment survive.
func quoteForBody(body string) string {
	lines := strings.Split(strings.Trim(body, "\n"), "\n")
	for i, l := range lines {
		if l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
