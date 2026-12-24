package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
)

// Ready arms a filed issue for the drainer from the command line (the
// `ready` verb, issue #794): it relabels an open issue to `agent-ready`
// so the next drain pass claims it, whatever its starting queue state.
// The inverse of `resume` — resume requeues a blocked issue from
// `needs-human`; ready arms anything that has not started yet.
//
// Guards, in order (issue #794 acceptance):
//   - only an open issue can be made ready — a closed issue dies here;
//   - an issue already labeled `agent-ready` is an exit-0 no-op
//     (unlike `resume`, which dies on it: for ready, "already armed"
//     is the requested end state and there is nothing to change);
//   - an issue labeled `agent-working` is refused — a live child owns
//     it and the labels must not change under that session's feet.
//     Every state that means "not started yet" is valid input:
//     `needs-triage`, plain `needs-human`, `agent-done` (a finished
//     run being re-filed) and a bare open issue with no queue label.
//
// The swap removes the other queue-state labels explicitly
// (`agent-working` kept in the remove list for the invariant even
// though the guard makes that arm unreachable — RelabelIssue only
// removes labels the issue actually carries, #325) and adds
// `agent-ready`. Non-queue labels — `priority:high`, `enhancement`,
// whatever else triage filed — are never touched. After the edit the
// labels are re-read and echoed so the operator sees the resulting
// set. No audit comment, no body edit, no dry-run: the label swap is
// the whole observable action.
func Ready(e *Env, args []string) (string, error) {
	if len(args) != 1 || !isPRNumber(args[0]) {
		return "", ArgError("ready", "ready: expected an issue number")
	}
	n := args[0]

	if err := checkGhPrereqs(e, "ready needs"); err != nil {
		return "", err
	}
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
	}
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return "", DieError{msg: err.Error()}
	}

	payload, err := ghFatal(e, "issue", "view", n, "--repo", repo,
		"--json", "state,labels",
		"--jq", `[.state, ([.labels[].name] | join(","))] | @tsv`)
	if err != nil {
		return "", err
	}

	// Real `gh --jq` prints @tsv strings raw; the test stub's plain jq
	// JSON-encodes them (quotes, literal \t/\n). Normalize to the raw
	// shape, then unescape the @tsv escapes, before splitting — the
	// same dual-path convergence resume.go leans on.
	p := strings.TrimPrefix(strings.TrimRight(payload, "\n"), "\"")
	fields := strings.SplitN(tsvUnescape(strings.TrimSuffix(p, "\"")), "\t", 2)
	if len(fields) < 2 {
		return "", DieError{msg: fmt.Sprintf("ready: issue #%s: gh returned no label data", n)}
	}
	state := fields[0]
	labels := tsvUnescape(fields[1])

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
		return "", DieError{msg: fmt.Sprintf("ready: issue #%s is %s — only an open issue can be made ready", n, state)}
	}
	// #1106: a verification gate refuses the verb outright — before the
	// already-ready courtesy, since a triage slip can leave the gate
	// beside agent-ready and the slip must be corrected, not no-op'd.
	if hasLabel(string(labelstate.LabelHumanVerification)) {
		return "", DieError{msg: fmt.Sprintf("ready: issue #%s is labeled %s — a verification gate is not queue work, never make it ready", n, string(labelstate.LabelHumanVerification))}
	}
	if hasLabel(e.Labels.Ready) {
		// Already armed is the requested end state — succeed without
		// touching anything (exit 0), unlike resume which dies here.
		return fmt.Sprintf("queue: issue #%s: already %s — nothing to change\n", n, e.Labels.Ready), nil
	}
	if hasLabel(e.Labels.Working) {
		return "", DieError{msg: fmt.Sprintf("ready: issue #%s is labeled %s — a live child is working it, do not make it ready", n, e.Labels.Working)}
	}
	if hasLabel(e.Labels.Blocked) {
		// #862: the drainer parked it — blocked is the drainer's own
		// hold state, armed by the pickup scan. Ready defers: exit-0
		// no-op until the blocker lands and the drainer re-arms the
		// issue (same courtesy as the already-ready no-op above).
		return fmt.Sprintf("queue: issue #%s: already %s — held until the blocker lands — nothing to change\n", n, e.Labels.Blocked), nil
	}

	var b strings.Builder
	// Mirror resume's stamp: the verb's own log artifact pairs with it.
	stamp := time.Now().Format("20060102-150405")
	if err := RelabelIssue(e, repo, n, e.Labels.Ready,
		e.Labels.Triage, e.Labels.NeedsHuman, e.Labels.Done, e.Labels.Working, e.Labels.Blocked); err != nil {
		return "", err
	}

	var removed []string
	for _, l := range []string{e.Labels.Triage, e.Labels.NeedsHuman, e.Labels.Done, e.Labels.Working, e.Labels.Blocked} {
		if l != "" && hasLabel(l) {
			removed = append(removed, l)
		}
	}
	if len(removed) > 0 {
		b.WriteString(fmt.Sprintf("queue: issue #%s: relabeled %s → %s\n", n, strings.Join(removed, ", "), e.Labels.Ready))
	} else {
		b.WriteString(fmt.Sprintf("queue: issue #%s: labeled %s\n", n, e.Labels.Ready))
	}

	// Echo the resulting label set so the operator sees what the next
	// pass inherits; a failed re-read just omits this line — GhApp
	// traced the failure in its log.
	if present, ok := issueLabels(e, repo, n); ok {
		names := make([]string, 0, len(present))
		for l := range present {
			names = append(names, l)
		}
		sort.Strings(names)
		b.WriteString(fmt.Sprintf("queue: issue #%s: labels now: %s\n", n, strings.Join(names, ", ")))
	}

	logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s-ready.log", n, stamp))
	if err := os.WriteFile(logFile, []byte(b.String()), 0o644); err != nil {
		b.WriteString(fmt.Sprintf("queue: WARNING could not write %s (%s)\n", logFile, err))
	}
	return b.String(), nil
}
