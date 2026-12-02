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

const systemctlWantLog = "--user daemon-reload\n--user enable --now opencode-queue-drain.timer\n"

func fixtureRepoTemplates(t *testing.T, root string) {
	t.Helper()
	opDir := filepath.Join(root, "opencode")
	if err := os.MkdirAll(opDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"opencode-queue-drain.service", "opencode-queue-drain.timer"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "opencode", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(opDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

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
	out, err := exec.Command("sed", "s|@FACTORY_ROOT@|"+escaped+"|g", filepath.Join(root, "opencode", name)).Output()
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
	root := t.TempDir()
	fixtureRepoTemplates(t, root)
	_, _, err := Install(&Env{Repo: "mlhamel/factory", RepoDir: root, TokenBin: tokenPath})
	if err == nil {
		t.Fatal("want die, got nil")
	}
	want := fmt.Sprintf("systemctl not found — copy %s and %s to ~/.config/systemd/user/ by hand",
		filepath.Join(root, "opencode", "opencode-queue-drain.service"),
		filepath.Join(root, "opencode", "opencode-queue-drain.timer"))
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
	fixtureRepoTemplates(t, root)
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
			"queue-drain: repo mlhamel/factory, checkout %s\n"+
			"queue-drain: watch it: journalctl --user -u opencode-queue-drain.service -f\n"+
			"queue-drain: run one pass now: make queue-drain\n", e.RepoDir)
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(logData) != systemctlWantLog {
		t.Fatalf("systemctl calls:\nwant: %q\ngot:  %q", systemctlWantLog, string(logData))
	}
	for _, name := range []string{"opencode-queue-drain.service", "opencode-queue-drain.timer"} {
		rendered, err := os.ReadFile(filepath.Join(units, name))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, name)
		if !bytes.Equal(rendered, golden) {
			t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", name, golden, rendered)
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
	fixtureRepoTemplates(t, root)
	e, units, _ := systemdUnitEnv(t, root, tokenPath)

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"opencode-queue-drain.service", "opencode-queue-drain.timer"} {
		rendered, err := os.ReadFile(filepath.Join(units, name))
		if err != nil {
			t.Fatal(err)
		}
		golden := goldenUnit(t, root, name)
		if !bytes.Equal(rendered, golden) {
			t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", name, golden, rendered)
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
	fixtureRepoTemplates(t, root)
	e, units, _ := systemdUnitEnv(t, root, tokenPath)

	if _, _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(units, "opencode-queue-drain.service"))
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

func TestInstallLingerHint(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	root := t.TempDir()
	fixtureRepoTemplates(t, root)
	e, _, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("USER", "alice")

	out, hint, err := Install(e)
	if err != nil {
		t.Fatal(err)
	}
	if out == "" {
		t.Fatal("want the four stdout lines, got empty")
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
	fixtureRepoTemplates(t, root)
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

func TestUninstallRemovesUnits(t *testing.T) {
	bin := stubPath(t)
	sysctlLog := stubSystemctl(t, bin)
	units := t.TempDir()
	logs := t.TempDir()
	unitService := filepath.Join(units, serviceName)
	unitTimer := filepath.Join(units, timerName)
	for _, path := range []string{unitService, unitTimer} {
		if err := os.WriteFile(path, []byte("unit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := Uninstall(&Env{UnitDir: units, LogDir: logs})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue-drain: removed (logs kept: %s)\n", logs)
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	for _, path := range []string{unitService, unitTimer} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s: want removed, stat err %v", path, statErr)
		}
	}
	logData, err := os.ReadFile(sysctlLog)
	if err != nil {
		t.Fatal(err)
	}
	wantLog := "--user disable --now opencode-queue-drain.timer\n--user daemon-reload\n"
	if string(logData) != wantLog {
		t.Fatalf("systemctl calls:\nwant: %q\ngot:  %q", wantLog, string(logData))
	}
}

func TestUninstallWithoutSystemctl(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	units := t.TempDir()
	logs := t.TempDir()
	unitService := filepath.Join(units, serviceName)
	unitTimer := filepath.Join(units, timerName)
	for _, path := range []string{unitService, unitTimer} {
		if err := os.WriteFile(path, []byte("unit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out, err := Uninstall(&Env{UnitDir: units, LogDir: logs})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue-drain: removed (logs kept: %s)\n", logs)
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	for _, path := range []string{unitService, unitTimer} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s: want removed, stat err %v", path, statErr)
		}
	}
}
