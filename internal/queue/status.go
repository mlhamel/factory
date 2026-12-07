package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var statusNow = time.Now

func Status(e *Env) (string, int) {
	t := e.startTrace("status")
	defer t.summary()
	step := time.Now()
	timer := instanceTimerName(e)
	service := instanceServiceName(e)
	legacy := false
	timerPath := filepath.Join(e.UnitDir, timer)
	if _, err := os.Stat(timerPath); err != nil {
		t.disk("stat " + timerPath + " (missing)")
		legacyPath := filepath.Join(e.UnitDir, legacyTimerName)
		if _, lerr := os.Stat(legacyPath); lerr != nil {
			t.disk("stat " + legacyPath + " (missing)")
			t.done("units", step)
			return notInstalledLine + "\n", 0
		}
		t.disk("stat " + legacyPath)
		legacy = true
		timer = legacyTimerName
		service = legacyServiceName
	} else {
		t.disk("stat " + timerPath)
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
	t.done("units", step)
	var b strings.Builder
	fmt.Fprintf(&b, "queue: timer %s, last run %s\n", timerState, result)
	if e.Verbose {
		step = time.Now()
		statusVerbose(&b, e, timer, service, t)
		t.done("detail", step)
	}
	if line := passProgressLine(e, timerState); line != "" {
		b.WriteString(line + "\n")
	}
	running, notRunning := runningLine, notRunningLine
	if legacy {
		running, notRunning = legacyRunningLine, legacyNotRunningLine
	}
	step = time.Now()
	countsLine(&b, e)
	t.done("counts", step)
	step = time.Now()
	workingTaskLines(&b, e)
	t.done("tasks", step)
	step = time.Now()
	writePrLines(&b, e)
	t.done("prs", step)
	if timerState == "active" {
		b.WriteString(running + "\n")
	} else {
		b.WriteString(notRunning + "\n")
	}
	return b.String(), 0
}

func statusVerbose(b *strings.Builder, e *Env, timer, service string, t *vtrace) {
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
		t.disk(fmt.Sprintf("%d %s in %s", n, unit, e.LogDir))
	}
}

func countsLine(b *strings.Builder, e *Env) {
	if !executable(e.TokenBin) || !lookPath("gh") {
		return
	}
	repo, _ := RepoSlug(e)
	if repo == "" {
		return
	}
	ready := ghCount(e, repo, e.Labels.Ready)
	working := ghCount(e, repo, e.Labels.Working)
	blocked := ghCount(e, repo, e.Labels.NeedsHuman)
	fmt.Fprintf(b, "queue: %s ready, %s working, %s blocked\n",
		orEmpty(ready, "?"), orEmpty(working, "?"), orEmpty(blocked, "?"))
}

func passProgressLine(e *Env, timerState string) string {
	now := statusNow()
	var segs []string
	switch {
	case timerState == "active":
		if t, ok := nextPassAt(e, now); ok {
			segs = append(segs, fmt.Sprintf("next pass at %s (%s)", passClock(now, t), durationText(now, t)))
		}
	case timerState != "unknown":
		segs = append(segs, "no next pass (timer inactive)")
	}
	if seg := passStateSeg(e); seg != "" {
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return ""
	}
	return "queue: " + strings.Join(segs, "; ")
}

func passStateSeg(e *Env) string {
	busy := busySlots(e)
	newest := ""
	if f := newestSessionLog(e); f != "" {
		newest = sessionClock(f)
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

func busySlots(e *Env) int {
	busy := 0
	for i := 0; i < e.effectiveMaxParallel(); i++ {
		f, err := os.OpenFile(e.slotLockPath(i), os.O_RDONLY, 0)
		if err != nil {
			continue
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			busy++
		}
		f.Close()
	}
	e.trace.disk(fmt.Sprintf("%d slot locks probed in %s", e.effectiveMaxParallel(), filepath.Dir(e.slotLockPath(0))))
	return busy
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

func writePrLines(b *strings.Builder, e *Env) {
	if !executable(e.TokenBin) || !lookPath("gh") || e.BotUser == "" {
		return
	}
	repo, _ := RepoSlug(e)
	if repo == "" {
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
		b.WriteString(prStatusLine(e, repo, n) + "\n")
	}
}

// workingTaskLines writes one progress line per agent-working issue:
// "queue: #N — <estimate>" — the completion percentage when the issue
// body carries acceptance checkboxes, the session runtime when it
// does not, n/a otherwise. Same gh gating as the counts: no helper or
// repo, no lines.
func workingTaskLines(b *strings.Builder, e *Env) {
	if !executable(e.TokenBin) || !lookPath("gh") {
		return
	}
	repo, _ := RepoSlug(e)
	if repo == "" {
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
		fmt.Fprintf(b, "queue: #%s — %s\n", line, progressSegment(e, repo, line, "working"))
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
	if err != nil {
		return "?"
	}
	wm := reviewWatermark(e.ReviewStateFile, strconv.Itoa(n))
	if pending := reviewPendingRows(reviewFilterHuman(input, e.BotUser), wm); pending != "" {
		k := strings.Count(strings.TrimRight(pending, "\n"), "\n") + 1
		if k == 1 {
			return "1 new human comment, handled at the next pass"
		}
		return fmt.Sprintf("%d new human comments, handled at the next pass", k)
	}
	if clock := lastReviewClock(e, strconv.Itoa(n)); clock != "" {
		return "caught up (last review session " + clock + ")"
	}
	return "caught up"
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

func ghCount(e *Env, repo, label string) string {
	return GhQuery(e, "issue", "list",
		"--repo", repo, "--label", label, "--limit", "100",
		"--json", "number", "--jq", "length")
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
	if state == "active" {
		b.WriteString(respondRunningLine + "\n")
	} else {
		b.WriteString(respondNotRunningLine + "\n")
	}
	return b.String(), 0
}
