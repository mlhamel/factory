package queuedrain

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var installWantLog = "--user disable --now opencode-queue-drain.timer opencode-queue-drain.service\n" +
	"--user daemon-reload\n" +
	"--user enable --now opencode-queue-drain@mlhamel--factory.timer\n"

var uninstallWantLog = "--user disable --now opencode-queue-drain@mlhamel--factory.timer opencode-queue-drain.timer\n" +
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

func goldenUnit(t *testing.T, root, name string) []byte {
	t.Helper()
	escaped := strings.ReplaceAll(root, "&", `\&`)
	out, err := exec.Command("sed", "s|@FACTORY_ROOT@|"+escaped+"|g", filepath.Join("templates", name)).Output()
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
	want := "systemctl not found — the per-repo units cannot be installed; the unit templates ship in the factory checkout (internal/queuedrain/templates)"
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
	if err.Error() != "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo" {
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

	out, hint, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	if hint != "" {
		t.Fatalf("hint: want empty, got %q", hint)
	}
	want := fmt.Sprintf(
		"queue-drain: installed — the timer runs a pass every 5 minutes\n"+
			"queue-drain: repo mlhamel/factory, checkout %s, instance %s\n"+
			"queue-drain: watch it: journalctl --user -u %s -f\n"+
			"queue-drain: run one pass now: make queue-drain\n",
		e.RepoDir, e.Slug, instanceServiceName(e))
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
	} {
		rendered, err := os.ReadFile(filepath.Join(units, unit.installed))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, unit.template)
		if !bytes.Equal(rendered, golden) {
			t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", unit.installed, golden, rendered)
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
	} {
		rendered, err := os.ReadFile(filepath.Join(units, unit.installed))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, unit.template)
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
	t.Setenv("QUEUE_DRAIN_DEFAULT_BRANCH", "trunk")
	t.Setenv("QUEUE_DRAIN_LABEL_READY", "ready-lbl")

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, instanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	want := "# EnvironmentFile for systemd unit opencode-queue-drain@mlhamel--factory\n" +
		"# Regenerated by every run of: make queue-drain-install\n" +
		"QUEUE_DRAIN_REPO=mlhamel/factory\n" +
		"QUEUE_DRAIN_REPO_DIR=" + root + "\n" +
		"QUEUE_DRAIN_DEFAULT_BRANCH=trunk\n" +
		"QUEUE_DRAIN_LABEL_READY=ready-lbl\n"
	if string(data) != want {
		t.Fatalf("env file:\nwant: %q\ngot:  %q", want, string(data))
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
	want := "queue-drain: note — enable linger so the timer survives logout on this always-on PC:\n" +
		"queue-drain:   sudo loginctl enable-linger \"alice\"\n"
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
	want := "queue-drain: note — enable linger so the timer survives logout on this always-on PC:\n" +
		"queue-drain:   sudo loginctl enable-linger \"bob\"\n"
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
	want := fmt.Sprintf("queue-drain: removed (logs kept: %s)\n", logs)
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
	want := fmt.Sprintf("queue-drain: removed (logs kept: %s)\n", logs)
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	for _, path := range created {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s: want removed, stat err %v", path, statErr)
		}
	}
}
