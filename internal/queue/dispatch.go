package queue

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Dispatch is the light pre-check the queue timer runs every tick:
// warm pickup (Option A, director decision 01M9E5ET4RNGNJD7N2A66RGQ6R).
// Instead of starting a full drain pass on every 5-minute tick, the
// oneshot unit runs this pre-check and only hands the real pass to
// systemd when there is work to drain AND a slot to drain it on:
//
//   - an agent-ready issue exists — firstReadyIssue, the same graphql
//     probe the claim phase uses;
//   - a drain slot is free — busySlots, the same flock probe status
//     reports from.
//
// When either is missing the tick has nothing to do: quiet exit 0, no
// unit, no output. When the pre-check itself fails — gh broken, repo
// unknown — the error surfaces and fails the oneshot unit: a
// dispatcher that cannot tell whether there is work reports sick
// instead of hiding it. When both checks pass the pass is launched as
// a transient systemd unit running `queue run` — the code path the
// timer used before warm pickup, unchanged — so dispatch adds launch
// policy only, never drain semantics. The transient pass inherits the
// dispatcher process environment (the installed instance env file is
// read by the timer unit, so the vars must be forwarded explicitly to
// a transient unit) via one --setenv per var — the name only:
// systemd-run (≥211) reads each value from this process's
// environment when the form --setenv=KEY omits "=VALUE", so secret
// values (QUEUE_GH_APP_TOKEN, tokens) never land in the launcher's
// argv, where they would be readable from /proc/<pid>/cmdline.
func Dispatch(e *Env) (string, error) {
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
	}
	free := e.effectiveMaxParallel() - busySlots(e)
	if free <= 0 {
		return "", nil
	}
	issue, err := firstReadyIssue(e, repo)
	if err != nil {
		return "", err
	}
	if issue == "" {
		return "", nil
	}
	return launchTransientPass(e, issue)
}

// systemdInternalEnv names the variables systemd injects into the
// dispatcher oneshot itself: forwarding them would hand the transient
// pass the parent unit's invocation/journal identity, so they are
// dropped instead of passed through like the rest of the environment.
var systemdInternalEnv = map[string]bool{
	"INVOCATION_ID":         true,
	"JOURNAL_STREAM":        true,
	"SYSTEMD_EXEC_PID":      true,
	"MONITOR_UNIT":          true,
	"MONITOR_INVOCATION_ID": true,
	"NOTIFY_SOCKET":         true,
}

// launchTransientPass hands one full drain pass to systemd as a
// transient user unit: `systemd-run --user --transient` running the
// installed `queue run` verb. The unit name stays auto (run-*) — a
// fixed name would collide with a still-running transient pass fired
// by a previous tick; the --description carries the dispatch context
// into the journal instead. --same-dir pins the unit's working
// directory to the dispatcher's (the oneshot unit's WorkingDirectory,
// the factory root from the template). A held drain lock or a slot
// taken between the pre-check and the launch is harmless: the pass
// starts, sees no free work, and exits quietly — the flock probes are
// advisory here by construction, exactly as a human firing
// `queue run` by hand is.
func launchTransientPass(e *Env, issue string) (string, error) {
	if !lookPath("systemd-run") {
		return "", DieError{msg: "systemd-run not found — warm pickup needs it to launch the drain pass"}
	}
	self, err := os.Executable()
	if err != nil {
		return "", DieError{msg: err.Error()}
	}
	description := fmt.Sprintf("factory queue drain pass — dispatched (ready issue #%s)", issue)
	args := []string{"--user", "--transient", "--same-dir", "--description=" + description}
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || systemdInternalEnv[key] {
			continue
		}
		args = append(args, "--setenv="+key)
	}
	args = append(args, self, "queue", "run")
	out, err := exec.Command("systemd-run", args...).CombinedOutput()
	if err != nil {
		return "", DieError{msg: fmt.Sprintf("systemd-run failed: %v\n%s", err, strings.TrimSpace(string(out)))}
	}
	return fmt.Sprintf("queue: dispatched a drain pass as a transient unit (ready issue #%s)\n%s", issue, strings.TrimRight(string(out), "\n")), nil
}
