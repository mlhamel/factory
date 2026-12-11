package queue

import (
	"strings"

	_ "embed"
)

//go:embed help.txt
var helpText string

//go:embed help-cmds.txt
var helpCmdsText string

func Help() string {
	return helpText
}

// The dispatched verbs; `<cmd> --help`/`-h` is answered from the
// embedded @cmd:<name> section. Unknown verbs fall through to the
// top-level usage.
var dispatchedVerbs = map[string]bool{
	"run":               true,
	"spawn":             true,
	"review":            true,
	"resume":            true,
	"install":           true,
	"status":            true,
	"list":              true,
	"logs":              true,
	"show":              true,
	"uninstall":         true,
	"clean":             true,
	"config":            true,
	"rollup":            true,
	"respond":           true,
	"respond install":   true,
	"respond restart":   true,
	"respond status":    true,
	"respond uninstall": true,
	"sandbox prune":     true,
	"sandbox check":     true,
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
	return DieError{msg: msg + "\n" + CommandUsage(cmd)}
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
