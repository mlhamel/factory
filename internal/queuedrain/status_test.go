package queuedrain

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStatusNotInstalled(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)

	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, code := Status(e)
	want := notInstalledLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// legacySystemctlStubBody is systemctlStubBody plus invocation logging,
// to assert the legacy unit names are what systemd is asked about.
const legacySystemctlStubBody = `if [ "$1 $2" = "--user is-active" ]; then
  echo "$*" >> "$SYSTEMCTL_LOG"
  echo "$SYSTEMCTL_ACTIVE"
  exit 0
fi
if [ "$1 $2" = "--user show" ]; then
  echo "$*" >> "$SYSTEMCTL_LOG"
  echo "$SYSTEMCTL_RESULT"
  exit 0
fi`

func TestStatusLegacyUnitsRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", legacySystemctlStubBody)
	t.Setenv("SYSTEMCTL_LOG", t.TempDir()+"/systemctl.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "2\n")
	writeStubData(t, data, "count-agent-working", "0\n")
	writeStubData(t, data, "count-needs-human", "0\n")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, legacyTimerName)
	out, code := Status(e)
	want := "queue drainer: timer active, last run success\n" +
		"queue drainer: 2 ready, 0 working, 0 blocked\n" +
		legacyRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("SYSTEMCTL_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"--user is-active " + legacyTimerName,
		"--user show " + legacyServiceName + " -p Result --value",
	} {
		if !containsLine(string(log), wantLine) {
			t.Fatalf("systemctl invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
}

func TestStatusLegacyUnitsNotRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", legacySystemctlStubBody)
	t.Setenv("SYSTEMCTL_LOG", t.TempDir()+"/systemctl.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	t.Setenv("SYSTEMCTL_RESULT", "")
	stubGhData(t)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, legacyTimerName)
	out, code := Status(e)
	want := "queue drainer: timer unknown, last run never ran\n" +
		"queue drainer: ? ready, ? working, ? blocked\n" +
		legacyNotRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusCountsUnknown(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	t.Setenv("SYSTEMCTL_RESULT", "")
	stubGhData(t)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue drainer: timer unknown, last run never ran\n" +
		"queue drainer: ? ready, ? working, ? blocked\n" +
		"queue drainer: not running — re-run: make queue-drain-install\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusFull(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-needs-human", "2\n")

	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue drainer: timer active, last run success\n" +
		"queue drainer: 3 ready, 1 working, 2 blocked\n" +
		"queue drainer: running (a pass every 5 minutes)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"agent-ready", "agent-working", "needs-human"} {
		wantLine := fmt.Sprintf("gh issue list --repo mlhamel/factory --label %s --limit 100 --json number --jq length", label)
		if !containsLine(string(log), wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
}

func TestStatusCustomLabels(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-rdy", "5\n")
	writeStubData(t, data, "count-wrk", "2\n")
	writeStubData(t, data, "count-blk", "1\n")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   Labels{Ready: "rdy", Working: "wrk", Done: "dun", NeedsHuman: "blk"},
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue drainer: timer active, last run success\n" +
		"queue drainer: 5 ready, 2 working, 1 blocked\n" +
		"queue drainer: running (a pass every 5 minutes)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"rdy", "wrk", "blk"} {
		wantLine := fmt.Sprintf("gh issue list --repo mlhamel/factory --label %s --limit 100 --json number --jq length", label)
		if !containsLine(string(log), wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
}
