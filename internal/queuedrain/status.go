package queuedrain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func Status(e *Env) (string, int) {
	timer := instanceTimerName(e)
	if _, err := os.Stat(filepath.Join(e.UnitDir, timer)); err != nil {
		return notInstalledLine + "\n", 0
	}
	timerState := "unknown"
	result := "unknown"
	if lookPath("systemctl") {
		if s := query("systemctl", "--user", "is-active", timer); s != "" {
			timerState = s
		}
		if r := query("systemctl", "--user", "show", instanceServiceName(e), "-p", "Result", "--value"); r != "" {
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
	if timerState == "active" {
		b.WriteString(runningLine + "\n")
	} else {
		b.WriteString(notRunningLine + "\n")
	}
	return b.String(), 0
}

func ghCount(e *Env, repo, label string) string {
	return ghQuery(e, "issue", "list",
		"--repo", repo, "--label", label, "--limit", "100",
		"--json", "number", "--jq", "length")
}

// WatchStatus reports the review watcher service state: the unit file
// presence, then systemd's is-active. Always exits 0, like Status.
func WatchStatus(e *Env) (string, int) {
	watch := instanceWatchServiceName(e)
	if _, err := os.Stat(filepath.Join(e.UnitDir, watch)); err != nil {
		return watchNotInstalledLine + "\n", 0
	}
	state := "unknown"
	if lookPath("systemctl") {
		if s := query("systemctl", "--user", "is-active", watch); s != "" {
			state = s
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "review watcher: service %s\n", state)
	if state == "active" {
		b.WriteString(watchRunningLine + "\n")
	} else {
		b.WriteString(watchNotRunningLine + "\n")
	}
	return b.String(), 0
}
