package setup

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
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
	out, hint, err := RespondRestart(&queue.Env{})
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
	out, hint, err := RespondRestart(&queue.Env{})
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
	out, hint, err := RespondRestart(&queue.Env{})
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
	lockPath := filepath.Join(queue.StateQueueBase(), "mlhamel--factory", "queue.lock")
	held, err := queue.AcquireDrainLock(&queue.Env{LockFile: lockPath})
	if err != nil || held == nil {
		t.Fatalf("could not take the drain lock for the fixture: %v %v", err, held)
	}
	defer held.Close()
	out, hint, err := RespondRestart(&queue.Env{})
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
	respond := queue.InstanceRespondServiceName(e)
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
	respond := queue.InstanceRespondServiceName(e)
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
