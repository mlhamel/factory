package queue

// Advisor consults (#1240): at three decision points — the plan/split
// before a work session starts, an unproductive requeue after a pass
// that finished without an open PR, and the pre-review diff check —
// the worker session optionally asks a stronger advisor model for a
// bounded opinion. A consult is a secondary `opencode run` on the
// advisor pair (provider + model, the #1239 name-only contract made
// active), never the worker's: it always runs host-side with the
// launcher-resolved key, even when QUEUE_SANDBOX routes worker
// sessions through a container, because the advisor credential exists
// only launcher-side.
//
// Every consult is bounded on both ends:
//
//   - The packet (issue, plan, diff-or-error evidence, explicit
//     question) is size-capped and never a session-log dump.
//   - The reply must satisfy the structured contract — exactly one
//     fenced ```json block {"approach", "risks", "next_step"} with all
//     three fields non-empty — or it is recorded as parse-failed and
//     never silently accepted.
//
// Every consult leaves an inspectable record: a JSON record file in
// the pass log dir (trigger, model, question, outcome, reply when
// parsed, token usage when the runner reported it) plus a Kind=
// "consult" cost entry through the standard recordCost hook. The
// record files double as the durable cap ledger, so the once-per-
// phase default survives drainer restarts without new state.
//
// Degrade-not-wedge is the posture a caller inherits: any consult
// failure (disabled, cap reached, launch error, malformed reply) is
// invisible to the pass beyond say-lines and the record files — the
// caller proceeds with its original prompt or note unchanged.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	// consultTimeoutS bounds one advisor consult hard: a consult is a
	// small side question, not a second work session.
	consultTimeoutS = 300
	// consultPacketMaxBytes caps the whole consult packet; the
	// per-trigger builders cap their heaviest section below it and
	// consult() truncates defensively on top.
	consultPacketMaxBytes = 8192
	// consultDiffMaxBytes caps the pr diff excerpt inside the review
	// packet — head of the diff, not the whole patch.
	consultDiffMaxBytes = 4096
	// consultEvidenceMaxBytes caps the autopsy evidence excerpt inside
	// the requeue packet.
	consultEvidenceMaxBytes = 4096
)

// The three consult triggers (#1240). Each rides file names, so each
// is one \w+ word: pass transcripts match queueLogFileRe
// (issue-<n>-<stamp>[-<kind>].log) and the record files share the base.
const (
	consultTriggerPlan    = "plan"
	consultTriggerRequeue = "requeue"
	consultTriggerReview  = "review"
)

const consultCostKind = "consult"

// consultReply is the structured reply contract (#1240): approach,
// risks, next step. A consult only counts as applied when all three
// fields parse non-empty; anything else is a parse-failed record.
type consultReply struct {
	Approach string `json:"approach"`
	Risks    string `json:"risks"`
	NextStep string `json:"next_step"`
}

// consultFenceRe finds fenced ```json blocks (deterministically: the
// first block that parses into consultReply with all three fields
// wins; earlier blocks that fail to parse or fail the contract are
// skipped, and no block at all means parse-failed).
var consultFenceRe = regexp.MustCompile("(?s)```json[ \t]*\\n(.*?)```")

// consultRecord is the inspectable consult record (#1240), written to
// the pass log dir under the same base name as its transcript.
type consultRecord struct {
	Trigger    string        `json:"trigger"`
	Model      string        `json:"model"`
	Question   string        `json:"question"`
	Outcome    string        `json:"outcome"`
	Reply      *consultReply `json:"reply,omitempty"`
	TokensIn   *int64        `json:"tokens_in,omitempty"`
	TokensOut  *int64        `json:"tokens_out,omitempty"`
	DurationS  float64       `json:"duration_s"`
	Transcript string        `json:"transcript"`
	Error      string        `json:"error,omitempty"`
}

// consult outcomes.
const (
	consultOutcomeApplied     = "applied"
	consultOutcomeParseFailed = "parse-failed"
	consultOutcomeFailed      = "failed"
)

// consultEnabled reports whether the advisor opt-in (#1239) is on:
// the consult slice stays zero machinery while no advisor provider is
// configured.
func consultEnabled(e *Env) bool {
	return strings.TrimSpace(e.Advisor) != ""
}

// consultRecordGlob names the cap ledger for one (issue, stamp,
// trigger) triple: every record file, applied or not, counts — a
// failed or parse-failed attempt consumed wall-clock against the same
// phase too. Absolute against the pass log dir, never the process
// cwd.
func consultRecordGlob(e *Env, issue, stamp, trigger string) string {
	return filepath.Join(e.LogDir, "issue-"+issue+"-"+stamp+"-"+trigger+"consult*.json")
}

// consultTrail is one applied consult's provenance summary (#1242):
// what the advisor was asked under (trigger), what model answered
// (the raw ref — the block records what ran, the label carries the
// canonical), and the billing the record carries (nil pointers when
// the runner exposed none).
type consultTrail struct {
	trigger             string
	model               string
	tokensIn, tokensOut *int64
	seconds             float64
}

// consultSessionTrails reads one session's applied consult records for
// the provenance trail (#1242): every issue-<issue>-<stamp>-*consult*
// record in the log dir, whatever the trigger — a session's records
// share its stamp, so the all-triggers glob is the reader, and
// writeConsultRecord's ".consult-*.tmp" temp names can never match the
// issue-anchored pattern. Decode failures are skipped; only applied
// consults come back — one that failed or lost its reply to the parse
// gate never rode the prompt, so it did not influence the session.
// Best-effort by wiring: a glob failure yields nil, and the read
// degrades to what earlier files decoded — a provenance read must
// never fail a session.
func consultSessionTrails(e *Env, issue, stamp string) []consultTrail {
	hits, err := filepath.Glob(filepath.Join(e.LogDir, "issue-"+issue+"-"+stamp+"-*consult*.json"))
	if err != nil {
		return nil
	}
	var trails []consultTrail
	for _, path := range hits {
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			continue
		}
		var rec consultRecord
		if jerr := json.Unmarshal(data, &rec); jerr != nil {
			continue
		}
		if rec.Outcome != consultOutcomeApplied || strings.TrimSpace(rec.Model) == "" {
			continue
		}
		trails = append(trails, consultTrail{
			trigger:   rec.Trigger,
			model:     strings.TrimSpace(rec.Model),
			tokensIn:  rec.TokensIn,
			tokensOut: rec.TokensOut,
			seconds:   rec.DurationS,
		})
	}
	return trails
}

// consultReplyParse pulls the structured reply out of a consult
// transcript: the text parts of the --format-json events joined in
// order, falling back to the raw transcript when no text part parsed
// (stderr-only or pre-text-shape transcripts). Returns ok=false for
// anything without a contract-satisfying block — the deterministic
// parse (#1240) that keeps malformed replies out of prompts.
func consultReplyParse(transcriptPath string) (consultReply, bool) {
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		return consultReply{}, false
	}
	text, parts := readTranscriptTextParts(string(data))
	if parts == 0 {
		text = string(data)
	}
	return parseConsultReply(text)
}

// readTranscriptTextParts joins the text of every
// {"type":"text","part":{"type":"text","text":...}} event in the
// transcript and returns the count of parts it saw.
func readTranscriptTextParts(transcript string) (string, int) {
	var b strings.Builder
	parts := 0
	for _, line := range strings.Split(transcript, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "{") {
			continue
		}
		var ev struct {
			Part struct {
				Text string `json:"text"`
			} `json:"part"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Part.Text == "" {
			continue
		}
		b.WriteString(ev.Part.Text)
		b.WriteString("\n")
		parts++
	}
	return b.String(), parts
}

// parseConsultReply implements the deterministic parse: the first
// fenced ```json block that unmarshals and satisfies the contract,
// or (fallback) the whole text as a bare contract object. Anything
// else returns ok=false — never a best-effort partial reply.
func parseConsultReply(text string) (consultReply, bool) {
	for _, block := range consultFenceRe.FindAllStringSubmatch(text, -1) {
		if r, ok := decodeConsultReply(block[1]); ok {
			return r, true
		}
	}
	var r consultReply
	if json.Unmarshal([]byte(strings.TrimSpace(text)), &r) != nil {
		return consultReply{}, false
	}
	return r, consultReplyOK(r)
}

func decodeConsultReply(body string) (consultReply, bool) {
	var r consultReply
	if json.Unmarshal([]byte(body), &r) != nil {
		return consultReply{}, false
	}
	return r, consultReplyOK(r)
}

func consultReplyOK(r consultReply) bool {
	return strings.TrimSpace(r.Approach) != "" &&
		strings.TrimSpace(r.Risks) != "" &&
		strings.TrimSpace(r.NextStep) != ""
}

// consultPacketCap truncates s to n bytes on a rune boundary — the
// packet stays bounded no matter what the caller hands it.
func consultPacketCap(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n…[truncated]"
}

func utf8RuneStart(b byte) bool {
	return b&0xC0 != 0x80
}

// consultPrompt renders the question packet: the role, the strict
// reply contract, then the bounded evidence the caller assembled.
func consultPrompt(trigger, packet string) string {
	var b strings.Builder
	b.WriteString("You are an advisor consulted by a queue-drainer worker session at its " + trigger + " decision point.\n")
	b.WriteString("Answer from the packet below only. Reply with exactly one fenced json block shaped:\n")
	b.WriteString("```json\n{\"approach\": \"<how to proceed>\", \"risks\": \"<what could go wrong>\", \"next_step\": \"<the single next action>\"}\n```\n")
	b.WriteString("All three fields are required and non-empty. Keep each under a few sentences.\n\n")
	fmt.Fprintf(&b, "## Packet (%s trigger)\n%s\n", trigger, packet)
	return b.String()
}

// consultRenderReply produces the caller-facing text a happy consult
// adds to a prompt or requeue note — clearly marked so a reply that
// reaches a session is never mistaken for the drainer's own words.
func consultRenderReply(trigger string, r consultReply) string {
	return fmt.Sprintf(
		"Advisor consult (%s):\n- approach: %s\n- risks: %s\n- next step: %s",
		trigger, strings.TrimSpace(r.Approach), strings.TrimSpace(r.Risks), strings.TrimSpace(r.NextStep))
}

// consultLaunch is the engine seam: tests stub it to script replies
// and launch failures; the production engine is consultSessionRun.
var consultLaunch = consultSessionRun

// consultSessionRun runs one bounded `opencode run` against the
// advisor pair, mirroring the SessionRun host path's provider
// composition (key on the provider's standard env var, -m the
// composed model) but never the sandbox route: a consult is a
// launcher-side question, and the advisor key exists only there
// (#1239). The transcript is the log file, stdout+stderr combined.
func consultSessionRun(e *Env, dir, logFile, prompt string) (int, sessionUsage, error) {
	provider := strings.ToLower(strings.TrimSpace(e.Advisor))
	keyRes, err := resolveProviderKey(provider, strings.TrimSpace(e.AdvisorModel))
	if err != nil {
		return 0, sessionUsage{}, fmt.Errorf("advisor consult: %v", err)
	}
	launchModel, err := providerLaunchModel(provider, keyRes.Model)
	if err != nil {
		return 0, sessionUsage{}, fmt.Errorf("advisor consult: %v", err)
	}
	if err := ensureOpenCodeDirs(e); err != nil {
		return 0, sessionUsage{}, fmt.Errorf("advisor consult: %v", err)
	}
	args := append(sessionRunBaseArgs(), "-m", launchModel, "--", prompt)
	logf, err := os.Create(logFile)
	if err != nil {
		return 0, sessionUsage{}, fmt.Errorf("advisor consult: %v", err)
	}
	defer logf.Close()
	ctx, cancel := context.WithTimeout(context.Background(), consultTimeoutS*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "opencode", args...)
	cmd.Dir = dir
	cmd.Env = overrideEnv(os.Environ(), keyRes.EnvVar, keyRes.Key)
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 10 * time.Second
	runErr := cmd.Run()
	usage := extractSessionUsage(logFile)
	if runErr == nil {
		return 0, usage, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 124, usage, nil
	}
	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) {
		logf.WriteString(fmt.Sprintf("consult: failed to run command %q: %v\n", "opencode", runErr))
	}
	return exitCodeOf(runErr), usage, nil
}

// consult runs one bounded advisor consult and returns the rendered
// reply for the caller to append, or "" when machinery is off, the
// #1241 budget is exhausted (a denial record is left and the reason
// recorded), the phase cap is reached, the launch failed, or the
// reply failed the contract. Every accepted attempt (including the
// failures that return "") leaves a record file plus a Kind="consult"
// cost entry — that ledger is what makes the cap durable across
// restarts.
func consult(e *Env, issue, stamp, trigger, packet string, say func(string)) string {
	if !consultEnabled(e) {
		return ""
	}
	// #1241: the per-issue budget gate sits before the phase cap — a
	// session past either cap must get no further consults, and every
	// denied attempt is recorded as a denial (never as a consult
	// record: a denied attempt burned no budget). A budget read
	// failure degrades to no cap, like a phase-glob read failure.
	if reason, blocked := consultBudgetBlocked(e, issue); blocked {
		recordConsultDenial(e, issue, stamp, trigger, packet, reason, say)
		if say != nil {
			say(fmt.Sprintf("queue: issue #%s: advisor consult denied (%s) — budget exhausted for this issue\n", issue, reason))
		}
		return ""
	}
	hits, globErr := filepath.Glob(consultRecordGlob(e, issue, stamp, trigger))
	if globErr != nil || len(hits) >= e.GetConsultMax() {
		return ""
	}
	base := "issue-" + issue + "-" + stamp + "-" + trigger + "consult"
	// The suffix comes from the first free name, not from the glob
	// count: a hand-deleted middle record must never be overwritten
	// by a later consult.
	if seq := nextConsultSeq(e, base); seq > 1 {
		base += strconv.Itoa(seq)
	}
	transcript := filepath.Join(e.LogDir, base+".log")
	packet = consultPacketCap(packet, consultPacketMaxBytes)
	question := consultPrompt(trigger, packet)
	model := consultModel(e)
	start := time.Now()
	rc, usage, err := consultLaunch(e, filepath.Dir(transcript), transcript, question)
	duration := costSeconds(time.Since(start).Seconds())
	rec := consultRecord{
		Trigger:    trigger,
		Model:      model,
		Question:   packet,
		Transcript: transcript,
		DurationS:  duration,
	}
	outcome := consultOutcomeApplied
	switch {
	case err != nil:
		outcome = consultOutcomeFailed
		rec.Error = err.Error()
	case rc != 0:
		outcome = consultOutcomeFailed
		rec.Error = fmt.Sprintf("advisor session exited %d — see %s", rc, transcript)
	default:
		r, ok := consultReplyParse(transcript)
		if !ok {
			outcome = consultOutcomeParseFailed
			rec.Error = "reply missing the required approach/risks/next_step json block"
		} else {
			rec.Reply = &r
		}
	}
	rec.Outcome = outcome
	rec.TokensIn = usage.tokensIn
	rec.TokensOut = usage.tokensOut
	recordCost(e, costRecord{
		Time:      time.Now().UTC().Format(time.RFC3339),
		Repo:      e.Repo,
		Issue:     issue,
		Kind:      consultCostKind,
		Model:     model,
		TokensIn:  usage.tokensIn,
		TokensOut: usage.tokensOut,
		DurationS: duration,
		Outcome:   outcome,
		Reason:    trigger,
	}, nil)
	if err := writeConsultRecord(e, rec); err != nil && say != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not write the advisor consult record — %v\n", issue, err))
	}
	if outcome == consultOutcomeApplied {
		return consultRenderReply(trigger, *rec.Reply)
	}
	if say != nil {
		say(fmt.Sprintf("queue: issue #%s: %s advisor consult %s — proceeding without it\n", issue, trigger, outcome))
	}
	return ""
}

// consultModel is the advisor pair as the launch addresses it: the
// lowercased provider over the advisor model, resolved through the
// same launcher probe SessionRun uses so a provider alias lands in
// records exactly as it launched.
func consultModel(e *Env) string {
	advisor := strings.ToLower(strings.TrimSpace(e.Advisor))
	model := advisor + "/" + strings.TrimSpace(e.AdvisorModel)
	if lm, lerr := providerLaunchModel(advisor, strings.TrimSpace(e.AdvisorModel)); lerr == nil {
		model = lm
	}
	return model
}

// consultBudgetGlob names the #1241 per-issue consult ledger: the
// consult records of every session, stamp and phase. This is the
// budget count (and the denial reason's count) — a phase cap
// (#1240) stays per (issue, stamp, trigger) and keeps consulting the
// per-phase glob.
func consultBudgetGlob(e *Env, issue string) string {
	return filepath.Join(e.LogDir, "issue-"+issue+"-*consult*.json")
}

// consultIssueRecords loads the issue's consult records for the
// #1241 budget rules. ok=false degrades: a directory the budget
// cannot read must never wedge a consult or park a queue — the
// caller proceeds without the cap it wanted.
func consultIssueRecords(e *Env, issue string) ([]consultRecord, bool) {
	hits, err := filepath.Glob(consultBudgetGlob(e, issue))
	if err != nil {
		return nil, false
	}
	recs := make([]consultRecord, 0, len(hits))
	for _, hit := range hits {
		body, err := os.ReadFile(hit)
		if err != nil {
			continue
		}
		var rec consultRecord
		if json.Unmarshal(body, &rec) != nil {
			// A corrupt record still counts against the file
			// glob above (the count cap never loses money);
			// the cost cap treats it as unpriced. Lenient by
			// design — a bad line must not unlock a runaway.
			continue
		}
		recs = append(recs, rec)
	}
	return recs, true
}

// consultIssueCount is the number of consult records the issue has
// burned, across every session, stamp and trigger.
func consultIssueCount(e *Env, issue string) (int, bool) {
	hits, err := filepath.Glob(consultBudgetGlob(e, issue))
	if err != nil {
		return 0, false
	}
	return len(hits), true
}

// consultIssueSpend sums the issue's consult records over the #1176
// per-model pricing table: pricedUsd on the recorded model and token
// totals. Records without pricing (a model off the table, token
// fields the runner never filled) contribute zero, capped as
// unpriced — documented, never guessed. ok=false degrades: proceed
// uncapped rather than misread the ledger.
func consultIssueSpend(e *Env, issue string) (float64, bool) {
	recs, ok := consultIssueRecords(e, issue)
	if !ok {
		return 0, false
	}
	spent := 0.0
	for _, rec := range recs {
		var tin, tout int64
		if rec.TokensIn != nil {
			tin = *rec.TokensIn
		}
		if rec.TokensOut != nil {
			tout = *rec.TokensOut
		}
		if usd, priced := loadPricing().pricedUsd(rec.Model, tin, tout); priced {
			spent += usd
		}
	}
	return spent, true
}

// consultAppliedRequeues counts the issue's applied requeue-trigger
// consult records — the durable contradiction ledger for the #1241
// stop rule. ok=false degrades to no escalation, never to escalation.
func consultAppliedRequeues(e *Env, issue string) (int, bool) {
	recs, ok := consultIssueRecords(e, issue)
	if !ok {
		return 0, false
	}
	n := 0
	for _, rec := range recs {
		if rec.Trigger == consultTriggerRequeue && rec.Outcome == consultOutcomeApplied {
			n++
		}
	}
	return n, true
}

// consultEscalationArmed applies the #1241 contradiction stop rule
// when the issue's last unproductive pass requeues: the threshold
// counts applied advisor plans that failed to change an outcome, and
// the freshest applied plan is still under judgment at that pass —
// it rode the requeue in — so observed contradictions are applied−1.
// A zero threshold keeps the rule off, and a ledger read failure
// degrades to never escalating, not to a strong-model bet.
func consultEscalationArmed(e *Env, issue string) (strikes int, armed bool) {
	threshold := e.GetAdvisorStrikes()
	if threshold <= 0 {
		return 0, false
	}
	applied, ok := consultAppliedRequeues(e, issue)
	if !ok || applied-1 < threshold {
		return 0, false
	}
	return applied - 1, true
}

// consultEscalationPossible gates the #1241 stop rule on the advisor
// pair actually running: consultEnabled sees only the provider, while
// an armed episode hands its whole pass to the strong model — with
// either half missing there is no strong model to hand to, and the
// rule stays off (the tallied claim parks as it did before #1239).
func consultEscalationPossible(e *Env) bool {
	return consultEnabled(e) && strings.TrimSpace(e.AdvisorModel) != ""
}

// consultRedemptionAvailable reports whether the tallied episode may
// spend one of its strong-model redemptions: the stop rule re-arms
// off the advisory ledger on every tallied requeue, so without a
// per-episode cap (advisor_redemptions) an advisor that keeps
// contradicting would rewrite the marker forever and the park — the
// human escape — is unreachable. The arm site runs only after a
// successful tally advance, so a missing record is belt-and-braces:
// refuse it and park.
func consultRedemptionAvailable(e *Env, issue string) bool {
	st := readUnproductive(e)
	rec, ok := st[issue]
	return ok && rec.Redeemed < e.GetAdvisorRedemptions()
}

// consultBudgetBlocked applies the #1241 per-issue budget rules to
// the next consult attempt: the escalation marker first (the stop
// rule already fired — consults stop for the whole episode), then
// the count cap, then the cost cap. Both caps are armed only while
// the advisor is configured; consult() checks that first, so this
// gate is inert exactly like the rest of the advisor slice.
func consultBudgetBlocked(e *Env, issue string) (string, bool) {
	if escalationMarkerExists(e, issue) {
		return "escalated", true
	}
	if n, ok := consultIssueCount(e, issue); ok && n >= e.GetAdvisorBudgetCount() {
		return "count-cap", true
	}
	if cap := e.GetAdvisorBudgetCost(); cap > 0 {
		if spend, ok := consultIssueSpend(e, issue); ok && spend >= cap {
			return "cost-cap", true
		}
	}
	return "", false
}

// consultDenial records one denied consult attempt. A denial is
// deliberately NOT a consult record: it consumed no advisor budget
// and must never count against the count cap, so its file carries no
// "consult" substring and never matches either record glob.
type consultDenial struct {
	Trigger    string  `json:"trigger"`
	Model      string  `json:"model"`
	Question   string  `json:"question"`
	Reason     string  `json:"reason"`
	Consults   int     `json:"consults"`
	CountLimit int     `json:"count_limit"`
	SpendUsd   float64 `json:"spend_usd"`
	SpendLimit float64 `json:"spend_limit"`
}

// recordConsultDenial writes the denial record atomically enough for
// a log dir — temp beside the target, rename in place, sequence
// probed by the first free .json name so a hand-deleted middle denial
// is never overwritten. A denial write failure is a say-line, never
// an error: the attempt was denied either way.
func recordConsultDenial(e *Env, issue, stamp, trigger, packet, reason string, say func(string)) {
	rec := consultDenial{
		Trigger:    trigger,
		Model:      consultModel(e),
		Question:   consultPacketCap(packet, consultPacketMaxBytes),
		Reason:     reason,
		CountLimit: e.GetAdvisorBudgetCount(),
		SpendLimit: e.GetAdvisorBudgetCost(),
	}
	if n, ok := consultIssueCount(e, issue); ok {
		rec.Consults = n
	}
	if spend, ok := consultIssueSpend(e, issue); ok {
		rec.SpendUsd = spend
	}
	base := filepath.Join(e.LogDir, "issue-"+issue+"-"+stamp+"-"+trigger+"denied")
	if seq := nextRecordedSeq(e, base); seq > 1 {
		base += strconv.Itoa(seq)
	}
	body, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(e.LogDir, ".consult-*.tmp")
	if err != nil {
		if say != nil {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not write the advisor consult denial — %v\n", issue, err))
		}
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		if say != nil {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not write the advisor consult denial — %v\n", issue, err))
		}
		return
	}
	if err := tmp.Close(); err != nil {
		if say != nil {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not write the advisor consult denial — %v\n", issue, err))
		}
		return
	}
	if err := os.Rename(tmpPath, base+".json"); err != nil && say != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not write the advisor consult denial — %v\n", issue, err))
	}
}

// escalationMarker is the one-shot #1241 escalation record: written
// once by the pass whose requeue crossed the contradiction threshold,
// removed by the escalated redemption pass that consumes it.
// Glob-wise it matches neither the consult records nor the denials, so
// no cap ledger ever counts it.
type escalationMarker struct {
	Stamp      string  `json:"stamp"`
	Model      string  `json:"model"`
	Reason     string  `json:"reason"`
	Strikes    int     `json:"strikes"`
	Threshold  int     `json:"threshold"`
	SpendUsd   float64 `json:"spend_usd"`
	SpendLimit float64 `json:"spend_limit"`
}

// escalationMarkerGlob names every escalation marker for one issue.
func escalationMarkerGlob(e *Env, issue string) string {
	return filepath.Join(e.LogDir, "issue-"+issue+"-*escalate*.json")
}

// escalationMarkerExists reports whether the issue's stop rule has
// fired and the escalated redemption pass has not consumed its
// marker yet.
func escalationMarkerExists(e *Env, issue string) bool {
	hits, err := filepath.Glob(escalationMarkerGlob(e, issue))
	return err == nil && len(hits) > 0
}

// writeEscalationMarker leaves the one-shot marker. A write failure
// is a say-line and skips the escalation: the pass requeues plainly
// and the next episode re-evaluates the rule — the budget never bets
// a strong-model pass on an unwritable note.
func writeEscalationMarker(e *Env, issue, stamp string, strikes, threshold int, say func(string)) {
	rec := escalationMarker{
		Stamp:      stamp,
		Model:      consultModel(e),
		Reason:     "contradiction",
		Strikes:    strikes,
		Threshold:  threshold,
		SpendLimit: e.GetAdvisorBudgetCost(),
	}
	if spend, ok := consultIssueSpend(e, issue); ok {
		rec.SpendUsd = spend
	}
	base := filepath.Join(e.LogDir, "issue-"+issue+"-"+stamp+"-escalate")
	body, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(e.LogDir, ".consult-*.tmp")
	if err != nil {
		if say != nil {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not record the advisor escalation — %v\n", issue, err))
		}
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		if say != nil {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not record the advisor escalation — %v\n", issue, err))
		}
		return
	}
	if err := tmp.Close(); err != nil {
		if say != nil {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not record the advisor escalation — %v\n", issue, err))
		}
		return
	}
	if err := os.Rename(tmpPath, base+".json"); err != nil && say != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not record the advisor escalation — %v\n", issue, err))
	}
}

// clearEscalationMarker consumes the issue's escalation marker(s),
// best-effort: the one-shot rule only has to stay one-shot, and a
// marker the ledger cannot drop would leave consults refused
// forever. Called by the escalated pass when it starts and by the
// unproductive gate's human re-arm branch, which supersedes the
// episode.
func clearEscalationMarker(e *Env, issue string) {
	hits, err := filepath.Glob(escalationMarkerGlob(e, issue))
	if err != nil {
		return
	}
	for _, hit := range hits {
		_ = os.Remove(hit)
	}
}

// writeConsultRecord writes the record atomically enough for a log
// dir: create the temp beside it, rename in place. A record write
// failure is a say-line, never a wedge; the attempt then drops out of
// the cap ledger, which is acceptable — this path exits before any
// session runs, so a lost count cannot buy a runaway loop.
func writeConsultRecord(e *Env, rec consultRecord) error {
	base := rec.Transcript[:len(rec.Transcript)-len(".log")]
	body, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(e.LogDir, ".consult-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, base+".json")
}

// consultFileTail returns the last n bytes of path — the evidence
// excerpt for the requeue packet, read by seeking to the tail so the
// bounded packet never loads a whole session log.
func consultFileTail(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return ""
	}
	whence := io.SeekEnd
	offset := -int64(n)
	if fi.Size() <= int64(n) {
		whence = io.SeekStart
		offset = 0
	}
	if _, err := f.Seek(offset, whence); err != nil {
		return ""
	}
	data := make([]byte, n)
	read, _ := io.ReadFull(f, data)
	// A seek boundary can land mid-run: drop trailing bytes until the
	// excerpt ends on a clean rune boundary (at most utf8.UTFMax
	// bytes), so a split rune never rides into a prompt or record.
	for i := 0; read > 0 && i < utf8.UTFMax; i++ {
		if r, size := utf8.DecodeLastRune(data[:read]); r == utf8.RuneError && size == 1 {
			read--
			continue
		}
		break
	}
	return string(data[:read])
}

// nextConsultSeq returns the next free sequence under base by probing
// <base>.log, <base>2.log, … for the first absent name.
func nextConsultSeq(e *Env, base string) int {
	for i := 1; i < 100000; i++ {
		cand := base
		if i > 1 {
			cand += strconv.Itoa(i)
		}
		if _, err := os.Stat(filepath.Join(e.LogDir, cand+".log")); err == nil {
			continue
		}
		return i
	}
	return 0
}

// nextRecordedSeq returns the next free sequence under the absolute
// base prefix by probing <base>.json, <base>2.json, … for the first
// absent name (same first-free-name contract the consult records use,
// over the #1241 denial ledger: a hand-deleted middle denial is never
// overwritten).
func nextRecordedSeq(e *Env, base string) int {
	for i := 1; i < 100000; i++ {
		cand := base
		if i > 1 {
			cand += strconv.Itoa(i)
		}
		if _, err := os.Stat(cand + ".json"); err == nil {
			continue
		}
		return i
	}
	return 0
}

// advisePlan is hook 1 (#1240): before a work session starts, ask the
// advisor to sanity-check the split plan. The packet is the issue
// body plus a bounded excerpt of the already-built prompt; a reply
// appends as a clearly marked section after the plan, so the session
// reads the drainer's plan and the advisor's opinion on it in order.
func advisePlan(e *Env, issue, stamp, body, prompt string, say func(string)) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, "## Issue (%s)\n%s\n\n## Plan\n%s", issue, consultPacketCap(body, consultDiffMaxBytes), consultPacketCap(prompt, consultPacketMaxBytes-consultDiffMaxBytes))
	return consult(e, issue, stamp, consultTriggerPlan, b.String(), say)
}

// adviseRequeue is hook 2 (#1240): a pass finished unproductively and
// will requeue for a fresh session — ask the advisor what the next
// pass should change before it walks into the same wall. The packet
// is the requeue reason plus the bounded autopsy evidence; the reply
// rides the requeue note so the next pass sees it on the issue.
func adviseRequeue(e *Env, issue, stamp, reason, evidence string, say func(string)) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, "## Reason\n%s\n\n## Evidence\n%s", consultPacketCap(reason, consultEvidenceMaxBytes), consultPacketCap(evidence, consultEvidenceMaxBytes))
	return consult(e, issue, stamp, consultTriggerRequeue, b.String(), say)
}

// adviseReview is hook 3 (#1240): before the review session takes a
// PR, ask the advisor to look at the diff the same bounded way. The
// packet is the closing issue body plus the head of `gh pr diff`; a
// reply appends to the review prompt after the diff.
func adviseReview(e *Env, issue, stamp, body, diff string, say func(string)) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, "## Issue (%s)\n%s\n\n## Diff (head)\n%s", issue, consultPacketCap(body, consultDiffMaxBytes), consultPacketCap(diff, consultDiffMaxBytes))
	return consult(e, issue, stamp, consultTriggerReview, b.String(), say)
}
