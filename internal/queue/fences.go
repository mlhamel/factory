package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// fenceNetRe matches the per-session egress fence networks
// docker/session-run.sh mints: factory-fence-<issue>-<stamp>. The stamp
// comes in two shapes — the script's own date +%Y%m%d%H%M%S default
// (14 continuous digits) and the dashed YYYYMMDD-HHMMSS form the
// runner passes through QUEUE_DOCKER_STAMP — and both must parse: a
// fence that slips the regex is skipped silently by the sweep and the
// manual prune, leaking networks until docker's pool runs dry. The
// runner mints one stamp per session and uses it for the network name
// AND the session log (and so the `<log>.fence.pid` proxy pidfile),
// which is what makes the pidfile path derivable from the network
// name. Anything else is not ours to sweep.
var fenceNetRe = regexp.MustCompile(`^factory-fence-(\d+)-(\d{8}-\d{6}|\d{14})$`)

// fenceMinAge is the launch floor: a session's fence predates the
// container attachment by a beat, so a newly created network without
// containers is a session being born, not an orphan. Never prune
// younger than this.
const fenceMinAge = 5 * time.Minute

type fenceNetwork struct {
	name       string
	issue      string
	stamp      string
	created    time.Time
	containers int
	gateway    string
}

// PruneSandboxFences backs `factory sandbox prune`: remove the
// orphaned egress fences (network + CONNECT proxy) sessions left
// behind when they died without running their EXIT trap. With no
// arguments it prunes; any argument is rejected.
func PruneSandboxFences(e *Env, args []string) (string, error) {
	if len(args) > 0 {
		return "", ArgError("sandbox prune", fmt.Sprintf("sandbox prune: unknown argument '%s'", args[0]))
	}
	if !lookPath("docker") {
		return "", DieError{msg: "queue: sandbox: docker not found — fences only exist under QUEUE_SANDBOX=docker|gvisor runs"}
	}
	var b strings.Builder
	if e.Verbose {
		fmt.Fprintf(&b, "queue: fences: pattern %s, age floor %s, pidfile dir %s\n",
			fenceNetRe, fenceMinAge, e.LogDir)
	}
	report := pruneOrphanFences(e)
	if report == "" {
		report = "queue: fences: no orphan egress fences\n"
	}
	return b.String() + report, nil
}

// pruneOrphanFences is the drain-pass housekeeping form: silent when
// docker is missing, no daemon answers, or no fence exists; otherwise
// a report that names every fence kept or removed.
func pruneOrphanFences(e *Env) string {
	if !lookPath("docker") {
		return ""
	}
	raw, err := runOut("docker", "network", "ls", "--format", "{{.Name}}")
	if err != nil {
		return fmt.Sprintf("queue: fences: WARNING docker network ls failed (%s) — skipping the fence sweep\n", withStderr(err))
	}
	var b strings.Builder
	for _, name := range strings.Split(raw, "\n") {
		name = strings.TrimSpace(name)
		if fenceNetRe.MatchString(name) {
			b.WriteString(pruneFenceEntry(e, name))
		}
	}
	return b.String()
}

func pruneFenceEntry(e *Env, name string) string {
	fence, err := inspectFence(name)
	if err != nil {
		return fmt.Sprintf("queue: fences: WARNING could not inspect %s (%s) — skipping\n", name, err)
	}
	if reason := fenceLiveReason(e, fence); reason != "" {
		return fmt.Sprintf("queue: fences: kept %s — %s\n", name, reason)
	}
	return reapFence(e, fence)
}

func inspectFence(name string) (fenceNetwork, error) {
	sub := fenceNetRe.FindStringSubmatch(name)
	if sub == nil {
		return fenceNetwork{}, fmt.Errorf("%s does not name a fence", name)
	}
	raw, err := runOut("docker", "network", "inspect", name)
	if err != nil {
		return fenceNetwork{}, withStderr(err)
	}
	var nets []struct {
		Created    string
		Containers map[string]struct {
			Name string
		}
		IPAM struct {
			Config []struct {
				Gateway string
			}
		}
	}
	if err := json.Unmarshal([]byte(raw), &nets); err != nil || len(nets) == 0 {
		return fenceNetwork{}, fmt.Errorf("docker network inspect %s: cannot parse %q", name, raw)
	}
	var gateway string
	if cfg := nets[0].IPAM.Config; len(cfg) > 0 {
		gateway = cfg[len(cfg)-1].Gateway
	}
	var created time.Time
	if created, err = time.Parse(time.RFC3339, nets[0].Created); err != nil {
		created = time.Now()
	}
	return fenceNetwork{
		name:       name,
		issue:      sub[1],
		stamp:      sub[2],
		created:    created,
		containers: len(nets[0].Containers),
		gateway:    gateway,
	}, nil
}

// fenceLiveReason answers with the empty string only when the fence is
// confidently orphaned; any doubt is a reason to keep it (fail-closed).
func fenceLiveReason(e *Env, f fenceNetwork) string {
	if age := time.Since(f.created); age < fenceMinAge {
		return fmt.Sprintf("created %s ago — inside the %s launch floor", age.Round(time.Second), fenceMinAge)
	}
	if f.containers > 0 {
		return fmt.Sprintf("%d container(s) still attached", f.containers)
	}
	pgrep := e.Pgrep
	if pgrep == "" {
		pgrep = "pgrep"
	}
	if !lookPath(pgrep) {
		return "pgrep not found — cannot probe the launcher, keeping it (fail-closed)"
	}
	// The docker-run launcher session-run.sh spawns carries the
	// container name — it pairs with the fence 1:1 via issue+stamp.
	matched, probeErr := probePgrep(pgrep, "factory-queue-"+f.issue+"-"+f.stamp)
	if probeErr != "" {
		return fmt.Sprintf("launcher pgrep failed (%s) — keeping it (fail-closed)", probeErr)
	}
	if matched {
		return "the docker-run launcher is still alive"
	}
	for _, st := range slotStates(e) {
		if !st.busy {
			continue
		}
		fields := strings.Fields(st.label)
		if len(fields) > 0 && fields[0] == "#"+f.issue {
			return "slot " + strconv.Itoa(st.idx) + " lock is held by issue #" + f.issue
		}
	}
	return ""
}

// reapFence removes an orphaned fence: kill its proxy first (the
// pgrep pattern pins the gateway, which disappears with the network),
// then remove the network, then clear the pidfile. Only runs after
// fenceLiveReason answered empty, and skips the rm — logging why —
// when the proxy's fate did not settle (fail-closed).
func reapFence(e *Env, f fenceNetwork) string {
	proxy, failed := killFenceProxy(e, f)
	if failed {
		return fmt.Sprintf("queue: fences: kept %s — %s\n", f.name, proxy)
	}
	if _, err := runCombined("docker", "network", "rm", f.name); err != nil {
		msg := fmt.Sprintf("queue: fences: kept %s — network rm failed (%s)", f.name, withStderr(err))
		if proxy != "" {
			msg += ", " + proxy
		}
		return msg + "\n"
	}
	line := fmt.Sprintf("queue: fences: removed %s (issue #%s, died %s ago)", f.name, f.issue, fenceAge(f.created))
	if proxy != "" {
		line += ", " + proxy
	}
	return line + "\n"
}

func fenceAge(t time.Time) string {
	return time.Since(t).Round(time.Second).String()
}

// killFenceProxy stops the CONNECT proxy bound to the fence gateway.
// The pidfile session-run.sh writes next to the session log names the
// exact pid, but only after /proc confirms that the process still IS
// an egress proxy bound to this gateway — a recycled pid is left
// alone. The pgrep fallback covers sessions from before the pidfile
// existed and proxies whose pidfile is stale. failed is true — with
// notes naming why — whenever the proxy's fate could not be settled:
// a pgrep probe error, or a proxy that survived signaling. The caller
// must keep the fence then: a network must never be rm-ed while a
// proxy bound to it may still be live.
func killFenceProxy(e *Env, f fenceNetwork) (notes string, failed bool) {
	pgrep := e.Pgrep
	if pgrep == "" {
		pgrep = "pgrep"
	}
	if !lookPath(pgrep) {
		return "", false
	}
	var (
		list    []string
		handled = map[int]bool{}
	)
	pid, err := fencePidFromFile(e, f)
	if err == nil {
		if proxyCmdline(pid, f) {
			handled[pid] = true
			note, alive := signalProxy(pid)
			list = append(list, note)
			if alive {
				return strings.Join(list, ", "), true
			}
		} else {
			list = append(list, fmt.Sprintf("pidfile pid %d is not an egress proxy (PID reuse) — left alone", pid))
		}
	}
	found, probeErr := proxyPids(pgrep, f)
	if probeErr != "" {
		list = append(list, "pgrep probe failed ("+probeErr+") — proxy state unknown, keeping it (fail-closed)")
		return strings.Join(list, ", "), true
	}
	for _, pid := range found {
		if handled[pid] {
			continue
		}
		handled[pid] = true
		note, alive := signalProxy(pid)
		list = append(list, note)
		if alive {
			return strings.Join(list, ", "), true
		}
	}
	if err == nil {
		// best-effort: a leftover pidfile in the log dir is harmless
		os.Remove(fencePidPath(e, f))
	}
	return strings.Join(list, ", "), false
}

func fencePidPath(e *Env, f fenceNetwork) string {
	return filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s.fence.pid", f.issue, f.stamp))
}

func fencePidFromFile(e *Env, f fenceNetwork) (int, error) {
	raw, err := os.ReadFile(fencePidPath(e, f))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("bad pidfile %s", fencePidPath(e, f))
	}
	return pid, nil
}

// proxyCmdline reports whether /proc/<pid>/cmdline still names the
// egress proxy bound to this fence's gateway — the PID-reuse guard.
// The session launches it as `python3 <dir>/egress-proxy.py --bind <gw>
// …`, so the probe is argv-shaped, not argv[0]-shaped.
func proxyCmdline(pid int, f fenceNetwork) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	argv := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	var (
		proxy   bool
		binding bool
	)
	for i, arg := range argv {
		if strings.HasSuffix(arg, "egress-proxy.py") {
			proxy = true
		}
		if arg == "--bind" {
			binding = i+1 < len(argv) && argv[i+1] == f.gateway
		}
	}
	return proxy && binding
}

// proxyPids lists live egress proxies bound to the fence gateway via
// pgrep -f; the pattern includes the gateway, which only this fence's
// proxy carries. A pgrep exit 1 is a clean "no match"; any other
// failure comes back as probeErr, and the caller must fail closed —
// the network must not be rm-ed while a proxy's existence is unknown.
func proxyPids(pgrep string, f fenceNetwork) ([]int, string) {
	out, err := runOut(pgrep, "-f", "egress-proxy\\.py --bind "+regexp.QuoteMeta(f.gateway))
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, ""
		}
		return nil, withStderr(err).Error()
	}
	var pids []int
	for _, line := range strings.Fields(out) {
		if pid, err := strconv.Atoi(line); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids, ""
}

var (
	proxyTermGrace = 5 * time.Second
	proxyKillGrace = 2 * time.Second
)

// signalProxy delivers SIGTERM to a verified proxy pid and waits for
// the exit, mirroring session-run.sh's cleanup: kill before the
// network rm, never rm out from under a live proxy. A proxy that
// outlives the SIGTERM grace is escalated to SIGKILL (safe: the /proc
// probe already confirmed it is ours). alive is only true when even
// the SIGKILL did not take the pid down, and the caller must keep the
// fence then.
func signalProxy(pid int) (note string, alive bool) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Sprintf("proxy pid %d already gone", pid), false
	}
	if err := p.Signal(syscall.SIGTERM); err != nil {
		return fmt.Sprintf("proxy pid %d already gone", pid), false
	}
	if waitGone(pid, proxyTermGrace) {
		return fmt.Sprintf("proxy pid %d sent SIGTERM and exited", pid), false
	}
	if err := p.Signal(syscall.SIGKILL); err != nil {
		return fmt.Sprintf("proxy pid %d already gone", pid), false
	}
	if waitGone(pid, proxyKillGrace) {
		return fmt.Sprintf("proxy pid %d survived SIGTERM and was SIGKILLed", pid), false
	}
	return fmt.Sprintf("proxy pid %d survived SIGTERM and SIGKILL — keeping its fence (fail-closed)", pid), true
}

// waitGone polls /proc/<pid> until the cmdline is gone or empty (a
// reaped-or-unwaited zombie counts as gone), bounded by grace.
func waitGone(pid int, grace time.Duration) bool {
	deadline := time.Now().Add(grace)
	for {
		if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err != nil || len(raw) == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// probePgrep runs `pgrep -f <pattern>` and reports whether it matched.
// matched is only trustworthy when probeErr is empty: pgrep exit 1 is
// "nothing matched", while any other failure (exit 2 syntax error,
// exit 3 fatal, missing binary) is a probe failure the caller must
// fail closed on — a broken probe must never read as "nothing found".
func probePgrep(pgrep, pattern string) (matched bool, probeErr string) {
	_, err := runOut(pgrep, "-f", pattern)
	if err == nil {
		return true, ""
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, ""
	}
	return false, withStderr(err).Error()
}
