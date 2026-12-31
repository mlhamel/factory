package queue

import (
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/theme"
)

// The 22 dispatched keys — 16 bare verbs (ready among them) plus six
// space-joined subcommand keys: the four respond subcommands and the
// two sandbox subcommands (`factory sandbox prune` from #648 and
// `factory sandbox check` from #646); every `<cmd> --help`/`-h` must
// find a section in help-cmds.txt and every invalid-arg error must
// carry the matching usage line. The space-joined keys are coalesced
// by the runQueue shim — `queue respond install` and `queue sandbox
// prune|check`.
var knownVerbs = []string{
	"run",
	"spawn",
	"review",
	"resume",
	"ready",
	"install",
	"status",
	"list",
	"logs",
	"show",
	"uninstall",
	"clean",
	"config",
	"rollup",
	"stats",
	"gatecheck",
	"egress",
	"respond",
	"respond install",
	"respond restart",
	"respond status",
	"respond uninstall",
	"sandbox prune",
	"sandbox check",
	"zombies",
}

func wantUsage(cmd string) string {
	return "usage: factory " + cmd
}

func TestCommandHelpPerVerb(t *testing.T) {
	for _, cmd := range knownVerbs {
		env := []string{wantUsage(cmd), "arguments:", "env:", "example:"}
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
		{"run", "run: expected one issue number",
			"run: expected one issue number\nusage: factory run [<issue>]"},
		{"show", "show: expected an issue number",
			"show: expected an issue number\nusage: factory show <issue-number> [--tree] [--raw]"},
		{"logs", "logs takes a single issue number",
			"logs takes a single issue number\nusage: factory logs [--session] [issue-number] [--raw]"},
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

// ColorHelp's zero-palette contract: piped output and NO_COLOR get
// bytes identical to CommandHelp — no spans, no changed whitespace.
func TestColorHelpZeroPaletteMatchesCommandHelp(t *testing.T) {
	for _, cmd := range knownVerbs {
		want := CommandHelp(cmd)
		if got := ColorHelp(theme.Palette{}, cmd); got != want {
			t.Fatalf("%s: ColorHelp(zero palette) must equal CommandHelp:\nwant: %q\ngot:  %q",
				cmd, want, got)
		}
	}
}

// The colored form dresses exactly the heading label tokens in the
// Heading role — the usage synopsis, the prose and the example bodies
// stay plain, so the pinned synopsis fragments stay contiguous under
// every ArgError contract.
func TestColorHelpDressesHeadingLabels(t *testing.T) {
	for _, cmd := range knownVerbs {
		plain := CommandHelp(cmd)
		got := ColorHelp(hudPalette, cmd)
		if got == plain {
			t.Fatalf("%s: ColorHelp on a live palette must differ from plain", cmd)
		}
		if !strings.Contains(got, wantUsage(cmd)) {
			t.Fatalf("%s: synopsis fragment must stay contiguous in the colored help:\n%s",
				cmd, got)
		}
		labels := 0
		for _, line := range strings.Split(plain, "\n") {
			for _, label := range helpHeadingLabels {
				if rest, ok := strings.CutPrefix(line, label); ok {
					labels++
					if !strings.Contains(got, hudPalette.Or+label+hudPalette.Reset+rest) {
						t.Fatalf("%s: heading label %q not dressed in the Heading role (want %q)",
							cmd, label, hudPalette.Or+label+hudPalette.Reset+rest)
					}
					break
				}
			}
		}
		if n := strings.Count(got, hudPalette.Or); n != labels {
			t.Fatalf("%s: got %d Heading spans, want %d — one per heading label (coloring must not leak into usage or prose)",
				cmd, n, labels)
		}
	}
}

// TestSetupHelpSection pins the @cmd:setup section in help-cmds.txt
// (#1184 slice 2: moved back to the root queue package — the section
// lives in root help.go, which the setup package does not own).
func TestSetupHelpSection(t *testing.T) {
	help := CommandHelp("setup")
	if help == "" {
		t.Fatal("no @cmd:setup section in help-cmds.txt")
	}
	if !strings.HasPrefix(help, "usage: factory setup [--tooling-repo owner/repo] [--provider anthropic|ollama|openai] [--model name] [--no-install] [--check]") {
		t.Fatalf("usage line:\n%s", help)
	}
	for _, frag := range []string{"arguments:", "env:", "example:"} {
		if !strings.Contains(help, frag) {
			t.Fatalf("help missing %q:\n%s", frag, help)
		}
	}
	// #746: the help documents the report shape, the exit codes and
	// the read-only --check probe.
	for _, frag := range []string{
		"consolidated report (#746)",
		"action required with the exact fix",
		"remaining-manual-actions list",
		"0 — everything is ready; 2 — the pass completed",
		"--check runs every step's verification read-only",
		// the help text keeps the file's line wrap after the "# "
		// markers are stripped, so this phrase is pinned across the wrap.
		"--check and --no-install\nare mutually exclusive",
	} {
		if !strings.Contains(help, frag) {
			t.Fatalf("help missing %q:\n%s", frag, help)
		}
	}
	if got := CommandUsage("setup"); got != "usage: factory setup [--tooling-repo owner/repo] [--provider anthropic|ollama|openai] [--model name] [--no-install] [--check]" {
		t.Fatalf("usage: %q", got)
	}
}
