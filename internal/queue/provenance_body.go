package queue

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	pins "github.com/mlhamel/factory"
)

// provenanceRunner is the runner-side label stem: SessionRun execs
// `opencode run`, so every session the queue drives is an opencode
// session (run.go).
const provenanceRunner = "opencode"

// provenanceSession is one finished session's provenance — the block
// row and the label pair describe this, nothing more. No tokens, keys
// or auth material ride in any field: the block is public by nature
// (it lands in a PR's body).
type provenanceSession struct {
	// session is the queue-minted stamp the session log is named
	// with (issue-<issue>-<ts>.log) — the identifier the reader can
	// cross-reference in the artifacts.
	session string
	// model is the exact configured model reference, never the
	// canonicalized tag — the block records what ran, not what it
	// would alias to (the model: label already carries the tag).
	model string
	// provider is the configured provider or the model reference's
	// prefix; "" renders as unknown and skips nothing the block needs.
	provider string
	// duration is the wall-clock billing the cost record carries.
	duration float64
	// usage is the runner-reported token accounting; unknown when
	// the runner exposed none.
	usage sessionUsage
	// consults are the session's applied advisor consults (#1242),
	// read back from the records the pass minted under its (issue,
	// stamp) key — the advisor trail the Consult column renders and
	// the advisor model labels come from. No secrets ride: the
	// records' billing pair and trigger only. Nil when the session
	// ran alone; "" renders as none.
	consults []consultTrail
}

// provenanceProvider resolves a session's provider column: the Env's
// configured provider when one is set, else the model reference's
// slash prefix, else "" (rendered unknown).
func provenanceProvider(e *Env, model string) string {
	if e != nil && e.Provider != "" {
		return e.Provider
	}
	if i := strings.Index(model, "/"); i > 0 {
		return model[:i]
	}
	return ""
}

// provenanceSessionFor builds a finished session's provenanceSession
// (#1097): the model is what the session was billed as — the queue's
// e.Model when it knew it, else the versions.env MODEL_DEFAULT pin
// (embedded via the pins package, the same pin docker/session-run.sh
// sources for -e MODEL) — so a keyless session labels and rows as the
// shared default instead of unknown. The provider column derives from
// the resolved model. The fallback lives here, at the only place a
// session's model is named: the label/row functions stay total and
// empty-skipping (#1065, #1066). The advisor trail (#1242) is read
// from the consult records minted under the same (issue, stamp) key
// the consult hooks wrote them under — applied consults only.
func provenanceSessionFor(e *Env, issue, stamp string, duration float64, usage sessionUsage) provenanceSession {
	model := e.Model
	if model == "" {
		model = pins.ModelDefault
	}
	return provenanceSession{
		session:  stamp,
		model:    model,
		provider: provenanceProvider(e, model),
		duration: duration,
		usage:    usage,
		consults: consultSessionTrails(e, issue, stamp),
	}
}

// provBlock marks the provenance block's extent in a PR body. HTML
// comments — invisible in the rendered page, greppable in the blob —
// and specific enough that no other body text can collide with them.
const (
	provBlockBegin     = "<!-- queue-provenance:begin -->"
	provBlockEnd       = "<!-- queue-provenance:end -->"
	provBlockHeader    = "| Session | Runner | Model | Provider | Tokens | Duration | Consult |"
	provBlockSeparator = "| --- | --- | --- | --- | --- | --- | --- |"
)

// counts unpacks a sessionUsage into its billing pair; false when the
// runner exposed no usable accounting (degrade to unknown, never
// fail a session — the same contract sessionUsage's doc carries).
func (u sessionUsage) counts() (int64, int64, bool) {
	if u.tokensIn == nil || u.tokensOut == nil {
		return 0, 0, false
	}
	return *u.tokensIn, *u.tokensOut, true
}

// provKnown renders the unknown placeholder for a provenance cell the
// session gave no value for.
const provUnknown = "unknown"

// provenanceRow renders one session's table row. Columns the session
// could not know render unknown, never guessed.
// provConsultNone is the Consult cell for a session no applied
// consult record names: the trail is a fact about the log dir, so the
// unknown placeholder would lie about a read that succeeded empty.
const provConsultNone = "none"

// consultTrailCell renders one row's Consult cell (#1242): per
// applied consult — the trigger that minted it, the model that
// answered (the raw ref; the block records what ran), and the billing
// when the record knows it — joined with "; " for the multi-consult
// shape. Cells never carry pipes; model refs never do either.
func consultTrailCell(trails []consultTrail) string {
	if len(trails) == 0 {
		return provConsultNone
	}
	parts := make([]string, 0, len(trails))
	for _, tr := range trails {
		part := tr.trigger + " (" + tr.model
		if tr.tokensIn != nil && tr.tokensOut != nil {
			part += fmt.Sprintf(", %d in / %d out", *tr.tokensIn, *tr.tokensOut)
		}
		if tr.seconds > 0 {
			part += fmt.Sprintf(", %vs", strconv.FormatFloat(tr.seconds, 'f', -1, 64))
		}
		part += ")"
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// provenanceRow returns the block table's row for one session: the
// unknown placeholder renders wherever the session exposed nothing.
func provenanceRow(ps provenanceSession) string {
	model := ps.model
	if model == "" {
		model = provUnknown
	}
	provider := ps.provider
	if provider == "" {
		provider = provUnknown
	}
	tokens := provUnknown
	if in, out, ok := ps.usage.counts(); ok {
		tokens = fmt.Sprintf("%d in / %d out", in, out)
	}
	consults := consultTrailCell(ps.consults)
	return fmt.Sprintf("| %s | %s | %s | %s | %s | %vs | %s |\n",
		ps.session, provenanceRunner, model, provider, tokens,
		strconv.FormatFloat(ps.duration, 'f', -1, 64), consults)
}

// renderProvBlock builds the block from row lines (each already
// newline-terminated) — a fresh header every time, so a block written
// by an older shape reads forward without migration.
func renderProvBlock(rows []string) string {
	var b strings.Builder
	b.WriteString(provBlockBegin + "\n")
	b.WriteString("## Session provenance\n\n")
	b.WriteString(provBlockHeader + "\n")
	b.WriteString(provBlockSeparator + "\n")
	for _, row := range rows {
		b.WriteString(row)
	}
	b.WriteString(provBlockEnd)
	return b.String()
}

// withProvenanceBlock splices a session's row into the PR body's
// provenance block. Bodies without a block gain one at the end; a row
// already carrying the session's id is replaced in place (never
// duplicated), every other row is kept verbatim, and everything
// outside the block — the title markdown, the issue closing
// references, whatever else — is byte-for-byte untouched. Blank-body
// safe: an empty body becomes the block alone.
func withProvenanceBlock(body string, ps provenanceSession) string {
	start := strings.Index(body, provBlockBegin)
	if start >= 0 {
		tail := body[start+len(provBlockBegin):]
		end := strings.Index(tail, provBlockEnd)
		if end >= 0 {
			// A malformed block that carries no end marker would
			// consume the rest of the body — only a matched pair
			// counts as a splice target.
			return body[:start] + renderProvBlock(provBlockRows(tail[:end], ps)) + tail[end+len(provBlockEnd):]
		}
	}
	block := renderProvBlock([]string{provenanceRow(ps)})
	if strings.TrimSpace(body) == "" {
		return block + "\n"
	}
	if strings.HasSuffix(body, "\n\n") {
		return body + block + "\n"
	}
	if strings.HasSuffix(body, "\n") {
		return body + "\n" + block + "\n"
	}
	return body + "\n\n" + block + "\n"
}

// provBlockRows returns a block segment's data rows, kept verbatim:
// the generated header/separator are dropped, non-table lines are
// skipped, and the row naming the recorded session is dropped so the
// caller re-renders it fresh (the refresh path). Everything else —
// prior sessions' rows — survives untouched.
func provBlockRows(segment string, ps provenanceSession) []string {
	var rows []string
	for _, line := range strings.Split(segment, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		session := strings.TrimSpace(cells[1])
		if session == "Session" || session == "---" {
			continue
		}
		if session == ps.session {
			continue
		}
		rows = append(rows, line+"\n")
	}
	// The caller's session takes the fresh row — rendered after the
	// kept history, never duplicated by the row it dropped.
	rows = append(rows, provenanceRow(ps))
	return rows
}

// prNumberOfURL pulls the PR number out of the open-PR scan's URL —
// the scan answers one url per line and `first` carries it. The pull
// endpoint's number is the URL's trailing path segment; anything
// unparseable yields 0 (the caller's skip signal), never a guessed
// number.
func prNumberOfURL(url string) int {
	url = strings.TrimSpace(url)
	url = strings.TrimSuffix(url, "/")
	i := strings.LastIndex(url, "/")
	if i < 0 {
		return 0
	}
	n, err := strconv.Atoi(url[i+1:])
	if err != nil {
		return 0
	}
	return n
}

// tagSessionProvenance records one finished session's provenance on
// the PR the pull the session closed: the agent/model label pair via
// the #1065 engine, then the body block row via the REST PATCH
// endpoint (`gh pr edit` is unusable on this box — see
// stagePatchPayload). Best-effort by contract (#1066): each step warns
// and continues on its own failure; the drain's outcome, the issue's
// queue-state labels and the session's exit are never touched by any
// failure here.
func tagSessionProvenance(e *Env, repo string, number int, ps provenanceSession, say func(string)) {
	if number <= 0 {
		return
	}
	if say == nil {
		say = func(string) {}
	}
	warn := func(err error) {
		say(fmt.Sprintf("queue: provenance: WARNING could not tag PR #%d (%v) — the drain continues\n", number, err))
	}
	// The #1242 extension rides the same engine: the advisor model
	// labels the session's applied consults imply join the want-list,
	// so one listing, mint pass and attach pass lands both —
	// accumulating, and never touching the worker model's label.
	want := provenanceLabels(provenanceRunner, ps.model)
	want = append(want, advisorProvenanceLabels(ps.consults, ps.model)...)
	if err := ensureProvenanceLabelSet(e, repo, number, want); err != nil {
		warn(err)
	}
	if err := upsertProvenanceBody(e, repo, number, ps); err != nil {
		warn(err)
	}
}

// upsertProvenanceBody appends/refreshes the session's row in the PR
// body: the body is fetched plain (jq unquotes `.body`; the trailing
// newline jq appends is stripped), spliced, and written back with the
// same REST PATCH shape the close-reference path stages (#1032).
func upsertProvenanceBody(e *Env, repo string, number int, ps provenanceSession) error {
	pr := strconv.Itoa(number)
	body, err := GhApp(e, "api", "repos/"+repo+"/pulls/"+pr, "--jq", ".body")
	if err != nil {
		return fmt.Errorf("provenance block fetch for PR #%d failed — %w", number, err)
	}
	updated := withProvenanceBlock(strings.TrimSuffix(body, "\n"), ps)
	payload, err := stagePatchPayload("factory-provenance-*.json", updated)
	if err != nil {
		return fmt.Errorf("provenance block payload for PR #%d failed — %w", number, err)
	}
	defer os.Remove(payload)
	if _, err := GhApp(e, "api", "repos/"+repo+"/pulls/"+pr, "-X", "PATCH", "--input", payload); err != nil {
		return fmt.Errorf("provenance block write for PR #%d failed — %w", number, err)
	}
	return nil
}
