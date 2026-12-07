package promptguard

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

const guardedFile = "../prompt.go"

// TestPromptGoParses is the external backtick guard: promptTemplate is a raw
// string, so a backtick pasted into the template text terminates it and
// prompt.go stops parsing. This package does not import queue, so the test
// still runs and reports the constraint when the queue package cannot.
func TestPromptGoParses(t *testing.T) {
	raw, err := os.ReadFile(guardedFile)
	if err != nil {
		t.Fatalf("read %s: %v", guardedFile, err)
	}
	fset := token.NewFileSet()
	_, perr := parser.ParseFile(fset, guardedFile, raw, parser.ParseComments)
	if perr == nil {
		return
	}
	var lines []string
	for i, b := range raw {
		if b == '`' {
			lines = append(lines, fmt.Sprintf("line %d", 1+bytes.Count(raw[:i], []byte("\n"))))
		}
	}
	hint := "no backtick found, so check the syntax error itself"
	switch {
	case len(lines) == 1:
		hint = "one backtick at " + lines[0] + " — a raw-string delimiter is missing or a stray backtick landed in the file"
	case len(lines) == 2:
		hint = "two backticks at " + strings.Join(lines, ", ") + " — confirm they still delimit promptTemplate only; the raw template cannot contain a backtick"
	default:
		n := "none"
		if len(lines) > 2 {
			n = fmt.Sprint(len(lines))
		}
		hint = "exactly two backticks (the raw-string delimiters) are expected, found " + n + " (" + strings.Join(lines, ", ") + ")"
	}
	t.Fatalf("%s does not parse — almost certainly a pasted backtick terminated the promptTemplate raw string. %s. This test lives outside the queue package on purpose so it compiles while internal/queue cannot (see the comment above promptTemplate): %v", guardedFile, hint, perr)
}
