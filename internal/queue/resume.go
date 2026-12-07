package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Stamp inside the "## Note for the retry" heading: UTC, minute precision.
const resumeNoteStamp = "2006-01-02 15:04 UTC"

// Resume relabels an open `needs-human` issue back to `agent-ready` and,
// with a message, appends a dated operator note to the END of the issue
// body. The note goes in the body because the prompt builder feeds a
// retry session the body — comments never reach the run. Pure
// GitHub-side: no lock, no checkout, no git state.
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
	note := ""
	if message != "" {
		note = fmt.Sprintf("## Note for the retry (%s, operator)\n%s", now.Format(resumeNoteStamp), message)
	}

	if dryRun {
		b.WriteString(fmt.Sprintf("queue: issue #%s: would relabel %s → %s\n", n, e.Labels.NeedsHuman, e.Labels.Ready))
		if note != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: would append to the end of the body:\n", n))
			for _, line := range strings.Split(note, "\n") {
				b.WriteString("+" + line + "\n")
			}
		} else {
			b.WriteString(fmt.Sprintf("queue: issue #%s: no message given — the body would stay as is\n", n))
		}
		b.WriteString("queue: dry-run — nothing done\n")
		return b.String(), nil
	}

	stamp := now.Format("20060102-150405")
	if _, err := ghFatal(e, "issue", "edit", n, "--repo", repo,
		"--remove-label", e.Labels.NeedsHuman, "--add-label", e.Labels.Ready); err != nil {
		return "", err
	}
	b.WriteString(fmt.Sprintf("queue: issue #%s: relabeled %s → %s\n", n, e.Labels.NeedsHuman, e.Labels.Ready))

	if note != "" {
		tmp, err := os.CreateTemp("", "factory-resume-*.md")
		if err != nil {
			return b.String(), DieError{msg: err.Error()}
		}
		bodyPath := tmp.Name()
		_, writeErr := tmp.WriteString(appendNoteToBody(body, note))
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
		b.WriteString(fmt.Sprintf("queue: issue #%s: appended the operator note to the end of the body\n", n))
	} else {
		b.WriteString(fmt.Sprintf("queue: issue #%s: no message given — the body stays as is\n", n))
	}

	audit := fmt.Sprintf("Queue drainer: operator resumed this issue — relabeled %s → %s; retry note appended to the body.", e.Labels.NeedsHuman, e.Labels.Ready)
	if note == "" {
		audit = fmt.Sprintf("Queue drainer: operator resumed this issue — relabeled %s → %s; no retry note (no message given).", e.Labels.NeedsHuman, e.Labels.Ready)
	}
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
