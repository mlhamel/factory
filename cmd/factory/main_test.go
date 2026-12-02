package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queuedrain"
)

func drainUsageLine(label string) string {
	return "usage: " + label + " {run|review|install|status|list|logs|show|uninstall|clean} [--help]"
}

func TestRunNoArgsShowsTopUsageExit2(t *testing.T) {
	out, errMsg, code := Run(nil, "factory", &queuedrain.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
	if out != topUsage {
		t.Fatalf("stdout must be the top-level usage:\nwant: %q\ngot:  %q", topUsage, out)
	}
}

func TestRunHelpFlagsShowTopUsageExit0(t *testing.T) {
	for _, argv := range [][]string{{"-h"}, {"--help"}} {
		out, errMsg, code := Run(argv, "factory", &queuedrain.Env{})
		if code != 0 {
			t.Fatalf("%v: exit code: want 0, got %d", argv, code)
		}
		if errMsg != "" || out != topUsage {
			t.Fatalf("%v: mismatched output", argv)
		}
	}
}

func TestRunUnknownTopCommand(t *testing.T) {
	out, errMsg, code := Run([]string{"bogus"}, "factory", &queuedrain.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	if errMsg != topUsage {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", topUsage, errMsg)
	}
}

func TestRunQueueDrainNoArgsShowsFullHelpExit2(t *testing.T) {
	out, errMsg, code := Run([]string{"queue-drain"}, "factory", &queuedrain.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
	if out != queuedrain.Help() {
		t.Fatal("stdout must be the embedded help text")
	}
	if !strings.Contains(out, "factory queue-drain — the agent task queue drainer") {
		t.Fatal("help body must begin with the queue-drain prose block")
	}
}

func TestRunQueueDrainHelpFlagsExit0(t *testing.T) {
	for _, argv := range [][]string{{"-h"}, {"--help"}} {
		out, errMsg, code := Run([]string{"queue-drain", string(argv[0])}, "factory", &queuedrain.Env{})
		if code != 0 {
			t.Fatalf("%v: exit code: want 0, got %d", argv, code)
		}
		if errMsg != "" || out != queuedrain.Help() {
			t.Fatalf("%v: mismatched output", argv)
		}
	}
}

func TestRunDrainUnknownCommand(t *testing.T) {
	label := "factory queue-drain"
	out, errMsg, code := Run([]string{"queue-drain", "bogus"}, "factory", &queuedrain.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := drainUsageLine(label) + "\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunCleanUnknownArgDies(t *testing.T) {
	out, errMsg, code := Run([]string{"queue-drain", "clean", "--force"}, "factory", &queuedrain.Env{})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := "queue-drain: clean: unknown argument '--force' (usage: factory queue-drain clean [--apply])\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunCleanApplyRunsExit0(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "pgrep"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(t.TempDir(), "gh-app-token")
	if err := os.WriteFile(tokenPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &queuedrain.Env{Repo: "x/y", TokenBin: tokenPath, LockFile: filepath.Join(t.TempDir(), "queue-drain.lock")}
	out, errMsg, code := Run([]string{"queue-drain", "clean", "--apply"}, "factory", e)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
}

func TestRunShowDiesExit1(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	out, errMsg, code := Run([]string{"queue-drain", "show", "abc"}, "factory", &queuedrain.Env{})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := "queue-drain: usage: factory queue-drain show <issue-number>\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunLogsDiesExit1(t *testing.T) {
	logDir := t.TempDir()
	out, errMsg, code := Run([]string{"queue-drain", "logs", "7"}, "factory", &queuedrain.Env{LogDir: logDir})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := "queue-drain: no log file for issue #7\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunLogsFollowOverrideGetsLine(t *testing.T) {
	orig := follow
	defer func() { follow = orig }()
	follow = nil
	logDir := t.TempDir()
	writeLog := func(n string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(logDir, "issue-"+n+"-20261130-101500.log"), []byte("log\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLog("7")
	out, errMsg, code := Run([]string{"queue-drain", "logs", "7"}, "factory", &queuedrain.Env{LogDir: logDir})
	if code != 0 || errMsg != "" {
		t.Fatalf("code %d stderr %q", code, errMsg)
	}
	want := "queue-drain: tailing " + filepath.Join(logDir, "issue-7-20261130-101500.log") + " (Ctrl-C to stop)\n"
	if out != want {
		t.Fatalf("stdout:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunLogsFollowOverrideStreams(t *testing.T) {
	orig := follow
	defer func() { follow = orig }()
	logDir := t.TempDir()
	path := filepath.Join(logDir, "issue-7-20261130-101500.log")
	if err := os.WriteFile(path, []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tailLine := "queue-drain: tailing " + path + " (Ctrl-C to stop)\n"
	follow = func(line, file string) int {
		if line != tailLine || file != path {
			t.Errorf("follow got line %q file %q", line, file)
		}
		return 9
	}
	_, errMsg, code := Run([]string{"queue-drain", "logs", "7"}, "factory", &queuedrain.Env{LogDir: logDir})
	if code != 9 {
		t.Fatalf("exit code: want 9 from the overridden follow, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
}

func TestRunStatusDelegates(t *testing.T) {
	e := &queuedrain.Env{UnitDir: t.TempDir()}
	out, errMsg, code := Run([]string{"queue-drain", "status"}, "factory", e)
	if errMsg != "" || code != 0 {
		t.Fatalf("stderr %q, code %d", errMsg, code)
	}
	want := "queue drainer: not installed — re-run: make queue-drain-install\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunListDieError(t *testing.T) {
	out, errMsg, code := Run([]string{"queue-drain", "list"}, "factory", &queuedrain.Env{Repo: "x/y"})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	if !strings.HasPrefix(errMsg, "queue-drain: ") {
		t.Fatalf("stderr must die-prefix, got %q", errMsg)
	}
}
