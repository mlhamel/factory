package setup

import (
	"bytes"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var installWantLog = "--user disable --now opencode-queue-drain.timer opencode-queue-drain.service\n" +
	"--user daemon-reload\n" +
	"--user is-active opencode-queue-respond@mlhamel--factory.service\n" +
	"--user enable --now opencode-queue@mlhamel--factory.timer\n" +
	"--user enable --now opencode-queue-rollup@mlhamel--factory.timer\n" +
	"--user enable --now opencode-tokens@mlhamel--factory.timer\n"

var uninstallWantLog = "--user disable --now opencode-queue-drain.timer opencode-queue-drain.service\n" +
	"--user stop opencode-queue-pass-mlhamel--factory-*.service\n" +
	"--user daemon-reload\n"

func stubSystemctl(t *testing.T, dir string) string {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "systemctl.log")
	stubBin(t, dir, "systemctl", "if [ -n \"$SYSTEMCTL_STUB_LOG\" ]; then printf '%s\\n' \"$*\" >> \"$SYSTEMCTL_STUB_LOG\"; fi")
	t.Setenv("SYSTEMCTL_STUB_LOG", logPath)
	return logPath
}

// stubSandboxRunsc stubs the docker CLI with a daemon whose `docker
// info` reports runsc registered — the shape the #699 install default
// (QUEUE_SANDBOX=gvisor) preflight verifies. Every Install and
// RespondInstall fixture that reaches the env-file render must lay it
// down, or the install dies loudly with the runsc fix.
func stubSandboxRunsc(t *testing.T, bin string) {
	t.Helper()
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
}

func systemdUnitEnv(t *testing.T, root, tokenPath string) (*Env, string, string) {
	t.Helper()
	units := filepath.Join(t.TempDir(), "units")
	logs := filepath.Join(t.TempDir(), "logs")
	e := &Env{Repo: "mlhamel/factory", RepoDir: root, UnitDir: units, LogDir: logs, TokenBin: tokenPath}
	return e, units, logs
}

func goldenUnit(t *testing.T, root, stateRoot, name string, interval int) []byte {
	t.Helper()
	escaped := strings.ReplaceAll(root, "&", `\&`)
	escapedState := strings.ReplaceAll(stateRoot, "&", `\&`)
	self, err := SelfBinary()
	if err != nil {
		t.Fatal(err)
	}
	escapedSelf := strings.ReplaceAll(self, "&", `\&`)
	out, err := exec.Command("sed",
		"-e", "s|@FACTORY_ROOT@|"+escaped+"|g",
		"-e", "s|@SELF_BIN@|"+escapedSelf+"|g",
		"-e", "s|@STATE_ROOT@|"+escapedState+"|g",
		"-e", "s|@INTERVAL_MIN@|"+strconv.Itoa(interval)+"|g",
		filepath.Join("templates", name)).Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestInstallPrereqsDie(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, _, err := Install(&Env{})
	if err == nil {
		t.Fatal("want die, got nil")
	}
	if err.Error() != "opencode not installed — run: factory setup" {
		t.Fatalf("error: %v", err)
	}
}

func TestInstallMissingSystemctl(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	_, _, err := Install(&Env{Repo: "mlhamel/factory", RepoDir: t.TempDir(), TokenBin: tokenPath})
	if err == nil {
		t.Fatal("want die, got nil")
	}
	want := "systemctl not found — the per-repo units cannot be installed; the unit templates ship in the factory checkout (internal/queue/templates)"
	if err.Error() != want {
		t.Fatalf("error:\nwant: %q\ngot:  %q", want, err.Error())
	}
}

func TestInstallRepoUndetermined(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	_, _, err := Install(&Env{RepoDir: t.TempDir(), TokenBin: tokenPath})
	if err == nil {
		t.Fatal("want die, got nil")
	}
	if err.Error() != "cannot determine the repo — set QUEUE_REPO=owner/repo" {
		t.Fatalf("error: %v", err)
	}
}

func TestInstallRendersUnitsGoldenVsSed(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	sysctlLog := stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	home := t.TempDir()
	t.Setenv("HOME", home)

	out, hint, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	if hint != "" {
		t.Fatalf("hint: want empty, got %q", hint)
	}
	if wantRoot := filepath.Join(home, ".local", "share", "factory", "queue", e.Slug); e.Root != wantRoot {
		t.Fatalf("state root: want %q, got %q", wantRoot, e.Root)
	}
	want := fmt.Sprintf(
		"queue: installed — the timer dispatches a pass every 1 minute, each pass its own systemd-run unit\n"+
			"queue: repo mlhamel/factory, checkout %s, instance %s\n"+
			"queue: watch it: journalctl --user -u '%s' -f\n"+
			"queue: run one pass now: factory run\n"+
			"queue: weekly rollup: %s appends the spend report to %s\n",
		e.RepoDir, e.Slug, PassUnitPrefix(e.Slug)+"*.service", instanceRollupTimerName(e), filepath.Join(e.Root, "rollup.log")) +
		fmt.Sprintf("queue: weekly tokens audit: %s runs one oc-tokens pass over recent sessions, journal-logged\n", InstanceTokensTimerName(e))
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(logData) != installWantLog {
		t.Fatalf("systemctl calls:\nwant: %q\ngot:  %q", installWantLog, string(logData))
	}
	for _, unit := range []struct{ installed, template string }{
		{InstanceServiceName(e), ServiceTemplateName},
		{InstanceTimerName(e), TimerTemplateName},
		{InstanceRollupServiceName(e), RollupServiceTempl},
		{instanceRollupTimerName(e), RollupTimerTempl},
		{InstanceRespondServiceName(e), RespondServiceTempl},
		{InstanceTokensServiceName(e), TokensServiceTempl},
		{InstanceTokensTimerName(e), TokensTimerTempl},
	} {
		rendered, err := os.ReadFile(filepath.Join(units, unit.installed))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, e.Root, unit.template, e.GetTimerIntervalMinutes())
		if !bytes.Equal(rendered, golden) {
			t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", unit.installed, golden, rendered)
		}
	}
	dispatcher, err := os.ReadFile(filepath.Join(units, InstanceServiceName(e)))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^ExecStart=.* spawn$`).Match(dispatcher) {
		t.Fatalf("timer oneshot must dispatch the transient pass unit (ExecStart=… spawn), installed:\n%s", dispatcher)
	}
}

// Issue #727: one install pass heals this repo's respond unit. A
// stale render — an ExecStart spelling an invocation the current
// template no longer produces, the #718-style drift — is re-rendered
// from the current template, and a running respond loop restarts in
// the same pass so the freshly written unit goes live without a
// manual systemctl touch.
func TestInstallRerendersStaleRespondUnitAndAligns(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	sysctlLog := stubRestartSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("HOME", t.TempDir())
	// A pre-#727 render whose ExecStart the current template no longer
	// spells, left behind by `docker`/install-era drift. The units dir
	// does not exist until Install's MkdirAll, so lay it down first.
	stale := "[Unit]\nDescription=pre-#727 render\n[Service]\nExecStart=/usr/local/bin/factory queue drain --respond\n"
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(units, InstanceRespondServiceName(e)), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	out, hint, err := Install(e)
	if err != nil {
		t.Fatalf("Install: %v\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("hint: want empty, got %q", hint)
	}
	align := "queue respond: aligning " + InstanceRespondServiceName(e) +
		" — the queue is idle, restarting the service on the new binary (issue #511)\n"
	want := fmt.Sprintf(
		"queue: installed — the timer dispatches a pass every 1 minute, each pass its own systemd-run unit\n"+
			"queue: repo mlhamel/factory, checkout %s, instance %s\n"+
			"queue: watch it: journalctl --user -u '%s' -f\n"+
			"queue: run one pass now: factory run\n"+
			"queue: weekly rollup: %s appends the spend report to %s\n",
		e.RepoDir, e.Slug, PassUnitPrefix(e.Slug)+"*.service", instanceRollupTimerName(e), filepath.Join(e.Root, "rollup.log")) +
		fmt.Sprintf("queue: weekly tokens audit: %s runs one oc-tokens pass over recent sessions, journal-logged\n", InstanceTokensTimerName(e)) + align
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	wantLog := installWantLog + "--user restart " + InstanceRespondServiceName(e) + "\n"
	if string(logData) != wantLog {
		t.Fatalf("systemctl calls:\nwant: %q\ngot:  %q", wantLog, string(logData))
	}
	rendered, err := os.ReadFile(filepath.Join(units, InstanceRespondServiceName(e)))
	if err != nil {
		t.Fatal(err)
	}
	golden := goldenUnit(t, root, e.Root, RespondServiceTempl, e.GetTimerIntervalMinutes())
	if !bytes.Equal(rendered, golden) {
		t.Fatalf("re-rendered respond unit differs from the sed golden:\nsed: %q\ngo: %q", golden, rendered)
	}
}

// The same heal, quiet variant: a stale render is re-rendered even
// when the respond loop is not running, but nothing restarts and no
// align note appears — the pass must stay inert while nothing uses
// the unit.
func TestInstallRerendersStaleRespondUnitWithoutRestart(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	sysctlLog := stubRestartSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("HOME", t.TempDir())
	stale := "[Unit]\nDescription=pre-#727 render\n[Service]\nExecStart=/usr/local/bin/factory queue drain --respond\n"
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(units, InstanceRespondServiceName(e)), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	out, hint, err := Install(e)
	if err != nil {
		t.Fatalf("Install: %v\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("hint: want empty, got %q", hint)
	}
	if strings.Contains(out, "queue respond:") {
		t.Fatalf("an inactive respond unit must not announce anything, got:\n%s", out)
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(logData) != installWantLog {
		t.Fatalf("systemctl calls:\nwant: %q\ngot:  %q", installWantLog, string(logData))
	}
	rendered, err := os.ReadFile(filepath.Join(units, InstanceRespondServiceName(e)))
	if err != nil {
		t.Fatal(err)
	}
	golden := goldenUnit(t, root, e.Root, RespondServiceTempl, e.GetTimerIntervalMinutes())
	if !bytes.Equal(rendered, golden) {
		t.Fatalf("re-rendered respond unit differs from the sed golden:\nsed: %q\ngo: %q", golden, rendered)
	}
}

// A response session in flight holds the drain lock, so the guard
// inside the align step skips the restart with the standard note —
// the re-render still lands and the busy loop swaps itself between
// ticks. The queue is never restarted while it is busy.
func TestInstallRespondSkipsRestartWhileSessionInFlight(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	sysctlLog := stubRestartSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	root := t.TempDir()
	e, _, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("HOME", t.TempDir())
	// Take the drain lock the guard claims first — the shape a
	// response session leaves behind.
	held, err := AcquireDrainLock(&Env{LockFile: filepath.Join(config.StateQueueBase(), "mlhamel--factory", "queue.lock")})
	if err != nil || held == nil {
		t.Fatalf("could not take the drain lock for the fixture: %v %v", err, held)
	}
	defer held.Close()

	out, hint, err := Install(e)
	if err != nil || hint != "" {
		t.Fatalf("a busy queue never fails the install: err %v hint %q out:\n%s", err, hint, out)
	}
	if !strings.Contains(out, "skipped — a response session is in flight") {
		t.Fatalf("want the busy-skip line, got:\n%s", out)
	}
	if !strings.Contains(out, "swaps itself to the new binary between ticks") {
		t.Fatalf("the skip line says why it is safe, got:\n%s", out)
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logData), "--user restart") {
		t.Fatalf("a busy respond unit must not be restarted:\n%s", logData)
	}
	if string(logData) != installWantLog {
		t.Fatalf("systemctl calls beyond the probe are unexpected:\nwant: %q\ngot:  %q", installWantLog, string(logData))
	}
}

// TestInstallRendersConfiguredInterval pins the factory.toml-driven
// cadence (#679): timer_interval = 15 folds into the env through
// loadRepoConfig and renders the timer at *:0/15 — with the install
// phrase and the sed golden tracking the same 15 — while the default
// env keeps shipping the built-in 1-minute unit.
func TestInstallRendersConfiguredInterval(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_TIMER_INTERVAL", "")
	if err := os.WriteFile(filepath.Join(root, "factory.toml"), []byte("timer_interval = 15\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.LoadRepoConfig()
	if e.TimerInterval != "15" {
		t.Fatalf("the file value must fold into the env, got %q", e.TimerInterval)
	}
	out, _, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	if want := "the timer dispatches a pass every 15 minutes"; !strings.Contains(out, want) {
		t.Fatalf("install phrase must contain %q, got:\n%s", want, out)
	}
	rendered, err := os.ReadFile(filepath.Join(units, InstanceTimerName(e)))
	if err != nil {
		t.Fatal(err)
	}
	golden := goldenUnit(t, root, e.Root, TimerTemplateName, e.GetTimerIntervalMinutes())
	if !bytes.Equal(rendered, golden) {
		t.Fatalf("rendered timer differs from the 15-minute sed golden:\nsed: %q\ngo: %q", golden, rendered)
	}
	for _, want := range []string{"OnBootSec=15min", "OnCalendar=*:0/15"} {
		if !strings.Contains(string(rendered), want) {
			t.Fatalf("installed timer must contain %q:\n%s", want, rendered)
		}
	}
}

func TestInstallRendersUnitsAmpersandRoot(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := filepath.Join(t.TempDir(), "ro&ot")
	e, units, _ := systemdUnitEnv(t, root, tokenPath)

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	for _, unit := range []struct{ installed, template string }{
		{InstanceServiceName(e), ServiceTemplateName},
		{InstanceTimerName(e), TimerTemplateName},
		{InstanceRollupServiceName(e), RollupServiceTempl},
		{instanceRollupTimerName(e), RollupTimerTempl},
		{InstanceRespondServiceName(e), RespondServiceTempl},
		{InstanceTokensServiceName(e), TokensServiceTempl},
		{InstanceTokensTimerName(e), TokensTimerTempl},
	} {
		rendered, err := os.ReadFile(filepath.Join(units, unit.installed))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, e.Root, unit.template, e.GetTimerIntervalMinutes())
		if !bytes.Equal(rendered, golden) {
			t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", unit.installed, golden, rendered)
		}
	}
}

func TestInstallRendersServiceWorkingDirectory(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, InstanceServiceName(e)))
	if err != nil {
		t.Fatal(err)
	}
	want := "WorkingDirectory=" + root
	for _, line := range strings.Split(string(data), "\n") {
		if line == want {
			return
		}
	}
	t.Fatalf("rendered service unit has no %q line:\n%s", want, data)
}

func TestInstallWritesEnvFile(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("QUEUE_DEFAULT_BRANCH", "trunk")
	t.Setenv("QUEUE_LABEL_READY", "ready-lbl")
	t.Setenv("QUEUE_TIMER_INTERVAL", "15")

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, InstanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	// #726: the env file carries the stamp of the binary that rendered
	// it — here the test binary, resolved the same way the install did.
	self, err := SelfBinary()
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := StampFile(self)
	if err != nil {
		t.Fatal(err)
	}
	want := "# EnvironmentFile for systemd unit opencode-queue@mlhamel--factory\n" +
		"# Regenerated by every run of: factory install\n" +
		"QUEUE_REPO=mlhamel/factory\n" +
		"QUEUE_REPO_DIR=" + root + "\n" +
		"QUEUE_DEFAULT_BRANCH=trunk\n" +
		"QUEUE_LABEL_READY=ready-lbl\n" +
		// #699: an unset QUEUE_SANDBOX adopts the gvisor install default.
		"QUEUE_SANDBOX=gvisor\n" +
		"QUEUE_TIMER_INTERVAL=15\n" +
		EnvBinStampKey + "=" + FormatBinaryStamp(stamp) + "\n"
	if string(data) != want {
		t.Fatalf("env file:\nwant: %q\ngot:  %q", want, string(data))
	}
}

func TestInstallSeedsSandboxKnobs(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	readEnv := func() string {
		t.Helper()
		// Install fills e.Slug, so resolve the name at read time.
		data, err := os.ReadFile(filepath.Join(units, InstanceEnvName(e)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	install := func() {
		t.Helper()
		if _, _, err := Install(e); err != nil {
			t.Fatal(err)
		}
	}
	have := func(want ...string) {
		t.Helper()
		got := readEnv()
		for _, line := range want {
			if !strings.Contains(got, line) {
				t.Fatalf("env file missing %q:\n%s", line, got)
			}
		}
	}
	miss := func(not ...string) {
		t.Helper()
		got := readEnv()
		for _, line := range not {
			if strings.Contains(got, line) {
				t.Fatalf("env file unexpectedly has %q:\n%s", line, got)
			}
		}
	}

	t.Setenv("QUEUE_SANDBOX", "docker")
	t.Setenv("QUEUE_DOCKER_MEMORY", "4g")
	install()
	have("QUEUE_SANDBOX=docker\n", "QUEUE_DOCKER_MEMORY=4g\n")

	os.Unsetenv("QUEUE_DOCKER_MEMORY")
	os.Unsetenv("QUEUE_SANDBOX")
	out, _, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	have("QUEUE_SANDBOX=docker\n", "QUEUE_DOCKER_MEMORY=4g\n")
	if want := "queue: kept from the previous env file: QUEUE_DOCKER_MEMORY=4g, QUEUE_SANDBOX=docker\n"; !strings.Contains(out, want) {
		t.Fatalf("the kept-knobs note misses the preserved values, want %q:\n%s", want, out)
	}

	t.Setenv("QUEUE_SANDBOX", "gvisor")
	install()
	have("QUEUE_SANDBOX=gvisor\n", "QUEUE_DOCKER_MEMORY=4g\n")
	miss("QUEUE_SANDBOX=docker\n")

	os.Unsetenv("QUEUE_SANDBOX")
	install()
	have("QUEUE_SANDBOX=gvisor\n", "QUEUE_DOCKER_MEMORY=4g\n")

	// The host opt-out: a set-but-empty QUEUE_SANDBOX renders no
	// QUEUE_SANDBOX line and skips the gvisor preflight entirely —
	// docker is gone from PATH, so a preflight run here would die.
	t.Setenv("QUEUE_SANDBOX", "")
	if err := os.Remove(filepath.Join(bin, "docker")); err != nil {
		t.Fatal(err)
	}
	install()
	miss("QUEUE_SANDBOX=")
	have("QUEUE_DOCKER_MEMORY=4g\n")

	// #699: unset now adopts the gvisor install default — the old
	// host no-op is an explicit set-but-empty QUEUE_SANDBOX=.
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	os.Unsetenv("QUEUE_SANDBOX")
	install()
	have("QUEUE_SANDBOX=gvisor\n", "QUEUE_DOCKER_MEMORY=4g\n")
}

func TestInstallKeepsHandPatchedKnobs(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(units, InstanceEnvName(e))
	data, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	patched := strings.TrimRight(string(data), "\n") +
		"\nQUEUE_DOCKER_SCRIPT=" + root + "/docker/session-run.sh\n" +
		"QUEUE_DOCKER_MEMORY=4g\n" +
		"QUEUE_LABEL_TRIAGE=agent-ready\n" +
		"QUEUE_TOKEN_SECRET=hush\n"
	if err := os.WriteFile(envPath, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"QUEUE_DOCKER_SCRIPT=" + root + "/docker/session-run.sh\n",
		"QUEUE_DOCKER_MEMORY=4g\n",
		"QUEUE_LABEL_TRIAGE=agent-ready\n",
		"QUEUE_SANDBOX=gvisor\n",
		EnvBinStampKey + "=",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("the hand patch did not survive the reinstall, missing %q:\n%s", want, data)
		}
	}
	if got := string(data); strings.Contains(got, "QUEUE_TOKEN_SECRET=") {
		t.Fatalf("a key outside envFileKnobs carried forward:\n%s", got)
	}
	if !strings.Contains(out, "queue: kept from the previous env file: ") {
		t.Fatalf("the install output does not name the kept knobs:\n%s", out)
	}
	for _, want := range []string{"QUEUE_DOCKER_SCRIPT=", "QUEUE_DOCKER_MEMORY=4g", "QUEUE_LABEL_TRIAGE=agent-ready"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the kept-knobs note misses %q:\n%s", want, out)
		}
	}
	if got := out; strings.Contains(got, "QUEUE_TOKEN_SECRET=") {
		t.Fatalf("a key outside envFileKnobs reached the kept-knobs note:\n%s", got)
	}
}

// #699: the install default QUEUE_SANDBOX=gvisor must fail loudly —
// quoting the manual runsc recipe from docs/queue-docker.md — when the
// daemon cannot run it, and leave no env file behind. The fixture's
// default `docker info` reports runc only, no runsc.
func TestInstallGvisorDefaultDiesWithoutRunsc(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	t.Setenv("STUB_SANDBOX_INFO", "")
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	_, _, err := Install(e)
	if err == nil {
		t.Fatal("want the gvisor install default to die without runsc, got nil")
	}
	for _, want := range []string{
		"the gvisor mode (the install default, or explicit QUEUE_SANDBOX=gvisor) needs the runsc runtime registered in the docker daemon",
		"found: io.containerd.runc.v2, runc",
		"/usr/local/bin/runsc",
		"re-run: factory install once the daemon runs runsc",
		"export QUEUE_SANDBOX= (host, no sandbox) or QUEUE_SANDBOX=docker",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the runsc fix is missing %q:\n%s", want, err.Error())
		}
	}
	if _, err := os.Stat(filepath.Join(units, InstanceEnvName(e))); !os.IsNotExist(err) {
		t.Fatalf("the failed install must not write the env file: %v", err)
	}
}

func TestInstallGvisorPreflightDiesWhenDaemonUnreachable(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	t.Setenv("STUB_SANDBOX_INFO_FAIL", "1")
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	_, _, err := Install(e)
	if err == nil {
		t.Fatal("want the install to die when the docker daemon is unreachable, got nil")
	}
	for _, want := range []string{
		"the gvisor mode (the install default, or explicit QUEUE_SANDBOX=gvisor) needs the docker daemon",
		"Cannot connect to the Docker daemon",
		"check DOCKER_HOST",
		"export QUEUE_SANDBOX= (host, no sandbox) or QUEUE_SANDBOX=docker",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the daemon-down fix is missing %q:\n%s", want, err.Error())
		}
	}
	if _, err := os.Stat(filepath.Join(units, InstanceEnvName(e))); !os.IsNotExist(err) {
		t.Fatalf("the failed install must not write the env file: %v", err)
	}
}

func TestInstallPreflightDiesWithoutDockerCLI(t *testing.T) {
	// No docker stub on PATH at all: the gvisor default dies with the
	// exact manual steps instead of silently downgrading to host.
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	_, _, err := Install(e)
	if err == nil {
		t.Fatal("want the install to die without the docker CLI, got nil")
	}
	for _, want := range []string{
		"the gvisor mode (the install default, or explicit QUEUE_SANDBOX=gvisor) needs docker",
		"docker not on PATH",
		"install docker (docs/queue-docker.md), then re-run: factory install",
		"export QUEUE_SANDBOX= (host, no sandbox) or QUEUE_SANDBOX=docker",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the no-docker fix is missing %q:\n%s", want, err.Error())
		}
	}
	if _, err := os.Stat(filepath.Join(units, InstanceEnvName(e))); !os.IsNotExist(err) {
		t.Fatalf("the failed install must not write the env file: %v", err)
	}
}

func TestInstallDockerModeInstallsWithoutDockerAvailable(t *testing.T) {
	// The explicit docker opt-out installs even with no docker CLI
	// present — the preflight gates only the mode it writes into the
	// env file, so docker sessions fail noisily at run time they must
	// not silently downgrade here (#699 keeps docker first-class).
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("QUEUE_SANDBOX", "docker")
	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, InstanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "QUEUE_SANDBOX=docker\n") {
		t.Fatalf("env file misses the docker opt-out:\n%s", data)
	}
}

func TestInstallGvisorPreflightHonorsQueueDockerRuntime(t *testing.T) {
	// QUEUE_DOCKER_RUNTIME steers the preflight like the live sandbox
	// check: a custom runtime verifies against that name, not runsc.
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("QUEUE_DOCKER_RUNTIME", "kata")
	t.Setenv("STUB_SANDBOX_INFO", "version=29.10.1 runtimes=io.containerd.runc.v2 runc")

	_, _, err := Install(e)
	if err == nil {
		t.Fatal("want the install to die while kata is not registered, got nil")
	}
	if !strings.Contains(err.Error(), "QUEUE_SANDBOX=gvisor with QUEUE_DOCKER_RUNTIME=kata needs that runtime registered") {
		t.Fatalf("the custom-runtime miss must say so:\n%s", err.Error())
	}
	if _, err := os.Stat(filepath.Join(units, InstanceEnvName(e))); !os.IsNotExist(err) {
		t.Fatalf("the failed install must not write the env file: %v", err)
	}

	t.Setenv("STUB_SANDBOX_INFO", "version=29.10.1 runtimes=io.containerd.runc.v2 runc kata")
	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, InstanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"QUEUE_SANDBOX=gvisor\n", "QUEUE_DOCKER_RUNTIME=kata\n"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("env file misses %q:\n%s", want, data)
		}
	}
}

func TestInstallLingerHint(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, _, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("USER", "alice")

	out, hint, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	if out == "" {
		t.Fatal("want the stdout lines, got empty")
	}
	want := "queue: note — enable linger so the timer survives logout on this always-on PC:\n" +
		"queue:   sudo loginctl enable-linger \"alice\"\n"
	if hint != want {
		t.Fatalf("hint:\nwant: %q\ngot:  %q", want, hint)
	}
}

func TestInstallLingerHintIDFallback(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "exit 1")
	stubBin(t, bin, "id", "echo bob")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, _, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("USER", "")

	_, hint, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: note — enable linger so the timer survives logout on this always-on PC:\n" +
		"queue:   sudo loginctl enable-linger \"bob\"\n"
	if hint != want {
		t.Fatalf("hint:\nwant: %q\ngot:  %q", want, hint)
	}
}

func TestInstallSecondRepoKeepsFirst(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	units := filepath.Join(t.TempDir(), "units")
	first := &Env{Repo: "mlhamel/one", RepoDir: t.TempDir(), UnitDir: units, LogDir: t.TempDir(), TokenBin: tokenPath}
	second := &Env{Repo: "mlhamel/two", RepoDir: t.TempDir(), UnitDir: units, LogDir: t.TempDir(), TokenBin: tokenPath}

	if _, _, err := Install(first); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Install(second); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*Env{first, second} {
		for _, name := range []string{InstanceServiceName(e), InstanceTimerName(e), InstanceEnvName(e)} {
			if _, err := os.Stat(filepath.Join(units, name)); err != nil {
				t.Fatalf("%s: want present after both installs: %v", name, err)
			}
		}
	}
	for _, name := range []string{LegacyServiceName, LegacyTimerName} {
		if _, err := os.Stat(filepath.Join(units, name)); !os.IsNotExist(err) {
			t.Fatalf("%s: want absent (legacy units removed): %v", name, err)
		}
	}
}

func TestUninstallRemovesUnits(t *testing.T) {
	bin := stubPath(t)
	sysctlLog := stubSystemctl(t, bin)
	units := t.TempDir()
	logs := t.TempDir()
	e := &Env{UnitDir: units, LogDir: logs, Slug: "mlhamel--factory"}
	created := []string{
		filepath.Join(units, LegacyServiceName),
		filepath.Join(units, LegacyTimerName),
		filepath.Join(units, InstanceServiceName(e)),
		filepath.Join(units, InstanceTimerName(e)),
		filepath.Join(units, InstanceEnvName(e)),
		filepath.Join(units, InstanceRollupServiceName(e)),
		filepath.Join(units, instanceRollupTimerName(e)),
		filepath.Join(units, InstanceTokensServiceName(e)),
		filepath.Join(units, InstanceTokensTimerName(e)),
	}
	for _, path := range created {
		if err := os.WriteFile(path, []byte("unit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := Uninstall(e)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue: removed (logs kept: %s)\n", logs)
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	for _, path := range created {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s: want removed, stat err %v", path, statErr)
		}
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(logData) != uninstallWantLog {
		t.Fatalf("systemctl calls:\nwant: %q\ngot:  %q", uninstallWantLog, string(logData))
	}
}

func TestUninstallWithoutSystemctl(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	units := t.TempDir()
	logs := t.TempDir()
	e := &Env{UnitDir: units, LogDir: logs, Slug: "mlhamel--factory"}
	created := []string{
		filepath.Join(units, LegacyServiceName),
		filepath.Join(units, LegacyTimerName),
		filepath.Join(units, InstanceServiceName(e)),
		filepath.Join(units, InstanceTimerName(e)),
		filepath.Join(units, InstanceEnvName(e)),
		filepath.Join(units, InstanceRollupServiceName(e)),
		filepath.Join(units, instanceRollupTimerName(e)),
		filepath.Join(units, InstanceTokensServiceName(e)),
		filepath.Join(units, InstanceTokensTimerName(e)),
	}
	for _, path := range created {
		if err := os.WriteFile(path, []byte("unit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := Uninstall(e)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue: removed (logs kept: %s)\n", logs)
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	for _, path := range created {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s: want removed, stat err %v", path, statErr)
		}
	}
}

func TestInstallRemovesLegacyUnitsAndMigratesState(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	sysctlLog := stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Old state base (issue #135) is only named here to stage the
	// pre-rename fixture — MigrateLegacy derives it from HOME too.
	legacy := filepath.Join(home, ".local", "share", "factory", "queue-drain")
	oldState := filepath.Join(legacy, "mlhamel--factory")
	logDir := filepath.Join(t.TempDir(), "logs")
	state := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	for _, dir := range []string{oldState, filepath.Join(oldState, "logs"), logDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	legacyState := map[string]string{
		filepath.Join(oldState, "review-state.json"):                    `{"done":1}`,
		filepath.Join(oldState, "conflicts-state.json"):                 `{"x":1}`,
		filepath.Join(oldState, "logs", "issue-40-20261130-090000.log"): "log\n",
	}
	for path, body := range legacyState {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, units, _ := systemdUnitEnv(t, t.TempDir(), tokenPath)
	e.Root = state
	e.ReviewStateFile = filepath.Join(state, "review-state.json")
	e.ConflictsStateFile = filepath.Join(state, "conflicts-state.json")
	e.LogDir = logDir
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	created := []string{
		filepath.Join(units, LegacyServiceName+".d", "override.conf"),
		filepath.Join(units, LegacyServiceName),
		filepath.Join(units, LegacyTimerName),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.service"),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.timer"),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.env"),
		filepath.Join(units, "opencode-queue-drain-respond@mlhamel--factory.service"),
	}
	for _, path := range created {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("unit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, hint, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	if hint != "" {
		t.Fatalf("hint: want empty, got %q", hint)
	}
	if !containsFragment(out, "queue: migrated state from "+legacy) {
		t.Fatalf("output misses the migration notice, want fragment %q, got:\n%s", "queue: migrated state from "+legacy, out)
	}
	if !containsWholeLine(out, "queue: a rename pass in flight during this migration is not supported; if one was running, re-run: factory install once it exits") {
		t.Fatalf("want the in-flight notice line %q, got:\n%s", "queue: a rename pass in flight during this migration is not supported; if one was running, re-run: factory install once it exits", out)
	}
	moved := map[string]string{
		filepath.Join(oldState, "review-state.json"):                    e.ReviewStateFile,
		filepath.Join(oldState, "conflicts-state.json"):                 filepath.Join(state, "conflicts-state.json"),
		filepath.Join(oldState, "logs", "issue-40-20261130-090000.log"): filepath.Join(logDir, "issue-40-20261130-090000.log"),
	}
	for src, dst := range moved {
		data, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("%s: want migrated into %s: %v", src, dst, err)
		}
		if string(data) != legacyState[src] {
			t.Fatalf("%s: body changed: %q", dst, data)
		}
		if _, sameErr := os.Stat(src); !os.IsNotExist(sameErr) {
			t.Fatalf("%s: want moved away", src)
		}
	}
	for _, name := range []string{InstanceServiceName(e), InstanceTimerName(e), InstanceEnvName(e)} {
		if _, err := os.Stat(filepath.Join(units, name)); err != nil {
			t.Fatalf("%s: want installed: %v", name, err)
		}
	}
	for _, path := range created {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s: want removed, stat err %v", path, statErr)
		}
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	logs := string(logData)
	for _, name := range []string{
		"opencode-queue-drain@mlhamel--factory.timer",
		"opencode-queue-drain@mlhamel--factory.service",
		"opencode-queue-drain-respond@mlhamel--factory.service",
	} {
		if !strings.Contains(logs, "--user disable --now "+name+"\n") {
			t.Fatalf("systemctl log misses the disable of %s:\n%s", name, logs)
		}
	}
	if !strings.Contains(logs, "--user disable --now "+LegacyTimerName+" "+LegacyServiceName+"\n") {
		t.Fatalf("systemctl log misses the disable of the pre-rename pair:\n%s", logs)
	}
	if strings.Contains(logs, "--user enable --now opencode-queue-drain") {
		t.Fatalf("systemctl log enables a pre-rename unit:\n%s", logs)
	}
}

func TestUninstallRemovesLegacyInstanceFiles(t *testing.T) {
	bin := stubPath(t)
	sysctlLog := stubSystemctl(t, bin)
	units := t.TempDir()
	logs := t.TempDir()
	e := &Env{UnitDir: units, LogDir: logs, Slug: "mlhamel--factory"}
	created := []string{
		filepath.Join(units, LegacyServiceName+".d", "override.conf"),
		filepath.Join(units, LegacyServiceName),
		filepath.Join(units, LegacyTimerName),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.service"),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.timer"),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.env"),
		filepath.Join(units, "opencode-queue-drain-respond@mlhamel--factory.service"),
		filepath.Join(units, InstanceServiceName(e)),
		filepath.Join(units, InstanceTimerName(e)),
		filepath.Join(units, InstanceEnvName(e)),
		filepath.Join(units, InstanceRollupServiceName(e)),
		filepath.Join(units, instanceRollupTimerName(e)),
		filepath.Join(units, InstanceTokensServiceName(e)),
		filepath.Join(units, InstanceTokensTimerName(e)),
	}
	for _, path := range created {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("unit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := Uninstall(e); err != nil {
		t.Fatal(err)
	}
	for _, path := range created {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s: want removed, stat err %v", path, statErr)
		}
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	logsLog := string(logData)
	for _, name := range []string{"opencode-queue-drain@mlhamel--factory.timer", "opencode-queue-drain@mlhamel--factory.service", "opencode-queue-drain-respond@mlhamel--factory.service"} {
		if !strings.Contains(logsLog, "--user disable --now "+name+"\n") {
			t.Fatalf("systemctl log misses the disable of %s:\n%s", name, logsLog)
		}
	}
	if !strings.Contains(logsLog, "--user disable --now "+LegacyTimerName+" "+LegacyServiceName+"\n") {
		t.Fatalf("systemctl log misses the disable of the pre-rename pair:\n%s", logsLog)
	}
}
