package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The installation limiter (#1218): the factory's drain repos share
// one GitHub App installation, and while the installation quota is
// exhausted every mint answers 403 — the timer's one-minute pass kept
// dispatching, minting and failing for the whole window, spending the
// shared bucket on guaranteed refusals. The token helper's die
// already names the reset ("quota resets at <time>"), so the refuse
// half of this module records that window and the gate half holds
// every mint — drain pass, render, respond, rollup — until the
// reset, without touching the API. The pass loop skips its sweeps on
// the same record: no checkout sync, no rebase, no claim.
//
// The state file follows the breaker conventions: it lives beside
// unproductive-state.json (QUEUE_LIMITER_STATE_FILE override), the
// read is fail-open — an absent or unparseable file never holds, so
// a broken disk can never wedge the mints shut — and a reset stamp
// that does not parse records no hold at all, so the hold needs
// positive evidence, never a guess.
//
// The default file is installation-scoped (#1264): beside every
// root's queue.lock, at <install base>/limiter-state.json, so a 403
// minted by one root holds every sibling root of the same
// installation within the same window — no per-root cold starts in
// front of an already-hot hold. The default presumes the one-App
// installation this drainer deploys; QUEUE_LIMITER_STATE_FILE
// re-scopes the file when a machine drains for more than one App
// (one file per App) or pins it for tests and sandboxes — one App's
// red must not hold a different App's mints for a window.

// LimiterStateLimited is the state-file value: a positive hold
// window. The zero behavior — no file, anything else — never holds.
const LimiterStateLimited = "limited"

// rateResetLayout is the "quota resets at" stamp: the helper prints
// its own local wall clock, and the mint runs in the same machine
// zone, so parsing in time.Local recovers the instant even though
// the zone is named by an abbreviation.
const rateResetLayout = "2006-01-02 15:04:05 MST"

// LimiterRecord is the persisted limiter state: one installation, one
// record. Until is the reset wall clock in RFC3339; Repo and At name
// the mint that recorded it (a human reading the drain log starts
// there).
type LimiterRecord struct {
	State string `json:"state"`
	Until string `json:"until,omitempty"`
	Repo  string `json:"repo,omitempty"`
	At    string `json:"at,omitempty"`
}

// limiterEnabled reports whether the limiter runs at all: the empty
// LimiterStateFile (the zero Env most run fixtures use unless a test
// opts in) keeps it off by construction, exactly like the breaker.
func limiterEnabled(e *Env) bool {
	return e != nil && e.LimiterStateFile != ""
}

// readLimiter loads the state file. Missing, unreadable or
// unparseable files read as no hold — the fail-open model of the
// breaker and the unproductive tally.
func readLimiter(e *Env) LimiterRecord {
	rec := LimiterRecord{}
	if !limiterEnabled(e) {
		return rec
	}
	data, err := os.ReadFile(e.LimiterStateFile)
	if err != nil || json.Unmarshal(data, &rec) != nil {
		return LimiterRecord{}
	}
	return rec
}

// WriteLimiter persists the record tmp+rename (the breaker-state
// model) so a reader never sees a torn file.
func WriteLimiter(e *Env, rec LimiterRecord) error {
	dir := filepath.Dir(e.LimiterStateFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("limiter state: %w", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("limiter state: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".limiter-state-*")
	if err != nil {
		return fmt.Errorf("limiter state: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("limiter state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("limiter state: %w", err)
	}
	if err := os.Rename(name, e.LimiterStateFile); err != nil {
		os.Remove(name)
		return fmt.Errorf("limiter state: %w", err)
	}
	return nil
}

// parseRateReset reads the "quota resets at" stamp back into a time:
// the reset the die named, on the same machine zone the die printed
// it in. Unparseable stamps refuse the hold — fail-open, never a
// guess.
func parseRateReset(reset string) (time.Time, bool) {
	t, err := time.ParseInLocation(rateResetLayout, strings.TrimSpace(reset), time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// ParseRateReset is the exported read for render-side helpers (#1259):
// a "quota resets at" stamp a refusal or limiter note carries, parsed
// on the machine zone that printed it. Returns ok=false for an
// unparseable stamp — callers fall back to the raw text rather than
// guessing a clock.
func ParseRateReset(reset string) (time.Time, bool) {
	return parseRateReset(reset)
}

// limiterHold reports whether a record currently holds: positive
// limited state and a reset still in the future. An expired or
// unparseable until never holds.
func limiterHold(rec LimiterRecord, now time.Time) (bool, time.Time) {
	if rec.State != LimiterStateLimited || rec.Until == "" {
		return false, time.Time{}
	}
	until, err := time.Parse(time.RFC3339, rec.Until)
	if err != nil {
		return false, time.Time{}
	}
	return until.After(now), until
}

// limiterGate is the mint-entry hold: while the record holds the
// mint returns before the helper runs — the mint is the API spend,
// and a red window's refusals are already known (#1218). The refusal
// keeps the helper's die vocabulary ("rate limit", "quota resets at
// <when>;") so every downstream classification — AppRateLimited, the
// setup folds — recognizes it unchanged.
func limiterGate(e *Env, now time.Time) error {
	rec := readLimiter(e)
	hold, until := limiterHold(rec, now)
	if !hold {
		return nil
	}
	return &GhMintError{err: fmt.Errorf(
		"installation rate limit exceeded (HTTP 403) — quota resets at %s; wait out the window, then retry",
		until.Format(rateResetLayout))}
}

// LimiterHoldNote is the pass-side hold: the reason text for a
// record that currently holds, mirroring the breaker's hold note —
// Run exits before its sweeps and RunTargeted holds the pickup, so a
// red window costs local file reads only.
func LimiterHoldNote(e *Env) (bool, string) {
	rec := readLimiter(e)
	hold, until := limiterHold(rec, time.Now())
	if !hold {
		return false, ""
	}
	return true, "quota resets at " + until.Format(rateResetLayout)
}

// limiterMintNote is the mint's limiter hook, one call per exit path:
// a nil mint error drops the hold (the quota breathes again), a 403
// die records the reset window. Best-effort — a failed write never
// replaces the mint's own error — and a die without a parseable reset
// records no hold, so retries keep going rather than sitting out a
// guessed window.
func limiterMintNote(e *Env, mintErr error) {
	if !limiterEnabled(e) {
		return
	}
	if mintErr == nil {
		_ = os.Remove(e.LimiterStateFile)
		return
	}
	reset, limited := AppRateLimited(mintErr.Error())
	if !limited {
		return
	}
	untilAt, ok := parseRateReset(reset)
	if !ok {
		return
	}
	_ = WriteLimiter(e, LimiterRecord{
		State: LimiterStateLimited,
		Until: untilAt.Format(time.RFC3339),
		Repo:  e.Repo,
		At:    time.Now().UTC().Format(time.RFC3339),
	})
}

// AppRateLimited classifies a helper or in-process mint failure as a
// GitHub rate limit: a 403 shares the refusal status and only the body
// names the quota, so the classification keys on the die text both the
// shell helper and the in-process mint embed ("rate limit" occurs in
// every rate-limit die, in neither the not-installed nor the reach
// die). The extraction yields the reset window when the response
// carried x-ratelimit-reset — the "quota resets at <time>" the dies
// append, trimmed at the trailing instruction — "" when unknown.
// Rate-limited is classified first at every fold: neither the
// installation URL nor the install-wait loop fixes an exhausted quota.
func AppRateLimited(msg string) (reset string, rateLimited bool) {
	if !strings.Contains(strings.ToLower(msg), "rate limit") {
		return "", false
	}
	const lead = "quota resets at "
	if i := strings.Index(msg, lead); i >= 0 {
		tail := msg[i+len(lead):]
		if j := strings.Index(tail, ";"); j >= 0 {
			tail = tail[:j]
		}
		reset = strings.TrimSpace(tail)
	}
	return reset, true
}
