package queue

import (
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
// This module ships the open side only. The close belongs to the
// probe sibling (the preflight/half-open probes are out of scope for
// #1086): a probe pass would read the record below (LastProbe and
// NextProbe are reserved fields for it), run its own health check and
// flip State back to breakerStateClosed — the single transition point
// this module deliberately does not automate. While the record reads
// open, the hold is unconditional; there is no timer and no auto-
// close here.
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
// reserved for the probe sibling's close transition — this module
// never writes them.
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
