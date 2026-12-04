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
// mirroring the dispatch in runQueue/runSetup in main.go. When a verb's
// argument handling changes, update this table together with
// internal/queue/help-cmds.txt — TestArgProseMatchesDispatch fails with
// the offending help-cmds.txt line when the two drift apart.
var argPin = []struct {
	verb     string
	rejected bool
}{
	{"setup", true},
	{"run", true},
	{"review", true},
	{"resume", true},
	{"install", false},
	{"status", true},
	{"list", true},
	{"logs", true},
	{"show", true},
	{"uninstall", false},
	{"clean", true},
	{"respond", true},
	{"respond-install", false},
	{"respond-status", true},
	{"respond-uninstall", false},
}

// probeArgDispatch runs verb with a bogus extra argument through the real
// dispatch — runQueue, runSetup for setup — exactly as
// `factory queue <verb> bogus-extra-arg` would. PATH is emptied so every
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
	return runQueue(e, []string{verb, argProbe}, "factory")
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
		line int
		text string
	}
	prose := map[string]proseAt{}
	var order []string
	cur := ""
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if head, ok := strings.CutPrefix(line, "# @cmd:"); ok && strings.HasSuffix(head, "-begin") {
			cur = strings.TrimSuffix(head, "-begin")
			order = append(order, cur)
			continue
		}
		if text, ok := strings.CutPrefix(line, "# arguments:"); ok && cur != "" {
			prose[cur] = proseAt{line: i + 1, text: strings.TrimSpace(text)}
		}
	}
	for _, c := range argPin {
		p, ok := prose[c.verb]
		if !ok {
			t.Errorf("%s: no `# arguments:` prose in %s — add the help section or drop the argPin row", c.verb, helpFile)
			continue
		}
		// Prose promises "extra arguments are ignored" exactly when the
		// dispatch table pins rejected=false; every other wording,
		// including the required-argument forms, must pin rejected=true.
		if c.rejected == strings.Contains(p.text, "ignored") {
			t.Errorf("%s: dispatch %s extra arguments, but %s:%d documents %q — align the prose and argPin",
				c.verb, rejectOrIgnore(c.rejected), helpFile, p.line, p.text)
		}
	}
	for _, verb := range order {
		p, ok := prose[verb]
		if !ok {
			continue
		}
		pinned := false
		for _, c := range argPin {
			if c.verb == verb {
				pinned = true
				break
			}
		}
		if !pinned {
			t.Errorf("%s:%d: help section %q documents arguments but argPin pins no behavior for it — add a row or drop the section",
				helpFile, p.line, verb)
		}
	}
}

func rejectOrIgnore(rejected bool) string {
	if rejected {
		return "rejects"
	}
	return "ignores"
}
