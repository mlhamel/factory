package queue

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// jqCheckboxes returns the pair [checked, total] for the acceptance
// checkboxes of an issue body: "- [x]"/"- [X]" count as checked,
// "- [ ]" joins the total. Both counts are numbers on either side of
// the jq call — gh and the test stubs print numbers identically, so
// the parse never fights output quoting.
const jqCheckboxes = `([.body | scan("- \\[[xX]\\]")] | length) as $c` +
	` | ([.body | scan("- \\[[xX ]\\]")] | length) as $t` +
	` | [$c, $t]`

// jqClosesIssue derives the closing issue number from a PR body
// ("Closes #N", case-insensitive; also Fixes/Resolves), 0 when the
// body carries none — a jq number, same quoting guarantee as above.
const jqClosesIssue = `[.body | ascii_downcase | scan("(?:closes|fixes|resolves) #([0-9]+)") | .[0] | tonumber] | first // 0`

// localCheckbox regexes mirror jqCheckboxes on a body already in hand:
// "- [x]"/"- [X]" count as checked, "- [ ]" joins the total.
var (
	reCheckboxChecked = regexp.MustCompile(`- \[[xX]\]`)
	reCheckboxTotal   = regexp.MustCompile(`- \[[xX ]\]`)
)

// checkboxCounts reads the acceptance checkboxes out of an issue body
// without a gh call (the list fetch carries bodies); ok is false when
// the body carries no checklist at all.
func checkboxCounts(body string) (checked, total int, ok bool) {
	checked = len(reCheckboxChecked.FindAllString(body, -1))
	total = len(reCheckboxTotal.FindAllString(body, -1))
	if total <= 0 || checked < 0 || total < checked {
		return 0, 0, false
	}
	return checked, total, true
}

// issueCompletion reads one issue body (one gh call) and reports the
// checked and total acceptance checkboxes; ok is false when the body
// carries no checklist at all or gh returns nothing usable.
func issueCompletion(e *Env, repo, n string) (checked, total int, ok bool) {
	out := strings.TrimSpace(GhQuery(e, "issue", "view", n, "--repo", repo,
		"--json", "body", "--jq", jqCheckboxes))
	if len(out) < 2 || out[0] != '[' || out[len(out)-1] != ']' {
		return 0, 0, false
	}
	parts := strings.SplitN(out[1:len(out)-1], ",", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	checked, cerr := strconv.Atoi(strings.TrimSpace(parts[0]))
	total, terr := strconv.Atoi(strings.TrimSpace(parts[1]))
	if cerr != nil || terr != nil || total <= 0 || checked < 0 || total < checked {
		return 0, 0, false
	}
	return checked, total, true
}

// progressSegment renders the completion estimate for one issue:
// "60% (3/5 criteria)" from the acceptance checkboxes the agent
// session flips in the issue body as it implements and verifies; a
// live claim without a checklist falls back to the session runtime
// ("session for 34 min", measured from the log's start stamp);
// anything else is "n/a" so a line without a signal still names
// itself instead of going silent.
func progressSegment(e *Env, repo, n, role string) string {
	checked, total, ok := issueCompletion(e, repo, n)
	return progressText(e, n, role, checked, total, ok)
}

// progressText renders the completion segment from checkbox counts
// already in hand, sharing the fallback ladder with the gh-backed
// progressSegment. While the claim is working, a live sidecar estimate
// (the agent-overwritten .estimate.json beside the newest session log)
// prefixes the segment and carries the labeled live signal — the
// checkbox counts stay visible alongside as the verified signal; with
// no usable checklist the estimate stands alone; without an estimate
// the ladder is exactly as before (checkboxes, session runtime, n/a).
func progressText(e *Env, n, role string, checked, total int, ok bool) string {
	now := statusNow()
	verified := ""
	if ok {
		verified = fmt.Sprintf("%d%% (%d/%d criteria)", checked*100/total, checked, total)
	}
	if role == "working" {
		if logFile := newestLogInDir(e, n); logFile != "" {
			if est, _, live := readEstimate(logFile, now); live {
				seg := estimateSegment(est)
				if verified != "" {
					return seg + " · " + verified
				}
				return seg
			}
		}
	}
	if verified != "" {
		return verified
	}
	if role == "working" {
		if seg := sessionRuntimeSegment(e, n, now); seg != "" {
			return seg
		}
	}
	return "n/a"
}

// stampZone is where session log stamps live: run.go writes them from
// time.Now() in local wall-clock time, so the reader parses with the
// same location instead of time.Parse's implicit UTC. Swappable in
// tests to simulate a non-UTC local zone.
var stampZone = time.Local

// sessionRuntimeSegment measures how long the claim's newest session
// has been running, from its log file name's start stamp. Empty when
// the claim carries no session log.
func sessionRuntimeSegment(e *Env, n string, now time.Time) string {
	logFile := newestLogInDir(e, n)
	if logFile == "" {
		return ""
	}
	stamp := logStamp(logFile)
	if !stampPattern.MatchString(stamp) {
		return ""
	}
	start, err := time.ParseInLocation("20060102-150405", stamp, stampZone)
	if err != nil {
		return ""
	}
	mins := int(now.Sub(start).Minutes())
	if mins < 0 {
		mins = 0
	}
	return fmt.Sprintf("session for %d min", mins)
}

// linkedIssueProgress maps an open PR to the issue it closes ("Closes
// #N" in the PR body) and renders that issue's progress segment,
// empty when the PR carries no closing issue.
func linkedIssueProgress(e *Env, repo string, pr int) string {
	out := strings.TrimSpace(GhQuery(e, "pr", "view", strconv.Itoa(pr), "--repo", repo,
		"--json", "body", "--jq", jqClosesIssue))
	n, err := strconv.Atoi(out)
	if err != nil || n <= 0 {
		return ""
	}
	return progressSegment(e, repo, strconv.Itoa(n), "")
}
