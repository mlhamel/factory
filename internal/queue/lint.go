package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// lintScratchDir is the worktrees/<name> directory the probe builds
// its detached scratch worktree in. It sits under the queue worktree
// dir but carries no slot- prefix, so the housekeeping orphan sweep
// never matches it — the probe owns the whole lifecycle instead: it
// sweeps a leftover before use and removes the dir on every exit path,
// so a crashed pass self-heals on the next one (#666).
const lintScratchDir = "lint-head"

// lintStaleAfter bounds both the cache and the freeze: a verdict older
// than this no longer stands in for master — the pass re-probes it,
// and a stale red verdict freezes nothing (fail-open by design).
const lintStaleAfter = 24 * time.Hour

// The three verdicts a probe can record; anything else in the state
// file reads as unknown.
const (
	lintGreen   = "green"
	lintRed     = "red"
	lintUnknown = "unknown"
)

// lintRecord is the state-file shape: one verdict for one origin
// master head — {head sha, verdict (green/red/unknown), first failing
// step, timestamp} — written tmp+rename so a reader never sees a torn
// file.
type lintRecord struct {
	Head      string `json:"head"`
	Verdict   string `json:"verdict"`
	Failure   string `json:"failure,omitempty"`
	CheckedAt string `json:"checked_at"`
}

// lintSensorEnabled reports whether the master lint sensor runs this
// pass: the FACTORY_LINT_SENSOR=off kill switch beats everything, and
// the empty LintStateFile (the zero Env every Run fixture uses unless
// a test opts in) keeps the sensor off by construction.
func lintSensorEnabled(e *Env) bool {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("FACTORY_LINT_SENSOR")), "off") {
		return false
	}
	return e.LintStateFile != ""
}

func readLintRecord(e *Env) (lintRecord, bool) {
	data, err := os.ReadFile(e.LintStateFile)
	if err != nil {
		return lintRecord{}, false
	}
	var rec lintRecord
	if json.Unmarshal(data, &rec) != nil {
		return lintRecord{}, false
	}
	switch rec.Verdict {
	case lintGreen, lintRed, lintUnknown:
	default:
		// Anything outside the three verdicts reads as no record — a
		// torn or foreign file never stands in for a verdict.
		return lintRecord{}, false
	}
	return rec, true
}

// writeLintRecord lands the verdict with a tmp+rename so the status
// renderer on a concurrent surface never sees a torn file. It reports
// the write error so the probe can warn one line instead of letting a
// failed record ride along silently (#666 review).
func writeLintRecord(e *Env, rec lintRecord) error {
	if e.LintStateFile == "" {
		return nil
	}
	dir := filepath.Dir(e.LintStateFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("lint state: %w", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("lint state: %w", err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(e.LintStateFile)+".tmp.*")
	if err != nil {
		return fmt.Errorf("lint state: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return fmt.Errorf("lint state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("lint state: %w", err)
	}
	if err := os.Rename(tmp.Name(), e.LintStateFile); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("lint state: %w", err)
	}
	return nil
}

// lintRecordAge returns how long ago the verdict was checked; an
// undatable timestamp reads as (0, false), which every caller treats
// as stale (fail-open).
func lintRecordAge(rec lintRecord) (time.Duration, bool) {
	t, err := time.Parse(time.RFC3339, rec.CheckedAt)
	if err != nil {
		return 0, false
	}
	d := time.Since(t)
	// A skewed-future timestamp is as undatable as an unparseable one.
	if d < -time.Minute {
		return 0, false
	}
	return d, true
}

func lintRecordFresh(rec lintRecord) bool {
	d, ok := lintRecordAge(rec)
	return ok && d <= lintStaleAfter
}

// lintProbe is the pass housekeeping step: resolve the origin master
// head (the fetch already happened in syncCheckout) and lint it, but
// only when the recorded verdict is missing, stale or for another sha
// — five-minute passes on an unchanged master only read state. It
// returns the emitted lines together with the resolved head ("" when
// none could be resolved) so the claim gate can pin its freeze to the
// same sha. The lint gate runs in a fresh detached scratch worktree of
// origin master, never the owner's checkout, and the worktree is
// always removed afterwards so the orphan-prune never sees it.
func lintProbe(e *Env) (string, string) {
	if !lintSensorEnabled(e) {
		return "", ""
	}
	var b strings.Builder
	branch := e.EffectiveDefaultBranch()
	head, err := runOut("git", "-C", e.RepoDir, "rev-parse", "origin/"+branch)
	head = strings.TrimSpace(head)
	if err != nil || head == "" {
		// Fail-open: without a readable head the last verdict stands
		// and this pass may not freeze anything.
		reason := "no output"
		if err != nil {
			reason = err.Error()
		}
		fmt.Fprintf(&b, "queue: lint sensor: WARNING cannot resolve origin/%s head (%s) — keeping the last verdict, claims not frozen\n", branch, reason)
		return b.String(), ""
	}
	if rec, ok := readLintRecord(e); ok && rec.Head == head && rec.Verdict != lintUnknown && lintRecordFresh(rec) {
		if e.Verbose {
			fmt.Fprintf(&b, "queue: run pass: housekeeping — master %s verdict cached (%s, %s)\n", shortSha(rec.Head), rec.Verdict, lintAgePhrase(rec))
		}
		return b.String(), head
	}
	verdict, failure := lintRunGate(e, branch, head)
	rec := lintRecord{Head: head, Verdict: verdict, Failure: failure, CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := writeLintRecord(e, rec); err != nil {
		fmt.Fprintf(&b, "queue: lint sensor: WARNING could not write %s (%v) — the next pass re-probes\n", filepath.Base(e.LintStateFile), err)
	}
	switch verdict {
	case lintRed:
		fmt.Fprintf(&b, "queue: lint sensor: master %s RED (make lint, %s) — first failure: %s; new drain claims frozen until a green verdict\n", shortSha(head), lintWall, failure)
	case lintUnknown:
		fmt.Fprintf(&b, "queue: lint sensor: WARNING master %s unproven (%s) — claims not frozen\n", shortSha(head), failure)
	default:
		fmt.Fprintf(&b, "queue: lint sensor: master %s green (make lint, %s)\n", shortSha(head), lintWall)
	}
	return b.String(), head
}

// lintWall carries the probe wall time of the most recent lintRunGate
// call into its caller's verdict line — the gate runs synchronously
// inside one pass, so the single-var handoff has no interleaving.
var lintWall string

// lintRunGate runs `make lint` against the recorded head in a detached
// scratch worktree off the queue worktree dir. A non-zero gate exit is
// a red verdict with the first failing step its output names; a gate
// that could not run (worktree creation failed, make missing) is an
// unknown verdict and never freezes anything. Every exit path removes
// the worktree — git remove first, then a prune plus a physical sweep
// if the metadata removal could not.
func lintRunGate(e *Env, branch, head string) (verdict, failure string) {
	dir := filepath.Join(e.WorktreeDir, lintScratchDir)
	started := time.Now()
	defer func() { lintWall = time.Since(started).Round(time.Second).String() }()
	_ = os.RemoveAll(dir) // sweep a crashed pass's leftover before use
	if err := os.MkdirAll(e.WorktreeDir, 0o755); err != nil {
		return lintUnknown, fmt.Sprintf("cannot create %s (%v)", e.WorktreeDir, err)
	}
	if _, err := runCombined("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, head); err != nil {
		// A crashed pass can leave the worktree registered while this
		// function's opening sweep has already removed its directory,
		// which dead-ends every later add with rc 128: prune the stale
		// metadata and give the add one retry before recording unknown.
		_ = os.RemoveAll(dir)
		_, _ = runOut("git", "-C", e.RepoDir, "worktree", "prune")
		if _, err := runCombined("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, head); err != nil {
			return lintUnknown, fmt.Sprintf("scratch worktree of origin/%s failed (%s)", branch, withStderr(err))
		}
	}
	defer func() {
		if _, cerr := runCombined("git", "-C", e.RepoDir, "worktree", "remove", "--force", dir); cerr != nil {
			_, _ = runOut("git", "-C", e.RepoDir, "worktree", "prune")
			_ = os.RemoveAll(dir)
		}
	}()
	out, err := runCombinedDir(dir, "make", "lint")
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) {
			return lintUnknown, fmt.Sprintf("make unavailable (%v)", err)
		}
		return lintRed, firstLintFailure(out)
	}
	return lintGreen, ""
}

// lintStepSigs are the failure signatures the lint steps emit; the
// earliest one in make's combined output names the first failing step.
var lintStepSigs = []struct {
	sig  string
	step string
}{
	{"unformatted:", "gofmt"},
	{"lint-renames:", "lint-renames"},
	{"lint-stubs:", "lint-stubs"},
	{"lint-workflows:", "lint-workflows"},
	{"lint-dockerfiles:", "lint-dockerfiles"},
	{"lint-blockquotes:", "lint-blockquotes"},
	{"lint-hooks:", "lint-hooks"},
}

var lintVetRe = regexp.MustCompile(`\.go:\d+:\d+:`)

// firstLintFailure names the make-lint step whose failure stopped the
// gate: the earliest recognized step signature in the combined output,
// else a vet diagnostic (a `.go:line:col:` line — vet is the only step
// whose failure text carries one without a signature above), else the
// gate itself.
func firstLintFailure(out string) string {
	best, bestAt := "", -1
	for _, ls := range lintStepSigs {
		i := strings.Index(out, ls.sig)
		if i >= 0 && (bestAt < 0 || i < bestAt) {
			best, bestAt = ls.step, i
		}
	}
	if best != "" {
		return best
	}
	if lintVetRe.MatchString(out) {
		return "go vet"
	}
	return "make lint"
}

// lintFreeze gates new drain claims on the recorded verdict: a red
// verdict younger than the staleness cap freezes them until a green
// one, while a missing, staled or unproven verdict fails open with a
// warning line (missing/stale) or stays silent when the probe already
// warned this pass (unproven). The verdict only freezes when it still
// describes the head the pass resolved — a record for another sha, or
// a pass that could not resolve a head at all, says nothing about what
// would be claimed now. The returned line is the claim-time freeze
// announcement and doubles as the status wording.
func lintFreeze(e *Env, head string) (string, bool) {
	if !lintSensorEnabled(e) {
		return "", false
	}
	if head == "" {
		// No resolved head: the probe's cannot-resolve warning stands
		// for this pass and nothing may freeze on it (fail-open).
		return "", false
	}
	rec, ok := readLintRecord(e)
	if !ok {
		return "queue: lint sensor: WARNING no readable master verdict — new drain claims proceed, fail-open\n", false
	}
	if rec.Head != head {
		return "", false
	}
	if !lintRecordFresh(rec) {
		return fmt.Sprintf("queue: lint sensor: WARNING the %s verdict is stale (over %s old) — new drain claims proceed, fail-open\n", rec.Verdict, lintStaleAfter), false
	}
	if rec.Verdict == lintRed {
		return fmt.Sprintf("queue: master lint: RED since %s (first failure: %s) — claims paused\n", rec.CheckedAt, rec.Failure), true
	}
	return "", false
}

// renderLintStatus appends the recorded master lint verdict to the
// status surface: green with age, red with the paused-claims note (a
// staled red fails open like everywhere else), unknown as a warning.
// Silent when the sensor is off or no verdict was ever recorded.
func renderLintStatus(b *strings.Builder, e *Env) {
	if !lintSensorEnabled(e) {
		return
	}
	rec, ok := readLintRecord(e)
	if !ok {
		return
	}
	fresh := lintRecordFresh(rec)
	switch {
	case rec.Verdict == lintGreen:
		fmt.Fprintf(b, "queue: master lint: green (%s, %s)\n", shortSha(rec.Head), lintAgePhrase(rec))
	case rec.Verdict == lintRed && fresh:
		fmt.Fprintf(b, "queue: master lint: RED since %s (first failure: %s) — claims paused\n", rec.CheckedAt, rec.Failure)
	case rec.Verdict == lintRed:
		fmt.Fprintf(b, "queue: WARNING master lint: red verdict is stale (over %s old) — claims not frozen, fail-open\n", lintStaleAfter)
	default:
		fmt.Fprintf(b, "queue: WARNING master lint: verdict unknown — the last probe failed, claims not frozen (fail-open)\n")
	}
}

// shortSha renders a head sha the way the lint lines name master —
// seven characters, matching `git log --oneline`.
func shortSha(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// lintAgePhrase renders a record's age — `N min ago`, `N h ago`,
// `N d ago`, sub-minute ages flooring to `0 min ago` — or `unknown`
// when the timestamp cannot be dated (fail-open everywhere).
func lintAgePhrase(rec lintRecord) string {
	d, ok := lintRecordAge(rec)
	if !ok {
		return "unknown"
	}
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d d ago", int(d.Hours()/24))
	}
}
