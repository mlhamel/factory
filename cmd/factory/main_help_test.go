package main

import (
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
)

var drainedVerbs = []string{
	"run", "spawn", "review", "install", "status", "list", "logs", "show",
	"uninstall", "clean", "config", "respond", "respond install",
	"respond restart", "respond status", "respond uninstall",
}

func TestRunQueueCommandHelp(t *testing.T) {
	for _, cmd := range drainedVerbs {
		for _, flag := range []string{"--help", "-h"} {
			// The CLI tokenizes; spaced compounds arrive as separate
			// argv words ("factory respond install --help").
			args := append(strings.Split(cmd, " "), flag)
			out, errMsg, code := Run(args, "factory", &queue.Env{})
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
	// `factory bogus --help` answers with the full top-level usage on
	// stderr and exit 2 — no unknown verb has a help page.
	out, errMsg, code := Run([]string{"bogus", "--help"}, "factory", &queue.Env{})
	if code != 2 || out != "" || errMsg != topUsage {
		t.Fatalf("want empty stdout, topUsage on stderr, exit 2, got code %d stdout %q stderr %q",
			code, out, errMsg)
	}
}

func TestRunQueueZeroArgVerbsRejectExtras(t *testing.T) {
	cases := []struct {
		cmd     string
		argv    string
		wantMsg string
	}{
		{"run", "run no such thing", "run: expected one issue number"},
		{"respond status", "respond status extras", "respond status takes no arguments"},
	}
	for _, c := range cases {
		argv := strings.Fields(c.argv)
		out, errMsg, code := Run(argv, "factory", &queue.Env{})
		want := "queue: " + c.wantMsg + "\n" + queue.CommandUsage(c.cmd) + "\n"
		if code != 1 || out != ctxLine("") || errMsg != want {
			t.Fatalf("%s: want exit 1 stderr %q stdout %q, got code %d stderr %q stdout %q",
				c.argv, want, ctxLine(""), code, errMsg, out)
		}
	}
}

func TestRunQueueLogsRejectsSecondIssueNumber(t *testing.T) {
	_, errMsg, code := Run([]string{"logs", "1", "2"}, "factory", &queue.Env{})
	want := "queue: logs takes a single issue number\n" +
		queue.CommandUsage("logs") + "\n"
	if code != 1 || errMsg != want {
		t.Fatalf("want exit 1 stderr %q, got code %d stderr %q", want, code, errMsg)
	}
}

func TestRunQueueReportVerbsRejectExtras(t *testing.T) {
	for _, cmd := range []string{"status", "list"} {
		out, errMsg, code := Run([]string{cmd, "extra"}, "factory", &queue.Env{UnitDir: t.TempDir()})
		want := "queue: " + cmd + " takes no arguments\n" + queue.CommandUsage(cmd) + "\n"
		if code != 1 || out != ctxLine("") || errMsg != want {
			t.Fatalf("%s extra: want exit 1 stderr %q stdout %q, got code %d stderr %q stdout %q",
				cmd, want, ctxLine(""), code, errMsg, out)
		}
	}
}

// The dispatched top-level commands — the verbs Run routes, which the
// #697 groups must cover exactly once (respond and sandbox list their
// subcommands behind their own --help).
var topHelpCommands = map[string]bool{
	"setup": true, "triage": true,
	"run": true, "spawn": true, "review": true, "resume": true, "ready": true,
	"status": true, "list": true, "logs": true, "show": true,
	"install": true, "uninstall": true, "clean": true, "config": true,
	"rollup": true, "stats": true, "respond": true, "sandbox": true, "changelog": true,
	"zombies": true, "gatecheck": true, "egress": true,
}

// The #697 top-level help: one screen (≤40 lines), the first line the
// pinned synopsis, groups in daily/manual/admin order covering every
// dispatched command exactly once, the per-command pointer present,
// and topUsage byte-identical to the zero-palette render.
func TestTopHelpGroups(t *testing.T) {
	if topHelp(theme.Palette{}) != topUsage {
		t.Fatalf("topUsage must be topHelp's plain-bytes render")
	}
	if first := strings.SplitN(topUsage, "\n", 2)[0]; first != "usage: factory {setup|triage|changelog} [-h|--help]" {
		t.Fatalf("first line must be the pinned synopsis, got %q", first)
	}
	if strings.ContainsRune(topUsage, '\033') {
		t.Fatalf("topUsage carries escapes:\n%s", topUsage)
	}
	if !strings.Contains(topUsage, "try 'factory <command> --help'") {
		t.Fatalf("top help must point at the per-command help:\n%s", topUsage)
	}
	order := []string{"daily:", "manual:", "admin:"}
	last := -1
	for _, label := range order {
		i := strings.Index(topUsage, label)
		if i < 0 {
			t.Fatalf("top help missing the %s group:\n%s", label, topUsage)
		}
		if i < last {
			t.Fatalf("groups out of order — want daily, manual, admin:\n%s", topUsage)
		}
		last = i
	}
	counts := map[string]int{}
	for _, line := range strings.Split(topUsage, "\n") {
		fields := strings.Fields(line)
		i := counts["rows"]
		if len(fields) < 2 || i >= len(order) || fields[0] != order[i] {
			continue
		}
		counts["rows"]++
		for _, cmd := range fields[1:] {
			if !topHelpCommands[cmd] {
				t.Fatalf("group row lists %q — not a dispatched command:\n%s", cmd, line)
			}
			counts[cmd]++
		}
	}
	if got := counts["rows"]; got != len(order) {
		t.Fatalf("found %d group rows, want %d:\n%s", got, len(order), topUsage)
	}
	if got := len(counts) - 1; got != len(topHelpCommands) {
		t.Fatalf("groups cover %d of %d dispatched commands:\n%s", got, len(topHelpCommands), topUsage)
	}
	for cmd, n := range counts {
		if cmd == "rows" {
			continue
		}
		if n != 1 {
			t.Fatalf("%q listed %d times, want once:\n%s", cmd, n, topUsage)
		}
	}
	if len(strings.Split(strings.TrimSuffix(topUsage, "\n"), "\n")) > 40 {
		t.Fatalf("top help exceeds one screen (40 lines):\n%s", topUsage)
	}
}

// The colored top help dresses group labels and command tokens in the
// Heading role and the flags tail plus pointer lines in Dim — 26+3 = 29
// warm spans, the same 29 the pty matrix pins in test/shell/run.sh —
// while the usage synopsis and the description line stay plain.
func TestTopHelpColored(t *testing.T) {
	p := theme.Palette{Reset: "\033[0m", Or: "\033[38;5;220m", Fer: "\033[38;5;240m"}
	got := topHelp(p)
	if got == topUsage {
		t.Fatal("colored topHelp must differ from the plain form")
	}
	if n := strings.Count(got, p.Or); n != 26 {
		t.Fatalf("colored top help has %d Heading spans, want 26 (3 labels + 23 command tokens)", n)
	}
	if n := strings.Count(got, p.Fer); n != 3 {
		t.Fatalf("colored top help has %d Dim spans, want 3 (flags tail + 2 pointer lines)", n)
	}
	if want := "usage: factory {setup|triage|changelog} " + p.Fer + "[-h|--help]"; !strings.HasPrefix(got, want) {
		t.Fatalf("usage synopsis must stay plain behind the flags tail, want prefix %q:\n%s", want, got)
	}
	if want := "\nthe press: filed agent-ready issues in, reviewed pull requests out.\n"; !strings.Contains(got, want) {
		t.Fatalf("description line must stay plain:\n%s", got)
	}
}
