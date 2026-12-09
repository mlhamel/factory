package main

import (
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
)

var drainedVerbs = []string{
	"run", "dispatch", "review", "install", "status", "list", "logs",
	"show", "uninstall", "clean", "config", "respond", "respond-install",
	"respond-restart", "respond-status", "respond-uninstall",
}

func TestRunQueueCommandHelp(t *testing.T) {
	for _, cmd := range drainedVerbs {
		for _, flag := range []string{"--help", "-h"} {
			out, errMsg, code := Run([]string{"queue", cmd, flag}, "factory", &queue.Env{})
			if code != 0 || errMsg != "" || out == "" {
				t.Fatalf("%s %s: want exit 0 stdout, got exit %d stderr %q stdout %q",
					cmd, flag, code, errMsg, out)
			}
			if usage := queue.CommandUsage(cmd); !strings.Contains(out, usage) {
				t.Fatalf("%s %s: stdout missing usage %q:\n%s", cmd, flag, usage, out)
			}
		}
	}
}

func TestRunQueueUnknownVerbHelpIsTopUsage(t *testing.T) {
	_, errMsg, code := Run([]string{"queue", "bogus", "--help"}, "factory", &queue.Env{})
	if code != 2 || errMsg != drainUsageLine("factory queue")+"\n" {
		t.Fatalf("want one-liner exit 2, got code %d stderr %q", code, errMsg)
	}
}

func TestRunQueueZeroArgVerbsRejectExtras(t *testing.T) {
	cases := []struct {
		cmd     string
		argv    string
		wantMsg string
	}{
		{"run", "run no such thing", "run: expected one issue number"},
		{"dispatch", "dispatch extras", "dispatch takes no arguments"},
		{"respond-status", "respond-status extras", "respond-status takes no arguments"},
	}
	for _, c := range cases {
		argv := append([]string{"queue"}, strings.Fields(c.argv)...)
		out, errMsg, code := Run(argv, "factory", &queue.Env{})
		want := "queue: " + c.wantMsg + "\n" + queue.CommandUsage(c.cmd) + "\n"
		if code != 1 || out != ctxLine("") || errMsg != want {
			t.Fatalf("%s: want exit 1 stderr %q stdout %q, got code %d stderr %q stdout %q",
				c.argv, want, ctxLine(""), code, errMsg, out)
		}
	}
}

func TestRunQueueLogsRejectsSecondIssueNumber(t *testing.T) {
	_, errMsg, code := Run([]string{"queue", "logs", "1", "2"}, "factory", &queue.Env{})
	want := "queue: logs takes a single issue number\n" +
		queue.CommandUsage("logs") + "\n"
	if code != 1 || errMsg != want {
		t.Fatalf("want exit 1 stderr %q, got code %d stderr %q", want, code, errMsg)
	}
}

func TestRunQueueReportVerbsRejectExtras(t *testing.T) {
	for _, cmd := range []string{"status", "list"} {
		out, errMsg, code := Run([]string{"queue", cmd, "extra"}, "factory", &queue.Env{UnitDir: t.TempDir()})
		want := "queue: " + cmd + " takes no arguments\n" + queue.CommandUsage(cmd) + "\n"
		if code != 1 || out != ctxLine("") || errMsg != want {
			t.Fatalf("%s extra: want exit 1 stderr %q stdout %q, got code %d stderr %q stdout %q",
				cmd, want, ctxLine(""), code, errMsg, out)
		}
	}
}
