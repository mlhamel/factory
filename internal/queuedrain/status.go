package queuedrain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func Status(e *Env) (string, int) {
	if _, err := os.Stat(filepath.Join(e.UnitDir, timerName)); err != nil {
		return notInstalledLine + "\n", 0
	}
	timerState := "unknown"
	result := "unknown"
	if lookPath("systemctl") {
		if s := query("systemctl", "--user", "is-active", timerName); s != "" {
			timerState = s
		}
		if r := query("systemctl", "--user", "show", serviceName, "-p", "Result", "--value"); r != "" {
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
			ready := ghCount(e, repo, "agent-ready")
			working := ghCount(e, repo, "agent-working")
			blocked := ghCount(e, repo, "needs-human")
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
