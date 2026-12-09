package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const estimateQuietWindow = 15 * time.Minute

type stepEstimate struct {
	Percent   int    `json:"percent"`
	Step      string `json:"step"`
	UpdatedAt string `json:"updated_at"`
}

func estimatePathFor(e *Env, issue, stamp string) string {
	name := estimateFile("issue-" + issue + "-" + stamp + ".log")
	if e.LogDir == "" {
		return name
	}
	return filepath.Join(e.LogDir, name)
}

func estimateFile(logFile string) string {
	return strings.TrimSuffix(logFile, ".log") + ".estimate.json"
}

func loadEstimate(path string) (est stepEstimate, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return stepEstimate{}, false
	}
	if json.Unmarshal(raw, &est) != nil || est.Percent < 0 || est.Percent > 100 {
		return stepEstimate{}, false
	}
	return est, true
}

func readEstimate(logFile string, now time.Time) (est stepEstimate, at time.Time, ok bool) {
	sidecar := estimateFile(logFile)
	est, ok = loadEstimate(sidecar)
	if !ok {
		return stepEstimate{}, time.Time{}, false
	}
	info, err := os.Stat(logFile)
	if err != nil || now.Sub(info.ModTime()) > estimateQuietWindow {
		return stepEstimate{}, time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, est.UpdatedAt); err == nil {
		at = t
	} else if sinfo, err := os.Stat(sidecar); err == nil {
		at = sinfo.ModTime()
	}
	return est, at, true
}

func estimateSegment(est stepEstimate) string {
	return fmt.Sprintf("~%d%% (estimate)", est.Percent)
}

func estimateAgo(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

func estimateTailSegment(logFile string, now time.Time) string {
	est, at, ok := readEstimate(logFile, now)
	if !ok {
		return ""
	}
	seg := estimateSegment(est)
	if est.Step != "" {
		seg += " · " + est.Step
	}
	if !at.IsZero() {
		seg += " · updated " + estimateAgo(now.Sub(at)) + " ago"
	}
	return seg
}
