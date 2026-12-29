package queue

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/queue/sandbox"
	"github.com/mlhamel/factory/internal/spinner"
	"github.com/mlhamel/factory/internal/theme"
)

var statusNow = time.Now

// dispatcherBusyGrace is the age at which an activating dispatcher
// counts as stuck: the spawn design keeps the oneshot unit alive only
// ~1-2 s (#636), so `activating` a full grace budget old is either a
// legacy in-process pass or a hung systemd-run — and while the
// dispatcher is up, systemd silently discards every timer tick (#665).
const dispatcherBusyGrace = 30 * time.Second

// statusProcRoot is where process cmdlines are read; a var so tests
// can point the dispatcher argv reader at a fake process tree.
var statusProcRoot = "/proc"

func Status(e *Env) (string, int) {
	t := e.StartTrace("status")
	defer t.Summary()
	step := time.Now()
	timer := instanceTimerName(e)
	service := instanceServiceName(e)
	legacy := false
	timerPath := filepath.Join(e.UnitDir, timer)
	if _, err := os.Stat(timerPath); err != nil {
		e.TraceDisk("stat " + timerPath + " (missing)")
		legacyPath := filepath.Join(e.UnitDir, legacyTimerName)
		if _, lerr := os.Stat(legacyPath); lerr != nil {
			e.TraceDisk("stat " + legacyPath + " (missing)")
			t.Done("units", step)
			return notInstalledLine + "\n", 0
		}
		e.TraceDisk("stat " + legacyPath)
		legacy = true
		timer = legacyTimerName
		service = legacyServiceName
	} else {
		e.TraceDisk("stat " + timerPath)
	}
	timerState := "unknown"
	result := "unknown"
	if lookPath("systemctl") {
		if s := query("systemctl", "--user", "is-active", timer); s != "" {
			timerState = s
		}
		if r := query("systemctl", "--user", "show", service, "-p", "Result", "--value"); r != "" {
			result = r
		} else {
			result = "never ran"
		}
	}
	t.Done("units", step)
	var b strings.Builder
	fmt.Fprintf(&b, "queue: timer %s, last run %s\n", timerState, result)
	b.WriteString(waveRule(e.HUD, e.WavePhase))
	if e.Verbose {
		step = time.Now()
		statusVerbose(&b, e, timer, service)
		t.Done("detail", step)
	}
	if line := passProgressLine(e, timerState, service); line != "" {
		b.WriteString(line + "\n")
	}
	b.WriteString(workersLine(e) + "\n")
	b.WriteString(respondLine(e) + "\n")
	// #726: binary drift between the env file's stamp and the file on
	// disk — warn-only, and never on the legacy page whose units were
	// never stamped.
	if !legacy {
		if line := binaryDriftLine(e,
			instanceServiceName(e)+", "+instanceRollupServiceName(e),
			"factory install"); line != "" {
			b.WriteString(line + "\n")
		}
	}
	running, notRunning := runningCadenceLine(e), notRunningLine
	if legacy {
		running, notRunning = legacyRunningLine, legacyNotRunningLine
	}
	step = time.Now()
	if e.WavePhase == 0 {
		sp := spinner.Start("loading queue status")
		defer sp.Stop()
	}
	var repo string
	var snap *statusSnapshot
	if executable(e.TokenBin) && lookPath("gh") {
		repo, _ = RepoSlug(e)
		if repo != "" && statusLabelsUsable(e.Labels) {
			snap = fetchStatusSnapshot(e, repo, e.Labels)
		}
	}
	t.Done("fetched", step)
	step = time.Now()
	if line := breakerStatusLine(e); line != "" {
		b.WriteString(line + "\n")
	}
	t.Done("breaker", step)
	step = time.Now()
	countsLine(&b, e, repo, snap)
	t.Done("counts", step)
	step = time.Now()
	workingTaskLines(&b, e, repo, snap)
	t.Done("tasks", step)
	step = time.Now()
	trackerTaskLines(&b, e, repo, snap)
	t.Done("trackers", step)
	step = time.Now()
	writePrLines(&b, e, repo, snap)
	t.Done("prs", step)
	step = time.Now()
	renderConflictStatus(&b, e)
	t.Done("conflicts", step)
	step = time.Now()
	renderCIStatus(&b, e)
	t.Done("ci", step)
	step = time.Now()
	renderLintStatus(&b, e)
	t.Done("lint", step)
	if timerState == "active" {
		b.WriteString(running + "\n")
	} else {
		b.WriteString(notRunning + "\n")
	}
	return b.String(), 0
}

// binaryDriftLine is the #726 warning: the env file's stamp records
// the identity of the binary that rendered it, and the installed units
// keep executing the file the stamp's path names — when that file has
// since changed, the units run a binary their configuration never came
// from (the #718 upgrade incident). Read-only: status warns and names
// the heal, it never repairs. Quiet on every absent-data case: no env
// file, no stamp (a legacy env file predates the stamp; a render that
// could not stat its own binary), a stamp whose path no longer stats,
// and a match.
func binaryDriftLine(e *Env, units, heal string) string {
	stamp, ok := envFileStamp(e)
	if !ok {
		return ""
	}
	cur, err := stampFile(stamp.path)
	if err != nil || cur == stamp {
		return ""
	}
	return fmt.Sprintf(
		"queue: binary drift — %s rendered by an older factory binary — heal: %s",
		units, heal)
}

// envFileStamp reads the FACTORY_BIN_STAMP the last render wrote into
// the instance env file; ok is false when the file or the stamp is
// missing or the stamp line does not parse.
func envFileStamp(e *Env) (binaryStamp, bool) {
	data, err := os.ReadFile(filepath.Join(e.UnitDir, instanceEnvName(e)))
	if err != nil {
		return binaryStamp{}, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, "=")
		if found && strings.TrimSpace(key) == envBinStampKey {
			return parseBinaryStamp(value)
		}
	}
	return binaryStamp{}, false
}

// parseBinaryStamp decodes the stamp line writeEnvFile wrote: the path
// first — it may contain spaces — and the four numbers last, so the
// numbers are cut from the right and everything before them is the
// path. A hand-mangled line degrades to quiet, never to a false
// warning.
func parseBinaryStamp(value string) (binaryStamp, bool) {
	fields := strings.Fields(value)
	if len(fields) < 5 {
		return binaryStamp{}, false
	}
	tail := fields[len(fields)-4:]
	ino, errIno := strconv.ParseUint(tail[0], 10, 64)
	size, errSize := strconv.ParseInt(tail[1], 10, 64)
	sec, errSec := strconv.ParseInt(tail[2], 10, 64)
	nsec, errNsec := strconv.ParseInt(tail[3], 10, 64)
	if errIno != nil || errSize != nil || errSec != nil || errNsec != nil {
		return binaryStamp{}, false
	}
	numeric := len(tail[0]) + len(tail[1]) + len(tail[2]) + len(tail[3]) + len(tail) - 1
	path := strings.TrimSpace(value[:len(value)-numeric])
	return binaryStamp{
		path:  path,
		inode: ino,
		size:  size,
		mtime: sec*stampNanosPerSec + nsec,
	}, true
}

// waveRule is the brass rule drawn under the status summary: one sweep
// of the theme wave across 21 rule runes, reset at the end. phase
// advances the wave one color per watch tick so the sweep glides
// between renders; one-shot frames run at phase zero — today's sweep.
// An off palette writes nothing — the rule exists only on a live TTY,
// so piped, NO_COLOR and JSON bytes stay identical.
func waveRule(p theme.Palette, phase int) string {
	if p.Reset == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < 21; i++ {
		b.WriteString(p.Wave[(i+phase)%len(p.Wave)])
		b.WriteString("─")
	}
	b.WriteString(p.Reset)
	return b.String() + "\n"
}

func statusVerbose(b *strings.Builder, e *Env, timer, service string) {
	unit := filepath.Join(e.UnitDir, timer)
	if cal := onCalendarIn(unit); cal != "" {
		fmt.Fprintf(b, "queue: status detail: timer unit %s fires on schedule %s\n", unit, cal)
	} else {
		fmt.Fprintf(b, "queue: status detail: timer unit %s (no OnCalendar found)\n", unit)
	}
	fmt.Fprintf(b, "queue: status detail: service unit %s\n", filepath.Join(e.UnitDir, service))
	if matches, err := filepath.Glob(filepath.Join(e.LogDir, "issue-*.log")); err == nil {
		n := 0
		for _, f := range matches {
			if info, err := os.Stat(f); err == nil && info.Mode().IsRegular() {
				n++
			}
		}
		unit := "session logs"
		if n == 1 {
			unit = "session log"
		}
		fmt.Fprintf(b, "queue: status detail: %d %s in %s\n", n, unit, e.LogDir)
		e.TraceDisk(fmt.Sprintf("%d %s in %s", n, unit, e.LogDir))
	}
}

// breakerStatusLine is the hold line every pass-facing surface shares
// (issue #1088): while the #1086 breaker record reads open, ONE line
// announces the outage — the tripping evidence, how long the breaker
// has been open, and the probe schedule — closed or disabled renders
// nothing at all. Fail-open per segment: a field that refuses to date
// is omitted, never blocks the line.
func breakerStatusLine(e *Env) string {
	if !breakerEnabled(e) {
		return ""
	}
	rec := readBreaker(e)
	if rec.State != breakerStateOpen {
		return ""
	}
	reason := strings.TrimSpace(rec.Reason)
	if reason == "" {
		reason = "recorded infra failure"
	}
	p := e.HUD
	seg := fmt.Sprintf("queue: infra breaker %sOPEN%s — %s", p.Fer, p.Reset, reason)
	now := statusNow()
	if since, err := time.Parse(time.RFC3339, rec.Since); err == nil {
		if since.After(now) {
			since = now
		}
		seg += fmt.Sprintf(", open %s ago", estimateAgo(now.Sub(since)))
	}
	if rec.LastProbe != "" {
		if last, err := time.Parse(time.RFC3339, rec.LastProbe); err == nil {
			if last.After(now) {
				last = now
			}
			seg += fmt.Sprintf(", last probe %s ago", estimateAgo(now.Sub(last)))
		}
	}
	if rec.NextProbe != "" {
		if next, err := time.Parse(time.RFC3339, rec.NextProbe); err == nil {
			if !now.Before(next) {
				seg += ", next probe due"
			} else {
				seg += ", next probe " + durationText(now, next)
			}
		}
	}
	return seg
}

// breakerHoldSeg is the one-segment hold marker shared by the pass
// tail surfaces (issue #1088): the claim comment's Live progress line
// and the `logs` tailing header carry the same open/close state the
// status line announces, compact enough to ride a single line.
func breakerHoldSeg(e *Env) string {
	if !breakerOpen(e) {
		return ""
	}
	reason := strings.TrimSpace(readBreaker(e).Reason)
	if reason == "" {
		reason = "recorded infra failure"
	}
	return "infra breaker OPEN — " + reason
}

func countsLine(b *strings.Builder, e *Env, repo string, snap *statusSnapshot) {
	if !executable(e.TokenBin) || !lookPath("gh") {
		return
	}
	if repo == "" {
		return
	}
	p := e.HUD
	if snap != nil {
		drainable := ""
		if snap.conflict > 0 {
			drainable = fmt.Sprintf(", %s%d%s not drainable", p.Brique, snap.conflict, p.Reset)
		}
		// #1109: gated and tracked count the states the queue never
		// drains — the owner's gate wait and the open tracker parents —
		// and append only when non-zero so the zero-state line stays
		// byte-stable. Gated wears the gate row's brique, tracked the
		// tracker's cuivre.
		gated := ""
		if snap.gates > 0 {
			gated = fmt.Sprintf(", %s%d%s gated", p.Brique, snap.gates, p.Reset)
		}
		tracked := ""
		if n := len(snap.trackers); n > 0 {
			tracked = fmt.Sprintf(", %s%d%s tracked", p.Cuivre, n, p.Reset)
		}
		fmt.Fprintf(b, "queue: %s%d%s ready%s, %s%d%s working, %s%d%s blocked%s%s\n",
			p.Or, snap.ready, p.Reset,
			drainable,
			p.Accent, snap.working, p.Reset,
			p.Cuivre, snap.blocked, p.Reset,
			gated, tracked)
		return
	}
	ready := ghCount(e, repo, e.Labels.Ready)
	working := ghCount(e, repo, e.Labels.Working)
	// #1109: blocked measures the agent-blocked rows (it measured
	// needs-human; the two states conflated under one number), gates
	// measures the #1106 human-verification gate — the owner's wait
	// gets its own segment — and tracked the open #1039 tracker
	// parents. An unfetchable count reads as "0"/off the line: gated
	// and tracked drop off when their label has no count, blocked
	// falls back to "0" (no such label, no parked rows).
	blocked := "0"
	if e.Labels.Blocked != "" {
		blocked = ghCount(e, repo, e.Labels.Blocked)
	}
	gated := ""
	if n, err := strconv.Atoi(strings.TrimSpace(
		ghCount(e, repo, string(labelstate.LabelHumanVerification)))); err == nil && n > 0 {
		gated = fmt.Sprintf(", %s%d%s gated", p.Brique, n, p.Reset)
	}
	tracked := ""
	if n, err := strconv.Atoi(strings.TrimSpace(
		ghCount(e, repo, string(labelstate.LabelTracker)))); err == nil && n > 0 {
		tracked = fmt.Sprintf(", %s%d%s tracked", p.Cuivre, n, p.Reset)
	}
	var drainable string
	if n, ok := ghConflictCount(e, repo); ok && n > 0 {
		drainable = fmt.Sprintf(", %s%d%s not drainable", p.Brique, n, p.Reset)
	}
	fmt.Fprintf(b, "queue: %s%s%s ready%s, %s%s%s working, %s%s%s blocked%s%s\n",
		p.Or, orEmpty(ready, "?"), p.Reset,
		drainable,
		p.Accent, orEmpty(working, "?"), p.Reset,
		p.Cuivre, orEmpty(blocked, "?"), p.Reset,
		gated, tracked)
}

func passProgressLine(e *Env, timerState, service string) string {
	now := statusNow()
	var segs []string
	switch {
	case timerState == "active":
		if seg := dispatcherBusySeg(e, service, now); seg != "" {
			segs = append(segs, seg)
		} else if t, ok := nextPassAt(e, now); ok {
			p := e.HUD
			segs = append(segs, fmt.Sprintf("next pass at %s%s%s (%s%s%s)",
				p.Bronze, passClock(now, t), p.Reset,
				p.Bronze, durationText(now, t), p.Reset))
		}
	case timerState != "unknown":
		segs = append(segs, "no next pass (timer inactive)")
	}
	if seg := drainFailSeg(e, now); seg != "" {
		segs = append(segs, seg)
	}
	if seg := passStateSeg(e); seg != "" {
		segs = append(segs, seg)
	}
	if seg := passUnitsSeg(e); seg != "" {
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return ""
	}
	return "queue: " + strings.Join(segs, "; ")
}

// dispatcherBusySeg qualifies the next pass when the oneshot dispatcher
// unit is stuck activating (issue #665): while it is up, systemd drops
// every timer tick silently, so today's `next pass at <ts>` reads as a
// guarantee while nothing will fire. Key=value props arrive from one
// `systemctl show`; SubState rides the same call (the issue's probe
// lists it) and may sharpen triage later — rendering keys only on
// ActiveState, and ExecMainStartTimestampUSec over the localized
// timestamp because Go cannot parse a "CET"-style zone abbreviation
// back to its true offset. Any unreadable piece degrades to "" —
// status keeps today's rendering, fail-open.
func dispatcherBusySeg(e *Env, service string, now time.Time) string {
	if !lookPath("systemctl") {
		return ""
	}
	props := map[string]string{}
	for _, line := range strings.Split(query("systemctl", "--user", "show", service,
		"-p", "ActiveState", "-p", "SubState", "-p", "ExecMainPID",
		"-p", "ExecMainStartTimestampUSec"), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			props[key] = value
		}
	}
	if props["ActiveState"] != "activating" {
		return ""
	}
	usec, err := strconv.ParseInt(strings.TrimSpace(props["ExecMainStartTimestampUSec"]), 10, 64)
	if err != nil || usec <= 0 {
		return ""
	}
	start := time.UnixMicro(usec)
	if now.Sub(start) < dispatcherBusyGrace {
		return ""
	}
	p := e.HUD
	age := strings.TrimPrefix(durationText(start, now), "in ")
	seg := fmt.Sprintf("dispatcher busy since %s (%s",
		p.Bronze+passClock(now, start)+p.Reset, p.Bronze+age+p.Reset)
	if argv := dispatcherArgv(props["ExecMainPID"]); argv != "" {
		seg += ", " + argv
	}
	seg += ") — timer ticks skipped until it exits"
	if t, ok := nextPassAt(e, now); ok {
		seg += fmt.Sprintf(" (next pass at %s%s%s may be skipped)",
			p.Bronze, passClock(now, t), p.Reset)
	}
	return seg
}

// dispatcherArgv classifies the busy dispatcher's process for triage
// (issue #665): a `factory run` argv is the legacy in-process pass, a
// hung `factory spawn` argv is systemd-run itself stuck. "" when the pid
// is gone or the argv is unreadable — the busy line drops its triage
// clause instead of failing.
func dispatcherArgv(pid string) string {
	// systemd leaves ExecMainPID 0 until the exec starts, so a 0
	// cannot be busy; pid 1 is init, whose argv can never be this
	// unit — both read as "no triage" rather than a classification.
	n, err := strconv.Atoi(strings.TrimSpace(pid))
	if err != nil || n <= 1 {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(statusProcRoot, strconv.Itoa(n), "cmdline"))
	if err != nil {
		return ""
	}
	// Token scan is deliberately loose triage: real dispatchers run
	// as `factory run|spawn`, and run wins when both tokens
	// appear; an unrelated argv simply classifies as "".
	run, spawn := false, false
	for _, arg := range strings.FieldsFunc(string(data), func(r rune) bool { return r == '\x00' }) {
		switch arg {
		case "run":
			run = true
		case "spawn":
			spawn = true
		}
	}
	switch {
	case run:
		return "factory run"
	case spawn:
		return "factory spawn"
	}
	return ""
}

// passUnitsSeg reports the transient pass units `factory spawn`
// dispatched that systemd still lists as running (issue #636): the
// status evidence that overlapping passes are in flight side by side.
func passUnitsSeg(e *Env) string {
	units, err := activePassUnits(e)
	if err != nil || len(units) == 0 {
		return ""
	}
	p := e.HUD
	colored := make([]string, len(units))
	for i, u := range units {
		colored[i] = p.Bronze + u + p.Reset
	}
	if len(units) == 1 {
		return "pass unit " + colored[0] + " running now"
	}
	return fmt.Sprintf("%d pass units running now (%s)", len(units), strings.Join(colored, ", "))
}

func passStateSeg(e *Env) string {
	busy := busySlots(e)
	newest := ""
	if f := newestSessionLog(e); f != "" {
		p := e.HUD
		newest = p.Bronze + sessionClock(f) + p.Reset
	}
	switch {
	case busy > 0:
		unit := "sessions"
		if busy == 1 {
			unit = "session"
		}
		seg := fmt.Sprintf("a pass is running now (%d %s", busy, unit)
		if newest != "" {
			seg += ", started " + newest
		}
		return seg + ")"
	case newest != "":
		return "last pass started " + newest
	}
	return ""
}

// slotState is one worker slot as the status sees it: whether a live
// session holds its lock (busy) and the identity the running session
// stamped into the lock file (label — busy slots only).
type slotState struct {
	idx   int
	busy  bool
	label string
}

// slotStates probes the drain slot locks 0..max_parallel-1. A lock
// counts busy only when a live process holds its flock — a stale lock
// file with no holder is free no matter what an old session stamped
// into it. The stamped identity is read only under a held flock, and
// that holder cleared the file when it acquired the lock, so a label
// always names the live session on the slot (#548). The dedicated
// respond slot (#557) has its own lock and is probed by respondState.
func slotStates(e *Env) []slotState {
	max := e.GetEffectiveMaxParallel()
	states := make([]slotState, 0, max)
	for i := 0; i < max; i++ {
		f, err := os.OpenFile(e.SlotLockPath(i), os.O_RDONLY, 0)
		if err != nil {
			states = append(states, slotState{idx: i})
			continue
		}
		st := slotState{idx: i}
		if err := flockExclusiveNB(f); err != nil {
			st.busy = true
			if raw, rerr := io.ReadAll(f); rerr == nil {
				st.label = strings.TrimSpace(string(raw))
			}
		}
		f.Close()
		states = append(states, st)
	}
	e.TraceDisk(fmt.Sprintf("%d slot locks probed in %s", max, filepath.Dir(e.SlotLockPath(0))))
	return states
}

func busySlots(e *Env) int {
	busy := 0
	for _, st := range slotStates(e) {
		if st.busy {
			busy++
		}
	}
	return busy
}

// workersLine is the drain-pool worker-availability line (issue #548):
// how many of the effective max_parallel drain workers are busy, every
// slot named by the session on it, plus where max_parallel comes from.
// The dedicated respond slot (#557) reports separately in respondLine.
func workersLine(e *Env) string {
	p := e.HUD
	states := slotStates(e)
	total := len(states)
	busy := 0
	names := make([]string, 0, total)
	for _, st := range states {
		name := "free"
		if st.busy {
			busy++
			name = st.label
			if name == "" {
				name = "busy"
			}
		} else if _, dirty, unreadable := sandbox.WorktreeStatus(e.SlotWorktreePath(st.idx)); dirty || unreadable {
			// A free slot holding an uncommitted tree is the toxic
			// state #615 fixed: before the claim-time rescue, every
			// claim landing on it flipped the issue to needs-human.
			name = "dirty"
		}
		name = slotNameColor(p, name)
		names = append(names, fmt.Sprintf("slot-%d: %s", st.idx, name))
	}
	return fmt.Sprintf("queue: workers %s%d/%d%s busy (%s); max_parallel %d — %s",
		p.Accent, busy, total, p.Reset,
		strings.Join(names, ", "),
		total, maxParallelSource(e))
}

// respondState probes the dedicated respond lock (#557) the way the
// drain slots are probed: busy only when a live process holds its
// flock, with the identity stamped under that flock read back.
func respondState(e *Env) (bool, string) {
	f, err := os.OpenFile(e.RespondLockPath(), os.O_RDONLY, 0)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	if err := flockExclusiveNB(f); err != nil {
		raw, rerr := io.ReadAll(f)
		if rerr != nil {
			return true, ""
		}
		return true, strings.TrimSpace(string(raw))
	}
	return false, ""
}

// respondLine is the responder-worker line of the status output (issue
// #557): whether the dedicated respond slot is busy — with what a busy
// responder is doing — or free.
func respondLine(e *Env) string {
	p := e.HUD
	busy, label := respondState(e)
	if !busy {
		return "queue: respond worker: free — slot-respond"
	}
	name := label
	if name == "" {
		name = "busy"
	}
	return fmt.Sprintf("queue: respond worker: %sbusy%s (%s) — slot-respond",
		p.Accent, p.Reset, slotNameColor(p, name))
}

// slotNameColor wraps a colored slot detail: a session label wears
// bronze, a free/busy state stays plain.
func slotNameColor(p theme.Palette, name string) string {
	switch name {
	case "free", "busy":
		return name
	}
	return p.Bronze + name + p.Reset
}

// maxParallelSource names where max_parallel comes from: the per-knob
// source map the factory.toml fold records (#521), falling back to
// the raw env value for Env paths that never loaded a repo config.
func maxParallelSource(e *Env) string {
	switch e.ConfigSources["max_parallel"] {
	case "env":
		return "QUEUE_MAX_PARALLEL"
	case "file":
		return "factory.toml"
	case "default":
		return "default"
	}
	if strings.TrimSpace(e.MaxParallel) != "" {
		return "QUEUE_MAX_PARALLEL"
	}
	return "default"
}

// cadencePhrase formats the cadence half of the running and install
// lines — plural minutes, singular at the 1-minute default.
func cadencePhrase(n int) string {
	if n == 1 {
		return "a pass every 1 minute"
	}
	return fmt.Sprintf("a pass every %d minutes", n)
}

// runningCadenceLine phrases the cadence half of the running line from
// the installed timer's OnCalendar (#679): `*:0/N` reads back as "a
// pass every N minutes", so an install at an interval other than the
// default reports what the unit actually fires. Anything this read
// cannot reduce — unit absent, no OnCalendar, a form outside *:0/N —
// falls back to the built-in 1-minute constant.
var onCalendarIntervalRe = regexp.MustCompile(`\*:0/(\d+)`)

func runningCadenceLine(e *Env) string {
	unit := filepath.Join(e.UnitDir, instanceTimerName(e))
	if m := onCalendarIntervalRe.FindStringSubmatch(onCalendarIn(unit)); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return "queue: running (" + cadencePhrase(n) + ")"
		}
	}
	return runningLine
}

func nextPassAt(e *Env, now time.Time) (time.Time, bool) {
	value := onCalendarIn(filepath.Join(e.UnitDir, instanceTimerName(e)))
	if value == "" {
		return time.Time{}, false
	}
	cal, err := parseCalendar(value)
	if err != nil {
		return time.Time{}, false
	}
	return nextFiring(cal, now)
}

func passClock(now, t time.Time) string {
	if now.Format("2006-01-02") == t.Format("2006-01-02") {
		return t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

func writePrLines(b *strings.Builder, e *Env, repo string, snap *statusSnapshot) {
	if !executable(e.TokenBin) || !lookPath("gh") || e.BotUser == "" {
		return
	}
	if repo == "" {
		return
	}
	if snap != nil {
		prs := append([]statusPr(nil), snap.prs...)
		sort.Slice(prs, func(i, j int) bool {
			ni, _ := strconv.Atoi(prs[i].number)
			nj, _ := strconv.Atoi(prs[j].number)
			return ni < nj
		})
		for _, pr := range prs {
			b.WriteString(e.HUD.Fer + prStatusLineFromSnap(e, repo, pr) + e.HUD.Reset + "\n")
		}
		return
	}
	out, err := openQueuePrs(e, repo)
	if err != nil {
		return
	}
	var nums []int
	for _, line := range strings.Split(out, "\n") {
		if n, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && n > 0 {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	for _, n := range nums {
		b.WriteString(e.HUD.Fer + prStatusLine(e, repo, n) + e.HUD.Reset + "\n")
	}
}

// workingTaskLines writes one progress line per agent-working issue:
// "queue: #N — <estimate>" — the completion percentage when the issue
// body carries acceptance checkboxes, the session runtime when it
// does not, n/a otherwise. Same gh gating as the counts: no helper or
// repo, no lines.
func workingTaskLines(b *strings.Builder, e *Env, repo string, snap *statusSnapshot) {
	if !executable(e.TokenBin) || !lookPath("gh") {
		return
	}
	if repo == "" {
		return
	}
	if snap != nil {
		for _, task := range snap.workingTasks {
			checked, total, ok := checkboxCounts(task.body)
			seg := fmt.Sprintf("queue: #%s — %s", task.number,
				progressText(e, task.number, "working", checked, total, ok))
			if tail := workingCheckpointTail(e, task.number, statusNow()); tail != "" {
				seg += " · " + tail
			}
			b.WriteString(e.HUD.Fer + seg + e.HUD.Reset + "\n")
		}
		return
	}
	out := GhQuery(e, "issue", "list", "--repo", repo,
		"--label", e.Labels.Working, "--limit", "10",
		"--json", "number", "--jq", ".[].number")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !isAllDigits(line) {
			continue
		}
		seg := fmt.Sprintf("queue: #%s — %s", line, progressSegment(e, repo, line, "working"))
		if tail := workingCheckpointTail(e, line, statusNow()); tail != "" {
			seg += " · " + tail
		}
		b.WriteString(e.HUD.Fer + seg + e.HUD.Reset + "\n")
	}
}

// trackerTaskLines writes one marker line per open #1039 tracker
// parent: "queue: #N — tracker". Trackers are not queue work — the
// marker replaces any agent-state label and carries no progress
// machinery; sub-issue progress surfaces on the tree instead. #1134: a
// tracker whose inline ledger carries an eligible team plan renders
// its team line instead — who acts next, the action and the slice
// counts; every miss keeps the plain marker, and the REST fallback has
// no team data to offer — the batched snapshot is the one path with
// it, so the fallback prints the plain markers only. Same gh gating as
// the counts: no helper or repo, no lines.
func trackerTaskLines(b *strings.Builder, e *Env, repo string, snap *statusSnapshot) {
	if !executable(e.TokenBin) || !lookPath("gh") {
		return
	}
	if repo == "" {
		return
	}
	tracker := string(labelstate.LabelTracker)
	var numbers []string
	var kids map[int]trackerChildren
	if snap != nil {
		for _, task := range snap.trackers {
			numbers = append(numbers, task.number)
		}
		kids = snap.trackerKids
	} else {
		out := GhQuery(e, "issue", "list", "--repo", repo,
			"--label", tracker, "--limit", "10",
			"--json", "number", "--jq", ".[].number")
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || !isAllDigits(line) {
				continue
			}
			numbers = append(numbers, line)
		}
	}
	for _, line := range teamStatusTrackerLines(e, numbers, kids) {
		b.WriteString(line + "\n")
	}
}

// prStatusLine describes PR n's review state, suffixed with its
// closing issue's completion estimate (" · 80% (4/5 criteria)") when
// the PR body names one.
func prStatusLine(e *Env, repo string, n int) string {
	prefix := fmt.Sprintf("queue: PR #%d — ", n)
	state := prStatusState(e, repo, n)
	if seg := linkedIssueProgress(e, repo, n); seg != "" {
		state += " · " + seg
	}
	return prefix + state
}

func prStatusState(e *Env, repo string, n int) string {
	if reviewRunning(e, repo, n) {
		return "review in progress"
	}
	input, err := prReviewInputsErr(e, repo, strconv.Itoa(n))
	return prStatusStateFromReview(e, n, input, err)
}

func reviewRunning(e *Env, repo string, n int) bool {
	pgrep := e.Pgrep
	if pgrep == "" {
		pgrep = "pgrep"
	}
	if !lookPath(pgrep) {
		return false
	}
	pattern := fmt.Sprintf(`running a review session for pull request #%d in %s`, n, regexp.QuoteMeta(repo))
	_, err := runOut(pgrep, "-f", pattern)
	return err == nil
}

func lastReviewClock(e *Env, n string) string {
	matches, _ := filepath.Glob(filepath.Join(e.LogDir, "issue-"+n+"-*-review.log"))
	sort.Strings(matches)
	for i := len(matches) - 1; i >= 0; i-- {
		if info, err := os.Stat(matches[i]); err == nil && info.Mode().IsRegular() {
			return sessionClock(matches[i])
		}
	}
	return ""
}

// conflictClaim is one watermark entry from the conflicts state file
// (key "<pr>#:<sha>"): a PR head sha the queue tracks between
// conflict-resolution passes. Settles counts recorded clean settles,
// Exhausted marks the terminal "!" pin, and Running and SessionTitle
// come from probing the sessions that run right now. The same model
// serves the conflicts ledger and, since #709, the CI-fix one — the
// "<pr>#:<sha>" dialect and watermark grammar are shared.
type conflictClaim struct {
	Pr           string `json:"pr"`
	Sha          string `json:"sha"`
	Settles      int    `json:"settles"`
	SettleLimit  int    `json:"settleLimit"`
	Exhausted    bool   `json:"exhausted"`
	Outcome      string `json:"outcome"`
	Running      bool   `json:"running"`
	SessionTitle string `json:"sessionTitle"`
}

// conflictSession is a signal session — conflict-resolution or CI-fix
// — found running right now, whether or not a watermark claim still
// accounts for it; Matched marks the ones a claim already rendered.
type conflictSession struct {
	Pr           string `json:"pr"`
	Sha          string `json:"sha"`
	SessionTitle string `json:"sessionTitle"`
	Matched      bool   `json:"-"`
}

type conflictData struct {
	Claims   []conflictClaim   `json:"conflictClaims"`
	Sessions []conflictSession `json:"conflictSessions"`
}

var (
	conflictPRRe     = regexp.MustCompile(`pull request #([0-9]+) in `)
	conflictCommitRe = regexp.MustCompile(`commit ([0-9a-f]{6,40})\)`)
	conflictTitleRe  = regexp.MustCompile(`--title (.+?)( -m | -- )`)
)

// outcome maps a claim's watermark value to the settle outcome the
// status reports. Exhausted ("!") pins need a human: at the cap that
// is clean-exit exhaustion, below it a relaunched attempt failed hard
// — both terminal. A bare sha (no settle recorded) is an attempt still
// in flight or one that died before any settle; clean attempts stay
// recorded and relaunchable below the cap.
func (c *conflictClaim) outcome() string {
	switch {
	case c.Exhausted && c.Settles >= c.SettleLimit:
		return "needs-human"
	case c.Exhausted:
		return "failed"
	case c.Settles > 0:
		return "clean"
	default:
		return "in-flight"
	}
}

// readSignalClaims loads every "<pr>#:<sha>" entry from one signal's
// watermark file — the conflicts state file, or the CI-fix one for the
// ci kind (#709): the same dialect, claim model and UNKNOWN rules. The
// drain's gcClaims pass retires entries whose PR merged or whose head
// moved on, so the file holds
// the recent claim history of open PRs tracked at their live heads —
// in-flight, relaunch and exhausted values included. UNKNOWN-sighting
// markers ("unknown:<n>" values, issue #478) are observations, not
// sessions — they are skipped. A missing or unreadable file yields no
// claims, like reviewWatermark.
func readSignalClaims(e *Env, kind string) []conflictClaim {
	file, limit := e.ConflictsStateFile, e.GetConflictMaxAttempts()
	if kind == "ci" {
		file, limit = e.CIStateFile, e.GetCiMaxAttempts()
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var raw map[string]string
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	var claims []conflictClaim
	for key, val := range raw {
		if key == "__sentinel__" || val == "" {
			continue
		}
		pr, sha, ok := strings.Cut(key, "#:")
		if !ok || pr == "" || sha == "" {
			continue
		}
		if unknownSightings(val) > 0 {
			continue
		}
		_, settles, exhausted := parseConflictWatermark(val)
		claims = append(claims, conflictClaim{
			Pr:          pr,
			Sha:         sha,
			Settles:     settles,
			SettleLimit: limit,
			Exhausted:   exhausted,
		})
	}
	sort.Slice(claims, func(i, j int) bool {
		a, _ := strconv.Atoi(claims[i].Pr)
		b, _ := strconv.Atoi(claims[j].Pr)
		if a != b {
			return a < b
		}
		return claims[i].Sha < claims[j].Sha
	})
	return claims
}

// signalSessionsRunning finds one signal's sessions that run right now
// by matching their prompt fingerprint in the process list — the same
// pgrep -f probe reviewRunning uses, listed instead of asked yes/no,
// for the conflict-resolution sessions and the CI-fix ones alike (the
// prompt nouns differ, the shape matches). A missing pgrep or an empty
// match yields no sessions.
func signalSessionsRunning(e *Env, kind string) []conflictSession {
	noun := "conflict-resolution"
	if kind == "ci" {
		noun = "CI-fix"
	}
	pgrep := e.Pgrep
	if pgrep == "" {
		pgrep = "pgrep"
	}
	if !lookPath(pgrep) {
		return nil
	}
	pattern := `running a ` + noun + ` session for pull request #[0-9]+ in ` + regexp.QuoteMeta(e.Slug)
	out, err := runOut(pgrep, "-a", "-f", pattern)
	if err != nil {
		return nil
	}
	// Live pgrep pre-filters with this exact pattern; a stubbed pgrep
	// ignores its arguments and serves the whole seeded list — so the
	// filter is repeated here: the ci probe must not pick up the
	// conflict sessions and the conflicts probe the CI-fix ones
	// (#1017).
	re := regexp.MustCompile(pattern)
	var sessions []conflictSession
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if _, cmdline, ok := strings.Cut(line, " "); ok {
			if !re.MatchString(cmdline) {
				continue
			}
			m := conflictPRRe.FindStringSubmatch(cmdline)
			if m == nil {
				continue
			}
			s := conflictSession{Pr: m[1]}
			if c := conflictCommitRe.FindStringSubmatch(cmdline); c != nil {
				s.Sha = c[1]
			}
			if tt := conflictTitleRe.FindStringSubmatch(cmdline); tt != nil {
				s.SessionTitle = strings.TrimSpace(tt[1])
			}
			sessions = append(sessions, s)
		}
	}
	sort.Slice(sessions, func(i, j int) bool {
		a, _ := strconv.Atoi(sessions[i].Pr)
		b, _ := strconv.Atoi(sessions[j].Pr)
		if a != b {
			return a < b
		}
		return sessions[i].Sha < sessions[j].Sha
	})
	return sessions
}

// collectConflictData reads the conflicts file and probes the running
// sessions once, then wires the two: a claim matches the session whose
// prompt pins the same head sha (commit <sha> in the prompt); when the
// sha is unreadable from the prompt it can still match at PR level if
// the PR has exactly one claim. Each claim gets its outcome; the
// sessions a claim rendered are marked Matched so they don't also list
// standalone.
func collectConflictData(e *Env) conflictData {
	return collectSignalData(e, "conflicts")
}

func collectSignalData(e *Env, kind string) conflictData {
	data := conflictData{Claims: []conflictClaim{}, Sessions: []conflictSession{}}
	claims := readSignalClaims(e, kind)
	sessions := signalSessionsRunning(e, kind)
	perPr := map[string]int{}
	for _, c := range claims {
		perPr[c.Pr]++
	}
	for i := range claims {
		c := &claims[i]
		for j := range sessions {
			s := &sessions[j]
			if s.Matched || s.Pr != c.Pr {
				continue
			}
			if s.Sha != "" && s.Sha != c.Sha {
				continue
			}
			if s.Sha == "" && perPr[c.Pr] != 1 {
				continue
			}
			s.Matched = true
			c.Running = true
			c.SessionTitle = s.SessionTitle
			break
		}
		c.Outcome = c.outcome()
	}
	data.Claims = claims
	data.Sessions = sessions
	if data.Claims == nil {
		data.Claims = []conflictClaim{}
	}
	if data.Sessions == nil {
		data.Sessions = []conflictSession{}
	}
	return data
}

func settleNoun(n int) string {
	if n == 1 {
		return "1 settle"
	}
	return fmt.Sprintf("%d settles", n)
}

// renderConflictStatus appends one line per watermark claim plus the
// running sessions no claim accounts for. The section is silent when
// the state file holds nothing and nothing runs.
func renderConflictStatus(b *strings.Builder, e *Env) {
	data := collectConflictData(e)
	for i := range data.Claims {
		b.WriteString(conflictClaimLine(data.Claims[i]) + "\n")
	}
	for i := range data.Sessions {
		s := data.Sessions[i]
		if s.Matched {
			continue
		}
		line := fmt.Sprintf("queue: conflicts — PR #%s · running (no watermark claim)", s.Pr)
		if s.SessionTitle != "" {
			line += fmt.Sprintf(" — session \"%s\"", s.SessionTitle)
		}
		b.WriteString(line + "\n")
	}
}

func conflictClaimLine(c conflictClaim) string {
	prefix := fmt.Sprintf("queue: conflicts — PR #%s head %s · ", c.Pr, c.Sha)
	if c.Running {
		attempt := c.Settles + 1
		if attempt > c.SettleLimit {
			attempt = c.SettleLimit
		}
		line := fmt.Sprintf("%srunning (attempt %d/%d)", prefix, attempt, c.SettleLimit)
		if c.SessionTitle != "" {
			line += fmt.Sprintf(" — session \"%s\"", c.SessionTitle)
		}
		return line
	}
	switch c.Outcome {
	case "needs-human":
		return prefix + fmt.Sprintf("needs-human (%d/%d settle attempts exhausted — a human needs to rebase with master)", c.Settles, c.SettleLimit)
	case "failed":
		return prefix + fmt.Sprintf("failed (hard failure on attempt %d of %d — flagged needs-human)", c.Settles, c.SettleLimit)
	case "clean":
		return prefix + fmt.Sprintf("clean (%s recorded — relaunchable below the %d-attempt cap)", settleNoun(c.Settles), c.SettleLimit)
	default:
		return prefix + "in-flight (no settle recorded — session not running)"
	}
}

func attemptNoun(n int) string {
	if n == 1 {
		return "1 attempt"
	}
	return fmt.Sprintf("%d attempts", n)
}

// renderCIStatus mirrors renderConflictStatus for the CI-fix ledger
// (ci-state.json, #709): one line per claim — in-flight, retryable,
// exhausted — plus the running CI-fix sessions no claim accounts for.
// The wording follows the respond CI dialect: a bare sha is attempt 1
// claimed (running or dead between retries), a count below
// QUEUE_CI_MAX_ATTEMPTS is relaunchable and the "!" pin is terminal.
// Human lines only — StatusJSON keeps rendering the conflicts picture.
// Silent when the file holds nothing and nothing runs.
func renderCIStatus(b *strings.Builder, e *Env) {
	data := collectSignalData(e, "ci")
	for i := range data.Claims {
		b.WriteString(ciClaimLine(data.Claims[i]) + "\n")
	}
	for i := range data.Sessions {
		s := data.Sessions[i]
		if s.Matched {
			continue
		}
		line := fmt.Sprintf("queue: CI-fix — PR #%s · running (no watermark claim)", s.Pr)
		if s.SessionTitle != "" {
			line += fmt.Sprintf(" — session \"%s\"", s.SessionTitle)
		}
		b.WriteString(line + "\n")
	}
}

func ciClaimLine(c conflictClaim) string {
	prefix := fmt.Sprintf("queue: CI-fix — PR #%s head %s · ", c.Pr, c.Sha)
	if c.Running {
		attempt := c.Settles + 1
		if attempt > c.SettleLimit {
			attempt = c.SettleLimit
		}
		line := fmt.Sprintf("%srunning (attempt %d/%d)", prefix, attempt, c.SettleLimit)
		if c.SessionTitle != "" {
			line += fmt.Sprintf(" — session \"%s\"", c.SessionTitle)
		}
		return line
	}
	switch c.Outcome {
	case "needs-human":
		return prefix + fmt.Sprintf("needs-human (%d/%d CI-fix attempts exhausted — a human needs to look at the checks)", c.Settles, c.SettleLimit)
	case "failed":
		return prefix + fmt.Sprintf("failed (hard failure on attempt %d of %d — flagged needs-human)", c.Settles, c.SettleLimit)
	case "clean":
		return prefix + fmt.Sprintf("clean (%s recorded — relaunchable below the %d-attempt cap)", attemptNoun(c.Settles), c.SettleLimit)
	default:
		return prefix + fmt.Sprintf("in-flight (attempt %d of %d claimed — session not running)", c.Settles+1, c.SettleLimit)
	}
}

// StatusJSON reports the same conflict-state picture Status renders as
// human lines, as JSON: every watermark claim with its settle outcome,
// plus the sessions a claim does not account for — a matched session is
// already represented by its claim's running/sessionTitle fields, so
// listing it again would duplicate it. It prints only the JSON object —
// no repo/dir context line — so it stays machine-parseable, and like
// Status it never fails.
func StatusJSON(e *Env) (string, int) {
	t := e.StartTrace("status")
	defer t.Summary()
	data := collectConflictData(e)
	orphans := []conflictSession{}
	for i := range data.Sessions {
		if !data.Sessions[i].Matched {
			orphans = append(orphans, data.Sessions[i])
		}
	}
	data.Sessions = orphans
	out, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return "", 1
	}
	return string(out) + "\n", 0
}

func ghCount(e *Env, repo, label string) string {
	return GhQuery(e, "issue", "list",
		"--repo", repo, "--label", label, "--limit", "100",
		"--json", "number", "--jq", "length")
}

func ghCountPair(e *Env, repo, label, other string) string {
	return GhQuery(e, "issue", "list",
		"--repo", repo, "--label", label, "--label", other, "--limit", "100",
		"--json", "number", "--jq", "length")
}

// ghConflictCount totals the ready+evictor pair counts backing the
// fallback "not drainable" segment. A pair whose count cannot be
// parsed — a broken gh, a missing stub fixture — aborts the whole
// segment: a partial or "?"-serving number must not read as a clean 0.
// The pair queries cap at --limit 100 like ghCount's single-label
// counts; the graphql alias path tallies unbounded totalCounts, so for
// repos past 100 the two paths can disagree on the segment.
func ghConflictCount(e *Env, repo string) (int, bool) {
	pairs := [][2]string{
		{e.Labels.Ready, e.Labels.Triage},
		{e.Labels.Ready, e.Labels.NeedsHuman},
		{e.Labels.Ready, e.Labels.Blocked},
	}
	sum := 0
	for _, p := range pairs {
		if p[0] == "" || p[1] == "" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(ghCountPair(e, repo, p[0], p[1])))
		if err != nil {
			return 0, false
		}
		sum += n
	}
	return sum, true
}

// RespondStatus reports the respond service state: the unit file
// presence, then systemd's is-active. Always exits 0, like Status.
func RespondStatus(e *Env) (string, int) {
	respond := instanceRespondServiceName(e)
	if _, err := os.Stat(filepath.Join(e.UnitDir, respond)); err != nil {
		return respondNotInstalledLine + "\n", 0
	}
	state := "unknown"
	if lookPath("systemctl") {
		if s := query("systemctl", "--user", "is-active", respond); s != "" {
			state = s
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "queue respond: service %s\n", state)
	// #726: the shared env file's stamp records the binary that last
	// rendered it; a drifted stamp warns here so the respond unit gets
	// its own heal — factory respond install.
	if line := binaryDriftLine(e, respond, "factory respond install"); line != "" {
		b.WriteString(line + "\n")
	}
	if state == "active" {
		b.WriteString(respondRunningLine + "\n")
	} else {
		b.WriteString(respondNotRunningLine + "\n")
	}
	return b.String(), 0
}
