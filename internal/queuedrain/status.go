package queuedrain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func Status(e *Env) (string, int) {
	timer := instanceTimerName(e)
	service := instanceServiceName(e)
	legacy := false
	if _, err := os.Stat(filepath.Join(e.UnitDir, timer)); err != nil {
		if _, lerr := os.Stat(filepath.Join(e.UnitDir, legacyTimerName)); lerr != nil {
			return notInstalledLine + "\n", 0
		}
		legacy = true
		timer = legacyTimerName
		service = legacyServiceName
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
	var b strings.Builder
	fmt.Fprintf(&b, "queue drainer: timer %s, last run %s\n", timerState, result)
	if executable(e.TokenBin) && lookPath("gh") {
		repo, _ := repoSlug(e)
		if repo != "" {
			ready := ghCount(e, repo, e.Labels.Ready)
			working := ghCount(e, repo, e.Labels.Working)
			blocked := ghCount(e, repo, e.Labels.NeedsHuman)
			fmt.Fprintf(&b, "queue drainer: %s ready, %s working, %s blocked\n",
				orEmpty(ready, "?"), orEmpty(working, "?"), orEmpty(blocked, "?"))
		}
	}
	running, notRunning := runningLine, notRunningLine
	if legacy {
		running, notRunning = legacyRunningLine, legacyNotRunningLine
	}
	if timerState == "active" {
		b.WriteString(running + "\n")
	} else {
		b.WriteString(notRunning + "\n")
	}
	return b.String(), 0
}

func ghCount(e *Env, repo, label string) string {
	return ghQuery(e, "issue", "list",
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
	fmt.Fprintf(&b, "queue-drain respond: service %s\n", state)
	if state == "active" {
		b.WriteString(respondRunningLine + "\n")
	} else {
		b.WriteString(respondNotRunningLine + "\n")
	}
	return b.String(), 0
}
