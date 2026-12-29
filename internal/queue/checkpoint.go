package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The host half of the checkpoint contract (#1031): the drainer reads
// the slot worktree a claim sidecar names and reports the age and
// branch of the last pushed checkpoint on every live surface — claim
// comment, exit note, status row. A checkpoint is a pushed commit on
// the session topic branch plus a current logbook. No read needs the
// network: a successful push updates the slot's own remote-tracking
// ref, so every probe here is a local git read of the worktree.

// claimSidecarRe matches the claim sidecars (`issue-<n>-<stamp>.claim.json`)
// and only those — the pattern claimStateFileRe enforces for logs.
var claimSidecarRe = regexp.MustCompile(`^issue-(\d+)-(\d{8}-\d{6})\.claim\.json$`)

// checkpointInfo is one slot's checkpoint state: the session branch,
// the pushed tip's committer date and the commits still un-pushed.
// Branch is empty while the slot carries no session branch (unborn,
// detached, or still seeded on the base branch the claim checked out).
type checkpointInfo struct {
	Branch   string
	PushedAt time.Time // the pushed tip's committer date; zero when nothing is pushed
	Unpushed int       // commits on HEAD the pushed tip does not reach; with no tip, commits since the claim's base branch — a first-push failure stays visible
}

// slotCheckpoint reads the session branch and its pushed state out of
// dir's git. ok is false when the slot names no readable git repo
// (dir empty, no .git yet) — every caller then degrades to the plain
// "no checkpoint" phrasing instead of guessing.
func slotCheckpoint(e *Env, dir string) (checkpointInfo, bool) {
	var cp checkpointInfo
	if dir == "" {
		return cp, false
	}
	br, err := runOut("git", "-C", dir, "branch", "--show-current")
	if err != nil {
		return cp, false
	}
	cp.Branch = strings.TrimSpace(br)
	base, alt := slotBase(e, dir)
	if cp.Branch == "" || cp.Branch == base || cp.Branch == alt {
		// Unborn or detached HEAD (empty read), or still seeded on
		// the base branch: no session branch yet, so the pushed-tip
		// probes below are meaningless. Branch resets: the struct's
		// contract and the "branch unknown" renders key off a zero
		// Branch.
		return checkpointInfo{}, true
	}
	cp.PushedAt = slotPushedTipAge(dir, cp.Branch)
	// The count reads against the pushed tip when one exists, else
	// against the claim's base: a first-push failure then still
	// shows its work parked on the branch the base lacks.
	counted := cp.Branch
	if cp.PushedAt.IsZero() {
		counted = base
	}
	if out, err := runOut("git", "-C", dir, "rev-list", "--count",
		"refs/remotes/origin/"+counted+"..HEAD"); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(out)); err == nil && v > 0 {
			cp.Unpushed = v
		}
	}
	return cp, true
}

// slotBase returns the base branch names the seed guard compares the
// session branch against: the operator's pin when DefaultBranch is
// set, else the slot's own origin/HEAD — a local symbolic-ref read
// standing in for EffectiveDefaultBranch, whose ls-remote probe would
// hang a network call on every render path (#1031) — else both
// defaults, master and main. The first name is also the count base
// for a branch with no pushed tip.
func slotBase(e *Env, dir string) (base, alt string) {
	if e.DefaultBranch != "" {
		return e.DefaultBranch, ""
	}
	if out, err := runOut("git", "-C", dir, "symbolic-ref", "--short",
		"refs/remotes/origin/HEAD"); err == nil {
		if name := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); name != "" {
			return name, ""
		}
	}
	return "master", "main"
}

// slotPushedTipAge resolves the slot's remote-tracking tip for branch
// and reads its committer date; zero when the branch was never pushed.
func slotPushedTipAge(dir, branch string) time.Time {
	tip, err := runOut("git", "-C", dir, "rev-parse", "refs/remotes/origin/"+branch)
	if err != nil {
		return time.Time{}
	}
	tip = strings.TrimSpace(tip)
	if tip == "" {
		return time.Time{}
	}
	date, err := runOut("git", "-C", dir, "show", "-s", "--format=%cI", tip)
	if err != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(date))
	if err != nil {
		return time.Time{}
	}
	return t
}

// slotLogbookAt returns the logbook's mtime — the "current logbook"
// half of a checkpoint. Zero when the file does not exist yet.
func slotLogbookAt(dir, n, stamp string) time.Time {
	if dir == "" || n == "" || stamp == "" {
		return time.Time{}
	}
	if st, err := os.Stat(logbookPathFor(dir, n, stamp)); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}

// slotPhase reads the session logbook's phase line — the "phase:
// explore (7/15m)" heading the phase-budget contract (#1032) requires
// sessions to keep current in the {{STATE}} logbook. It returns the
// value as written ("explore (7/15m)") — the host reports what the
// session declared, it never infers a phase. The last non-empty
// phase: line wins, so an appended newer line shadows an older one.
// ok is false when the logbook or a phase line is absent — absence
// is reported, never guessed.
func slotPhase(dir, n, stamp string) (string, bool) {
	if dir == "" || n == "" || stamp == "" {
		return "", false
	}
	data, err := os.ReadFile(logbookPathFor(dir, n, stamp))
	if err != nil {
		return "", false
	}
	value := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "phase:") {
			continue
		}
		if v := strings.TrimSpace(strings.TrimPrefix(line, "phase:")); v != "" {
			value = v
		}
	}
	if value == "" {
		return "", false
	}
	return value, true
}

// phaseTail appends the logbook's phase line to a status tail —
// " · phase: implement (10/20m)" — or " · phase: none in logbook"
// when the session has not named one yet. The named-absence keeps the
// contract's earliest signal visible without grading it unhealthy:
// the phase budget's enforcement lives in the prompt contract, the
// host only observes.
func phaseTail(dir, n, stamp string) string {
	if v, ok := slotPhase(dir, n, stamp); ok {
		return " · phase: " + v
	}
	return " · phase: none in logbook"
}

// claimedAtFromStamp parses a session stamp into the moment the claim
// was taken (session stamps are local wall-clock, same as
// sessionRuntimeSegment's parse). ok is false for an unknown stamp.
func claimedAtFromStamp(stamp string) (time.Time, bool) {
	if !stampPattern.MatchString(stamp) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102-150405", stamp, stampZone)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// checkpointUnpushedSegment composes the nothing-pushed tail shared by
// every surface: the un-pushed window against the grace budget, with
// the un-pushed commit count as the push-failed picture (committed
// work the tip does not reach, named instead of silent), and "unhealthy"
// once past the grace (#1031's criterion 3 — visibly sick before the
// timeout ever fires).
func checkpointUnpushedSegment(age time.Duration, unpushed, grace int) string {
	seg := fmt.Sprintf("checkpoint none — %s", estimateAgo(age))
	if unpushed > 0 {
		seg += fmt.Sprintf(", %d unpushed", unpushed)
	}
	seg += fmt.Sprintf(" (grace %dm)", grace)
	if age > time.Duration(grace)*time.Minute {
		seg += " — past grace, unhealthy"
	}
	return seg
}

// checkpointSegment renders a claim comment's checkpoint tail —
// appended to the Live progress section.
func checkpointSegment(e *Env, cp checkpointInfo, claimedAt, now time.Time) string {
	grace := e.GetCheckpointGrace()
	switch {
	case cp.Branch == "":
		age := now.Sub(claimedAt)
		return fmt.Sprintf("checkpoint none — branch unknown, %s since claim (grace %dm)",
			estimateAgo(age), grace) + fmtPastGrace(age, grace)
	case cp.PushedAt.IsZero():
		return checkpointUnpushedSegment(now.Sub(claimedAt), cp.Unpushed, grace)
	default:
		age := now.Sub(cp.PushedAt)
		seg := fmt.Sprintf("checkpoint %s ago · %s", estimateAgo(age), cp.Branch)
		if cp.Unpushed > 0 {
			seg += fmt.Sprintf(", %d unpushed", cp.Unpushed)
		}
		return seg + fmtPastGrace(age, grace)
	}
}

// fmtPastGrace renders the unhealthy suffix when an age is past the
// grace budget; empty when the age is within it.
func fmtPastGrace(age time.Duration, grace int) string {
	if age > time.Duration(grace)*time.Minute {
		return " — past grace, unhealthy"
	}
	return ""
}

// checkpointExitNoteLine renders the exit note's checkpoint line (the
// tail after "- checkpoint: "): the pushed tip's branch and age, or
// the un-pushed window against the grace budget — the named state a
// timed-out or killed session left behind (#1031's criterion 1).
func checkpointExitNoteLine(e *Env, cp checkpointInfo, claimedAt, now time.Time) string {
	grace := e.GetCheckpointGrace()
	switch {
	case cp.Branch == "":
		age := now.Sub(claimedAt)
		return fmt.Sprintf("none — branch unknown, %s since claim (grace %dm)",
			estimateAgo(age), grace) + fmtPastGrace(age, grace)
	case cp.PushedAt.IsZero():
		return fmt.Sprintf("nothing pushed — %s since claim (grace %dm)",
			estimateAgo(now.Sub(claimedAt)), grace) + fmtPastGrace(now.Sub(claimedAt), grace)
	default:
		age := now.Sub(cp.PushedAt)
		line := fmt.Sprintf("%s — origin tip %s ago", cp.Branch, estimateAgo(age))
		if cp.Unpushed > 0 {
			line += fmt.Sprintf(", %d unpushed", cp.Unpushed)
		}
		return line + fmtPastGrace(age, grace)
	}
}

// checkpointCompactSegment renders the status row's checkpoint tail:
// age first — the row is an age-first glance — with the branch named
// right behind it (#1031's criterion 2), and the un-pushed window with
// its grace when nothing was pushed yet. Empty when the slot read is
// unavailable.
func checkpointCompactSegment(e *Env, cp checkpointInfo, claimedAt, now time.Time) string {
	grace := e.GetCheckpointGrace()
	switch {
	case cp.Branch == "":
		return fmt.Sprintf("checkpoint none — branch unknown, %s (grace %dm)",
			estimateAgo(now.Sub(claimedAt)), grace) + fmtPastGrace(now.Sub(claimedAt), grace)
	case cp.PushedAt.IsZero():
		return checkpointUnpushedSegment(now.Sub(claimedAt), cp.Unpushed, grace)
	default:
		return fmt.Sprintf("checkpoint %s · %s", estimateAgo(now.Sub(cp.PushedAt)), cp.Branch) +
			fmtPastGrace(now.Sub(cp.PushedAt), grace)
	}
}

// workingCheckpointTail renders the status row's checkpoint tail for
// one working issue: the freshest captured claim sidecar names the
// slot worktree to observe, its stamp clocks the grace. Empty when
// the issue carries no live sidecar or the slot read is unavailable
// — the row stays exactly as before, never a broken line for it.
func workingCheckpointTail(e *Env, n string, now time.Time) string {
	st, stamp, ok := newestCapturedClaim(e, n)
	if !ok {
		return ""
	}
	cp, ok := slotCheckpoint(e, st.Dir)
	if !ok {
		return ""
	}
	claimedAt, ok := claimedAtFromStamp(stamp)
	if !ok {
		return ""
	}
	return checkpointCompactSegment(e, cp, claimedAt, now) + phaseTail(st.Dir, n, stamp)
}

// newestCapturedClaim loads the freshest captured claim sidecar for an
// issue (newest stamp wins; done or uncaptured sidecars lose) — the
// status row's pointer to the slot worktree to observe.
func newestCapturedClaim(e *Env, n string) (claimState, string, bool) {
	if e.LogDir == "" {
		return claimState{}, "", false
	}
	matches, _ := filepath.Glob(filepath.Join(e.LogDir, "issue-"+n+"-*.claim.json"))
	sort.Strings(matches)
	for i := len(matches) - 1; i >= 0; i-- {
		base := filepath.Base(matches[i])
		m := claimSidecarRe.FindStringSubmatch(base)
		if m == nil {
			continue
		}
		if st, ok := loadClaimState(matches[i]); ok && !st.Done && st.Dir != "" {
			return st, m[2], true
		}
	}
	return claimState{}, "", false
}
