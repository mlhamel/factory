package queue

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// #1033: the post-pass autopsy. Every pass that ends without an open
// pull request is classified from evidence that already exists on the
// host — the saved checkpoint, the salvage sweep, the slot's logbook —
// and never from a guess about the model. The classification rides
// with the pass into the tally, shows in the park diagnosis, and names
// the one material change the next attempt is pinned to, so an
// identical retry is structurally impossible and a parked issue
// carries a decision the human can act on. Classes are deliberately
// about the pass (what did or did not materialize), not about the
// model; #1033's own out-of-scope line rejects blaming the model
// without evidence.

// The failure classes, in the words the state file and the prompts
// spell: each names the pass's shape, not its author.
const (
	autopsyClassDelivered         = "delivered"
	autopsyClassInfrastructure    = "infrastructure"
	autopsyClassProviderStall     = "provider-stall"
	autopsyClassToolUnavailable   = "tool-unavailable"
	autopsyClassMissingCheckpoint = "missing-checkpoint"
	autopsyClassOversize          = "oversize"
	autopsyClassSlowVerification  = "slow-verification"
	autopsyClassImplementation    = "implementation"
	autopsyClassAmbiguity         = "ambiguity"
	autopsyClassNeedsHumanStop    = "needs-human stop"
	autopsyClassUnknown           = "unknown"
	unproductiveMaterialHuman     = "human override"

	// #1280: the one phrasing of what remains on a shipped-but-unreviewed
	// pull request. The delivered rung's evidence and the done line in
	// run.go both quote it, so the two can never drift apart.
	pendingReviewNote = "review and CI checks are still pending"
)

const autopsyCancelledInput = "a request for input this run cannot answer"

// autopsyLadders is the material-change ladder per class: the rungs a
// retry walks in order, ending in a human override (no rung asks a
// model to retry the same shape a third time). The tally stores one
// rung at a time — autopsyPickMaterial picks the next untried rung
// from the latest pass's class, so an identical retry never gets
// pinned and a class change resets the walk from that ladder's top.
var autopsyLadders = map[string][]string{
	autopsyClassInfrastructure:    {"infra fix", unproductiveMaterialHuman},
	autopsyClassProviderStall:     {"split smaller first milestone", unproductiveMaterialHuman},
	autopsyClassToolUnavailable:   {"infra fix", unproductiveMaterialHuman},
	autopsyClassMissingCheckpoint: {"different verification plan", "narrower scope/split", unproductiveMaterialHuman},
	autopsyClassOversize:          {"narrower scope/split", unproductiveMaterialHuman},
	autopsyClassSlowVerification:  {"different verification plan", "narrower scope/split", unproductiveMaterialHuman},
	autopsyClassImplementation:    {"narrower scope/split", "different verification plan", unproductiveMaterialHuman},
	autopsyClassAmbiguity:         {"corrected premise", unproductiveMaterialHuman},
	autopsyClassNeedsHumanStop:    {"the human's chosen fix lands", unproductiveMaterialHuman},
	autopsyClassUnknown:           {"narrower scope/split", "different verification plan", unproductiveMaterialHuman},
}

// autopsyInfo is the evidence one pass left behind, gathered before
// the worktree is removed: how the session ended and in which phase,
// what the checkpoint recorded, and what the salvage sweep rescued.
type autopsyInfo struct {
	RunErr        string        // non-empty only when the session errored before finishing
	Verdict       string        // "exit %d", "timeout", "no pull request" or "session error"
	Phase         string        // the logbook's last phase: line; empty when none was recorded
	Logbook       bool          // the slot had a logbook at this session's stamp
	Branch        string        // the session's own branch from the checkpoint; empty when the slot had none
	SalvageBranch string        // the WIP branch the salvage sweep pushed, distinct from the session branch
	Artifact      string        // the issue artifact the salvage sweep filed
	Files         []string      // dirty paths the salvage sweep listed (capped at unproductiveMaxFiles)
	Pushed        bool          // the checkpoint saw a pushed tip (PushedAt non-zero)
	Unpushed      int           // commits on HEAD the pushed tip does not reach
	Duration      time.Duration // wall time the pass ran, for the timeout lines only
	ParkStop      string        // the deliberate park the issue showed (#1092); empty when it did not
	PR            string        // the issue's open pull request the drainer discovered (#1276); empty when none was open
	LogEmpty      bool          // the pass log is missing or zero bytes — no transcript ever landed
	TranscriptErr string
}

// autopsyGather reads the pass's evidence. Best effort by
// construction: every source below fails open (checkpoint, logbook
// mtime, phase line), so a pass that leaves nothing gatherable simply
// classifies as provider-stall or unknown instead of failing the run.
func autopsyGather(e *Env, n, dir, stamp string, rc int, first, runErr, logFile string, salvage salvageInfo, start time.Time) autopsyInfo {
	info := autopsyInfo{
		RunErr:  runErr,
		Verdict: autopsyVerdict(rc, first, runErr),
		PR:      first,
	}
	if cp, _ := slotCheckpoint(e, dir); !cp.PushedAt.IsZero() || cp.Branch != "" || cp.Unpushed != 0 {
		info.Branch = cp.Branch
		info.Pushed = !cp.PushedAt.IsZero()
		info.Unpushed = cp.Unpushed
	}
	info.Phase, _ = slotPhase(dir, n, stamp)
	info.Logbook = !slotLogbookAt(dir, n, stamp).IsZero()
	info.SalvageBranch = salvage.Branch
	info.Artifact = salvage.Artifact
	info.Files = salvage.Files
	info.Duration = time.Since(start)
	// #1074: the transcript's emptiness is evidence the launcher died
	// before docker run could write one — a missing or zero-byte log on
	// a non-zero exit is a pre-run failure, not a provider stall.
	if stat, err := os.Stat(logFile); err != nil || stat.Size() == 0 {
		info.LogEmpty = true
	}
	info.TranscriptErr = sessionLogError(logFile)
	return info
}

// autopsyVerdict names how the session ended. It keeps the exact
// strings the #919 advance already recorded (exit %d / timeout) and
// adds the two observe-path verdicts (#1033): a session that errored
// before finishing, and a session that finished without an open PR.
func autopsyVerdict(rc int, first, runErr string) string {
	switch {
	case runErr != "":
		return "session error"
	case rc == 124:
		return "timeout"
	case rc == 0 && first == "":
		return "no pull request"
	default:
		return fmt.Sprintf("exit %d", rc)
	}
}

// autopsyClassify applies the classifier ladder — the first condition
// that matches names the class. The order encodes the semantics:
// a deliberate needs-human park the issue itself showed (the park
// comment or the relabel — #1092) outranks the worktree's silence; an
// errored session is infrastructure before anything else is
// diagnosed; an exit-3 end with an empty log is the launcher dying
// before docker run wrote a transcript (#1074), also infrastructure;
// an empty work trail (nothing written at all, no logbook)
// is a provider stall; work that died un-pushed and un-salvaged is a
// lost checkpoint before oversize or slow verification can claim it;
// a saturated dirty-file list is oversize; a timeout spent in a
// verify phase is slow verification; any other work trail is an
// unshipped implementation; a logbook with no output is a premise
// that never materialized; the rest is genuinely unknown and says so.
func autopsyClassify(info autopsyInfo) (class, evidence string) {
	switch {
	case info.PR != "":
		// #1276: the pass opened its "Closes #N" pull request — the
		// work shipped even when the session then timed out or ended
		// non-zero. Delivered outranks every failure rung: a shipped
		// PR must not be parked needs-human behind a verdict that
		// calls the pass unproductive, and the evidence names what
		// remains (review and CI), never that nothing was written.
		return autopsyClassDelivered, "the pull request is open but unreviewed — " + pendingReviewNote
	case info.ParkStop != "":
		// #1092: a park's trail is on GitHub — the worktree reads
		// empty (the provider-stall rung below) even when the run was
		// a deliberate stop, so the probe's evidence names the stop.
		return autopsyClassNeedsHumanStop, info.ParkStop
	case info.RunErr != "":
		return autopsyClassInfrastructure, "session error: " + autopsyClamp(info.RunErr)
	case info.Verdict == "exit 3" && info.LogEmpty:
		// #1074: session-run.sh dies exit 3 before docker run when the
		// sandbox setup fails (fence network, gateway, proxy port) and
		// no transcript ever lands — a runner/pool failure the next
		// pass should retry with its own preflight sweep, not a
		// provider stall and not an immediate human.
		return autopsyClassInfrastructure, "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript; the launcher's own output is in the log's .diag.sh sidecar"
	case strings.Contains(strings.ToLower(info.TranscriptErr), autopsyCancelledInput):
		return autopsyClassToolUnavailable, autopsyToolEvidence(info.TranscriptErr)
	case !info.Logbook && info.Unpushed == 0 && info.Branch == "" && info.SalvageBranch == "" && info.Artifact == "" && len(info.Files) == 0:
		return autopsyClassProviderStall, "no logbook and no work trail — the pass wrote nothing at all"
	case info.Unpushed > 0 && !info.Pushed && info.SalvageBranch == "" && info.Artifact == "" && len(info.Files) == 0:
		return autopsyClassMissingCheckpoint, fmt.Sprintf("%d unpushed commit(s) on %s were neither pushed nor salvaged",
			info.Unpushed, autopsyBranchName(info.Branch, false))
	case len(info.Files) >= unproductiveMaxFiles:
		return autopsyClassOversize, fmt.Sprintf("at least %d dirty files sat uncommitted at the pass's end — the salvage list itself is capped at %d",
			unproductiveMaxFiles, unproductiveMaxFiles)
	case info.Verdict == "timeout" && strings.HasPrefix(info.Phase, "verify"):
		return autopsyClassSlowVerification, "timed out in the `" + info.Phase + "` phase" + autopsyAfter(info.Duration)
	case info.Unpushed > 0 || len(info.Files) > 0:
		return autopsyClassImplementation, "work existed but nothing shipped — " + strings.Join(info.workTrail(), "; ")
	case info.Logbook:
		return autopsyClassAmbiguity, "the logbook advanced but left no branch, artifact or dirty files — the work never materialized"
	default:
		known := []string{}
		if info.Phase != "" {
			known = append(known, "last recorded phase `"+info.Phase+"`")
		}
		if info.Logbook {
			known = append(known, "a logbook existed")
		} else {
			known = append(known, "no logbook")
		}
		return autopsyClassUnknown, "no recognizable failure signal — " + strings.Join(known, "; ")
	}
}

func autopsyToolEvidence(err string) string {
	tool := ""
	if i := strings.Index(strings.ToLower(err), autopsyCancelledInput); i >= 0 {
		if tail, ok := strings.CutPrefix(err[i+len(autopsyCancelledInput):], ": "); ok {
			tool = strings.TrimSpace(tail)
		}
	}
	if tool == "" {
		return "the headless run cancelled a request for input this run cannot answer: " + autopsyClamp(err)
	}
	return "the headless run cancelled a request for input this run cannot answer (tool `" + tool + "`): " + autopsyClamp(err)
}

// workTrail lists the concrete work the pass left behind, for the
// evidence phrases.
func (i autopsyInfo) workTrail() []string {
	var parts []string
	if i.Unpushed > 0 {
		parts = append(parts, fmt.Sprintf("%d unpushed commit(s)", i.Unpushed))
	}
	if i.Pushed {
		parts = append(parts, "a pushed checkpoint")
	}
	if i.Branch != "" {
		parts = append(parts, "session branch `"+i.Branch+"`")
	}
	if i.SalvageBranch != "" {
		parts = append(parts, "salvaged WIP branch `"+i.SalvageBranch+"`")
	}
	if i.Artifact != "" {
		parts = append(parts, "salvaged issue artifact `"+i.Artifact+"`")
	}
	if len(i.Files) > 0 {
		parts = append(parts, fmt.Sprintf("%d salvaged dirty file(s)", len(i.Files)))
	}
	return parts
}

// autopsyBranchName renders a branch in evidence text; without one,
// the commits sat on the base branch the claim checked out.
func autopsyBranchName(branch string, salvage bool) string {
	if branch != "" {
		return "`" + branch + "`"
	}
	if salvage {
		return "the salvaged branch"
	}
	return "the base branch"
}

// autopsyAfter is the " after 22m3s" tail on timeout evidence; zero
// durations (a pass interrupted before any measurable run) add none.
func autopsyAfter(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return " after " + d.Round(time.Second).String()
}

// autopsyClamp keeps a raw error string from owning a whole comment:
// evidence is a phrase, not a transcript.
func autopsyClamp(s string) string {
	const maxEvidence = 200
	s = strings.TrimSpace(s)
	if len(s) > maxEvidence {
		return s[:maxEvidence] + "..."
	}
	return s
}

// autopsyReasonClause is the tail appended to a block or requeue
// reason: the pass's class and the evidence phrase behind it, so the
// issue comment and the claim-progress file name the failure shape
// alongside the exit line (#1033).
func autopsyReasonClause(class, evidence string) string {
	if class == "" {
		return ""
	}
	if evidence == "" {
		return fmt.Sprintf(" — failed as `%s`", class)
	}
	return fmt.Sprintf(" — failed as `%s`: %s", class, evidence)
}

// autopsyPickMaterial pins the next attempt to the rung after the
// last-tried one, walking each class's ladder toward the human
// override rung; a walked-out ladder repeats its final rung — the
// human override stays pinned with every later pass instead of
// resurrecting a change the record marks as tried. A fresh tally
// (empty lastTried) or an off-ladder rung walks from the top: a class
// change lands there by construction, the old rung not being on the
// new ladder, which is exactly the restart a class change wants. A
// class with no ladder at all (a hand-edited state file) never pins
// anything mechanical — it goes straight to the human.
func autopsyPickMaterial(class, lastTried string) string {
	ladder := autopsyLadders[class]
	if len(ladder) == 0 {
		return unproductiveMaterialHuman
	}
	for i, rung := range ladder {
		if rung == lastTried {
			if i+1 < len(ladder) {
				return ladder[i+1]
			}
			return rung
		}
	}
	return ladder[0]
}

// autopsyRenderPrompt rebuilds the {{AUTOPSY}} prompt bullet: the
// recorded passes with their verdicts, classes, evidence and the
// material each tried, plus the one material change this pass is
// pinned to. Empty whenever the tally has nothing (the tracker is
// off, or the issue carries no record) — the template line collapses
// to a blank line and first-attempt prompts go unchanged.
func autopsyRenderPrompt(e *Env, n string) string {
	if !unproductiveEnabled(e) {
		return ""
	}
	rec := readUnproductive(e)[n]
	if rec == nil {
		return ""
	}
	// #1089: an infra-death record never renders the strategy bullet —
	// the last pass died before a session could run, so every claim the
	// ordinary block makes (a tried rung, the pin, the exhausted ladder)
	// would be invented. A dedicated block names the substrate failure
	// and the launcher evidence instead.
	if unproductiveAutopsyInfraDeath(rec) {
		return autopsyRenderPromptInfra(rec)
	}
	b := &strings.Builder{}
	b.WriteString("- **Autopsy of your previous passes on this issue** — the drain classified them from recorded evidence alone; never repeat a change the record marks as tried:\n")
	for _, p := range rec.Passes {
		// #1089 (review): the record routes on its LAST pass, but an
		// older infrastructure pass never ran — its pinned rung would
		// render "— tried" for a session that never started. The
		// substrate shape shields it the same way the infra-death
		// block does.
		if p.Class == autopsyClassInfrastructure {
			autopsyRenderPromptInfraPass(b, p)
			continue
		}
		autopsyRenderPromptPass(b, p)
	}
	switch {
	case rec.NextMaterial == "":
		// No rung pinned yet (the tally carries observed passes
		// only): the history above is the instruction.
	case rec.NextMaterial != unproductiveMaterialHuman:
		fmt.Fprintf(b, "  This pass, try the ONE material change no previous pass tried: `%s` — plan the change in one line before you start working.\n", rec.NextMaterial)
	default:
		b.WriteString("  The fix ladder for your last failure class is exhausted — no further automated change remains, and the next pass without an open PR parks this issue for a human. Make your single best attempt and keep the pushed checkpoint current.\n")
	}
	if rec.Count+1 >= unproductiveMaxAttempts {
		b.WriteString("  This is the final automated pass: a finish without an open PR parks the issue for a human.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// autopsyRenderPromptPass renders one pass's line in the ordinary
// {{AUTOPSY}} bullet: verdict, class, evidence and the material the
// pass declared as tried. Shared with the infra block, which sends
// only its non-infra passes here — an infrastructure pass renders the
// substrate shape instead (#1089).
func autopsyRenderPromptPass(b *strings.Builder, p unproductivePass) {
	fmt.Fprintf(b, "  - pass %s: %s", p.Stamp, p.Verdict)
	if p.Class != "" {
		fmt.Fprintf(b, " — failed as `%s`", p.Class)
	}
	if p.Evidence != "" {
		fmt.Fprintf(b, ": %s", p.Evidence)
	}
	if p.Material != "" {
		fmt.Fprintf(b, " — tried `%s`", p.Material)
	}
	b.WriteString("\n")
}

// autopsyRenderPromptInfraPass renders one infrastructure pass's line —
// the substrate shape (#1089): the failure named as the substrate's with
// the launcher evidence, and no "tried" clause, because a session that
// never started tried no strategy — its pinned rung stays in the tally
// but never renders. Shared by both prompt loops, so an older infra
// pass under ordinary routing renders this shape too.
func autopsyRenderPromptInfraPass(b *strings.Builder, p unproductivePass) {
	fmt.Fprintf(b, "  - pass %s: %s", p.Stamp, p.Verdict)
	fmt.Fprintf(b, " — a substrate failure as `%s`", p.Class)
	if p.Evidence != "" {
		fmt.Fprintf(b, ": %s", p.Evidence)
	}
	b.WriteString("\n")
}

// unproductiveAutopsyInfraDeath reports whether the record's last pass
// is infrastructure-classed (#1089): the launcher died before a session
// could run, so no strategy was tried and the strategy-ladder wording
// does not apply. Both classifier infra branches are pre-run failures
// (a session error, or an exit 3 with an empty pass log), and the
// gather records the class whether or not the breaker tripped, so the
// class — evidence the tally carries — is the truth the wording keys
// on.
func unproductiveAutopsyInfraDeath(rec *unproductiveRecord) bool {
	if rec == nil || len(rec.Passes) == 0 {
		return false
	}
	return rec.Passes[len(rec.Passes)-1].Class == autopsyClassInfrastructure
}

// autopsyRenderPromptInfra is the {{AUTOPSY}} bullet for an infra-death
// record (#1089): the per-pass lines name the substrate failure and the
// launcher evidence, no pass claims a strategy as tried (an infra pass
// never ran one), and the pin/exhausted switch is replaced by a line
// that pins nothing — for a substrate death a strategy rung would be
// invented. Non-infra passes in a mixed record keep the ordinary
// per-pass rendering: their verdicts come from real sessions. The
// final-pass park line is shared wording.
func autopsyRenderPromptInfra(rec *unproductiveRecord) string {
	b := &strings.Builder{}
	b.WriteString("- **Autopsy of your previous passes on this issue** — the drain classified them from recorded evidence alone; the last pass died on the substrate before a session could run, so no strategy was tried and none is pinned; fix the substrate failure first:\n")
	for _, p := range rec.Passes {
		if p.Class != autopsyClassInfrastructure {
			autopsyRenderPromptPass(b, p)
			continue
		}
		autopsyRenderPromptInfraPass(b, p)
	}
	b.WriteString("  The last pass was killed by the substrate, not by the work: restore the substrate first, and treat none of the history above as implementation guidance or as a strategy that was tried.\n")
	if rec.Count+1 >= unproductiveMaxAttempts {
		b.WriteString("  This is the final automated pass: a finish without an open PR parks the issue for a human.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// unproductiveAutopsySubline renders one pass's classification under
// its diagnosis line: failed as <class>, the evidence, and the
// material that pass declared. Empty when the record carries no
// autopsy fields (older tallies, a hand-edited state file) so those
// lines keep exactly the #919 shape.
func unproductiveAutopsySubline(p unproductivePass) string {
	var parts []string
	if p.Class != "" {
		parts = append(parts, "failed as `"+p.Class+"`")
	}
	if p.Evidence != "" {
		parts = append(parts, p.Evidence)
	}
	if p.Material != "" {
		parts = append(parts, "tried `"+p.Material+"`")
	}
	if len(parts) == 0 {
		return ""
	}
	return "  - " + strings.Join(parts, " — ")
}

// unproductiveAutopsyNextLine is the decision-ready tail of the park
// comment: the rung the tally computed for the next attempt, so the
// human resumes with the walk already advanced.
func unproductiveAutopsyNextLine(rec *unproductiveRecord) string {
	if rec == nil || rec.NextMaterial == "" {
		return ""
	}
	return fmt.Sprintf("The next attempt is pinned to the one material change not yet tried: `%s` — never repeat a change above marked as tried; a human override is yours to make.", rec.NextMaterial)
}

// unproductiveAutopsyInfraSubline renders one infrastructure pass's
// classification under its park-comment line (#1089): a substrate
// failure with the launcher evidence, and the claim that no strategy
// was tried — no session ran to try one. The ordinary subline's
// "tried" clause is exactly what must never appear for a substrate
// death.
func unproductiveAutopsyInfraSubline(p unproductivePass) string {
	parts := []string{"a substrate failure as `" + autopsyClassInfrastructure + "`"}
	if p.Evidence != "" {
		parts = append(parts, p.Evidence)
	}
	return "  - " + strings.Join(append(parts, "no strategy was tried"), " — ")
}

// unproductiveAutopsyInfraNextLine replaces the ordinary next-line for
// an infra-death record (#1089): the substrate failure named with the
// launcher evidence, no strategy claimed as tried, and the human
// pointed at the positional `factory resume <n>` re-arm — the legacy
// non-positional re-arm stays untouched below in the ordinary wording.
// No rung pin, no strategy-ladder advice: for a substrate death the
// one material change is the substrate itself.
func unproductiveAutopsyInfraNextLine(n string, rec *unproductiveRecord) string {
	evidence := ""
	if rec != nil && len(rec.Passes) > 0 {
		evidence = rec.Passes[len(rec.Passes)-1].Evidence
	}
	if evidence != "" {
		evidence = " — launcher evidence: " + evidence
	}
	return fmt.Sprintf("The last pass died on the substrate before a session could run%s. No strategy was tried, and none is pinned — restore the substrate, then re-arm with `factory resume %s`, which drops the tally and the next pass claims fresh.", evidence, n)
}
