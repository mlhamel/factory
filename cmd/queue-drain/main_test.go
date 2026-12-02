package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queuedrain"
)

func helpUsageLine(self string) string {
	return "usage: " + self + " {run|review|install|status|list|logs|show|uninstall|clean} [--help]"
}

func TestRunNoArgsShowsHelpExit2(t *testing.T) {
	out, errMsg, code := Run(nil, "queue-drain.sh", &queuedrain.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
	if out != queuedrain.Help() {
		t.Fatal("stdout must be the embedded help text")
	}
	if !strings.Contains(out, "queue-drain.sh — the agent task queue drainer") {
		t.Fatal("help body must begin with the queue-drain prose block")
	}
}

func TestRunHelpFlagsExit0(t *testing.T) {
	for _, argv := range [][]string{{"-h"}, {"--help"}} {
		out, errMsg, code := Run(argv, "queue-drain.sh", &queuedrain.Env{})
		if code != 0 {
			t.Fatalf("%v: exit code: want 0, got %d", argv, code)
		}
		if errMsg != "" || out != queuedrain.Help() {
			t.Fatalf("%v: mismatched output", argv)
		}
	}
}

func TestRunUnknownCommand(t *testing.T) {
	out, errMsg, code := Run([]string{"bogus"}, "q.sh", &queuedrain.Env{})
	if code != 2 {
		t.Fatalf("exit code: want 2, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := helpUsageLine("q.sh") + "\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunNotImplementedCommands(t *testing.T) {
	for _, cmd := range []string{"run", "review"} {
		out, errMsg, code := Run([]string{cmd}, "queue-drain.sh", &queuedrain.Env{})
		if code != 2 {
			t.Fatalf("%s: exit code: want 2, got %d", cmd, code)
		}
		if out != "" {
			t.Fatalf("%s: stdout: want empty, got %q", cmd, out)
		}
		want := "queue-drain: " + cmd + " is not implemented in the Go spike — use opencode/queue-drain.sh\n"
		if errMsg != want {
			t.Fatalf("%s: stderr:\nwant: %q\ngot:  %q", cmd, want, errMsg)
		}
	}
}

func TestRunCleanUnknownArgDies(t *testing.T) {
	out, errMsg, code := Run([]string{"clean", "--force"}, "queue-drain.sh", &queuedrain.Env{})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := "queue-drain: clean: unknown argument '--force' (usage: opencode/queue-drain.sh clean [--apply])\n"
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
	out, errMsg, code := Run([]string{"clean", "--apply"}, "queue-drain.sh", e)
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
	out, errMsg, code := Run([]string{"show", "abc"}, "queue-drain.sh", &queuedrain.Env{})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := "queue-drain: usage: queue-drain.sh show <issue-number>\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestRunLogsDiesExit1(t *testing.T) {
	logDir := t.TempDir()
	out, errMsg, code := Run([]string{"logs", "7"}, "queue-drain.sh", &queuedrain.Env{LogDir: logDir})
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
	out, errMsg, code := Run([]string{"logs", "7"}, "queue-drain.sh", &queuedrain.Env{LogDir: logDir})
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
	_, errMsg, code := Run([]string{"logs", "7"}, "queue-drain.sh", &queuedrain.Env{LogDir: logDir})
	if code != 9 {
		t.Fatalf("exit code: want 9 from the overridden follow, got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty, got %q", errMsg)
	}
}

func TestRunStatusDelegates(t *testing.T) {
	e := &queuedrain.Env{UnitDir: t.TempDir()}
	out, errMsg, code := Run([]string{"status"}, "queue-drain.sh", e)
	if errMsg != "" || code != 0 {
		t.Fatalf("stderr %q, code %d", errMsg, code)
	}
	want := "queue drainer: not installed — re-run: make queue-drain-install\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestRunListDieError(t *testing.T) {
	out, errMsg, code := Run([]string{"list"}, "queue-drain.sh", &queuedrain.Env{Repo: "x/y"})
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
