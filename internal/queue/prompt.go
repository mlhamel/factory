package queue

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

func buildPrompt(e *Env, repo, n, body, stamp string) string {
	return strings.NewReplacer(
		"{{BT}}", "\x60",
		"{{N}}", n,
		"{{STATE}}", ".opencode/STATE-"+n+"-"+stamp+".md",
		"{{REPO}}", repo,
		"{{BODY}}", body,
		"{{BRANCH}}", e.EffectiveDefaultBranch(),
		"{{LABEL_WORKING}}", e.Labels.Working,
		"{{LABEL_DONE}}", e.Labels.Done,
		"{{LABEL_NEEDS_HUMAN}}", e.Labels.NeedsHuman,
		"{{LABEL_TRIAGE}}", e.Labels.Triage,
		"{{AUTOPSY}}", autopsyRenderPrompt(e, n),
	).Replace(promptTemplate)
}

func logbookPathFor(dir, n, stamp string) string {
	return filepath.Join(dir, ".opencode", "STATE-"+n+"-"+stamp+".md")
}

// scoutPromptTemplate drives the read-only team-mode scout session
// (#1128, #1132): a team-mode-labeled issue routes a judging pass, not
// a work pass. The scout drafts the team plan and posts it as the one
// comment the drainer machine-reads; every verdict — eligibility,
// fallback, labels — stays with the drainer. Same raw-string
// discipline as drainprompt's PromptTemplate (moved out in #1248):
// backticks are illegal in the literal, authors write {{BT}}.
const scoutPromptTemplate = `You are the team-mode scout on GitHub issue #{{N}} in {{REPO}}, run by the factory's agent task queue drainer. The issue body follows.

---
{{BODY}}
---

The drainer found the team-mode label on this issue and routes you as a scout: judge whether the issue has a real team decomposition and draft the team plan. You do NOT do the work.

Read-only rules — breaking any of them is a failed pass:
- No branch, no commits, no push, no pull request, no code changes to any file.
- No issue edits: never relabel, never close, never edit the issue body, never create sub-issues, never post more than the ONE comment required below.
- The drainer judges the draft and records the verdict; you draft and stop. You may read anything: the issue and its comment threads (gh-app-token gh issue view {{N}} --repo {{REPO}} --comments), the repository files, git log. Keep working notes in the session logbook {{STATE}}; nothing else is written.

Post exactly ONE comment containing the team plan draft:
- Stage the comment body in a file and post with gh-app-token gh issue comment {{N}} --repo {{REPO}} --body-file <file> — never --body with command substitution, which silently drops trailing newlines.
- The body carries exactly one fenced block: a line {{BT}}{{BT}}{{BT}}teamplan, then the plan as JSON, then a line {{BT}}{{BT}}{{BT}}. The drainer machine-reads the newest {{BT}}teamplan{{BT}} fence on the issue; prose outside the fence is commentary, never the artifact.
- The JSON uses exactly these keys and shapes (the drainer's parser is strict — unknown or missing fields reject the draft):
  {"roles": [{"role": "<scout|planner-integrator|worker>", "agent": "<optional session id>", "note": "<optional>"}],
   "slices": [{"id": "<unique id>", "title": "...", "owns": ["<file or module path>", ...], "acceptance": ["<verifiable outcome>", ...], "blocked_by": ["<slice id>", ...]}],
   "frozen_interfaces": [{"boundary": "<path two slices share>", "between": ["<slice id>", "<slice id>"], "contract": "<the agreed seam>"}],
   "integration_order": ["<slice id>", ...],
   "stop_conditions": ["<when to stop or escalate>"]}
- Hard requirements the plan must meet: every slice owns at least one file or module path; integration_order names every slice exactly once and never a slice before one it is blocked_by; roles come only from the three above.
- Genuinely disjoint means each working slice claims paths no other working slice claims — one slice owning a module and another owning a file inside it is an overlap unless a frozen_interface at the boundary covers it.

Honesty outranks eligibility. Two genuinely disjoint slices clear the gate; fewer do not. When the issue does not decompose — one module, one seam nothing can cross, inseparable parts — do NOT manufacture artificial slices or thin cosmetic boundaries to pass the gate: draft the honest plan anyway (a single slice is a valid draft) and post it. The drainer records the fallback decision from a validating plan with fewer than two disjoint slices, and the issue continues on the normal single-agent path with the reason recorded. A plan that games the gate loses to an honest fallback.
- Post no fence at all only when you cannot draft any plan whatsoever; the drainer reads a fence-less scout as a pass for a human to handle.
`

// buildScoutPrompt renders scoutPromptTemplate for the team-mode-
// labeled issue's scouting pass. It is the scout counterpart of
// buildPrompt: a pure replacer over the template, no side effects on
// the environment — an issue without the label never reaches it and
// the normal buildPrompt output is byte-identical without it.
func buildScoutPrompt(e *Env, repo, n, body, stamp string) string {
	return strings.NewReplacer(
		"{{BT}}", "\x60",
		"{{N}}", n,
		"{{STATE}}", ".opencode/STATE-"+n+"-"+stamp+".md",
		"{{REPO}}", repo,
		"{{BODY}}", body,
	).Replace(scoutPromptTemplate)
}

// buildIntegratorPrompt renders integratorPromptTemplate for the
// team-integrate-labeled tracker's assembly pass. It is the
// integrator counterpart of buildScoutPrompt: a pure replacer over
// the template, no side effects on the environment — an issue
// without the label never reaches it (run.go routes on the claim
// read) and the normal buildPrompt output is byte-identical without
// it. {{BRANCH}} carries the default branch: the PR's base, the
// branch the drainer checked the integration workspace off.
func buildIntegratorPrompt(e *Env, repo, n, body, stamp string) string {
	return strings.NewReplacer(
		"{{BT}}", "\x60",
		"{{N}}", n,
		"{{STATE}}", ".opencode/STATE-"+n+"-"+stamp+".md",
		"{{REPO}}", repo,
		"{{BODY}}", body,
		"{{BRANCH}}", e.EffectiveDefaultBranch(),
	).Replace(integratorPromptTemplate)
}

// integratorPromptTemplate drives the team integration session
// (#1135): a team-integrate-labeled tracker routes an assembling
// pass, not a work pass. The integrator consumes the landed worker
// slice branches as the plan's integration_order names them, resolves
// the conflicts the machine's rules allow, runs the documented test
// subset and opens exactly one pull request closing the parent. Same
// raw-string discipline as drainprompt's PromptTemplate (moved out in
// #1248): backticks are illegal in the literal, authors write {{BT}}.
const integratorPromptTemplate = `You are the team integrator on GitHub issue #{{N}} in {{REPO}}, run by the factory's agent task queue drainer. The issue body follows.

---
{{BODY}}
---

The drainer armed this team tracker for integration: every open slice sub-issue carries {{BT}}agent-done{{BT}} (its worker session opened the slice PR), meaning the worker slice branches are landed and ready to assemble. You assemble them on the branch your workspace has checked out, and open exactly ONE pull request closing this issue. The work was split by the team plan; the assembly is yours.

Assembly rules:
- Read the newest {{BT}}teamplan{{BT}} fence on the issue's comment ledger (gh-app-token gh issue view {{N}} --repo {{REPO}} --comments): {{BT}}integration_order{{BT}} is the assembly sequence, the {{BT}}slices{{BT}} entries map slice ids to what each owns, {{BT}}frozen_interfaces{{BT}} record the seams two slices share. If no plan fence exists, assemble in sub-issue listing order and say so in the tracking comment.
- Discover each slice's branch from its open pull request head ref (gh-app-token gh pr list --repo {{REPO}} --state open --json number,headRefName,body and match the {{BT}}Closes #<child>{{BT}} keyword against the slice's sub-issue number). Merge or cherry-pick those branch heads onto your workspace branch — branch-level merges and cherry-picks ARE the assembly — strictly in {{BT}}integration_order{{BT}} order. Never touch the worker slices' own pull requests.
- Conflict policy: trivial conflicts (adjacent-line collisions, import merges you can settle mechanically) you resolve yourself and note in the summary comment; anything non-trivial — semantic collisions across slices, a shared seam one side reordered — stops the assembly: post one needs-human note on the parent describing the exact conflict, leave the branch exactly as the last clean step left it, and open NO pull request.
- The pull request opens only when the documented test subset is green: make test-go PKG=<the packages the slices touched> plus make lint, run with their full output going to the session log {{STATE}} (keep your working notes there too). A red run opens NO pull request — record the failure in the summary comment and stop.
- Open exactly one pull request, from your workspace branch to {{BRANCH}}, whose body carries the line {{BT}}Closes #{{N}}{{BT}} verbatim plus what each slice contributed. Never merge — merging is the human's action. Never relabel, never close, never reopen, never edit any issue body: the drainer's post-session machinery scans for the PR and records the outcome.

Provenance rules:
- The pull request body carries a provenance list naming every contributing agent/model — the plan's roles and every slice session that produced the branches you assembled (the slice pull requests record theirs). An entry you cannot find is flagged {{BT}}(unrecorded){{BT}} in place — never dropped, never invented.
- Post exactly ONE summary comment on this issue (stage the body in a file and post with gh-app-token gh issue comment {{N}} --repo {{REPO}} --body-file <file> — never --body with command substitution, which silently drops trailing newlines): what was assembled in what order, the test-subset verdict, the provenance list and the pull request URL; or, on an aborted pass, the reason and where you stopped.
`

// The gate's verification checklist (#1107) is a machine-rendered block
// appended to the gate issue's body, fenced by the two comments below. It
// names the cited work a human must verify, leaves room to record what was
// seen, and ends on the Outcome slot whose single word the machine reads
// back. Two hard wording rules: the section never says "blocked by" with a
// trailing issue number (dependency.ParseBlockedBy would re-cite work the
// body does not claim) and never contains a backtick (the gate body is
// edited through --body-file only, but the file joins raw string literals).
const (
	gateChecklistBegin = "<!-- queue: gate-checklist -->"
	gateChecklistEnd   = "<!-- /queue: gate-checklist -->"

	// gateConsumeToken marks the Outcome slot whose failing verdict the
	// queue has already acted on: the token rides the winning Outcome
	// line, so a later pass reads a consumed failure as spent and never
	// reopens the same work twice.
	gateConsumeToken = "queue sent back:"
)

// gateCheckItem is one cited work item as the checklist renders it: Number
// is the cited "#N", Open reports the work still in flight, Merged reports
// it closed through a merged pull request (landed code) rather than a
// completed issue.
type gateCheckItem struct {
	Number int
	Open   bool
	Merged bool
}

// gateChecklistSection returns the fenced checklist text of body, markers
// excluded. It matches the first begin marker through the first end marker
// after it; a body with only one of the two counts as unrendered.
func gateChecklistSection(body string) (string, bool) {
	i := strings.Index(body, gateChecklistBegin)
	if i < 0 {
		return "", false
	}
	rest := body[i+len(gateChecklistBegin):]
	j := strings.Index(rest, gateChecklistEnd)
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

// gateChecklistHas reports whether body already carries the rendered
// checklist section — the machine's "already wired" signal: a live
// checklist is never rewritten, its human notes ride across every state.
func gateChecklistHas(body string) bool {
	_, ok := gateChecklistSection(body)
	return ok
}

// gateChecklistRender renders the checklist section for the cited work:
// merged items landed as pull requests, other closed items landed as
// completed issues, open items have not landed yet and only ever will —
// the gate unblocks the moment they close, whatever later shape they take.
// Every item line ends on an Observed: stub the human fills in; the
// machine cannot invent observations and pre-claims none.
func gateChecklistRender(items []gateCheckItem) string {
	var b strings.Builder
	b.WriteString(gateChecklistBegin)
	b.WriteString("\n")
	b.WriteString("Verification checklist, rendered by the queue: only a human can verify this work. Walk the items, write what you saw after Observed:, then set the Outcome line at the bottom.\n\n")
	for _, it := range items {
		fmt.Fprintf(&b, "- #%d", it.Number)
		switch {
		case it.Open:
			b.WriteString(" is still open — it counts as landed once it lands, so re-check here after it closes.")
		case it.Merged:
			b.WriteString(" landed via merged pull request. Confirm the change is really in the default branch.")
		default:
			b.WriteString(" landed through a completed issue. Confirm the work is really done.")
		}
		b.WriteString(" Observed:\n")
	}
	b.WriteString("\n")
	b.WriteString("When every item holds, set the Outcome line to PASSED and close this gate by hand — the queue never closes a gate for you. When an item does not hold, set it to FAILED: the queue sends that work back and keeps this gate waiting.\n")
	b.WriteString("Outcome: PENDING\n")
	b.WriteString(gateChecklistEnd)
	return b.String()
}

// gateOutcomeRead splits the Outcome lines of a checklist section into the
// winner (the line whose verdict the machine acts on) and the verdict.
// An Outcome line is a trimmed line beginning, case-insensitive, with
// "Outcome:"; its verdict is the first word after the colon. PASSED and
// FAILED are the decisive verdicts, case-insensitive; anything else —
// including PENDING — marks the slot not yet decided. Several decisive
// lines resolve to the LAST one: a stale verdict never outweighs a fresh
// one written below it, and a fresh PENDING below a stale FAILED stays a
// spent slot only through its token (see gateConsumeToken).
func gateOutcomeRead(section string) (line, verdict string) {
	winner := ""
	found := false
	for _, l := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(l)
		if !gateOutcomeLine(trimmed) {
			continue
		}
		if v := gateOutcomeVerdict(trimmed); v == "PASSED" || v == "FAILED" {
			winner, found = trimmed, true
		}
	}
	if !found {
		return "", ""
	}
	return winner, gateOutcomeVerdict(winner)
}

// gateOutcomeLine reports whether a trimmed line is an Outcome line.
func gateOutcomeLine(trimmed string) bool {
	return len(trimmed) >= 8 && strings.EqualFold(trimmed[:8], "Outcome:")
}

// gateOutcomeVerdict extracts the Outcome slot's word: the first token
// after the colon, upper-cased. PASSED and FAILED are decisive; every
// other word — including PENDING — reads as the slot not yet decided.
func gateOutcomeVerdict(line string) string {
	rest := strings.TrimSpace(line[len("Outcome:"):])
	if rest == "" {
		return ""
	}
	word := rest
	if sp := strings.IndexAny(rest, " \t"); sp >= 0 {
		word = rest[:sp]
	}
	return strings.ToUpper(word)
}

// gateOutcome reads the gate body's verification verdict, only inside the
// checklist section: a body without a section has recorded nothing, and
// the machine acts on FAILED only when the winning Outcome line carries no
// consumption token — a tokenized line is a failure already acted on.
func gateOutcome(body string) (verdict string, consumed bool) {
	section, ok := gateChecklistSection(body)
	if !ok {
		return "", false
	}
	winner, v := gateOutcomeRead(section)
	if winner == "" {
		return "", false
	}
	return v, strings.Contains(winner, gateConsumeToken)
}

// gateOutcomeConsume marks the body's winning Outcome line as already
// acted on by appending the consumption token with the reopened work to
// the line's end — the human's recorded verdict text rides intact. The
// edit is idempotent: a slot already carrying the token is left exactly
// as it is, and a body with no decisive Outcome slot earns nothing.
func gateOutcomeConsume(body string, reopened []int) string {
	if len(reopened) == 0 {
		return body
	}
	section, ok := gateChecklistSection(body)
	if !ok || section == "" {
		return body
	}
	winner, v := gateOutcomeRead(section)
	if winner == "" || v != "FAILED" || strings.Contains(winner, gateConsumeToken) {
		return body
	}
	token := fmt.Sprintf(" (queue sent back: reopened %s)", gateNumberList(reopened))
	patched := winner + token
	// Replace the winner within the section, then the section within the
	// body: both strings are unique by construction (the winner is the
	// single last decisive Outcome line; the markers fence one section).
	newSection := strings.Replace(section, winner, patched, 1)
	return strings.Replace(body, section, newSection, 1)
}

// gateNumberList formats issue numbers for the consumption token: "#44,
// #45".
func gateNumberList(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = "#" + strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}
