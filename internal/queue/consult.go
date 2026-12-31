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
// phase cap is reached, the launch failed, or the reply failed the
// contract. Every attempt (including the failures that return "")
// leaves a record file plus a Kind="consult" cost entry — that
// ledger is what makes the cap durable across restarts.
func consult(e *Env, issue, stamp, trigger, packet string, say func(string)) string {
	if !consultEnabled(e) {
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
	advisor := strings.ToLower(strings.TrimSpace(e.Advisor))
	model := advisor + "/" + strings.TrimSpace(e.AdvisorModel)
	if lm, lerr := providerLaunchModel(advisor, strings.TrimSpace(e.AdvisorModel)); lerr == nil {
		model = lm
	}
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
