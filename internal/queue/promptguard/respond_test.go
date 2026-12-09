package promptguard

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"strings"
	"testing"
)

// TestRespondGoParses is the same external backtick guard for the two
// session prompts: buildConflictsPrompt and buildCIPrompt render their
// prompts from multi-line raw strings inside fmt.Sprintf, so one pasted
// backtick terminates one and leaves respond.go unparseable — the queue
// package, its tests and the affected goldens all stop compiling. The hint
// differs from TestPromptGoParses because respond.go legitimately holds
// five backtick-bearing lines (the two templates plus the jqFailingChecks
// raw constant): instead of a count expectation it points at the backtick
// lines near the parser's first error, naming the two render functions.
// This package does not import queue, so the test still runs and reports
// the constraint when the queue package cannot. The file stands alone — no
// package-level helpers — so any merge order against the shared
// parsesStandalone refactor of promptguard_test.go (#560) stays
// symbol-clash-free; folding this test onto that helper is the follow-up
// once it lands (#559).
func TestRespondGoParses(t *testing.T) {
	const file = "../respond.go"
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	fset := token.NewFileSet()
	_, perr := parser.ParseFile(fset, file, raw, parser.ParseComments)
	if perr == nil {
		return
	}
	const why = "Almost certainly a pasted backtick terminated a raw string (most likely the fmt.Sprintf session template in buildConflictsPrompt or buildCIPrompt)"
	errLine := 0
	switch e := perr.(type) {
	case *scanner.Error:
		errLine = e.Pos.Line
	case scanner.ErrorList:
		errLine = e[0].Pos.Line
	}
	const span = 8
	var near []string
	if errLine > 0 {
		for i, b := range raw {
			if b != '`' {
				continue
			}
			if n := 1 + bytes.Count(raw[:i], []byte("\n")); n >= errLine-span && n <= errLine+span {
				near = append(near, fmt.Sprintf("line %d", n))
			}
		}
	}
	var hint string
	switch {
	case len(near) > 0:
		hint = fmt.Sprintf("%s. Suspect backtick(s) near the parser's first error at line %d: %s.", why, errLine, strings.Join(near, ", "))
	case errLine > 0:
		hint = fmt.Sprintf("%s, but no backtick sits within %d lines of the parser's first error at line %d — match the syntax error against one of the two session templates.", why, span, errLine)
	default:
		hint = why + ", but the parse error carries no line."
	}
	t.Fatalf("%s does not parse. %s This test lives outside the queue package on purpose, so it keeps reporting the constraint while internal/queue itself cannot compile (see #297 and #559): %v", file, hint, perr)
}
