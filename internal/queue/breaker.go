package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The infra circuit breaker (#1086): when a drain pass collects the
// exact signature of a pre-container launcher death — the sandbox
// runner exiting 3 before an agent session ever started, a session
// log that never carried a session, a seconds-long pass — the breaker
// opens and the queue pauses: every claim holds repo-wide (drain,
// slot refill, nothing is labeled or parked on infra evidence) until
// the breaker closes.
//
// This module ships the open side and, since #1087, the close: the
// probe half below reads the record (LastProbe and NextProbe are its
// fields), runs the substrate health check on a backoff schedule while
// the record holds and flips State back to breakerStateClosed — the
// close transition lives here so the drain resumes on its own. While
// the record reads open, the hold is unconditional between probes;
// there is no timer and no auto-close beyond the probe schedule.
//
// The state file lives beside unproductive-state.json and follows the
// same conventions (QUEUE_BREAKER_STATE_FILE override, fail-open
// read, tmp+rename write): an absent or unparseable file means
// closed, so a broken disk can never wedge the queue shut.

// A tripping pass is claimed before the breaker opens (the hold only
// guards the *next* claims), so its own tail decides between the
// per-issue verdicts. The trip branch in run.go requeues the issue to
// Ready — never needs-human: a launcher death is nobody's agent
// failure (#1086). The branch runs after the pass's outcome record,
// artifact attach and autopsy, so the tripping pass still leaves its
// durable trail exactly like any other pass.

const (
	// breakerRC is the pre-container exit: docker/session-run.sh
	// fails closed with exit 3 from its fence checks — image pull,
	// disk, staged repo, missing tools — before any agent container
	// starts. exitCodeOf surfaces it as the pass's rc in sandbox
	// mode.
	breakerRC = 3

	// breakerMaxLogBytes caps "near-empty session log": the
	// launcher's exec-failure note is a few dozen bytes; a log that
	// carried anything more is a session that actually ran.
	breakerMaxLogBytes = 256

	// breakerMaxSeconds caps "seconds-long pass": pre-container
	// deaths surface within seconds of the pass; a pass that lasted
	// minutes lost its session later, not to the launcher.
	breakerMaxSeconds = 90

	// breakerStateOpen / breakerStateClosed are the state-file
	// values. Closed is the zero behavior: claims proceed exactly as
	// before the breaker existed.
	breakerStateOpen   = "open"
	breakerStateClosed = "closed"
)

// breakerRecord is the persisted breaker state: one repo, one record.
// State open holds every claim; Reason names the tripping pass's
// evidence (a human reading the drain log starts there); Since is the
// RFC3339 moment the breaker opened. LastProbe and NextProbe are
// written only by the probe half (#1087): when the last substrate
// probe ran, and when the next one is due — the schedule lives in the
// record so a restart picks the probe back up mid-backoff.
type breakerRecord struct {
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Since     string `json:"since,omitempty"`
	LastProbe string `json:"last_probe,omitempty"`
	NextProbe string `json:"next_probe,omitempty"`
}

// breakerEnabled reports whether the breaker runs at all: the empty
// BreakerStateFile (the zero Env every Run fixture uses unless a test
// opts in) keeps it off by construction, exactly like the
// unproductive tally.
func breakerEnabled(e *Env) bool {
	return e != nil && e.BreakerStateFile != ""
}

// readBreaker loads the state file. Missing, unreadable, unparseable
// or blank-state files all read closed — the fail-open model of the
// stall counter and the unproductive tally: the hold needs positive
// evidence, never a guess. (The write side tmp+renames, so a torn
// file is not expected in practice.)
func readBreaker(e *Env) breakerRecord {
	rec := breakerRecord{State: breakerStateClosed}
	data, err := os.ReadFile(e.BreakerStateFile)
	if err != nil || json.Unmarshal(data, &rec) != nil {
		return breakerRecord{State: breakerStateClosed}
	}
	if rec.State == "" {
		rec.State = breakerStateClosed
	}
	return rec
}

// writeBreaker persists the record tmp+rename (the lint-state model)
// so a reader never sees a torn file.
func writeBreaker(e *Env, rec breakerRecord) error {
	dir := filepath.Dir(e.BreakerStateFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("breaker state: %w", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("breaker state: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".breaker-state-*")
	if err != nil {
		return fmt.Errorf("breaker state: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("breaker state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("breaker state: %w", err)
	}
	if err := os.Rename(name, e.BreakerStateFile); err != nil {
		os.Remove(name)
		return fmt.Errorf("breaker state: %w", err)
	}
	return nil
}

// breakerOpen reports the hold: the breaker runs and its record reads
// open. This is the only question the claim gates ask.
func breakerOpen(e *Env) bool {
	return breakerEnabled(e) && readBreaker(e).State == breakerStateOpen
}

// breakerOpenNote is breakerOpen with the recorded reason folded in
// for the claim-gate say lines: the hold announces itself with the
// evidence that opened it, and a bare record falls back to a generic
// line.
func breakerOpenNote(e *Env) (bool, string) {
	if !breakerEnabled(e) {
		return false, ""
	}
	rec := readBreaker(e)
	if rec.State != breakerStateOpen {
		return false, ""
	}
	if strings.TrimSpace(rec.Reason) == "" {
		rec.Reason = "recorded infra failure"
	}
	return true, rec.Reason
}

// breakerTripVerdict applies the infra-death predicate to a finished
// pass's evidence and returns the trip reason: empty means the pass
// stays with the ordinary per-issue verdicts, non-empty means the
// pass tripped the breaker. The predicate is intentionally one
// consecutive match — threshold 1 (#1086): a single pre-container
// death is already a queue-wide outage signal, and a repeat only
// burns claimed issues into requeues.
//
// The evidence required, all of it already on hand at the pass tail:
// the sandbox runner's exit 3 (the docker/session-run.sh fence
// family), no open PR for the issue (a pre-container death never
// produced one), a near-empty session log (missing counts as empty;
// an unknown stat error conservatively does not trip) and a
// seconds-long pass. Outside sandbox mode the same triple is a
// session dead before it ran any work — the launcher signature's
// shape, and the same protection applies.
func breakerTripVerdict(e *Env, rc int, logFile string, elapsed time.Duration, prOpen bool) string {
	if !breakerEnabled(e) || prOpen || rc != breakerRC ||
		elapsed > breakerMaxSeconds*time.Second {
		return ""
	}
	si, err := os.Stat(logFile)
	if err != nil && !os.IsNotExist(err) {
		return ""
	}
	if err == nil && si.Size() > breakerMaxLogBytes {
		return ""
	}
	seen := "absent"
	if err == nil {
		seen = fmt.Sprintf("%dB", si.Size())
	}
	return fmt.Sprintf("sandbox runner exited %d before starting the session: log %s, pass %ds",
		breakerRC, seen, int(elapsed.Seconds()))
}

// breakerTrip records the open state. Idempotent on a sequential
// trip order: a record already open stands as-is — the first
// tripping pass owns State, Reason and Since, and a later matching
// pass cannot rewind the open moment. Concurrent tripping passes are
// not serialized: the read-then-write is last-writer-wins on the
// evidence, the same tolerance as the other state-file writes. The
// caller treats an error as fail-open:
// the tripping pass still requeues (never blocks on infra evidence),
// and the next pass that collects the triple re-trips against the
// (still unwritable) file.
func breakerTrip(e *Env, reason string) error {
	if !breakerEnabled(e) {
		return nil
	}
	rec := readBreaker(e)
	if rec.State == breakerStateOpen {
		return nil
	}
	rec = breakerRecord{
		State:  breakerStateOpen,
		Reason: reason,
		Since:  time.Now().UTC().Format(time.RFC3339),
	}
	return writeBreaker(e, rec)
}

// --- the probe half (#1087) -------------------------------------------
//
// The first probe is due breakerProbeBase after the trip, every failed
// probe pushes the next one twice the previous gap, up to
// breakerProbeCap. Constants on purpose — like the trip predicate's
// thresholds this is policy, not a knob: retuning the schedule is a
// code change, and the record fields (not env) are what make it
// restartable mid-backoff.
const (
	breakerProbeBase = 2 * time.Minute
	breakerProbeCap  = time.Hour

	// breakerProbeTimeout bounds one live probe call: a hung docker
	// must fail the probe, not stretch the hold pass.
	breakerProbeTimeout = 30 * time.Second
)

// breakerSubstrateProbe is the fault-injection seam: the preflight at
// claim entry and the half-open probe both ask this one question — can
// the substrate start a fence network right now? Tests replace it to
// inject the #1067-style outage without a real docker outage. nil is
// the only healthy answer.
var breakerSubstrateProbe = breakerSubstrateProbeRun

// breakerSubstrateProbeRun is the live probe: a lean canary — one
// `docker network create --internal` answered by `network rm` — the
// cheapest pair that proves the substrate can still start what the
// drains need. Capacity, not census: fence pools are spent and
// released dynamically, so listing today's fences cannot see the
// headroom the next fence needs, while a canary create both proves
// the daemon answers and draws from the same pool the fences do.
// The rm always runs after a create; a failed rm still fails the
// probe (a one-network leak per failed pass is bounded, and the
// orphan sweep owns fence reaping).
func breakerSubstrateProbeRun() error {
	name := fmt.Sprintf("factory-preflight-%s-%d",
		time.Now().UTC().Format("20060102-150405"), os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), breakerProbeTimeout)
	defer cancel()
	_, stderr, err := dockerRun(ctx, "network", "create", "--internal", name)
	if err != nil {
		return breakerProbeFaultWrap("network create", err, stderr)
	}
	_, stderr, err = dockerRun(ctx, "network", "rm", name)
	if err != nil {
		return breakerProbeFaultWrap("network rm (network "+name+" leaked)", err, stderr)
	}
	return nil
}

// breakerProbeFaultWrap folds the docker stderr into the probe error:
// docker's failure answers land on stderr alone, and the record's
// reason is built from this text.
func breakerProbeFaultWrap(call string, err error, stderr string) error {
	err = fmt.Errorf("%s: %w", call, err)
	if s := strings.TrimSpace(stderr); s != "" {
		return fmt.Errorf("%w: %s", err, s)
	}
	return err
}

// breakerProbeReason classifies a failed probe into the breaker's
// reason: docker words pool exhaustion exactly ("all predefined
// address pools ... fully subnetted", the #1067 evidence), so that
// stderr names a capacity failure; anything else is recorded as
// unverifiable — the substrate said no without naming why. Both fail
// closed for the pass.
func breakerProbeReason(errText string) string {
	errText = strings.TrimSpace(errText)
	if strings.Contains(strings.ToLower(errText), "address pool") {
		return "fence-network capacity exhausted: " + errText
	}
	return "substrate cannot be verified: " + errText
}

// breakerPreflight is the claim-entry guard: with a sandbox substrate,
// every pass asks the probe once before any claim, so an outage holds
// the pass instead of claiming issues whose sessions would die
// seconds into docker setup — the same shape as the #646 sandbox
// report above it, pointed at the fence network. A refusal fails
// closed for the pass: nothing is claimed, no label moves, and the
// breaker opens with the reason so the probe schedule takes over.
// (The die is this pass only; the open record is the durable memory.
// A broken state file still dies the pass — it just cannot persist.)
func breakerPreflight(e *Env, say func(string)) error {
	if e.Sandbox == "" {
		// Host mode has no substrate to verify; the claim gate only
		// calls this for the sandbox values, but the guard keeps the
		// entry point safe on its own.
		return nil
	}
	probeErr := breakerSubstrateProbe()
	if probeErr == nil {
		return nil
	}
	reason := breakerProbeReason(probeErr.Error())
	if tripErr := breakerTrip(e, reason); tripErr != nil {
		say(fmt.Sprintf("queue: infra breaker: WARNING could not record the open state (%v) — the next pass re-preflights\n", tripErr))
	}
	say(fmt.Sprintf("queue: substrate preflight failed — holding this pass, nothing claimed: %s\n", reason))
	return Die("substrate preflight failed: " + reason)
}

// breakerProbeDue reports whether the half-open probe should fire this
// pass: a fresh trip with no schedule yet is due breakerProbeBase
// after Since; a booked schedule is due once NextProbe has passed; a
// field that refuses to parse probes immediately — failing toward
// asking again beats wedging the record open forever.
func breakerProbeDue(rec breakerRecord, now time.Time) bool {
	if ts := strings.TrimSpace(rec.NextProbe); ts != "" {
		next, err := time.Parse(time.RFC3339, ts)
		return err != nil || !now.Before(next)
	}
	since, err := time.Parse(time.RFC3339, rec.Since)
	if err != nil {
		return true
	}
	return !now.Before(since.Add(breakerProbeBase))
}

// breakerProbeBackoff derives the next gap from the record itself:
// double the previous gap (NextProbe minus LastProbe), floored at base
// — a fresh trip has no booked gap, so the base doubles — and capped.
// Because the doubling reads the record, a restart mid-backoff keeps
// its place.
func breakerProbeBackoff(rec breakerRecord) time.Duration {
	gap := breakerProbeBase
	last, lastErr := time.Parse(time.RFC3339, rec.LastProbe)
	next, nextErr := time.Parse(time.RFC3339, rec.NextProbe)
	if lastErr == nil && nextErr == nil {
		if d := next.Sub(last); d > 0 {
			gap = d
		}
	}
	step := 2 * gap
	if step < breakerProbeBase {
		step = breakerProbeBase
	}
	if step > breakerProbeCap {
		step = breakerProbeCap
	}
	return step
}

// breakerProbeTick drives the half-open state machine from the claim
// hold: with the record open, a due probe asks the substrate once,
// claims nothing, and either closes the breaker — the next pass
// drains, no relabel — or books the failure and pushes the next probe
// one backoff step out. Only the probe writes LastProbe and NextProbe;
// the trip leaves them empty.
func breakerProbeTick(e *Env, say func(string)) {
	if !breakerEnabled(e) {
		return
	}
	rec := readBreaker(e)
	if rec.State != breakerStateOpen {
		return
	}
	now := time.Now().UTC()
	if !breakerProbeDue(rec, now) {
		return
	}

	closeOpen := func() bool {
		rec.State = breakerStateClosed
		rec.NextProbe = ""
		if err := writeBreaker(e, rec); err != nil {
			say(fmt.Sprintf("queue: infra breaker: WARNING could not record the close (%v) — the hold stands until the next probe\n", err))
			return false
		}
		return true
	}
	if e.Sandbox == "" {
		// Nothing to probe in host mode: the record was tripped
		// against a substrate that has since left the picture, and
		// nothing here can run the probe — so the first due tick
		// closes, the never-wedge path.
		if closeOpen() {
			say("queue: infra breaker probe: no sandbox substrate to probe — breaker closed; the next pass drains\n")
		}
		return
	}
	if probeErr := breakerSubstrateProbe(); probeErr != nil {
		// The backoff reads the recorded gap (NextProbe minus
		// LastProbe), so it must run before either field is
		// restamped — double the last window, not the fresh stamp.
		step := breakerProbeBackoff(rec)
		rec.LastProbe = now.Format(time.RFC3339)
		rec.NextProbe = now.Add(step).Format(time.RFC3339)
		if err := writeBreaker(e, rec); err != nil {
			say(fmt.Sprintf("queue: infra breaker: WARNING could not record the probe schedule (%v) — the next pass re-probes\n", err))
			return
		}
		say(fmt.Sprintf("queue: infra breaker probe: substrate still down — holding; next probe by %s\n", rec.NextProbe))
		return
	}
	rec.LastProbe = now.Format(time.RFC3339)
	if closeOpen() {
		say(fmt.Sprintf("queue: infra breaker probe: substrate answered — breaker closed; the next pass drains (opened %s)\n", rec.Since))
	}
}
