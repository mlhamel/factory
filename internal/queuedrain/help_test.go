package queuedrain

import (
	"strings"
	"testing"
)

// The 14 dispatched verbs; every `<cmd> --help`/`-h` must find a section
// in help-cmds.txt and every invalid-arg error must carry the matching
// usage line.
var knownVerbs = []string{
	"run",
	"review",
	"resume",
	"install",
	"status",
	"list",
	"logs",
	"show",
	"uninstall",
	"clean",
	"respond",
	"respond-install",
	"respond-status",
	"respond-uninstall",
}

var movedVerbs = map[string]bool{
	"install":           true,
	"uninstall":         true,
	"respond-install":   true,
	"respond-uninstall": true,
}

func wantUsage(cmd string) string {
	return "usage: factory queue-drain " + cmd
}

func TestCommandHelpPerVerb(t *testing.T) {
	for _, cmd := range knownVerbs {
		env := []string{wantUsage(cmd), "arguments:", "example:"}
		if !movedVerbs[cmd] {
			env = append(env, "env:")
		} else {
			env = append(env, "make target:")
		}
		help := CommandHelp(cmd)
		if help == "" {
			t.Fatalf("%s: no help section in help-cmds.txt", cmd)
		}
		for _, frag := range env {
			if !strings.Contains(help, frag) {
				t.Fatalf("%s: help missing %q:\n%s", cmd, frag, help)
			}
		}
		if !strings.HasSuffix(help, "\n") {
			t.Fatalf("%s: help must end with a newline", cmd)
		}
	}
}

func TestDispatchedVerbsComplete(t *testing.T) {
	if len(dispatchedVerbs) != len(knownVerbs) {
		t.Fatalf("dispatchedVerbs has %d verbs, want %d: %v",
			len(dispatchedVerbs), len(knownVerbs), dispatchedVerbs)
	}
	for _, cmd := range knownVerbs {
		if !dispatchedVerbs[cmd] {
			t.Fatalf("dispatchedVerbs misses %q", cmd)
		}
	}
}

func TestArgErrorFormat(t *testing.T) {
	cases := []struct {
		cmd  string
		msg  string
		want string
	}{
		{"run", "run takes no arguments",
			"run takes no arguments\nusage: factory queue-drain run"},
		{"show", "show: expected an issue number",
			"show: expected an issue number\nusage: factory queue-drain show <issue-number>"},
		{"logs", "logs takes a single issue number",
			"logs takes a single issue number\nusage: factory queue-drain logs [issue-number]"},
	}
	for _, c := range cases {
		if got := ArgError(c.cmd, c.msg).Error(); got != c.want {
			t.Fatalf("%s:\nwant: %q\ngot:  %q", c.cmd, c.want, got)
		}
	}
	if got := ArgError("bogus", "x").Error(); got != "x\n" {
		t.Fatalf("unknown verb: got %q", got)
	}
}

func TestHelpRequested(t *testing.T) {
	if help, ok := HelpRequested("run", []string{"--help"}); !ok || help != CommandHelp("run") {
		t.Fatalf("run --help: ok=%v", ok)
	}
	if help, ok := HelpRequested("show", []string{"-h"}); !ok || help == "" {
		t.Fatalf("show -h: ok=%v", ok)
	}
	if _, ok := HelpRequested("clean", []string{"--apply", "-h"}); !ok {
		t.Fatal("clean --apply -h: want help")
	}
	if _, ok := HelpRequested("run", nil); ok {
		t.Fatal("run with no args: no help wanted")
	}
	if _, ok := HelpRequested("run", []string{"--force"}); ok {
		t.Fatal("run --force: no help wanted")
	}
	if _, ok := HelpRequested("bogus", []string{"--help"}); ok {
		t.Fatal("unknown verb must fall through to top-level usage")
	}
}
