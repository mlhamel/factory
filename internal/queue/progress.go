package queue

import (
	"fmt"
	"math"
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

// estimateCalibratedSegment renders the estimator core's calibrated
// output for the three progress surfaces (status rows here, claim
// comments in claimcomment.go, the `show --watch` header in logs.go
// and the live frame in live.go): "~55–75% · ETA 8–18 min · confidence
// medium". Every number comes from the model's own fields — when the
// read carried no comparable history the ETA segment says so rather
// than inventing a range, and an interval the model collapsed to one
// point renders as the single "~N%" it is. The core's unknown
// degradation (ok=false) never reaches this renderer: every surface
// falls back through its own ladder instead, so thin signal never
// becomes a precise-looking number.
func estimateCalibratedSegment(est stepEstimate) string {
	seg := estimateRangeSegment(est)
	if est.EtaLow <= 0 {
		seg += " · ETA — (no comparable history)"
	} else {
		seg += " · ETA " + estimateEtaRange(est.EtaLow, est.EtaHigh)
	}
	return seg + " · confidence " + est.Confidence
}

// estimateRangeSegment is the calibrated interval rendered as
// "~55–75%"; a collapsed interval drops the dash.
func estimateRangeSegment(est stepEstimate) string {
	if est.Low == est.High {
		return fmt.Sprintf("~%d%%", est.Low)
	}
	return fmt.Sprintf("~%d–%d%%", est.Low, est.High)
}

// estimateEtaRange formats the model's ETA window (seconds) as whole
// minutes — the low end floors, the high end ceils, so rounding never
// promises less than the model did — switching to hours once the
// window tops out past 90 minutes.
func estimateEtaRange(lowS, highS float64) string {
	if highS < 90*60 {
		return fmt.Sprintf("%d–%d min",
			int(math.Floor(lowS/60)),
			int(math.Ceil(highS/60)))
	}
	return fmt.Sprintf("%d–%d h",
		int(math.Ceil(lowS/3600)),
		int(math.Ceil(highS/3600)))
}

// estimateCalibratedTailSegment composes the calibrated triplet with
// the estimate's own raw freshness context — the working step and how
// stale the read is — for the surfaces that splice a sentence rather
// than a compact segment (claim comments, the tailing header).
func estimateCalibratedTailSegment(est stepEstimate, at, now time.Time) string {
	seg := estimateCalibratedSegment(est)
	if est.Step != "" {
		seg += " · " + est.Step
	}
	if !at.IsZero() {
		seg += " · updated " + estimateAgo(now.Sub(at)) + " ago"
	}
	return seg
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
// progressSegment. While the claim is working, a live estimate derived
// from the session log's todowrite milestones prefixes the segment in
// its calibrated form — "~55–75% · ETA 8–18 min · confidence medium";
// the ETA segment says when the core had no comparable-history basis —
// and the checkbox counts stay visible alongside as the verified
// signal; with no usable checklist the estimate stands alone; without
// an estimate the ladder is exactly as before (checkboxes, session
// runtime, n/a).
func progressText(e *Env, n, role string, checked, total int, ok bool) string {
	now := statusNow()
	verified := ""
	if ok {
		verified = fmt.Sprintf("%d%% (%d/%d criteria)", checked*100/total, checked, total)
	}
	if role == "working" {
		if logFile := newestLogInDir(e, n); logFile != "" {
			if est, _, live := readEstimate(logFile, now); live {
				seg := estimateCalibratedSegment(est)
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
