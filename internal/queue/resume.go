package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
)

// Stamp inside the "## Note for the retry" heading: UTC, minute precision.
const resumeNoteStamp = "2006-01-02 15:04 UTC"

// The marker comment the drain prompt tells a blocked session to post,
// and the heading the fold produces. The fold is idempotent: a body
// that already carries the heading is not folded twice.
const (
	clarificationMarker = "**Question for the human:**"
	foldHeading         = "## Clarifications (folded from the comment thread)"
	// #980: ackEmoji prefixes the drainer's receipt for parsed keycap
	// answers ("📝 Recorded: Q1 → 2️⃣ …", posted once the fold lands in
	// the body) and marks the comment as drainer-authored so an ack can
	// never be folded as an operator answer (see isDrainerComment).
	ackEmoji = "📝"
	// #984: reactionAckEmoji is the SUCCESS reaction the drainer adds
	// once per accepted answer comment (REST content `+1`) before the
	// 📝 receipt: a 👍 reads as "received and accepted" — the answer is
	// being recorded — while 👀 would read as "just looking". GitHub's
	// reaction set caps the choices at 👍 👎 😄 🎉 😕 ❤️ 🚀 👀, so a
	// numbered option itself can never be a reaction: the keycap answer
	// and the recognition never collide.
	reactionAckEmoji = "👍"
)

// jqClarifications renders every comment as one TSV row (comment id,
// author, body); @tsv escapes newlines and tabs inside the body so
// rows stay one line. The id feeds the #984 reaction ack — a row whose
// id is empty (old payloads) parses fine but can never be reacted on.
// The parens around the tostring cast are load-bearing: jq binds `,`
// tighter than `|`, so the bare cell would pipe `.author` onto the
// cast's "" output and fail every row.
const jqClarifications = `[.comments[] | [((.id // "") | tostring), (.author.login // ""), (.body // "")] | @tsv] | .[]`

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
	// #1106: a verification gate refuses the verb outright — even when
	// a triage slip parked it beside needs-human, the re-arm lane must
	// never fire for it.
	case hasLabel(string(labelstate.LabelHumanVerification)):
		return "", DieError{msg: fmt.Sprintf("resume: issue #%s is labeled %s — a verification gate is not queue work, never resume it", n, string(labelstate.LabelHumanVerification))}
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
	// One comment fetch feeds everything: fold answered clarification
	// Q&A into the body unless it was folded already (resume after a
	// second block), and #980's parse of keycap-numbered answers. A
	// thread-read failure still never blocks the relabel — GhApp traced
	// the call; an unreadable answer does stop it (cf.ask below).
	var cf clarFold
	if !strings.Contains(body, foldHeading) {
		if f, err := foldClarifications(e, repo, n, now.Format(resumeNoteStamp)); err == nil {
			cf = f
		}
	}
	note := ""
	if message != "" {
		note = fmt.Sprintf("## Note for the retry (%s, operator)\n%s", now.Format(resumeNoteStamp), message)
	}

	if dryRun {
		if cf.ask != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: unreadable numbered answer — no relabel, no fold, no operator note; would post:\n", n))
			for _, line := range strings.Split(strings.TrimSuffix(cf.ask, "\n"), "\n") {
				b.WriteString("+" + line + "\n")
			}
			b.WriteString(fmt.Sprintf("queue: issue #%s: the issue would stay %s\n", n, e.Labels.NeedsHuman))
			b.WriteString("queue: dry-run — nothing done\n")
			return b.String(), nil
		}
		b.WriteString(fmt.Sprintf("queue: issue #%s: would relabel %s → %s\n", n, e.Labels.NeedsHuman, e.Labels.Ready))
		if cf.fold != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: would append the folded clarification Q&A to the end of the body:\n", n))
			for _, line := range strings.Split(strings.TrimSuffix(cf.fold, "\n"), "\n") {
				b.WriteString("+" + line + "\n")
			}
			if cf.ack != "" {
				b.WriteString("+" + cf.ack + "\n")
			}
		}
		if note != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: would append to the end of the body:\n", n))
			for _, line := range strings.Split(note, "\n") {
				b.WriteString("+" + line + "\n")
			}
		} else if cf.fold == "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: no message given — the body would stay as is\n", n))
		}
		b.WriteString("queue: dry-run — nothing done\n")
		return b.String(), nil
	}

	stamp := time.Now().Format("20060102-150405")
	// #980: an attempted keycap answer that parses to nothing valid
	// stops the resume before any relabel, fold or operator note — the
	// thread stays needs-human and the drainer asks again, once.
	if cf.ask != "" && !cf.asked {
		if _, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", cf.ask); err != nil {
			return b.String(), err
		}
		b.WriteString(fmt.Sprintf("queue: issue #%s: posted the ask-again comment\n", n))
	}
	if cf.ask != "" {
		if cf.asked {
			b.WriteString(fmt.Sprintf("queue: issue #%s: the ask-again comment is already in the thread — not repeated\n", n))
		}
		b.WriteString(fmt.Sprintf("queue: issue #%s: unreadable numbered answer — nothing folded or relabeled; the issue stays %s\n", n, e.Labels.NeedsHuman))
		logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s-resume.log", n, stamp))
		if err := os.WriteFile(logFile, []byte(b.String()), 0o644); err != nil {
			b.WriteString(fmt.Sprintf("queue: WARNING could not write %s (%s)\n", logFile, err))
		}
		return b.String(), nil
	}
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
	if cf.fold != "" {
		newBody = appendNoteToBody(newBody, cf.fold)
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
		if cf.fold != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: appended the folded clarification Q&A to the end of the body\n", n))
			// #984: the 👍 success reactions precede the 📝 receipt —
			// the fold has landed, so the answers are accepted and
			// worth recognizing; a reaction that fails is logged and
			// moves on (never blocks the receipt nor the resume).
			for _, id := range cf.react {
				reacted, err := addAnswerReaction(e, repo, id)
				switch {
				case err != nil:
					b.WriteString(fmt.Sprintf("queue: WARNING could not react %s on answer comment %s (%s)\n",
						reactionAckEmoji, id, err))
				case reacted:
					b.WriteString(fmt.Sprintf("queue: issue #%s: %s answer reaction added on comment %s\n",
						n, reactionAckEmoji, id))
				default:
					b.WriteString(fmt.Sprintf("queue: issue #%s: %s answer reaction already on comment %s\n",
						n, reactionAckEmoji, id))
				}
			}
			// #980: the 📝 receipt follows the body edit it
			// acknowledges — once (an identical ack already in the
			// thread would have blanked cf.ack in foldClarifications).
			if cf.ack != "" {
				if _, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", cf.ack); err != nil {
					b.WriteString(fmt.Sprintf("queue: WARNING could not post the %s recorded-answers ack (%s)\n", ackEmoji, err))
				} else {
					b.WriteString(fmt.Sprintf("queue: issue #%s: %s recorded-answers ack posted\n", n, ackEmoji))
				}
			}
		}
		if note != "" {
			b.WriteString(fmt.Sprintf("queue: issue #%s: appended the operator note to the end of the body\n", n))
		}
	} else {
		b.WriteString(fmt.Sprintf("queue: issue #%s: no message given — the body stays as is\n", n))
	}

	details := fmt.Sprintf("relabeled %s → %s", e.Labels.NeedsHuman, e.Labels.Ready)
	switch {
	case cf.fold != "" && note != "":
		details += "; folded the answered clarification Q&A into the body; retry note appended to the body"
	case cf.fold != "":
		details += "; folded the answered clarification Q&A into the body"
	case note != "":
		details += "; retry note appended to the body"
	default:
		details += "; no retry note (no message given)"
	}
	if cf.fold != "" && cf.ack != "" {
		details = strings.Replace(details,
			"; folded the answered clarification Q&A into the body",
			"; folded the answered clarification Q&A into the body (acknowledged with "+ackEmoji+")", 1)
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

// clarReply is one comment row the fold loop can attribute: the id
// comes along for the #984 reaction ack ("" for payloads old enough to
// omit it — such answers fold but can never be reacted on).
type clarReply struct {
	id   string
	body string
}

// clarRound is one question round: the drainer's marker comment plus
// every reply after it that the drainer did not author. picks is
// filled only for rounds that are about to be folded.
type clarRound struct {
	question string
	answers  []clarReply
	picks    []clarPick
}

// clarQuestion is one question inside a round's marker comment: the
// prompt numbers multiple questions 1., 2., …, and Qn in an answer
// refers to them by order of appearance.
type clarQuestion struct {
	text    string
	options map[int]string
}

// clarPick is one parsed answer: Qq → opt (label from the question).
type clarPick struct {
	q, opt int
	label  string
}

// roundProblem is one reply that looked like a numbered answer but
// parsed to nothing valid.
type roundProblem struct {
	reply  string
	reason string
}

// clarFold is what one comment fetch yields for the emoji protocol.
type clarFold struct {
	fold  string   // "## Clarifications…" section, "" when nothing to fold
	ack   string   // 📝 receipt comment, "" when no new picks to acknowledge
	ask   string   // ask-again comment, non-empty when an answer is unreadable
	asked bool     // the identical ask-again comment is already in the thread
	react []string // #984: comment ids to react 👍 on — every reply of an
	// accepted round that itself parsed to at least one recorded pick,
	// in thread order; empty on the ask path and for free-text replies
}

// foldClarifications reads the comment thread once and builds a
// `## Clarifications` section from every ANSWERED round: a
// `**Question for the human:**` comment followed by one or more
// replies that the drainer did not author. Unanswered rounds stay out
// — the retry session asks again (the prompt pre-flight does the same
// triage). Returns "" when the thread has nothing to fold.
//
// #980: replies that look like numbered answers (keycap emoji, `Q1: …`
// tags, a bare option number) are parsed — parsed picks land in the
// fold's **Chosen (parsed):** lines and in the 📝 ack that Resume posts
// after the body edit. An attempt that parses to nothing valid aborts
// the fold: the returned ask comment makes the human reply again.
func foldClarifications(e *Env, repo, n, stamp string) (clarFold, error) {
	payload, err := GhApp(e, "issue", "view", n, "--repo", repo,
		"--json", "comments", "--jq", jqClarifications)
	if err != nil {
		return clarFold{}, err
	}
	var rounds []clarRound
	var bodies []string
	for _, line := range strings.Split(strings.TrimRight(payload, "\n"), "\n") {
		// Trim terminators only: a @tsv row may legitimately start
		// with a tab (empty comment id) or answer text, and
		// TrimSpace would eat into it.
		line = strings.Trim(line, "\r\n")
		if line == "" {
			continue
		}
		// Real gh prints the @tsv rows raw; the test stub's plain jq
		// JSON-encodes each one — strip the quotes, then unescape.
		id, author, body, ok := parseCommentRow(line)
		if !ok {
			continue
		}
		bodies = append(bodies, body)
		switch {
		case strings.Contains(body, clarificationMarker):
			rounds = append(rounds, clarRound{question: body})
		case len(rounds) > 0 && !isDrainerComment(author, body):
			rounds[len(rounds)-1].answers = append(rounds[len(rounds)-1].answers, clarReply{id: id, body: body})
		}
	}
	var answered []clarRound
	var problems []string
	var react []string
	for _, r := range rounds {
		if len(r.answers) == 0 {
			continue
		}
		qs := clarQuestions(r.question)
		parsed := make([]string, 0, len(r.answers))
		for _, a := range r.answers {
			parsed = append(parsed, a.body)
		}
		picks, ps := parseRoundAnswers(parsed, qs)
		if len(ps) > 0 {
			for _, p := range ps {
				problems = append(problems, fmt.Sprintf("- round %d reply %s: %s",
					len(answered)+1, quoteOneLine(p.reply), p.reason))
			}
			continue
		}
		r.picks = picks
		// #984: an accepted round earns the 👍 reaction on every reply
		// that itself parsed to at least one recorded pick — the one
		// numbered reply of a single-question round, the compact
		// Q1/Q2 list, a per-question follow-up, even a repeated
		// identical pick. Free-text replies inside the round answer
		// prose, not numbers, and stay unreacted; a round with any
		// problem reacts nowhere (the ask replaces it). The parse is
		// deterministic, so re-parsing each reply against its own
		// round is a safe way to attribute the picks to comments.
		for _, a := range r.answers {
			if a.id == "" || slices.Contains(react, a.id) {
				continue
			}
			if p, reason := parseClarAnswer(a.body, qs); reason == "" && len(p) > 0 {
				react = append(react, a.id)
			}
		}
		answered = append(answered, r)
	}
	var cf clarFold
	switch {
	case len(problems) > 0:
		cf.ask = clarAskComment(e.Labels.NeedsHuman, problems)
		cf.asked = slices.Contains(bodies, cf.ask)
	case len(answered) == 0:
		return clarFold{}, nil
	default:
		cf.fold = clarificationSection(stamp, answered)
		cf.react = react
		if cf.ack = clarAck(answered); cf.ack != "" && slices.Contains(bodies, cf.ack) {
			cf.ack = ""
		}
	}
	return cf, nil
}

// parseCommentRow splits one TSV comment row into id, author and body.
// Real gh prints the @tsv rows raw; the test stub's plain jq encodes
// each row as a JSON string — a fully quoted row is decoded first,
// then tsvUnescape handles the @tsv escapes (newlines, tabs, quotes)
// either way. GitHub logins never start with a quote, so a leading
// quote unambiguously marks the stub's JSON form.
func parseCommentRow(line string) (id, author, body string, ok bool) {
	row := line
	if strings.HasPrefix(line, "\"") {
		if u, err := strconv.Unquote(line); err == nil {
			row = u
		}
	}
	f := strings.SplitN(tsvUnescape(row), "\t", 3)
	if len(f) < 3 {
		return "", "", "", false
	}
	return f[0], f[1], f[2], true
}

// addAnswerReaction adds the #984 success reaction (👍, REST content
// `+1`) to one parsed answer comment. Idempotent by construction, two
// layers deep: the pre-check lists the comment's reactions filtered to
// +1 and skips the POST when any of them is the drainer's own login
// (botUserMatches folds the login's renderings together), and GitHub
// itself refuses a second identical reaction per user — so a pass that
// crashed right after reacting, or a human-answered round replayed by
// the watcher, never lands a duplicate. The reacted flag tells the
// caller which of the two benign outcomes happened; the error return
// exists to be logged as a WARNING and nothing more — a failed reaction
// must never block the 📝 receipt recorded right after it, nor the
// resume flow that follows.
func addAnswerReaction(e *Env, repo, id string) (reacted bool, err error) {
	path := fmt.Sprintf("repos/%s/issues/comments/%s/reactions", repo, id)
	out, err := GhApp(e, "api", path, "-f", "content=+1")
	if err != nil {
		return false, err
	}
	var rs []struct {
		User struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if jsonErr := json.Unmarshal([]byte(out), &rs); jsonErr == nil {
		for _, r := range rs {
			if botUserMatches(r.User.Login, e.BotUser) {
				return false, nil
			}
		}
	}
	if _, err := GhApp(e, "api", path, "--method", "POST", "-f", "content=+1"); err != nil {
		return false, err
	}
	return true, nil
}

// Keycap emoji matching. The variation selector (U+FE0F) is optional —
// both `2\uFE0F\u20E3` and bare `2\u20E3` render as the keycap digit —
// so every matcher below tolerates it instead of normalizing the text.
var (
	clarKeycapRe = regexp.MustCompile(`[0-9]+(?:\x{FE0F})?\x{20E3}`)
	clarQTagRe   = regexp.MustCompile(`(?i)Q([0-9]+)\s*[:：]`)
	clarNumLine  = regexp.MustCompile(`(?m)^\s*[0-9]+[.)]\s+\S`)
	clarAllDigit = regexp.MustCompile(`^[0-9]+$`)
	clarTagGap   = regexp.MustCompile(`^[\s,;]*$`)
)

// clarQuestions splits a question comment into its numbered questions
// (`1. …`, `2. …`); a comment without numbered lines is one question
// spanning the whole body. Preamble lines before the first number are
// ignored — only the numbered segments carry listed options.
func clarQuestions(body string) []clarQuestion {
	ms := clarNumLine.FindAllStringSubmatchIndex(body, -1)
	if len(ms) == 0 {
		return []clarQuestion{{text: body, options: clarOptions(body)}}
	}
	qs := make([]clarQuestion, 0, len(ms))
	for i, m := range ms {
		end := len(body)
		if i+1 < len(ms) {
			end = ms[i+1][0]
		}
		text := body[m[0]:end]
		qs = append(qs, clarQuestion{text: text, options: clarOptions(text)})
	}
	return qs
}

// clarOptions maps option number → label for every keycap emoji in
// text: `1️⃣ token — simplest; 2️⃣ keychain — safer.` Labels run from
// one keycap to the next, trimmed of separators.
func clarOptions(text string) map[int]string {
	ms := clarKeycapRe.FindAllStringSubmatchIndex(text, -1)
	if len(ms) == 0 {
		return nil
	}
	opts := make(map[int]string)
	for i, m := range ms {
		num, err := keycapNumber(text[m[0]:m[1]])
		if err != nil {
			continue
		}
		end := len(text)
		if i+1 < len(ms) {
			end = ms[i+1][0]
		}
		opts[num] = strings.Trim(text[m[1]:end], " \t\n;,.*_—–-.")
	}
	return opts
}

// keycapNumber strips the emoji dressing from a keycap token ("2️⃣")
// and returns the option number.
func keycapNumber(token string) (int, error) {
	var b strings.Builder
	for _, r := range token {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return strconv.Atoi(b.String())
}

// keycapString renders an option number the way the prompt lists
// options: the digit followed by the emoji keycap.
func keycapString(opt int) string {
	return strconv.Itoa(opt) + "\uFE0F\u20E3"
}

// parseRoundAnswers parses every reply of one round and aggregates the
// picks over all parsed replies (a repeated pick is idempotent; two
// different options for the same Q conflict). Any attempted-but-
// unreadable reply produces a problem, and any problem invalidates the
// whole round — the drainer asks again instead of guessing.
func parseRoundAnswers(answers []string, qs []clarQuestion) (picks []clarPick, problems []roundProblem) {
	chosen := map[int]int{}
	for _, a := range answers {
		p, reason := parseClarAnswer(a, qs)
		if reason != "" {
			problems = append(problems, roundProblem{reply: a, reason: reason})
			continue
		}
		for _, pk := range p {
			prev, ok := chosen[pk.q]
			if ok && prev != pk.opt {
				problems = append(problems, roundProblem{reply: a, reason: fmt.Sprintf(
					"it picks %s (%s) but an earlier reply already picked %s for Q%d — conflicting answers",
					pk.label, keycapString(pk.opt), keycapString(prev), pk.q)})
				continue
			}
			if !ok {
				chosen[pk.q] = pk.opt
				picks = append(picks, pk)
			}
		}
	}
	sort.Slice(picks, func(i, j int) bool { return picks[i].q < picks[j].q })
	return picks, problems
}

// parseClarAnswer parses one reply against one round's questions.
// Returns (picks, "") for a numbered answer, (nil, reason) for a reply
// that tries to answer by number but fails, and (nil, "") for ordinary
// free text — which folds verbatim, as it always has.
//
// Rules: `Q1: 2️⃣`-style tags pick that question; untagged keycap emoji
// and whole-reply bare digits only resolve when the round asked a
// single question; keycap-or-digit + prose mixes (emoji picks with
// context) stay parsed, bare-number + prose is free text.
func parseClarAnswer(body string, qs []clarQuestion) ([]clarPick, string) {
	s := strings.TrimSpace(body)
	if s == "" {
		return nil, ""
	}
	k := len(qs)
	keycaps := clarKeycapRe.FindAllStringSubmatchIndex(s, -1)
	tags := findQTags(s)
	if len(tags) == 0 && len(keycaps) == 0 {
		// A bare number as the whole reply: a choice only when the
		// round asked exactly one question ("bare digit + prose" is
		// free text — see the "2 use the token" case).
		if k == 1 && clarAllDigit.MatchString(s) {
			opt, err := strconv.Atoi(s)
			if err != nil {
				return nil, ""
			}
			p, reason := validatePick(qs, 1, opt)
			if reason != "" {
				return nil, reason
			}
			return []clarPick{p}, ""
		}
		if k > 1 && clarAllDigit.MatchString(s) {
			return nil, "a bare number is answered without saying which question it belongs to — tag it, like `Q1: 1️⃣`"
		}
		return nil, ""
	}
	var picks []clarPick
	consumed := make([]bool, len(keycaps))
	appendPick := func(q, opt int) string {
		p, reason := validatePick(qs, q, opt)
		if reason != "" {
			return reason
		}
		picks = append(picks, p)
		return ""
	}
	// Q-tagged picks: `Q1: 2️⃣`, `Q1: 2`, `q1：2️⃣`. The value must
	// follow immediately (separator characters allowed).
	for _, t := range tags {
		if !wordByteBoundary(s, t[0]) {
			continue // "FAQ2: …" is not a Q2 tag
		}
		q, err := strconv.Atoi(s[t[2]:t[3]])
		if err != nil {
			continue
		}
		vStart := t[1]
		if vStart < len(s) && s[vStart] >= '0' && s[vStart] <= '9' {
			// digit run value
			j := vStart
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			opt, err := strconv.Atoi(s[vStart:j])
			if err != nil {
				continue
			}
			// mark an overlapping keycap token consumed
			if ki, ok := keycapAt(keycaps, vStart, j); ok {
				consumed[ki] = true
			}
			if reason := appendPick(q, opt); reason != "" {
				return nil, reason
			}
			continue
		}
		for i, m := range keycaps {
			if m[0] < vStart || consumed[i] {
				continue
			}
			if !clarTagGap.MatchString(s[vStart:m[0]]) {
				break // next keycap is not this tag's value
			}
			opt, err := keycapNumber(s[m[0]:m[1]])
			if err != nil {
				continue
			}
			consumed[i] = true
			if reason := appendPick(q, opt); reason != "" {
				return nil, reason
			}
			break
		}
	}
	// Untagged keycaps: a choice only when the round asked a single
	// question; in a multi-question round they are ambiguous.
	for i, m := range keycaps {
		if consumed[i] {
			continue
		}
		if k > 1 {
			return nil, "an option emoji without a `Q<n>:` tag is ambiguous when several questions were asked — tag it, like `Q1: 1️⃣`"
		}
		opt, err := keycapNumber(s[m[0]:m[1]])
		if err != nil {
			continue
		}
		if reason := appendPick(1, opt); reason != "" {
			return nil, reason
		}
	}
	return picks, ""
}

// validatePick checks one (q, opt) against the round's questions.
func validatePick(qs []clarQuestion, q, opt int) (clarPick, string) {
	if q < 1 || q > len(qs) {
		return clarPick{}, fmt.Sprintf("question Q%d is not in this round's question list", q)
	}
	qq := &qs[q-1]
	if len(qq.options) == 0 {
		return clarPick{}, fmt.Sprintf("question Q%d lists no numbered options to pick from", q)
	}
	label, ok := qq.options[opt]
	if !ok {
		return clarPick{}, fmt.Sprintf("option %s is not listed for Q%d", keycapString(opt), q)
	}
	return clarPick{q: q, opt: opt, label: label}, ""
}

// findQTags returns Q-tag matches as [start, end, numStart, numEnd]
// spans; `Q1)` without a colon does not count.
func findQTags(s string) [][4]int {
	ms := clarQTagRe.FindAllStringSubmatchIndex(s, -1)
	var out [][4]int
	for _, m := range ms {
		out = append(out, [4]int{m[0], m[1], m[2], m[3]})
	}
	return out
}

// wordByteBoundary reports whether the match starting at i does not sit
// inside a word ("FAQ2:" must not yield a Q2 tag).
func wordByteBoundary(s string, i int) bool {
	if i == 0 {
		return true
	}
	c := s[i-1]
	return !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_')
}

// keycapAt finds a keycap token whose digit run is exactly [from, to).
func keycapAt(keycaps [][]int, from, to int) (int, bool) {
	for i, m := range keycaps {
		if m[0] == from && m[1] == to {
			return i, true
		}
	}
	return 0, false
}

// clarAskComment builds the single ask-again comment for unreadable
// numbered answers. Duplicate-guarded: Resume skips it when the exact
// same text is already in the thread.
func clarAskComment(needsHuman string, problems []string) string {
	var b strings.Builder
	b.WriteString("Queue drainer: ⚠️ could not read a numbered answer in the reply above:\n\n")
	for i, p := range problems {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(p + "\n")
	}
	fmt.Fprintf(&b, "\nReply again with a listed option number — `Q1: 1️⃣` — or write a plain-text answer.\nNothing was folded or relabeled; the issue stays `%s`.", needsHuman)
	return b.String()
}

// quoteOneLine flattens a reply to one short, backtick-free line for
// quoting inside the ask-again comment.
func quoteOneLine(body string) string {
	s := strings.Join(strings.Fields(body), " ")
	if len(s) > 80 {
		s = s[:77] + "…"
	}
	return "\"" + strings.ReplaceAll(s, "`", "'") + "\""
}

// isDrainerComment reports whether the drainer itself (or any GitHub
// bot) authored the comment — those are never operator answers. The 📝
// recorded-answers ack (and anything else prefixed with it) is
// drainer-written too, so an ack or a copy-pasted receipt can never be
// folded as an operator answer (#980).
func isDrainerComment(author, body string) bool {
	return strings.HasPrefix(body, "Queue drainer") || strings.HasPrefix(body, ackEmoji) || strings.HasSuffix(author, "[bot]")
}

// clarificationSection renders the fold: each answered round as the
// verbatim question and replies, quoted so they cannot read as
// instructions to the retry session. Rounds with parsed keycap answers
// (#980) also carry **Chosen (parsed):** lines — the machine-readable
// picks the drainer acknowledged with 📝.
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
			b.WriteString(quoteForBody(a.body))
		}
		if r.picks != nil {
			b.WriteString("\n**Chosen (parsed):**")
			for _, p := range r.picks {
				fmt.Fprintf(&b, "\n- Q%d → %s", p.q, p.label)
			}
			b.WriteString("\n")
		}
	}
	section := strings.TrimRight(b.String(), "\n")
	return section + "\n\n_Folded " + stamp + " by the queue drainer._"
}

// clarAck builds the 📝 receipt that resumes posts after folding parsed
// keycap answers: one line per pick, `Q<n> → <emoji> <label>`, plus the
// fold note. Empty when nothing was parsed — free-text replies fold as
// always and need no ack.
func clarAck(rounds []clarRound) string {
	var b strings.Builder
	var picks []clarPick
	for _, r := range rounds {
		picks = append(picks, r.picks...)
	}
	if len(picks) == 0 {
		return ""
	}
	b.WriteString(ackEmoji + " Recorded:")
	for _, p := range picks {
		fmt.Fprintf(&b, " Q%d → %s %s;", p.q, keycapString(p.opt), p.label)
	}
	s := strings.TrimSuffix(b.String(), ";")
	s += "\n\nThe parsed choices are folded into the issue body. This reply is a receipt, not an answer."
	return s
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
