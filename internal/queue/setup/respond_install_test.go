package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
)

func TestRespondInstallGolden(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubSystemctl(t, bin)
	stubBin(t, bin, "loginctl", "echo Linger=yes")
	stubSandboxRunsc(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	t.Setenv("QUEUE_WATCH_SECONDS", "30")

	out, hint, err := RespondInstall(e)
	if err != nil {
		t.Fatalf("RespondInstall: %v\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("with linger the hint is empty, got %q", hint)
	}
	if !strings.Contains(out, "queue respond: installed") {
		t.Fatalf("the install does not announce itself, got:\n%s", out)
	}
	respond := queue.InstanceRespondServiceName(e)
	if respond != "opencode-queue-respond@mlhamel--factory.service" {
		t.Fatalf("unit name: %q", respond)
	}
	rendered, err := os.ReadFile(filepath.Join(units, respond))
	if err != nil {
		t.Fatal(err)
	}
	golden := goldenUnit(t, root, e.Root, queue.RespondServiceTempl, e.TimerIntervalMinutes())
	if !bytes.Equal(rendered, golden) {
		t.Fatalf("rendered %s differs from sed golden:\nsed: %q\ngo:  %q", respond, golden, rendered)
	}
	data, err := os.ReadFile(filepath.Join(units, queue.InstanceEnvName(e)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "QUEUE_WATCH_SECONDS=30") {
		t.Fatalf("the env file misses the watch knob:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(units, queue.InstanceServiceName(e))); err == nil {
		t.Fatalf("installing the responder must not install the drainer units")
	}
	if _, err := os.Stat(filepath.Join(units, queue.InstanceTimerName(e))); err == nil {
		t.Fatalf("installing the responder must not install the timer")
	}
	sLog, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon-reload", "enable --now " + respond} {
		if !strings.Contains(sLog, want) {
			t.Errorf("systemctl log misses %q:\n%s", want, sLog)
		}
	}
}

func TestRespondInstallMissingSystemctl(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	_, _, err := RespondInstall(&queue.Env{RepoDir: t.TempDir(), TokenBin: tokenPath, UnitDir: t.TempDir(), LogDir: t.TempDir()})
	if err == nil {
		t.Fatal("want die without systemctl, got nil")
	}
	if !strings.Contains(err.Error(), "systemctl not found") {
		t.Fatalf("error: %v", err)
	}
}

func TestRespondStatusNotInstalled(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	e := &queue.Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, code := queue.RespondStatus(e)
	want := queue.RespondNotInstalledLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestRespondStatusRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	e := &queue.Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, queue.InstanceRespondServiceName(e)), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := queue.RespondStatus(e)
	want := "queue respond: service active\n" + queue.RespondRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// #726: the respond page warns when the shared env file's stamp
// drifted from the binary on disk, and heals with a respond
// re-install.
func TestRespondStatusBinaryDriftWarns(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	e := &queue.Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	fakeBin := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(fakeBin, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	stampedEnvFixture(t, e, fakeBin)
	if err := os.WriteFile(fakeBin, []byte("old binary, upgraded"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, queue.InstanceRespondServiceName(e)), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := queue.RespondStatus(e)
	want := "queue respond: service active\n" +
		"queue: binary drift — " + queue.InstanceRespondServiceName(e) + " rendered by an older factory binary — heal: factory respond install\n" +
		queue.RespondRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestRespondStatusQuietWhenStampMatches(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	e := &queue.Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	// The stamp is taken from the binary as it stands — nothing edits
	// it afterwards, so the check must stay quiet.
	stampedEnvFixture(t, e, formerBinary(t))
	if err := os.WriteFile(filepath.Join(e.UnitDir, queue.InstanceRespondServiceName(e)), []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := queue.RespondStatus(e)
	want := "queue respond: service active\n" + queue.RespondRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestRespondUninstallKeepsDrainer(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	logPath := stubSystemctl(t, bin)
	root := t.TempDir()
	e, units, _ := systemdUnitEnv(t, root, tokenPath)
	respond := queue.InstanceRespondServiceName(e)
	timer := queue.InstanceTimerName(e)
	envName := queue.InstanceEnvName(e)
	// Issue #135: stage the pre-rename respond instance to prove
	// respond uninstall clears it too.
	legacyRespond := "opencode-queue-drain-respond@" + e.Slug + ".service"
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{respond, timer, envName, legacyRespond} {
		if err := os.WriteFile(filepath.Join(units, name), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := RespondUninstall(e)
	if err != nil {
		t.Fatalf("RespondUninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(units, respond)); err == nil {
		t.Fatalf("the respond unit file is not removed:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(units, legacyRespond)); !os.IsNotExist(err) {
		t.Fatalf("the pre-rename respond unit file is not removed: %v", err)
	}
	for _, kept := range []string{timer, envName} {
		if _, err := os.Stat(filepath.Join(units, kept)); err != nil {
			t.Fatalf("RespondUninstall must keep %s: %v", kept, err)
		}
	}
	sLog, err := envLog(t, "SYSTEMCTL_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sLog, "disable --now "+respond) {
		t.Fatalf("systemctl log misses the respond disable:\n%s", sLog)
	}
	_ = logPath
}
