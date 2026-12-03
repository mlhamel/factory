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
