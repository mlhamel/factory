package triage

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
)

var cronRe = regexp.MustCompile(`cron:\s*['"]([^'"]+)['"]`)

func triageScheduleLine(e *queue.Env) string {
	raw, err := os.ReadFile(filepath.Join(e.RepoDir, callerPath))
	if err != nil {
		return theme.Blocked(e.HUD,
			"triage-dry: schedule unknown — "+callerPath+" is not readable in this checkout") + "\n"
	}
	m := cronRe.FindSubmatch(raw)
	if m == nil {
		return theme.Blocked(e.HUD, "triage-dry: schedule unknown — no cron entry in "+callerPath) + "\n"
	}
	spec := string(m[1])
	fields := strings.Fields(spec)
	if len(fields) == 5 && fields[2] == "*" && fields[3] == "*" && fields[4] != "*" {
		min, minErr := strconv.Atoi(fields[0])
		hour, hourErr := strconv.Atoi(fields[1])
		weekday, weekdayErr := strconv.Atoi(fields[4])
		if minErr == nil && hourErr == nil && weekdayErr == nil &&
			min >= 0 && hour >= 0 && weekday >= 0 && min < 60 && hour < 24 && weekday < 8 {
			next := nextWeeklyCron(time.Now().UTC(), min, hour, weekday)
			return theme.Dim(e.HUD, fmt.Sprintf("triage-dry: schedule cron %q — next %s UTC",
				spec, next.Format("Mon 2006-01-02 15:04"))) + "\n"
		}
	}
	return theme.Blocked(e.HUD,
		fmt.Sprintf("triage-dry: schedule unknown — cron %q is not a single weekly time (m h * * d)", spec)) + "\n"
}

func nextWeeklyCron(now time.Time, min, hour, weekday int) time.Time {
	cand := time.Date(now.Year(), now.Month(), now.Day(), hour, min, 0, 0, time.UTC)
	shift := (weekday%7 - int(cand.Weekday()) + 7) % 7
	cand = cand.AddDate(0, 0, shift)
	if !cand.After(now) {
		cand = cand.AddDate(0, 0, 7)
	}
	return cand
}
