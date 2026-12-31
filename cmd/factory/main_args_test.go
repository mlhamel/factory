package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
)

// argProbe is the bogus extra argument fed to every verb below; never
// "-h"/"--help" — HelpRequested intercepts those before dispatch.
const argProbe = "bogus-extra-arg"

// argPin pins, for every dispatched verb, whether extra arguments are
// refused (rejected) or never reach the verb's handler (ignored),
// mirroring the dispatch in runQueue/runSetup/runTriage in main.go.
// When a verb's argument handling changes, update this table together with
// internal/queue/help-cmds.txt — TestArgProseMatchesDispatch fails with
// the offending leading keyword when the two drift apart.
var argPin = []struct {
	verb     string
	rejected bool
}{
	{"setup", true},
	{"run", true},
	{"spawn", true},
	{"review", true},
	{"resume", true},
	{"ready", true},
	{"triage", true},
	{"triage <n>", true},
	{"install", false},
	{"status", true},
	{"list", true},
	{"logs", true},
	{"show", true},
	{"uninstall", false},
	{"clean", true},
	{"config", true},
	{"rollup", true},
	{"gatecheck", true},
	{"egress", true},
	{"stats", true},
	{"respond", true},
	{"respond install", false},
	{"respond restart", true},
	{"respond status", true},
	{"respond uninstall", false},
	{"sandbox prune", true},
	{"sandbox check", true},
	{"zombies", true},
}

// probeArgDispatch runs verb with a bogus extra argument through the real
// dispatch — runQueue, runSetup for setup — exactly as
// `factory <verb> bogus-extra-arg` would. PATH is emptied so every
// probe stops at its first prerequisite: rejected verbs refuse the
// argument (an ArgError whose message carries the usage line) before any
// tooling runs; ignored verbs never see the argument and end at a prereq
// failure or complete without touching the host.
func probeArgDispatch(t *testing.T, verb string) (string, string, int) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	e := &queue.Env{
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		LogDir:   filepath.Join(t.TempDir(), "logs"),
		LockFile: filepath.Join(t.TempDir(), "lock"),
	}
	if verb == "setup" {
		return runSetup(e, []string{argProbe})
	}
	if verb == "triage" {
		return runTriage(e, []string{"issues", argProbe}, "factory")
	}
	if verb == "triage <n>" {
		return runTriage(e, []string{"41", argProbe}, "factory")
	}
	return runQueue(e, append(strings.Fields(verb), argProbe), "factory")
}

func TestDispatchArgHandlingPerVerb(t *testing.T) {
	for _, c := range argPin {
		_, errMsg, code := probeArgDispatch(t, c.verb)
		if c.rejected {
			if code == 0 || !strings.Contains(errMsg, "\nusage: ") {
				t.Errorf("%s: want the extra argument %q rejected (nonzero exit, usage line), got exit %d stderr %q",
					c.verb, argProbe, code, errMsg)
			}
			continue
		}
		if strings.Contains(errMsg, "\nusage: ") {
			t.Errorf("%s: want the extra argument %q ignored (the verb never sees it), got %q",
				c.verb, argProbe, errMsg)
		}
	}
}

func TestArgProseMatchesDispatch(t *testing.T) {
	const helpFile = "../../internal/queue/help-cmds.txt"
	data, err := os.ReadFile(helpFile)
	if err != nil {
		t.Fatalf("read %s: %v", helpFile, err)
	}
	type proseAt struct {
		line  int
		text  string // full text after "# arguments:", trimmed
		token string // leading vocabulary keyword; "" when unrecognized
	}
	prose := map[string]proseAt{}
	var order []string
	begin := map[string]int{}
	cur := ""
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if head, ok := strings.CutPrefix(line, "# @cmd:"); ok {
			if name, isBegin := strings.CutSuffix(head, "-begin"); isBegin {
				if cur != "" {
					t.Errorf("%s:%d: section %q begins while %q is open — add the @cmd:%s-end marker",
						helpFile, i+1, name, cur, cur)
				}
				cur = name
				order = append(order, cur)
				begin[cur] = i + 1
				continue
			}
			if name, isEnd := strings.CutSuffix(head, "-end"); isEnd {
				if name != cur {
					t.Errorf("%s:%d: section %q ends while %q is open — fix the @cmd begin/end markers",
						helpFile, i+1, name, cur)
				}
				cur = ""
				continue
			}
			t.Errorf("%s:%d: unrecognized @cmd marker %q", helpFile, i+1, head)
			continue
		}
		if text, ok := strings.CutPrefix(line, "# arguments:"); ok && cur != "" {
			text = strings.TrimSpace(text)
			p := proseAt{line: i + 1, text: text, token: argProseToken(text)}
			if p.token == "" {
				t.Errorf("%s:%d: %q must lead with \"ignored — \", \"rejected — \" or \"required: <arg>\" and keep prose after the keyword",
					helpFile, i+1, text)
			}
			prose[cur] = p
		}
	}
	if cur != "" {
		t.Errorf("%s:%d: section %q is never closed — add the @cmd:%s-end marker",
			helpFile, begin[cur], cur, cur)
	}
	for _, c := range argPin {
		p, ok := prose[c.verb]
		if !ok {
			if b, hasSection := begin[c.verb]; hasSection {
				t.Errorf("%s:%d: no `# arguments:` prose for %q — add the help section or drop the argPin row",
					helpFile, b, c.verb)
			} else {
				t.Errorf("%s: no `# @cmd:%s-begin` section in %s — add the help section or drop the argPin row",
					c.verb, c.verb, helpFile)
			}
			continue
		}
		// The leading keyword pins the behavior exactly when the
		// dispatch table pins it: "ignored" means extra arguments
		// never reach the verb, "rejected" and "required: <arg>" mean
		// they are refused. Classification keys on the keyword alone —
		// free prose can no longer flip the verdict.
		// Unrecognized keywords were already failed above; skip them
		// here so the cross-check adds no noise of its own.
		if p.token == "" {
			continue
		}
		if c.rejected == (p.token == "ignored") {
			t.Errorf("%s: dispatch %s extra arguments, but %s:%d leads with %q (%q) — align the keyword and argPin",
				c.verb, rejectOrIgnore(c.rejected), helpFile, p.line, p.token, p.text)
		}
	}
	pinned := map[string]bool{}
	for _, c := range argPin {
		pinned[c.verb] = true
	}
	for _, verb := range order {
		if !pinned[verb] {
			t.Errorf("%s:%d: help section %q has no argPin row — pin its extra-argument behavior or drop the section",
				helpFile, begin[verb], verb)
		}
	}
}

// argProseToken resolves the controlled-vocabulary keyword an
// `# arguments:` line in help-cmds.txt must lead with: "ignored — ",
// "rejected — ", or "required: <arg>" (the closing ">" is part of the
// keyword). It returns "" for anything else so the checker can name the
// offending file:line. The keyword is the machine-readable part the
// checks below key on; everything after it is free prose kept for the
// human reading `factory <verb> --help`.
func argProseToken(text string) string {
	switch {
	case strings.HasPrefix(text, "ignored — "):
		return "ignored"
	case strings.HasPrefix(text, "rejected — "):
		return "rejected"
	case strings.HasPrefix(text, "required: <"):
		if _, _, ok := strings.Cut(text, ">"); ok {
			return "required: <arg>"
		}
	}
	return ""
}

func rejectOrIgnore(rejected bool) string {
	if rejected {
		return "rejects"
	}
	return "ignores"
}
