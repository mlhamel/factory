package main

import (
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queuedrain"
)

var drainedVerbs = []string{
	"run", "review", "install", "status", "list", "logs", "show",
	"uninstall", "clean", "respond", "respond-install", "respond-status",
	"respond-uninstall",
}

func TestRunQueueDrainCommandHelp(t *testing.T) {
	for _, cmd := range drainedVerbs {
		for _, flag := range []string{"--help", "-h"} {
			out, errMsg, code := Run([]string{"queue-drain", cmd, flag}, "factory", &queuedrain.Env{})
			if code != 0 || errMsg != "" || out == "" {
				t.Fatalf("%s %s: want exit 0 stdout, got exit %d stderr %q stdout %q",
					cmd, flag, code, errMsg, out)
			}
			if usage := queuedrain.CommandUsage(cmd); !strings.Contains(out, usage) {
				t.Fatalf("%s %s: stdout missing usage %q:\n%s", cmd, flag, usage, out)
			}
		}
	}
}

func TestRunQueueDrainUnknownVerbHelpIsTopUsage(t *testing.T) {
	_, errMsg, code := Run([]string{"queue-drain", "bogus", "--help"}, "factory", &queuedrain.Env{})
	if code != 2 || errMsg != drainUsageLine("factory queue-drain")+"\n" {
		t.Fatalf("want one-liner exit 2, got code %d stderr %q", code, errMsg)
	}
}

func TestRunQueueDrainZeroArgVerbsRejectExtras(t *testing.T) {
	cases := []struct {
		cmd  string
		argv string
	}{
		{"run", "run no such thing"},
		{"respond-status", "respond-status extras"},
	}
	for _, c := range cases {
		argv := append([]string{"queue-drain"}, strings.Fields(c.argv)...)
		out, errMsg, code := Run(argv, "factory", &queuedrain.Env{})
		want := "queue-drain: " + c.cmd + " takes no arguments\n" + queuedrain.CommandUsage(c.cmd) + "\n"
		if code != 1 || out != "" || errMsg != want {
			t.Fatalf("%s: want exit 1 stderr %q, got code %d stderr %q stdout %q",
				c.argv, want, code, errMsg, out)
		}
	}
}

func TestRunQueueDrainLogsRejectsSecondIssueNumber(t *testing.T) {
	_, errMsg, code := Run([]string{"queue-drain", "logs", "1", "2"}, "factory", &queuedrain.Env{})
	want := "queue-drain: logs takes a single issue number\n" +
		queuedrain.CommandUsage("logs") + "\n"
	if code != 1 || errMsg != want {
		t.Fatalf("want exit 1 stderr %q, got code %d stderr %q", want, code, errMsg)
	}
}

func TestRunQueueDrainReportVerbsRejectExtras(t *testing.T) {
	for _, cmd := range []string{"status", "list"} {
		out, errMsg, code := Run([]string{"queue-drain", cmd, "extra"}, "factory", &queuedrain.Env{UnitDir: t.TempDir()})
		want := "queue-drain: " + cmd + " takes no arguments\n" + queuedrain.CommandUsage(cmd) + "\n"
		if code != 1 || out != "" || errMsg != want {
			t.Fatalf("%s extra: want exit 1 stderr %q, got code %d stderr %q stdout %q",
				cmd, want, code, errMsg, out)
		}
	}
}
