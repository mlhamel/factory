package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The #919 unproductive-pass tracker: a pass is unproductive when the
// agent session ends in an exit or a timeout and leaves no open pull
// request. Two such passes in a row park the issue for a human — one
// diagnosis comment, relabeled needs-human — where two is
// unproductiveMaxAttempts below. The tally lives in its own queue-root
// state file (Env.UnproductiveStateFile, the same family as
// conflicts-state.json), so it survives drainer restarts, and a
// productive pass (any open PR) or an explicit re-arm drops it.

// unproductiveMaxAttempts is how many unproductive passes one issue
// may burn through before the claim flow parks it needs-human. A bare
// constant, not a config knob: the threshold is policy, like the
// stall/lint defaults, and no queue flag or env override exists in V1.
const unproductiveMaxAttempts = 2

// unproductiveCommentPrefix opens the first line of every park
// comment. The comment dedup matches on the first line only (see
// commentPosted), and the line carries the pass count and the latest
// session stamp — a fresh tally after a re-arm produces a new stamp,
// so a new episode always posts anew while retries inside one episode
// never re-comment.
const unproductiveCommentPrefix = "Queue drainer: unproductive — auto-paused — "

// unproductivePass is one run's evidence, captured when the pass ends:
// where the log lives, which worktree it ran in, how the session
// ended, and what the salvage sweep rescued before the worktree was
// removed. Files holds at most unproductiveMaxFiles dirty-file names.
type unproductivePass struct {
	Stamp    string   `json:"stamp"`
	Verdict  string   `json:"verdict,omitempty"`
	LogFile  string   `json:"log_file,omitempty"`
	Worktree string   `json:"worktree,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Artifact string   `json:"artifact,omitempty"`
	Files    []string `json:"files,omitempty"`
	// #1033 autopsy: the class the drain classified the pass into,
	// the evidence phrase behind it, and the material change the
	// pass declared it would try (empty on a first pass and on
	// observed passes — those tried nothing).
	Class    string `json:"class,omitempty"`
	Evidence string `json:"evidence,omitempty"`
	Material string `json:"material,omitempty"`
}

// unproductiveRecord is one issue's tally inside the state file.
// Parked marks a tally that already parked the issue: it flips on
// after the park relabel lands, and a later read of (tallied, parked)
// against an agent-ready issue reads as the human's approval — the
// relabel back to agent-ready drops the tally and the claim proceeds.
type unproductiveRecord struct {
	Count  int                `json:"count"`
	Parked bool               `json:"parked,omitempty"`
	Passes []unproductivePass `json:"passes,omitempty"`
	// NextMaterial is the rung the next attempt is pinned to: the
	// one material change no recorded pass has tried yet (#1033).
	// Empty until the first advance computes it; observed passes
	// never move it.
	NextMaterial string `json:"next_material,omitempty"`
	// #1241: redemptions already spent this episode — each armed
	// escalation verifies its marker write and then bumps this
	// counter, so the stop rule cannot re-arm past the episode's
	// advisor_redemptions cap and the park stays reachable.
	Redeemed int `json:"redeemed,omitempty"`
}

// unproductiveState is the state-file shape: issue number → record.
// encoding/json writes map keys sorted, so the file diffs cleanly.
type unproductiveState map[string]*unproductiveRecord

// unproductiveMaxFiles caps the dirty-file names carried per pass
// record — the diagnosis names a taste of the salvage, not a listing.
const unproductiveMaxFiles = 5

// unproductivePassesKept caps the per-issue pass history at the newest
// three records — the diagnosis names the tail; older evidence is
// already visible in the issue thread.
const unproductivePassesKept = 3

// unproductiveEnabled reports whether the tracker runs at all: the
// empty UnproductiveStateFile (the zero Env every Run fixture uses
// unless a test opts in) keeps it off by construction, exactly like
// the lint sensor.
func unproductiveEnabled(e *Env) bool {
	return e != nil && e.UnproductiveStateFile != ""
}

// readUnproductive loads the state file. A missing, unreadable or
// unparseable file counts as an empty tally — the cap then simply
// starts over, never blocks a first pass, mirroring the stall
// counter's fail-open read.
//
// The tally is a read-modify-write over the whole map with no lock on
// either side: drain-pass advances (one goroutine per slot) and a
// factory resume drop (run outside the drain lock) can interleave and
// lose an update — an extra requeue before a park, or a resurrected
// tally the human just cleared. The blast radius is one-pass scale and
// the shipped stall counter carries the same exposure, so V1 accepts
// the race; a state-file mutex is the noted follow-up.
func readUnproductive(e *Env) unproductiveState {
	st := unproductiveState{}
	data, err := os.ReadFile(e.UnproductiveStateFile)
	if err != nil || json.Unmarshal(data, &st) != nil {
		return unproductiveState{}
	}
	return st
}

// writeUnproductive persists the tally tmp+rename (the lint-state
// model) so a reader never sees a torn file: marshal, write to a
// sibling temp file, fsync-free rename over the real path.
func writeUnproductive(e *Env, st unproductiveState) error {
	if err := os.MkdirAll(filepath.Dir(e.UnproductiveStateFile), 0o755); err != nil {
		return fmt.Errorf("unproductive state: %w", err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("unproductive state: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(e.UnproductiveStateFile), ".unproductive-state-*")
	if err != nil {
		return fmt.Errorf("unproductive state: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("unproductive state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("unproductive state: %w", err)
	}
	if err := os.Rename(name, e.UnproductiveStateFile); err != nil {
		os.Remove(name)
		return fmt.Errorf("unproductive state: %w", err)
	}
	return nil
}

// unproductiveGrantRedemption bumps the tally's redemption counter —
// the #1241 arm site calls it only after writeEscalationMarker landed
// and escalationMarkerExists confirmed the marker on disk
// (writeEscalationMarker reports nothing, so the granted redemption
// rests on the verification, not on the write call). True is a
// granted-and-saved redemption; a missing record or an unwritable
// tally denies it.
func unproductiveGrantRedemption(e *Env, issue string) bool {
	st := readUnproductive(e)
	rec, ok := st[issue]
	if !ok {
		return false
	}
	rec.Redeemed++
	st[issue] = rec
	return writeUnproductive(e, st) == nil
}

// unproductiveAdvance bumps the issue's unproductive-pass count and
// appends the pass's evidence, keeping only the newest
// unproductivePassesKept records. count is the new tally and ok is
// true only when the state file was actually written: disabled (zero
// Env) and unwritable both return ok=false, and the caller fails
// closed to the plain block path — an untrackable pass must not
// requeue forever. Since #1033 the pass also pins the material walk:
// it carries the rung the previous advance pinned, and the pinned
// rung moves on to the next untried one for the pass's class.
func unproductiveAdvance(e *Env, n string, pass unproductivePass) (count int, ok bool) {
	if !unproductiveEnabled(e) {
		return 0, false
	}
	// #1086: breaker open — the tally stands. A launcher death is the
	// breaker's evidence, not the issue's unproductive resume; nothing
	// advances and no park rounds closer. The tripping pass returns
	// before this call, but a claimed sibling can finish after the
	// trip and reach the guard: it gets this do-nothing shape — the
	// same one the failed write shares — and the drain tail tells
	// hold from failed write with its own breakerOpen check,
	// requeueing on the hold while the failed write still blocks.
	if breakerOpen(e) {
		return 0, false
	}
	st := readUnproductive(e)
	rec := st[n]
	if rec == nil {
		rec = &unproductiveRecord{}
		st[n] = rec
	}
	// #1033: the pass declares the material the previous advance
	// pinned (empty on a first pass), and the pin moves to the next
	// untried rung of the pass's class — an identical retry is never
	// pinned, a class change restarts the walk, an exhausted ladder
	// repeats its human-override rung.
	pass.Material = rec.NextMaterial
	rec.Count++
	rec.Passes = append(rec.Passes, pass)
	rec.NextMaterial = autopsyPickMaterial(pass.Class, pass.Material)
	if len(rec.Passes) > unproductivePassesKept {
		rec.Passes = rec.Passes[len(rec.Passes)-unproductivePassesKept:]
	}
	if err := writeUnproductive(e, st); err != nil {
		return 0, false
	}
	return rec.Count, true
}

// unproductiveObserve records a pass's autopsy without advancing the
// tally (#1021 boundary, #1033): the no-requeue paths — a session
// that errored before finishing, a session that finished without an
// open PR — append their pass so its classification and evidence
// reach the next prompt and the park diagnosis, but Count and
// NextMaterial stand exactly as the last advance left them, so an
// observed pass neither shortcuts the park nor skips a ladder rung
// the agent never worked under. Best effort all the way: a disabled
// tally or a failed write changes nothing the caller does.
func unproductiveObserve(e *Env, n string, pass unproductivePass) {
	if !unproductiveEnabled(e) {
		return
	}
	// #1086: breaker open — nothing appended: an infra death never
	// reaches the park diagnosis as session evidence.
	if breakerOpen(e) {
		return
	}
	st := readUnproductive(e)
	rec := st[n]
	if rec == nil {
		rec = &unproductiveRecord{}
		st[n] = rec
	}
	rec.Passes = append(rec.Passes, pass)
	if len(rec.Passes) > unproductivePassesKept {
		rec.Passes = rec.Passes[len(rec.Passes)-unproductivePassesKept:]
	}
	_ = writeUnproductive(e, st)
}

// unproductiveDrop clears the issue's tally — a productive pass (an
// open PR landed) and an explicit re-arm both count as production,
// and the next unproductive pass starts from zero. Best effort, like
// the stall drop: a failed reset must not fail the caller's pass.
func unproductiveDrop(e *Env, n string) {
	if !unproductiveEnabled(e) {
		return
	}
	st := readUnproductive(e)
	if _, ok := st[n]; !ok {
		return
	}
	delete(st, n)
	_ = writeUnproductive(e, st)
}

// unproductiveSetParked flips the parked flag on the issue's record,
// after the park relabel lands. ok is false when the tally is missing
// or the write fails; a lost flag reads as lost parking history — the
// tally survives, so a later UI re-arm would re-park from the same
// evidence, and the `factory resume` re-arm never depends on the flag
// at all.
func unproductiveSetParked(e *Env, n string, parked bool) bool {
	if !unproductiveEnabled(e) {
		return false
	}
	st := readUnproductive(e)
	rec := st[n]
	if rec == nil {
		return false
	}
	rec.Parked = parked
	return writeUnproductive(e, st) == nil
}

// unproductiveReached reports whether the issue has burned
// unproductiveMaxAttempts unproductive passes.
func unproductiveReached(e *Env, n string) bool {
	if !unproductiveEnabled(e) {
		return false
	}
	rec := readUnproductive(e)[n]
	return rec != nil && rec.Count >= unproductiveMaxAttempts
}

// unproductiveGate is the claim-time checkpoint (#919): the tally
// parks the issue on the claim attempt, never at pass end, so an
// under-threshold issue stays claimable while a tallied one is
// handled before any slot prep runs. Returns parked=true when the
// caller must yield its claim round — the parking (comment, relabel)
// already ran — and err when a park write failed and the pass should
// surface it.
//
// Three outcomes:
//   - under threshold (or tracker off): claim proceeds untouched.
//   - tallied and not yet parked: the park flow runs — guarded comment
//     first, then the relabel to needs-human, then Parked=true — and
//     the claim yields. Every step re-tries on the next claim attempt
//     if it fails, and the comment's first-line dedup keeps the
//     retries at exactly one comment per episode.
//   - tallied and parked: the issue is agent-ready again, which can
//     only mean a human relabeled it back — that reads as approval.
//     The tally drops and the claim proceeds fresh. #1034: when the
//     parked record carries an oversize autopsy, the bare relabel
//     back is exactly the bypass that lets an oversized issue re-enter
//     the drain without ever getting smaller, so the lift requires
//     split evidence instead — unproductiveSizeGate runs.
func unproductiveGate(e *Env, repo, n, body string, say func(string)) (parked, escalated bool, err error) {
	if !unproductiveEnabled(e) {
		return false, false, nil
	}
	// #1086: the infra breaker open means the tally is untouched — a
	// launcher death is not an unproductive resume, so no park fires
	// and no size-gate decision runs on infra evidence. In the drain
	// this is reached never (the claim gates hold upstream); the
	// (false, nil) shape matches the disabled tracker's.
	if breakerOpen(e) {
		return false, false, nil
	}
	rec := readUnproductive(e)[n]
	if rec == nil || rec.Count < unproductiveMaxAttempts {
		return false, false, nil
	}
	if rec.Parked {
		if unproductiveOversized(rec) {
			parked, serr := unproductiveSizeGate(e, repo, n, rec, say)
			return parked, false, serr
		}
		// The approval supersedes the episode: a marker the
		// escalated pass never got to consume must not linger —
		// consult() would refuse the issue's consults for every
		// later episode while nothing escalates.
		clearEscalationMarker(e, n)
		unproductiveDrop(e, n)
		say(fmt.Sprintf("queue: issue #%s: parked unproductive tally lifted after the relabel back — claiming fresh\n", n))
		return false, false, nil
	}
	// #1241: a tallied claim with a live escalation marker is the
	// redemption pass, not the park — the caller marks the task and
	// runDrainTask consumes the marker when its strong-model session
	// starts.
	if escalationMarkerExists(e, n) {
		if consultEscalationPossible(e) {
			say(fmt.Sprintf("queue: issue #%s: tallied with a live advisor escalation marker — one strong-model redemption pass instead of parking\n", n))
			return false, true, nil
		}
		// #1241 review fix: a stale marker must not steer a regular
		// worker pass as if it were the strong model — the advisor
		// left the config mid-episode, so the marker is cleared and
		// the tallied claim parks as the unproductive pass it is.
		clearEscalationMarker(e, n)
		say(fmt.Sprintf("queue: issue #%s: stale advisor escalation marker cleared — the advisor is not configured; parking\n", n))
	}
	parked, perr := unproductivePark(e, repo, n, rec, body, say)
	return parked, false, perr
}

// unproductiveCommentOversizeHoldPrefix opens the hold comment an
// oversized relabel-back posts (#1034). It differs from the park
// comment's prefix on purpose: commentPosted's dedup keys on the first
// line, and the hold must never fold into — or be folded into by — a
// park episode's comment.
const unproductiveCommentOversizeHoldPrefix = "Queue drainer: unproductive — parked — oversize, split required — "

// unproductiveOversizePass names the latest pass the drain autopsied
// as oversized; ok is false when the record carries no oversize class.
func unproductiveOversizePass(rec *unproductiveRecord) (unproductivePass, bool) {
	for i := len(rec.Passes) - 1; i >= 0; i-- {
		if rec.Passes[i].Class == autopsyClassOversize {
			return rec.Passes[i], true
		}
	}
	return unproductivePass{}, false
}

// unproductiveOversized reports whether the issue stands under the
// #1034 gate: any recorded pass autopsied as oversized. Records without
// autopsy fields at all — every tally seeded before the classification
// or by a non-autopsy test — keep the plain approval semantics.
func unproductiveOversized(rec *unproductiveRecord) bool {
	_, ok := unproductiveOversizePass(rec)
	return ok
}

// unproductiveSizeGate is the parked branch for oversized issues
// (#1034): the human relabel back lifts the tally only on split
// evidence, and the sub-issue listing — the same read the #922 parent
// reconciliation trusts — is the sole truth source; body text never
// counts. Children exist — the split the oversize ladder pins is under
// way, the tally drops and the next pass claims fresh. Nothing split —
// or the listing unreadable — holds the park fail-closed: a distinct
// hold comment posts, the issue relabels back to needs-human, and the
// parked flag stays.
func unproductiveSizeGate(e *Env, repo, n string, rec *unproductiveRecord, say func(string)) (bool, error) {
	subs, err := func() ([]reconSubIssue, error) {
		num, conv := strconv.Atoi(n)
		if conv != nil {
			return nil, conv
		}
		return reconSubIssues(e, repo, num)
	}()
	if err == nil && len(subs) > 0 {
		unproductiveDrop(e, n)
		say(fmt.Sprintf("queue: issue #%s: parked unproductive tally lifted — %d sub-issues carry the split — claiming fresh\n", n, len(subs)))
		return false, nil
	}
	note := "the sub-issue listing is empty — nothing has been split out of this issue yet"
	if err != nil {
		note = fmt.Sprintf("the sub-issue listing could not be read (%s)", autopsyClamp(err.Error()))
	}
	say(fmt.Sprintf("queue: issue #%s: parked oversize relabeled back with no split in place — holding the park for a human\n", n))
	first, text := unproductiveOversizeHold(e, n, rec, note)
	if !commentPosted(e, repo, n, first) {
		if _, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", text); err != nil {
			return false, err
		}
	}
	if err := RelabelIssue(e, repo, n, e.Labels.NeedsHuman, e.Labels.Ready, e.Labels.Working); err != nil {
		return false, err
	}
	return true, nil
}

// unproductiveOversizeHold builds the hold comment: a first line the
// dedup keys on — count and latest stamp, stable while the issue stays
// parked — then the probe note (the empty listing or the read error
// behind the hold) and the latest oversize autopsy evidence, then the
// two ways forward: split first, then relabel agent-ready; or
// `factory resume` as the recorded human override.
func unproductiveOversizeHold(e *Env, n string, rec *unproductiveRecord, note string) (first, text string) {
	first = unproductiveCommentOversizeHoldPrefix + fmt.Sprintf("%d unproductive passes (latest session %s) — the oversize park held on relabel back",
		rec.Count, unproductiveLatestStamp(rec))
	b := &strings.Builder{}
	b.WriteString(first + "\n\n")
	fmt.Fprintf(b, "Oversized issue: %s.\n", note)
	if p, ok := unproductiveOversizePass(rec); ok && p.Evidence != "" {
		fmt.Fprintf(b, "The oversize autopsy: %s.\n", autopsyClamp(p.Evidence))
	}
	fmt.Fprintf(b, "\nSplit before re-arming: create sub-issues under this issue — the parts the diagnosis comment proposed — then relabel %s → %s; the parked lift reads the sub-issue listing and claims fresh once a split exists. A bare relabel parks the issue again. The human override stays `factory resume --issue %s`.\n",
		e.Labels.NeedsHuman, e.Labels.Ready, n)
	return first, strings.TrimRight(b.String(), "\n")
}

// unproductivePark carries out the parking: the diagnosis comment
// posts first (guarded, so a failed relabel re-tries it without ever
// re-posting), then the relabel, then the parked flag. Ordering
// matters: every failure leaves the issue agent-ready with the tally
// standing, so the next claim attempt re-runs the park from the exact
// step that failed instead of wedging the issue half-parked.
func unproductivePark(e *Env, repo, n string, rec *unproductiveRecord, body string, say func(string)) (bool, error) {
	say(fmt.Sprintf("queue: issue #%s: %d unproductive passes with no open PR — parking it for a human\n", n, rec.Count))
	first, bodyText := unproductiveDiagnosis(e, n, rec, body)
	if !commentPosted(e, repo, n, first) {
		if _, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", bodyText); err != nil {
			return false, err
		}
	}
	if err := RelabelIssue(e, repo, n, e.Labels.NeedsHuman, e.Labels.Ready, e.Labels.Working); err != nil {
		return false, err
	}
	unproductiveSetParked(e, n, true)
	if len(rec.Passes) > 0 {
		last := rec.Passes[len(rec.Passes)-1]
		// #1086/#1089: an infra death never routes material — the
		// session never ran, so there is no class to autopsy and no
		// rung to advance on the team ladder; the substrate flake
		// stays off the parent's failure ledger.
		if last.Class != autopsyClassInfrastructure {
			teamAutopsyPark(e, repo, n, body, last.Class, last.Evidence, say)
		}
	}
	return true, nil
}

// unproductiveDiagnosis builds the park comment: the count-plus-stamp
// first line the dedup keys on, then the per-pass evidence (log,
// worktree, verdict, whatever the salvage sweep rescued, #964: the
// cap pass's own session-log error when its transcript carries one),
// then the split proposal parsed from the issue body, then the re-arm
// line.
func unproductiveDiagnosis(e *Env, n string, rec *unproductiveRecord, body string) (first, text string) {
	first = unproductiveCommentPrefix + fmt.Sprintf("%d unproductive passes with no open PR (latest session %s)",
		rec.Count, unproductiveLatestStamp(rec))
	b := &strings.Builder{}
	b.WriteString(first + "\n\n")
	fmt.Fprintf(b, "The drain parked this issue after %d passes that ended in an exit or a timeout and produced no pull request:\n", rec.Count)
	for i, p := range rec.Passes {
		line := fmt.Sprintf("- pass %s: %s — log %s, worktree %s", p.Stamp, p.Verdict, p.LogFile, p.Worktree)
		if p.Branch != "" {
			line += fmt.Sprintf(", WIP saved as branch `%s`", p.Branch)
		}
		if p.Artifact != "" {
			line += fmt.Sprintf(", WIP saved as issue artifact `%s`", p.Artifact)
		}
		if len(p.Files) > 0 {
			line += fmt.Sprintf(" (dirty: %s)", strings.Join(p.Files, ", "))
		}
		// #964: the cap pass is the parking attempt, so its own
		// transcript carries the reason the park was deferred — when
		// the log holds a recognizable opencode error event the pass
		// line quotes it, the way #952 quotes it at the first
		// unproductive pass. Best effort: a missing, unreadable or
		// error-free log adds no quote and never fails the park.
		if i == len(rec.Passes)-1 {
			if found := sessionLogError(p.LogFile); found != "" {
				line += fmt.Sprintf(" — the session log reports %s", found)
			}
		}
		b.WriteString(line + "\n")
		// #1033: the classification under the pass line — the class,
		// the evidence phrase, the material the pass tried. Older
		// tallies without autopsy fields keep the exact #919 shape.
		// #1089: an infrastructure pass never ran, so the ordinary
		// subline's "tried" clause is an invention — the substrate
		// shape names the failure and the launcher evidence instead.
		if p.Class == autopsyClassInfrastructure {
			b.WriteString(unproductiveAutopsyInfraSubline(p) + "\n")
			continue
		}
		if sub := unproductiveAutopsySubline(p); sub != "" {
			b.WriteString(sub + "\n")
		}
	}
	// #1089: an infra-death record ends the diagnosis here — the
	// declared-try line, the pinned-run next-line, the split proposal
	// and the legacy `--issue` re-arm are wording for real
	// unproductive passes, and for a substrate death they would invent
	// a strategy no session ran (split advice for a session that never
	// ran is exactly the park-text bug this closes). The infra tail
	// names the substrate failure and re-arms positionally.
	if unproductiveAutopsyInfraDeath(rec) {
		fmt.Fprintf(b, "\n%s\n", unproductiveAutopsyInfraNextLine(n, rec))
		return first, strings.TrimRight(b.String(), "\n")
	}
	// #1033: the autopsy tail — what the last pass walked, and the
	// one material change pinned for the next attempt, so the human
	// re-arms with the ladder already advanced. Both lines vanish
	// when the record carries no autopsy yet.
	if len(rec.Passes) > 0 && rec.Passes[len(rec.Passes)-1].Material != "" {
		fmt.Fprintf(b, "\nThe last pass declared it would try `%s`.\n", rec.Passes[len(rec.Passes)-1].Material)
	}
	if next := unproductiveAutopsyNextLine(rec); next != "" {
		fmt.Fprintf(b, "%s\n", next)
	}
	parts := unproductiveSplitProposal(body)
	if len(parts) == 0 {
		b.WriteString("\nNo parseable part list in the issue body — scope-split it manually before re-arming.\n")
	} else {
		b.WriteString("\nIf this looks oversized, split it — the body names these parts:\n")
		for i, p := range parts {
			fmt.Fprintf(b, "%d. %s\n", i+1, p)
		}
	}
	if unproductiveOversized(rec) {
		// #1034: an oversized park is oversize-aware out the gate —
		// the plain relabel path the line below names no longer lifts
		// it, so the diagnosis says so instead of promising a lift the
		// gate will refuse.
		fmt.Fprintf(b, "\nRe-arm with `factory resume --issue %s` — the recorded human call; it drops the tally and the next pass claims fresh. A bare relabel of an oversized issue back to %s no longer lifts the park: the lift fires only once the sub-issue listing shows the split — sub-issues under this issue (#1034).\n",
			n, e.Labels.Ready)
	} else {
		fmt.Fprintf(b, "\nRe-arm with `factory resume --issue %s` or by relabeling %s → %s — that drops the tally and the next pass claims fresh.\n",
			n, e.Labels.NeedsHuman, e.Labels.Ready)
	}
	return first, strings.TrimRight(b.String(), "\n")
}

// unproductiveLatestStamp names the newest recorded session for the
// first line; an empty history (an externally hand-edited tally)
// falls back to a placeholder so the dedup line stays stable.
func unproductiveLatestStamp(rec *unproductiveRecord) string {
	if len(rec.Passes) == 0 || rec.Passes[len(rec.Passes)-1].Stamp == "" {
		return "unknown"
	}
	return rec.Passes[len(rec.Passes)-1].Stamp
}

// unproductiveSplitProposal pulls the split candidate list out of the
// issue body: `- [ ]`/`- [x]` checklist items and `##` headings, in
// order, capped at four. A body that names none reads as no
// parseable parts — the comment says so instead of inventing a split.
func unproductiveSplitProposal(body string) []string {
	var parts []string
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		var item string
		switch {
		case strings.HasPrefix(trim, "- [ ] "), strings.HasPrefix(trim, "- [x] "), strings.HasPrefix(trim, "- [X] "):
			item = strings.TrimSpace(trim[strings.IndexByte(trim, ']')+1:])
		case strings.HasPrefix(trim, "## "):
			item = strings.TrimSpace(strings.TrimPrefix(trim, "## "))
		}
		if item != "" {
			parts = append(parts, item)
		}
		if len(parts) >= 4 {
			break
		}
	}
	return parts
}

// unproductiveDirtyNames pulls at most unproductiveMaxFiles file names
// out of a `git status --porcelain` dump for the pass record. Porcelain
// lines read "XY path", with renames spelled "XY old -> new" — the path
// after the arrow is the one that survives. Quoted paths (spaces,
// non-ASCII) lose their quotes. The cap keeps one runaway `git add -A`
// from burying the diagnosis comment under a file list.
func unproductiveDirtyNames(status string) []string {
	var names []string
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		if len(line) <= 3 {
			continue
		}
		path := line[3:]
		if i := strings.LastIndex(path, " -> "); i >= 0 {
			path = path[i+len(" -> "):]
		}
		path = strings.Trim(path, `"`)
		if path == "" {
			continue
		}
		names = append(names, path)
		if len(names) == unproductiveMaxFiles {
			break
		}
	}
	return names
}
