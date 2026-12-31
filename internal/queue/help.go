package queue

import (
	"strings"

	_ "embed"

	"github.com/mlhamel/factory/internal/theme"
)

//go:embed help-cmds.txt
var helpCmdsText string

// The dispatched verbs; `<cmd> --help`/`-h` is answered from the
// embedded @cmd:<name> section. Unknown verbs fall through to the
// top-level usage.
var dispatchedVerbs = map[string]bool{
	"run":               true,
	"spawn":             true,
	"review":            true,
	"resume":            true,
	"ready":             true,
	"install":           true,
	"status":            true,
	"list":              true,
	"logs":              true,
	"show":              true,
	"uninstall":         true,
	"clean":             true,
	"config":            true,
	"rollup":            true,
	"stats":             true,
	"gatecheck":         true,
	"egress":            true,
	"respond":           true,
	"respond install":   true,
	"respond restart":   true,
	"respond status":    true,
	"respond uninstall": true,
	"sandbox prune":     true,
	"sandbox check":     true,
	"zombies":           true,
}

func commandSection(cmd string) []string {
	begin := "@cmd:" + cmd + "-begin"
	end := "@cmd:" + cmd + "-end"
	var out []string
	in := false
	for _, line := range strings.Split(helpCmdsText, "\n") {
		switch {
		case strings.HasPrefix(line, "# "+begin):
			in = true
		case strings.HasPrefix(line, "# "+end):
			in = false
		case in:
			trimmed := strings.TrimPrefix(line, "#")
			trimmed = strings.TrimPrefix(trimmed, " ")
			out = append(out, trimmed)
		}
	}
	return out
}

// CommandHelp returns the help section printed for `<cmd> --help`.
func CommandHelp(cmd string) string {
	section := commandSection(cmd)
	if len(section) == 0 {
		return ""
	}
	return strings.Join(section, "\n") + "\n"
}

// helpHeading labels are the section-label tokens ColorHelp dresses in
// the Heading role; everything else — the usage synopsis, the prose,
// the example bodies — stays plain, so the pinned synopsis fragments
// stay contiguous and piped/NO_COLOR output is unchanged. `skipped:`
// is deliberately absent: in setup's help it opens a mid-sentence
// phrase, not a heading.
var helpHeadingLabels = []string{
	"arguments:", "env:", "example:", "flags:", "verbose:", "options:",
}

// ColorHelp returns the help section printed for `<cmd> --help`, with
// its heading label tokens dressed in the palette's Heading role. On
// the zero palette (piped output, NO_COLOR) it is byte-identical to
// CommandHelp(cmd).
func ColorHelp(p theme.Palette, cmd string) string {
	help := CommandHelp(cmd)
	if help == "" {
		return ""
	}
	lines := strings.Split(strings.TrimSuffix(help, "\n"), "\n")
	for i, line := range lines {
		for _, label := range helpHeadingLabels {
			if rest, ok := strings.CutPrefix(line, label); ok {
				lines[i] = theme.Heading(p, label) + rest
				break
			}
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// Dispatched reports whether verb is one of the dispatched queue
// commands — the verbs that take the --repo/--dir pointers and print
// the ContextLine.
func Dispatched(verb string) bool {
	return dispatchedVerbs[verb]
}

// CommandUsage returns the `usage:` synopsis line for cmd.
func CommandUsage(cmd string) string {
	section := commandSection(cmd)
	if len(section) == 0 {
		return ""
	}
	return section[0]
}

// ArgError builds the uniform invalid-argument error for cmd: the
// message on one line, the command's usage line under it.
func ArgError(cmd, msg string) error {
	return DieError{Msg: msg + "\n" + CommandUsage(cmd)}
}

// HelpRequested answers a `<cmd> --help`/`-h` request for a dispatched
// verb before any argument parsing: it returns the command's help text
// and true for the caller to print and exit 0.
func HelpRequested(cmd string, args []string) (string, bool) {
	if !dispatchedVerbs[cmd] {
		return "", false
	}
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return CommandHelp(cmd), true
		}
	}
	return "", false
}
