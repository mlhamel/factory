package queuedrain

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/prompt.golden from current buildPrompt output")

func TestBuildPromptGolden(t *testing.T) {
	bodyRaw, err := os.ReadFile("testdata/prompt-body.txt")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimRight(string(bodyRaw), "\n")
	got := buildPrompt(&Env{Labels: defaultLabels}, "github.com/mlhamel/factory", "42", body)
	if *updateGolden {
		if err := os.WriteFile("testdata/prompt.golden", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Log("updated testdata/prompt.golden from current buildPrompt output")
		return
	}
	golden, err := os.ReadFile("testdata/prompt.golden")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(golden) {
		i := 0
		for i < len(got) && i < len(golden) && got[i] == golden[i] {
			i++
		}
		start := i - 40
		if start < 0 {
			start = 0
		}
		endGot := i + 40
		if endGot > len(got) {
			endGot = len(got)
		}
		endGolden := i + 40
		if endGolden > len(golden) {
			endGolden = len(golden)
		}
		t.Fatalf("prompt mismatch at byte %d (%d vs %d bytes total)\nGOT:    %q\nGOLDEN: %q", i, len(got), len(golden), got[start:endGot], golden[start:endGolden])
	}
}

func TestBuildPromptReflection(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body")

	discovery := strings.Index(got, "A discovery issue follows")
	reflect := strings.Index(got, "run a short self-reflection pass on this session")
	neverMerge := strings.Index(got, "Never merge")
	if discovery < 0 || reflect < 0 || neverMerge < 0 || !(discovery < reflect && reflect < neverMerge) {
		t.Fatalf("reflection block must sit between the discovery rules and the never-merge rule (discovery %d, reflection %d, never merge %d)", discovery, reflect, neverMerge)
	}

	want := []string{
		// Two lists, capped, nothing invented: a quiet session says so in one line.
		"two lists, each at most 3 bullets",
		"a session with nothing to report writes one line saying so",
		"Vague \"could be improved\" thoughts are not friction",
		// Friction names a concrete place and cost.
		"which file, tool, doc, or step",
		// Discovery vs reflection: distinct, never double-filed.
		"Discovery (above) stays the rule for real bugs and broken invariants found during the work",
		"file it once — as a discovery issue — and do not list it as friction too",
		// Actionable friction becomes a triage-labeled agent-task issue with a concrete invocation.
		"gh-app-token gh issue create --repo acme/widgets --label zz-triage",
		"using the agent-task template like a discovery issue",
		"the observed friction, the concrete cost, and the concrete improvement",
		// Cap, search-first, no duplicates, triage owns the labels.
		"at most 3 reflection issues per pull request",
		"Search the open issues first and link an existing issue from the summary instead of creating a duplicate",
		"carry only zz-triage and are never labeled agent-ready",
		// Reflection never blocks the label swap.
		"never delays removing q-working and adding q-done",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}

	// The ONE summary comment gains the reflection section and waits for the issues to exist.
	if !strings.Contains(got, "a reflection section — the went-well and friction lists from the self-reflection pass, with links to the friction issues you filed") {
		t.Errorf("summary comment rule lacks the reflection section")
	}
	if !strings.Contains(got, "Post the ONE summary comment only after the reflection issues exist, so the links resolve") {
		t.Errorf("summary comment rule must be posted after the reflection issues exist")
	}
}
