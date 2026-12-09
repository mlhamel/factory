package queue

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func dispatchStubs(t *testing.T, data, bin, logDir string) {
	t.Helper()
	writeStubData(t, data, "rows-agent-ready", "41\n")
	t.Setenv("SYSTEMD_STUB_LOG", filepath.Join(logDir, "systemd-run.log"))
	stubBin(t, bin, "systemd-run", `if [ -n "$SYSTEMD_STUB_LOG" ]; then echo "systemd-run $*" >> "$SYSTEMD_STUB_LOG"; fi
exit 0`)
}

func drainTestEnv(t *testing.T, bin string) *Env {
	t.Helper()
	return drainEnv(t, bin)
}

func TestDispatchLaunchesTransientPass(t *testing.T) {
	bin, data := drainSetup(t)
	dispatchStubs(t, data, bin, filepath.Dir(bin))
	// A secret-shaped var and the systemd-injected vars exercise the
	// argv discipline: env values must never reach the systemd-run
	// argv, and the parent oneshot's journal identity must not be
	// forwarded to the transient pass.
	t.Setenv("QUEUE_GH_APP_TOKEN", "whisker-secret-do-not-log")
	t.Setenv("INVOCATION_ID", "parent-oneshot-invocation")
	t.Setenv("JOURNAL_STREAM", "1")
	t.Setenv("NOTIFY_SOCKET", "parent-oneshot-notify")
	e := drainTestEnv(t, bin)

	out, err := Dispatch(e)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "queue: dispatched a drain pass as a transient unit") ||
		!strings.Contains(out, "#41") {
		t.Fatalf("want dispatch notice naming issue #41, got %q", out)
	}

	log, err := envLog(t, "SYSTEMD_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for missing, want := range map[string]string{
		"user flag":      "--user",
		"transient flag": "--transient",
		"same-dir flag":  "--same-dir",
		"description":    "--description=factory queue drain pass — dispatched (ready issue #41)",
		// forwarded by bare name only: systemd-run reads the value
		// from this process's environment, so the launcher's argv
		// never carries "KEY=VALUE"
		"env forwarding":  "--setenv=GH_STUB_LOG",
		"token forwarded": "--setenv=QUEUE_GH_APP_TOKEN",
		"the pass verb":   " queue run",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("systemd-run log missing %s (%q):\n%s", missing, want, log)
		}
	}
	for leaked, want := range map[string]string{
		"secret value in argv":  "whisker-secret-do-not-log",
		"secret value with key": "--setenv=QUEUE_GH_APP_TOKEN=",
		"invocation identity":   "--setenv=INVOCATION_ID",
		"journal stream":        "--setenv=JOURNAL_STREAM",
		"notify socket":         "--setenv=NOTIFY_SOCKET",
		"fixed unit name":       "--unit=",
	} {
		if strings.Contains(log, want) {
			t.Fatalf("%s leaked into the systemd-run argv, log has %q:\n%s", leaked, want, log)
		}
	}
}

func TestDispatchSkipsWithoutReadyIssue(t *testing.T) {
	bin, data := drainSetup(t)
	writeStubData(t, data, "rows-agent-ready", "")
	t.Setenv("SYSTEMD_STUB_LOG", filepath.Join(filepath.Dir(bin), "systemd-run.log"))
	e := drainTestEnv(t, bin)

	out, err := Dispatch(e)
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("want quiet skip, got %q", out)
	}
	if log, err := envLog(t, "SYSTEMD_STUB_LOG"); err == nil && log != "" {
		t.Fatalf("no unit must be launched with nothing ready:\n%s", log)
	}
}

func TestDispatchSkipsWhenAllSlotsBusy(t *testing.T) {
	bin, data := drainSetup(t)
	dispatchStubs(t, data, bin, filepath.Dir(bin))
	e := drainTestEnv(t, bin)
	// Hold every slot's flock in-process: a full slot pool is a quiet
	// skip — dispatch probes the same flocks status reports from.
	held := make([]*os.File, 0, e.effectiveMaxParallel())
	t.Cleanup(func() {
		for _, f := range held {
			f.Close()
		}
	})
	for i := 0; i < e.effectiveMaxParallel(); i++ {
		f, err := os.OpenFile(e.slotLockPath(i), os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatalf("slot %d: hold: %v", i, err)
		}
		held = append(held, f)
	}

	out, err := Dispatch(e)
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("want quiet skip with a full slot pool, got %q", out)
	}
	if log, err := envLog(t, "SYSTEMD_STUB_LOG"); err == nil && log != "" {
		t.Fatalf("no unit must be launched with a full slot pool:\n%s", log)
	}
}

func TestDispatchDiesWithoutSystemdRun(t *testing.T) {
	bin, data := drainSetup(t)
	// drainSetup never stubs systemd-run, so the harness PATH has no
	// such binary: the pre-check passes, the launch dies loud — a
	// dispatcher that cannot hand the pass to systemd reports sick
	// (failed oneshot unit) rather than skipping quietly.
	writeStubData(t, data, "rows-agent-ready", "41\n")
	e := drainTestEnv(t, bin)

	_, err := Dispatch(e)
	if err == nil || !strings.Contains(err.Error(), "systemd-run") {
		t.Fatalf("want a systemd-run die, got %v", err)
	}
}

func TestDispatchDiesWhenGhFails(t *testing.T) {
	bin, data := drainSetup(t)
	writeStubData(t, data, "rows-agent-ready", "41\n")
	t.Setenv("GH_STUB_GQL_RC", "2")
	e := drainTestEnv(t, bin)

	_, err := Dispatch(e)
	if err == nil || !strings.Contains(err.Error(), "server refused the batched graphql query") {
		t.Fatalf("want the graphql failure surfaced, got %v", err)
	}
}
