package queue

import (
	"github.com/mlhamel/factory/internal/queue/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// systemctlRestartStubBody extends the pure-logger stub with just
// enough systemd emulation for the restart paths: is-active and
// list-units answers come from env knobs, everything else (enable,
// restart, daemon-reload) is only logged.
const systemctlRestartStubBody = `if [ -n "$SYSTEMCTL_STUB_LOG" ]; then printf '%s\n' "$*" >> "$SYSTEMCTL_STUB_LOG"; fi
if [ "$1 $2" = "--user is-active" ]; then
  echo "${SYSTEMCTL_ACTIVE:-inactive}"
  exit 0
fi
if [ "$1 $2" = "--user list-units" ]; then
  printf '%s\n' "${SYSTEMCTL_UNITS:-}"
  exit 0
fi
`

func stubRestartSystemctl(t *testing.T, dir string) string {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "systemctl.log")
	stubBin(t, dir, "systemctl", systemctlRestartStubBody)
	t.Setenv("SYSTEMCTL_STUB_LOG", logPath)
	return logPath
}

const restartUnit = "opencode-queue-respond@mlhamel--factory.service"

func TestRespondRestartNoSystemctl(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	out, hint, err := RespondRestart(&Env{})
	if err != nil || hint != "" {
		t.Fatalf("without systemd respond restart never fails: err %v hint %q", err, hint)
	}
	if !strings.Contains(out, "systemctl not found") {
		t.Fatalf("want the no-systemd note, got:\n%s", out)
	}
}

func TestRespondRestartNoUnits(t *testing.T) {
	bin := stubPath(t)
	stubRestartSystemctl(t, bin)
	t.Setenv("HOME", t.TempDir())
	out, hint, err := RespondRestart(&Env{})
	if err != nil || hint != "" {
		t.Fatalf("without units respond restart never fails: err %v hint %q", err, hint)
	}
	if !strings.Contains(out, "nothing to restart") {
		t.Fatalf("want the nothing-running note, got:\n%s", out)
	}
}

func TestRespondRestartIdleRestarts(t *testing.T) {
	bin := stubPath(t)
	stubRestartSystemctl(t, bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("QUEUE_MAX_PARALLEL", "2")
	// one respond unit plus a foreign one the parser must reject
	t.Setenv("SYSTEMCTL_UNITS", restartUnit+" loaded active running respond\nopencode-queue-drain.timer loaded active waiting drain\n")
	out, hint, err := RespondRestart(&Env{})
	if err != nil || hint != "" {
		t.Fatalf("idle restart failed: err %v hint %q out:\n%s", err, hint, out)
	}
	if !strings.Contains(out, "aligning "+restartUnit) || !strings.Contains(out, "queue is idle, restarting") {
		t.Fatalf("want the idle-restart line, got:\n%s", out)
	}
	if strings.Contains(out, "queue is busy") {
		t.Fatalf("an idle queue is never reported busy:\n%s", out)
	}
	log, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, "--user restart "+restartUnit) {
		t.Errorf("systemctl log misses the restart:\n%s", log)
	}
	if strings.Contains(log, "opencode-queue-drain.timer") {
		t.Errorf("only respond instances align, not:\n%s", log)
	}
}

func TestRespondRestartBusySkips(t *testing.T) {
	bin := stubPath(t)
	stubRestartSystemctl(t, bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("QUEUE_MAX_PARALLEL", "2")
	t.Setenv("SYSTEMCTL_UNITS", restartUnit+" loaded active running respond\n")
	// A session in flight holds the drain lock — a tick claims only
	// under it — so the guard must see the queue busy and skip.
	lockPath := filepath.Join(config.StateQueueBase(), "mlhamel--factory", "queue.lock")
	held, err := acquireDrainLock(&Env{LockFile: lockPath})
	if err != nil || held == nil {
		t.Fatalf("could not take the drain lock for the fixture: %v %v", err, held)
	}
	defer held.Close()
	out, hint, err := RespondRestart(&Env{})
	if err != nil || hint != "" {
		t.Fatalf("a busy queue still never fails: err %v hint %q out:\n%s", err, hint, out)
	}
	if !strings.Contains(out, "skipped — a response session is in flight") {
		t.Fatalf("want the busy-skip line, got:\n%s", out)
	}
	if !strings.Contains(out, "swaps itself to the new binary between ticks") {
		t.Fatalf("the skip line says why it is safe, got:\n%s", out)
	}
	log, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(log, "--user restart") {
		t.Errorf("a busy queue must not be restarted:\n%s", log)
	}
}

func TestRespondInstallRestartsWhenActive(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubRestartSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("QUEUE_MAX_PARALLEL", "2")
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	e, _, _ := systemdUnitEnv(t, t.TempDir(), tokenPath)
	out, hint, err := RespondInstall(e)
	if err != nil {
		t.Fatalf("RespondInstall: %v\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("with linger the hint is empty, got %q", hint)
	}
	respond := instanceRespondServiceName(e)
	if !strings.Contains(out, "aligning "+respond) || !strings.Contains(out, "queue is idle, restarting") {
		t.Fatalf("re-installing onto an active unit restarts it, got:\n%s", out)
	}
	log, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon-reload", "enable --now " + respond, "restart " + respond} {
		if !strings.Contains(log, want) {
			t.Errorf("systemctl log misses %q:\n%s", want, log)
		}
	}
}

func TestRespondInstallIdleKeepsEnableOnly(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubRestartSystemctl(t, bin)
	stubSandboxRunsc(t, bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("QUEUE_MAX_PARALLEL", "2")
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	e, _, _ := systemdUnitEnv(t, t.TempDir(), tokenPath)
	out, _, err := RespondInstall(e)
	if err != nil {
		t.Fatalf("RespondInstall: %v\n%s", err, out)
	}
	respond := instanceRespondServiceName(e)
	if strings.Contains(out, "aligning") {
		t.Fatalf("a first install has nothing to align, got:\n%s", out)
	}
	log, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(log, "restart "+respond) {
		t.Errorf("an idle-before-install unit is only enabled now:\n%s", log)
	}
}

func TestRespondUnitSlug(t *testing.T) {
	for _, tc := range []struct {
		unit, want string
	}{
		{restartUnit, "mlhamel--factory"},
		{"opencode-queue-respond@a.service", "a"},
		{"opencode-queue-drain@mlhamel--factory.service", ""},
		{"opencode-queue-respond@.service", ""},
		{"", ""},
		{"opencode-queue-respond@evil/../../etc.service", ""},
		{"opencode-queue-respond@...service", ""},
		{"opencode-queue-respond@back\\slash.service", ""},
	} {
		if got := respondUnitSlug(tc.unit); got != tc.want {
			t.Errorf("respondUnitSlug(%q) = %q, want %q", tc.unit, got, tc.want)
		}
	}
}

func TestBinaryStampChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(path, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	stamp, err := stampFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if stamp.path != path {
		t.Fatalf("stamp records the file path, got %q", stamp.path)
	}
	if stamp.changed() {
		t.Fatal("an untouched file must not report a change")
	}
	if err := os.WriteFile(path, []byte("a much newer binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !stamp.changed() {
		t.Fatal("a rewritten binary must report a change")
	}
	future := time.Now().Add(5 * time.Minute)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if !stamp.changed() {
		t.Fatal("a same-size binary with a new mtime must report a change")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if stamp.changed() {
		t.Fatal("a missing file is not a change — the loop keeps watching until an install restores it")
	}
}

func TestBinaryWatchAction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(path, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	stamp, err := stampFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INVOCATION_ID", "unit-run")
	w := binaryWatch{stamp: stamp}
	if act := w.check(); act != "" {
		t.Fatalf("before any change the check stays quiet, got %q", act)
	}
	if err := os.WriteFile(path, []byte("v2 the install"), 0o755); err != nil {
		t.Fatal(err)
	}
	if act := w.check(); act != "exit" {
		t.Fatalf("under systemd a replaced binary ends the loop, got %q", act)
	}
	if act := w.check(); act != "" {
		t.Fatalf("the pickup fires once, got %q on the next boundary", act)
	}
	// A manually started loop only notes: no exit without systemd.
	t.Setenv("INVOCATION_ID", "")
	w2 := binaryWatch{stamp: stamp, off: true}
	if act := w2.check(); act != "" {
		t.Fatalf("a disarmed watch stays quiet, got %q", act)
	}
	w2.off = false
	if act := w2.check(); act != "note" {
		t.Fatalf("without systemd the loop notes the manual restart, got %q", act)
	}
	if w2.check() != "" {
		t.Fatal("the note fires once, not on every boundary")
	}
}

func TestNewBinaryWatchStampsSelf(t *testing.T) {
	w := newBinaryWatch()
	if w.off {
		t.Fatal("the running test binary always stamps")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	if w.stamp.path != self {
		t.Fatalf("the watch stamps the running executable, got %q want %q", w.stamp.path, self)
	}
	if w.check() != "" {
		t.Fatal("an unchanged binary never trips the check")
	}
}

func TestBinaryWatchForStamps(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	if w := binaryWatchFor(binaryStamp{}); !w.off || w.check() != "" {
		t.Fatal("a stamp without a path leaves nothing to watch and stays disarmed")
	}
	path := filepath.Join(t.TempDir(), "factory")
	w := binaryWatchFor(binaryStamp{path: path})
	if w.off {
		t.Fatal("a path-only stamp stays armed")
	}
	if act := w.check(); act != "" {
		t.Fatalf("a missing file never trips the check, got %q", act)
	}
	if err := os.WriteFile(path, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if act := w.check(); act != "note" {
		t.Fatalf("a file appearing at the path is the install pickup, got %q", act)
	}
	if w.check() != "" {
		t.Fatal("the path-only stamp pickup fires once too")
	}
}
