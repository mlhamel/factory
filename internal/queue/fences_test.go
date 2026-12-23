package queue

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const fenceGateway = "172.18.0.1"

// dockerStubBody answers the three docker calls the fence sweep makes,
// with state carried in $DOCKER_STUB_DIR: `network ls` cats a
// name-per-line fixture, `network inspect <name>` cats
// inspect/<name>.json, `network rm <name>` logs and de-lists the
// network — the same state change the real daemon makes, so a second
// prune sees nothing left. Anything else is refused loudly.
const dockerStubBody = `
case "$1 $2" in
  "network ls")
    cat "$DOCKER_STUB_DIR/nets"
    ;;
  "network inspect")
    name="$3"
    cat "$DOCKER_STUB_DIR/inspect/$name.json"
    ;;
  "network rm")
    name="$3"
    echo "network rm $name" >> "$DOCKER_STUB_DIR/rm.log"
    sed -e "/^$name$/d" "$DOCKER_STUB_DIR/nets" > "$DOCKER_STUB_DIR/nets.next"
    cat "$DOCKER_STUB_DIR/nets.next" > "$DOCKER_STUB_DIR/nets"
    ;;
  *)
    echo "docker-stub: unexpected argv: $*" >&2
    exit 64
    ;;
esac
`

// pgrepStubBody mimics pgrep -f: the pattern picks the env var to
// answer from (the egress-proxy probe reads PGREP_STUB_PROXY_PIDS, the
// launcher probe PGREP_STUB_LAUNCHER_PIDS), and no pids means no match
// — exit 1, like the real pgrep. PGREP_STUB_PROXY_EXIT and
// PGREP_STUB_LAUNCHER_EXIT override the exit code, to exercise the
// fail-closed handling of a probe that errors instead of answering.
const pgrepStubBody = `
pat="$2"
case "$pat" in
  *egress-proxy*)
    if [ -n "${PGREP_STUB_PROXY_EXIT:-}" ]; then
      exit "$PGREP_STUB_PROXY_EXIT"
    fi
    if [ -n "${PGREP_STUB_PROXY_PIDS:-}" ]; then
      echo "$PGREP_STUB_PROXY_PIDS" | awk -F, '{for(i=1;i<=NF;i++) print $i}'
    else
      exit 1
    fi
    ;;
  *)
    if [ -n "${PGREP_STUB_LAUNCHER_EXIT:-}" ]; then
      exit "$PGREP_STUB_LAUNCHER_EXIT"
    fi
    if [ -n "${PGREP_STUB_LAUNCHER_PIDS:-}" ]; then
      echo "$PGREP_STUB_LAUNCHER_PIDS" | awk -F, '{for(i=1;i<=NF;i++) print $i}'
    else
      exit 1
    fi
    ;;
esac
`

// proxyStubBody stands in for egress-proxy.py: run through /bin/sh it
// keeps its cmdline (the exec-optimization does not fire — the first
// sleep is a waited child), so /proc/<pid>/cmdline reads
// `sh <dir>/egress-proxy.py --bind <gw>`, exactly what proxyCmdline
// guards on. Two sleeps keep the shell alive even if one is optimized.
const proxyStubBody = `
sleep 299
sleep 299
`

func fenceTestEnv(t *testing.T) *Env {
	t.Helper()
	pathDir := stubPath(t)
	base := filepath.Dir(pathDir)
	stubBin(t, pathDir, "docker", dockerStubBody)
	stubBin(t, pathDir, "pgrep", pgrepStubBody)
	stubBin(t, pathDir, "egress-proxy.py", proxyStubBody)
	t.Setenv("DOCKER_STUB_DIR", base)
	return &Env{
		Repo:        "mlhamel/factory",
		Slug:        "mlhamel--factory",
		RepoDir:     base,
		LogDir:      base,
		LockFile:    filepath.Join(base, "queue.lock"),
		WorktreeDir: filepath.Join(base, "worktrees"),
		Labels:      defaultLabels,
	}
}

// seedFence registers a fence network with the docker stub: one line
// in the `network ls` fixture plus its inspect JSON with the given
// Created timestamp and container count.
func seedFence(t *testing.T, e *Env, name string, created time.Time, containers int) {
	t.Helper()
	inspectDir := filepath.Join(e.LogDir, "inspect")
	if err := os.MkdirAll(inspectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var ctrs []string
	for i := 0; i < containers; i++ {
		ctrs = append(ctrs, fmt.Sprintf(`"%064x": {"Name": "c%d"}`, i, i))
	}
	doc := fmt.Sprintf(`[{"Name":%q,"Created":%q,"Containers":{%s},"IPAM":{"Config":[{"Subnet":"172.18.0.0/16","Gateway":%q}]}}]`,
		name, created.UTC().Format(time.RFC3339), strings.Join(ctrs, ","), fenceGateway)
	if err := os.WriteFile(filepath.Join(inspectDir, name+".json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(e.LogDir, "nets"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "%s\n", name)
	f.Close()
}

func rmLog(e *Env) string {
	raw, err := os.ReadFile(filepath.Join(e.LogDir, "rm.log"))
	if err != nil {
		return ""
	}
	return string(raw)
}

// launchProxy starts the stub egress-proxy.py the same way the session
// launches the real one — through an interpreter so the cmdline reads
// `<interp> <dir>/egress-proxy.py --bind <gw>` — and returns its pid.
func launchProxy(t *testing.T, e *Env, bind string) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", filepath.Join(e.RepoDir, "stubs", "egress-proxy.py"), "--bind", bind)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
	})
	return cmd.Process.Pid
}

// launchPlain starts a process that is NOT an egress proxy — the shape
// a recycled pidfile pid carries.
func launchPlain(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "sleep 99; sleep 99")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
	})
	return cmd.Process.Pid
}

// waitProxyGone polls until the pid's /proc entry shows the process
// terminated (its cmdline empty or gone — an unwaited zombie counts as
// gone for the sweep's purposes).
func waitProxyGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil || len(raw) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("proxy pid %d still live after SIGTERM", pid)
}

func TestSandboxPruneRejectsArgs(t *testing.T) {
	e := fenceTestEnv(t)
	_, err := PruneSandboxFences(e, []string{"--all"})
	if err == nil {
		t.Fatal("sandbox prune must refuse arguments")
	}
	if !strings.Contains(err.Error(), "unknown argument '--all'") {
		t.Fatalf("the refusal must name the argument, got:\n%v", err)
	}
	if !strings.Contains(err.Error(), "usage: factory sandbox prune") {
		t.Fatalf("the refusal must carry the usage line, got:\n%v", err)
	}
}

func TestSandboxPruneWithoutDockerDies(t *testing.T) {
	e := fenceTestEnv(t)
	if err := os.Remove(filepath.Join(e.RepoDir, "stubs", "docker")); err != nil {
		t.Fatal(err)
	}
	_, err := PruneSandboxFences(e, nil)
	if err == nil || !strings.Contains(err.Error(), "docker not found") {
		t.Fatalf("the CLI must die with the docker hint, got:\n%v", err)
	}
	if got := pruneOrphanFences(e); got != "" {
		t.Fatalf("the drain-pass housekeeping must stay silent without docker, got:\n%s", got)
	}
}

func TestSandboxPruneWithoutFences(t *testing.T) {
	e := fenceTestEnv(t)
	if err := os.WriteFile(filepath.Join(e.LogDir, "nets"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PruneSandboxFences(e, nil)
	if err != nil || out != "queue: fences: no orphan egress fences\n" {
		t.Fatalf("an empty sweep must say so, got out=%q err=%v", out, err)
	}
	e.Verbose = true
	out, err = PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"queue: fences: pattern",
		", age floor ",
		", pidfile dir ",
		"queue: fences: no orphan egress fences",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("verbose trace missing %q:\n%s", frag, out)
		}
	}
}

func TestPruneFencesRemovesOrphanViaPidfile(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210120000"
	seedFence(t, e, name, time.Now().Add(-15*time.Minute), 0)
	pid := launchProxy(t, e, fenceGateway)
	pidfile := fencePidPath(e, fenceNetwork{issue: "648", stamp: "20261210120000"})
	if err := os.WriteFile(pidfile, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed "+name) {
		t.Fatalf("the orphan must be removed, got:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("proxy pid %d sent SIGTERM and exited", pid)) {
		t.Fatalf("the proxy kill must be named, got:\n%s", out)
	}
	if !strings.Contains(rmLog(e), "network rm "+name) {
		t.Fatalf("the network rm must reach docker, got:\n%s", rmLog(e))
	}
	if _, err := os.Stat(pidfile); !os.IsNotExist(err) {
		t.Fatalf("the pidfile must be cleared: %v", err)
	}
	waitProxyGone(t, pid)
}

func TestPruneFencesProxyViaGatewayPgrep(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-77-20261210110000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	pid := launchProxy(t, e, fenceGateway)
	t.Setenv("PGREP_STUB_PROXY_PIDS", strconv.Itoa(pid))
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed "+name) {
		t.Fatalf("the orphan must be removed, got:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("proxy pid %d sent SIGTERM and exited", pid)) {
		t.Fatalf("the pgrep-found proxy kill must be named, got:\n%s", out)
	}
	waitProxyGone(t, pid)
}

func TestPruneFencesPgrepMissingKept(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210120000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	e.Pgrep = filepath.Join(e.RepoDir, "stubs", "no-such-pgrep")
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "pgrep not found") {
		t.Fatalf("a fence the sweep cannot probe must be kept (fail-closed), got:\n%s", out)
	}
	if !strings.Contains(out, "keeping it") {
		t.Fatalf("the keep reason must say so explicitly, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed when pgrep is missing, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesLauncherPgrepErrorKept(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-64-20261210100000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	t.Setenv("PGREP_STUB_LAUNCHER_EXIT", "3")
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "launcher pgrep failed") {
		t.Fatalf("a failed launcher probe must keep the fence (fail-closed), got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed when the launcher probe errors, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesProxyPgrepErrorKept(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-77-20261210113000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	pid := launchProxy(t, e, fenceGateway)
	t.Setenv("PGREP_STUB_PROXY_EXIT", "2")
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "pgrep probe failed") {
		t.Fatalf("a failed proxy probe must keep the fence (fail-closed), got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed when the proxy probe errors, got:\n%s", rmLog(e))
	}
	if _, err := os.Stat(fmt.Sprintf("/proc/%d/cmdline", pid)); err != nil {
		t.Fatalf("the live proxy must not be touched while its probe errors: %v", err)
	}
}

func TestPruneFencesProxyPgrepErrorKeepsEvenAfterKill(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-77-20261210114000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	pid := launchProxy(t, e, fenceGateway)
	pidfile := fencePidPath(e, fenceNetwork{issue: "77", stamp: "20261210114000"})
	if err := os.WriteFile(pidfile, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGREP_STUB_PROXY_EXIT", "2")
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, fmt.Sprintf("proxy pid %d sent SIGTERM and exited", pid)) {
		t.Fatalf("the pidfile-verified proxy must still die, got:\n%s", out)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "pgrep probe failed") {
		t.Fatalf("a failed proxy probe must keep the fence even after the kill (fail-closed), got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed when the proxy probe errors, got:\n%s", rmLog(e))
	}
	if _, err := os.Stat(pidfile); err != nil {
		t.Fatalf("the pidfile must survive a fail-closed keep: %v", err)
	}
	waitProxyGone(t, pid)
}

// TestSignalProxyEscalatesToKill drives signalProxy directly with a
// shell that ignores SIGTERM: the escalation to SIGKILL must take it
// down and be named in the note. The trap is confirmed armed via a
// marker file, so the SIGTERM cannot race the trap's installation.
func TestSignalProxyEscalatesToKill(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "egress-proxy.py")
	if err := os.WriteFile(script, []byte("trap '' TERM\n: > \"$BIND_MARKER\"\nwhile :; do sleep 0.1; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "armed")
	t.Setenv("BIND_MARKER", marker)
	oldTerm := proxyTermGrace
	proxyTermGrace = 300 * time.Millisecond
	defer func() { proxyTermGrace = oldTerm }()
	cmd := exec.Command("/bin/sh", script, "--bind", fenceGateway)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	armed := false
	for i := 0; i < 200; i++ {
		if _, err := os.Stat(marker); err == nil {
			armed = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !armed {
		t.Fatal("the trap never armed — the marker file never appeared")
	}
	note, alive := signalProxy(cmd.Process.Pid)
	if alive {
		t.Fatalf("a SIGKILL must settle the proxy, got alive: %s", note)
	}
	if !strings.Contains(note, "was SIGKILLed") {
		t.Fatalf("the SIGTERM-to-SIGKILL escalation must be named, got: %s", note)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("the SIGKILLed shell must not exit cleanly")
	}
}

func TestPruneFencesDeduplicatesPids(t *testing.T) {
	e := fenceTestEnv(t)
	seedFence(t, e, "factory-fence-5-20261210090000", time.Now().Add(-10*time.Minute), 0)
	pid := launchProxy(t, e, fenceGateway)
	pidfile := fencePidPath(e, fenceNetwork{issue: "5", stamp: "20261210090000"})
	if err := os.WriteFile(pidfile, []byte(strconv.Itoa(pid)), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGREP_STUB_PROXY_PIDS", strconv.Itoa(pid))
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	one := fmt.Sprintf("proxy pid %d sent SIGTERM and exited", pid)
	if strings.Count(out, one) != 1 {
		t.Fatalf("one found pid must be signaled once, got:\n%s", out)
	}
	waitProxyGone(t, pid)
}

func TestPruneFencesKeptByAgeFloor(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210121000"
	seedFence(t, e, name, time.Now().Add(-time.Minute), 0)
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "launch floor") {
		t.Fatalf("a just-created fence must be kept, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed under the age floor, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesKeptByAttachedContainers(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210120000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 2)
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "2 container(s) still attached") {
		t.Fatalf("an attached fence must be kept, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed while containers attach, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesKeptByLiveLauncher(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210120000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	t.Setenv("PGREP_STUB_LAUNCHER_PIDS", "99999")
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "launcher is still alive") {
		t.Fatalf("a fence with a live docker-run launcher must be kept, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed while the launcher lives, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesKeptByHeldSlotLock(t *testing.T) {
	e := fenceTestEnv(t)
	e.MaxParallel = "2"
	name := "factory-fence-648-20261210120000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	lock, err := os.OpenFile(e.slotLockPath(0), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := lock.WriteString("#648 egress fence study"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("the test must hold the slot lock: %v", err)
	}
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "slot 0 lock is held by issue #648") {
		t.Fatalf("a fence whose session's slot lock is held must be kept, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed under a held slot lock, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesRecycledPidfilePidLeftAlone(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210120000"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	pid := launchPlain(t)
	pidfile := fencePidPath(e, fenceNetwork{issue: "648", stamp: "20261210120000"})
	if err := os.WriteFile(pidfile, []byte(strconv.Itoa(pid)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "is not an egress proxy (PID reuse)") {
		t.Fatalf("a recycled pidfile pid must be reported and left alone, got:\n%s", out)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the unrelated pid must survive the sweep: %v", err)
	}
	if !strings.Contains(out, fmt.Sprintf("pidfile pid %d is not", pid)) {
		t.Fatalf("the note must name the recycled pid, got:\n%s", out)
	}
	if _, err := os.Stat(pidfile); !os.IsNotExist(err) {
		t.Fatalf("a consumed pidfile must be cleared: %v", err)
	}
}

func TestPruneFencesInspectFailureKept(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210120000"
	f, err := os.OpenFile(filepath.Join(e.LogDir, "nets"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "%s\n", name)
	f.Close()
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "WARNING could not inspect "+name) || !strings.Contains(out, "skipping") {
		t.Fatalf("an uninspectable fence must be kept with a warning, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed when the inspect fails, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesScanFailureWarns(t *testing.T) {
	e := fenceTestEnv(t)
	got := pruneOrphanFences(e)
	if !strings.Contains(got, "WARNING docker network ls failed") {
		t.Fatalf("a failed scan must warn and skip, got:\n%s", got)
	}
	if !strings.Contains(got, "skipping the fence sweep") {
		t.Fatalf("the warning must say the sweep is skipped, got:\n%s", got)
	}
}

func TestPruneFencesIdempotent(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-648-20261210120000"
	seedFence(t, e, name, time.Now().Add(-15*time.Minute), 0)
	first := pruneOrphanFences(e)
	if !strings.Contains(first, "removed "+name) {
		t.Fatalf("the first sweep must reap the orphan, got:\n%s", first)
	}
	second := pruneOrphanFences(e)
	if second != "" {
		t.Fatalf("the second sweep must find nothing — idempotent, got:\n%s", second)
	}
	third, err := PruneSandboxFences(e, nil)
	if err != nil || third != "queue: fences: no orphan egress fences\n" {
		t.Fatalf("the CLI form must report an empty sweep, got %q err=%v", third, err)
	}
	if n := strings.Count(rmLog(e), "network rm "+name); n != 1 {
		t.Fatalf("the network must be removed exactly once, got %d", n)
	}
}

// The runner passes the dashed YYYYMMDD-HHMMSS stamp through
// QUEUE_DOCKER_STAMP; real deployments carry dashed fence names, so
// they must sweep and age exactly like the continuous
// date +%Y%m%d%H%M%S default (#1082).

func TestPruneFencesDashedStampOrphanRemoved(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-165-20261221-143617"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	pid := launchProxy(t, e, fenceGateway)
	pidfile := fencePidPath(e, fenceNetwork{issue: "165", stamp: "20261221-143617"})
	if err := os.WriteFile(pidfile, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed "+name) {
		t.Fatalf("a dashed-stamp orphan must be removed, got:\n%s", out)
	}
	if !strings.Contains(rmLog(e), "network rm "+name) {
		t.Fatalf("the docker stub must show the removal, got:\n%s", rmLog(e))
	}
	if _, err := os.Stat(pidfile); !os.IsNotExist(err) {
		t.Fatalf("the dashed-stamp pidfile must be cleared: %v", err)
	}
	waitProxyGone(t, pid)
}

func TestPruneFencesDashedStampKeptByAgeFloor(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-165-20261221-143617"
	seedFence(t, e, name, time.Now().Add(-time.Minute), 0)
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "launch floor") {
		t.Fatalf("a just-created dashed-stamp fence must be kept, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed under the age floor, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesDashedStampKeptByLiveLauncher(t *testing.T) {
	e := fenceTestEnv(t)
	name := "factory-fence-165-20261221-143617"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	t.Setenv("PGREP_STUB_LAUNCHER_PIDS", "99999")
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "launcher is still alive") {
		t.Fatalf("a dashed-stamp fence with a live launcher must be kept, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed while the launcher lives, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesDashedStampKeptByHeldSlotLock(t *testing.T) {
	e := fenceTestEnv(t)
	e.MaxParallel = "2"
	name := "factory-fence-165-20261221-143617"
	seedFence(t, e, name, time.Now().Add(-10*time.Minute), 0)
	lock, err := os.OpenFile(e.slotLockPath(0), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := lock.WriteString("#165 egress fence study"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("the test must hold the slot lock: %v", err)
	}
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "kept "+name) || !strings.Contains(out, "slot 0 lock is held by issue #165") {
		t.Fatalf("a dashed-stamp fence whose slot lock is held must be kept, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed under a held slot lock, got:\n%s", rmLog(e))
	}
}

// silence is reserved for "docker is gone" and "no fence matched": a
// network that is not ours must not trip the sweep into removing
// anything or inventing a report.

func TestPruneFencesIgnoresNonFenceNetworks(t *testing.T) {
	e := fenceTestEnv(t)
	nets := "bridge\nhost\nfactory-queue-165-20261221-143617\n"
	if err := os.WriteFile(filepath.Join(e.LogDir, "nets"), []byte(nets), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PruneSandboxFences(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "queue: fences: no orphan egress fences\n" {
		t.Fatalf("non-fence networks must be ignored silently, got:\n%s", out)
	}
	if rmLog(e) != "" {
		t.Fatalf("nothing may be removed among non-fences, got:\n%s", rmLog(e))
	}
}

func TestPruneFencesSilentWithoutDocker(t *testing.T) {
	e := fenceTestEnv(t)
	t.Setenv("PATH", "/nonexistent")
	if got := pruneOrphanFences(e); got != "" {
		t.Fatalf("pruneOrphanFences must be silent when docker is missing, got:\n%s", got)
	}
}
