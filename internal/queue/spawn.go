package queue

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// passUnitPrefix namespaces the transient pass units `queue spawn`
// dispatches (issue #636): each timer tick and `queue run` never
// share a unit — the drainer's per-repo lock makes overlapping passes
// safe, so they run side by side under their own names.
func passUnitPrefix(slug string) string {
	return fmt.Sprintf("opencode-queue-pass-%s-", slug)
}

// passUnitName stamps one transient unit name: the unix millisecond
// keeps simultaneous spawns from colliding while the slug keeps every
// unit inside its repo's namespace — the glob `queue uninstall` stops
// and `queue status` probes.
func passUnitName(slug string) string {
	return fmt.Sprintf("%s%d.service", passUnitPrefix(slug), time.Now().UnixMilli())
}

// Spawn dispatches one drain pass as a systemd transient unit and
// returns immediately: the `opencode-queue@.service` oneshot is a
// dispatcher, so overlapping timer ticks each start their own pass
// (`systemd-run` returns before the pass finishes). The transient
// inherits the dispatcher's environment — the EnvironmentFile the
// install rendered — and re-states it as a property so the pass is
// self-sufficient whatever context systemd starts it from.
func Spawn(e *Env) (string, error) {
	if !lookPath("systemd-run") {
		return "", Die("systemd-run not found — the pass dispatcher cannot launch pass units; check the systemd user session")
	}
	slug := e.Slug
	if slug == "" {
		if repo, ok := RepoSlug(e); ok {
			slug = StateSlug(repo)
		}
	}
	if slug == "" {
		return "", Die("cannot determine the queue instance — set QUEUE_REPO=owner/repo or run inside the repo")
	}
	self, err := selfBinary()
	if err != nil {
		return "", err
	}
	unit := passUnitName(slug)
	envFile := "-" + filepath.Join(e.UnitDir, instanceEnvName(e))
	cmd := exec.Command("systemd-run", "--user",
		"--unit="+unit,
		"--same-dir",
		"--collect",
		"--property=EnvironmentFile="+envFile,
		self, "queue", "run")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("systemd-run failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return fmt.Sprintf("queue: pass dispatched to %s — follow it: journalctl --user -u %s -f\n", unit, unit), nil
}

// activePassUnits lists the pass transients of this repo's queue that
// systemd still runs — the status evidence that overlapping passes
// are in flight (issue #636). Every line's first word is a unit name.
func activePassUnits(e *Env) ([]string, error) {
	out, err := exec.Command("systemctl", "--user", "list-units", "--type=service", "--no-legend", "--plain", passUnitPrefix(e.Slug)+"*.service").Output()
	if err != nil {
		return nil, err
	}
	var units []string
	for _, line := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(line)
		if i := strings.IndexAny(name, " \t"); i >= 0 {
			name = name[:i]
		}
		if name == "" || !strings.HasPrefix(name, passUnitPrefix(e.Slug)) || !strings.HasSuffix(name, ".service") {
			continue
		}
		units = append(units, name)
	}
	return units, nil
}
