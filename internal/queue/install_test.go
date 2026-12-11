package queue

import (
	"bytes"
	"fmt"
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
	"--user enable --now opencode-queue@mlhamel--factory.timer\n" +
	"--user enable --now opencode-queue-rollup@mlhamel--factory.timer\n"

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
	self, err := selfBinary()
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
	if err.Error() != "opencode not installed — re-run: make opencode-install" {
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
		"queue: installed — the timer dispatches a pass every 5 minutes, each pass its own systemd-run unit\n"+
			"queue: repo mlhamel/factory, checkout %s, instance %s\n"+
			"queue: watch it: journalctl --user -u '%s' -f\n"+
			"queue: run one pass now: factory queue run\n"+
			"queue: weekly rollup: %s appends the spend report to %s\n",
		e.RepoDir, e.Slug, passUnitPrefix(e.Slug)+"*.service", instanceRollupTimerName(e), filepath.Join(e.Root, "rollup.log"))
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
		{instanceServiceName(e), serviceTemplateName},
		{instanceTimerName(e), timerTemplateName},
		{instanceRollupServiceName(e), rollupServiceTempl},
		{instanceRollupTimerName(e), rollupTimerTempl},
	} {
		rendered, err := os.ReadFile(filepath.Join(units, unit.installed))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, e.Root, unit.template, e.timerIntervalMinutes())
		if !bytes.Equal(rendered, golden) {
			t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", unit.installed, golden, rendered)
		}
	}
	dispatcher, err := os.ReadFile(filepath.Join(units, instanceServiceName(e)))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^ExecStart=.* queue spawn$`).Match(dispatcher) {
		t.Fatalf("timer oneshot must dispatch the transient pass unit (ExecStart=… queue spawn), installed:\n%s", dispatcher)
	}
}

// TestInstallRendersConfiguredInterval pins the factory.toml-driven
// cadence (#679): timer_interval = 15 folds into the env through
// loadRepoConfig and renders the timer at *:0/15 — with the install
// phrase and the sed golden tracking the same 15 — while the default
// env keeps shipping the byte-identical 5-minute unit.
func TestInstallRendersConfiguredInterval(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_TIMER_INTERVAL", "")
	if err := os.WriteFile(filepath.Join(root, "factory.toml"), []byte("timer_interval = 15\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.loadRepoConfig()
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
	rendered, err := os.ReadFile(filepath.Join(units, instanceTimerName(e)))
	if err != nil {
		t.Fatal(err)
	}
	golden := goldenUnit(t, root, e.Root, timerTemplateName, e.timerIntervalMinutes())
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
	root := filepath.Join(t.TempDir(), "ro&ot")
	e, units, _ := systemdUnitEnv(t, root, tokenPath)

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	for _, unit := range []struct{ installed, template string }{
		{instanceServiceName(e), serviceTemplateName},
		{instanceTimerName(e), timerTemplateName},
		{instanceRollupServiceName(e), rollupServiceTempl},
		{instanceRollupTimerName(e), rollupTimerTempl},
	} {
		rendered, err := os.ReadFile(filepath.Join(units, unit.installed))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, e.Root, unit.template, e.timerIntervalMinutes())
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
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, instanceServiceName(e)))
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
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("QUEUE_DEFAULT_BRANCH", "trunk")
	t.Setenv("QUEUE_LABEL_READY", "ready-lbl")
	t.Setenv("QUEUE_TIMER_INTERVAL", "15")

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, instanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	want := "# EnvironmentFile for systemd unit opencode-queue@mlhamel--factory\n" +
		"# Regenerated by every run of: factory queue install\n" +
		"QUEUE_REPO=mlhamel/factory\n" +
		"QUEUE_REPO_DIR=" + root + "\n" +
		"QUEUE_DEFAULT_BRANCH=trunk\n" +
		"QUEUE_LABEL_READY=ready-lbl\n" +
		"QUEUE_TIMER_INTERVAL=15\n"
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
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	readEnv := func() string {
		t.Helper()
		// Install fills e.Slug, so resolve the name at read time.
		data, err := os.ReadFile(filepath.Join(units, instanceEnvName(e)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	t.Setenv("QUEUE_SANDBOX", "docker")
	t.Setenv("QUEUE_DOCKER_MEMORY", "4g")
	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"QUEUE_SANDBOX=docker\n", "QUEUE_DOCKER_MEMORY=4g\n"} {
		if !strings.Contains(readEnv(), want) {
			t.Fatalf("env file missing %q:\n%s", want, readEnv())
		}
	}

	os.Unsetenv("QUEUE_DOCKER_MEMORY")
	t.Setenv("QUEUE_SANDBOX", "gvisor")
	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	if got := readEnv(); !strings.Contains(got, "QUEUE_SANDBOX=gvisor\n") {
		t.Fatalf("gvisor seed missing:\n%s", got)
	}
	if got := readEnv(); strings.Contains(got, "QUEUE_DOCKER_MEMORY=") {
		t.Fatalf("a second install without QUEUE_DOCKER_MEMORY kept the knob:\n%s", got)
	}

	os.Unsetenv("QUEUE_SANDBOX")
	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	if got := readEnv(); strings.Contains(got, "QUEUE_SANDBOX=") {
		t.Fatalf("a second install without the host env kept QUEUE_SANDBOX:\n%s", got)
	}
}

func TestInstallLingerHint(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=no")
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
		for _, name := range []string{instanceServiceName(e), instanceTimerName(e), instanceEnvName(e)} {
			if _, err := os.Stat(filepath.Join(units, name)); err != nil {
				t.Fatalf("%s: want present after both installs: %v", name, err)
			}
		}
	}
	for _, name := range []string{legacyServiceName, legacyTimerName} {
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
		filepath.Join(units, legacyServiceName),
		filepath.Join(units, legacyTimerName),
		filepath.Join(units, instanceServiceName(e)),
		filepath.Join(units, instanceTimerName(e)),
		filepath.Join(units, instanceEnvName(e)),
		filepath.Join(units, instanceRollupServiceName(e)),
		filepath.Join(units, instanceRollupTimerName(e)),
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
		filepath.Join(units, legacyServiceName),
		filepath.Join(units, legacyTimerName),
		filepath.Join(units, instanceServiceName(e)),
		filepath.Join(units, instanceTimerName(e)),
		filepath.Join(units, instanceEnvName(e)),
		filepath.Join(units, instanceRollupServiceName(e)),
		filepath.Join(units, instanceRollupTimerName(e)),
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
		filepath.Join(units, legacyServiceName+".d", "override.conf"),
		filepath.Join(units, legacyServiceName),
		filepath.Join(units, legacyTimerName),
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
	if !containsWholeLine(out, "queue: a rename pass in flight during this migration is not supported; if one was running, re-run: factory queue install once it exits") {
		t.Fatalf("want the in-flight notice line %q, got:\n%s", "queue: a rename pass in flight during this migration is not supported; if one was running, re-run: factory queue install once it exits", out)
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
	for _, name := range []string{instanceServiceName(e), instanceTimerName(e), instanceEnvName(e)} {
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
	if !strings.Contains(logs, "--user disable --now "+legacyTimerName+" "+legacyServiceName+"\n") {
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
		filepath.Join(units, legacyServiceName+".d", "override.conf"),
		filepath.Join(units, legacyServiceName),
		filepath.Join(units, legacyTimerName),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.service"),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.timer"),
		filepath.Join(units, "opencode-queue-drain@mlhamel--factory.env"),
		filepath.Join(units, "opencode-queue-drain-respond@mlhamel--factory.service"),
		filepath.Join(units, instanceServiceName(e)),
		filepath.Join(units, instanceTimerName(e)),
		filepath.Join(units, instanceEnvName(e)),
		filepath.Join(units, instanceRollupServiceName(e)),
		filepath.Join(units, instanceRollupTimerName(e)),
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
	if !strings.Contains(logsLog, "--user disable --now "+legacyTimerName+" "+legacyServiceName+"\n") {
		t.Fatalf("systemctl log misses the disable of the pre-rename pair:\n%s", logsLog)
	}
}
