package main

import (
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
	for _, cmd := range []string{"run", "review", "install", "logs", "show", "uninstall", "clean"} {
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
