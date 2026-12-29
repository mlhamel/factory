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

const (
	promptFile = "../prompt.go"
	drainFile  = "../drainprompt/template.go"
	reviewFile = "../review.go"
)

// parsesStandalone is the shared raw-string backtick guard: it parses file —
// outside the queue package, so the guard still compiles while internal/queue
// cannot (#297, PR #391) — and fails the test when it no longer parses,
// almost certainly because a backtick pasted into a raw string terminated it.
// explain composes the per-file diagnostics from the raw bytes and the parse
// error; ref names the in-tree comment carrying the constraint.
func parsesStandalone(t *testing.T, file, ref string, explain func(raw []byte, perr error) string) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	fset := token.NewFileSet()
	_, perr := parser.ParseFile(fset, file, raw, parser.ParseComments)
	if perr == nil {
		return
	}
	t.Fatalf("%s does not parse. %s This test lives outside the queue package on purpose, so it keeps reporting the constraint while internal/queue itself cannot compile (see %s): %v", file, explain(raw, perr), ref, perr)
}

// backtickLines returns the 1-based line of every backtick in raw.
func backtickLines(raw []byte) []int {
	var lines []int
	for i, b := range raw {
		if b == '`' {
			lines = append(lines, 1+bytes.Count(raw[:i], []byte("\n")))
		}
	}
	return lines
}

// errorLine returns the source line of perr's first scanner error, 0 when the
// error carries no position.
func errorLine(perr error) int {
	switch err := perr.(type) {
	case *scanner.Error:
		return err.Pos.Line
	case scanner.ErrorList:
		return err[0].Pos.Line
	}
	return 0
}

// TestPromptGoParses is the external backtick guard for prompt.go's raw
// strings — the scout and integrator templates, since #1248 moved
// promptTemplate to drainprompt (guarded there by
// TestDrainpromptGoParses). A backtick pasted into a template's text
// terminates the raw string and prompt.go stops parsing. This package
// does not import queue, so the test still runs and reports the
// constraint when the queue package cannot.
func TestPromptGoParses(t *testing.T) {
	parsesStandalone(t, promptFile, "the raw-string discipline note above the scout template", func(raw []byte, _ error) string {
		var named []string
		for _, n := range backtickLines(raw) {
			named = append(named, fmt.Sprintf("line %d", n))
		}
		hint := "no backtick found, so check the syntax error itself"
		switch {
		case len(named) == 1:
			hint = "one backtick at " + named[0] + " — a raw-string delimiter is missing or a stray backtick landed in the file"
		case len(named) == 4:
			hint = "four backticks at " + strings.Join(named, ", ") + " — confirm two still delimit each of the scout and integrator templates; the raw templates cannot contain a backtick"
		default:
			n := "none"
			if len(named) != 0 {
				n = fmt.Sprint(len(named))
			}
			hint = "exactly four backticks (the raw-string delimiters of the scout and integrator templates) are expected, found " + n + " (" + strings.Join(named, ", ") + ")"
		}
		return "Almost certainly a pasted backtick terminated one of prompt.go's raw-string templates (scout or integrator; drainprompt's PromptTemplate has its own guard now). " + hint + "."
	})
}

// TestReviewGoParses is the same external backtick guard for the
// review-session prompt: buildReviewPrompt builds it from a multi-line raw
// string inside fmt.Sprintf, so one pasted backtick terminates it and leaves
// review.go unparseable — the queue package, its tests and the
// review-prompt goldens all stop compiling. The hint differs from
// TestPromptGoParses because review.go legitimately holds many backticks
// (regex literals, struct tags): instead of a count expectation it points at
// the backtick lines near the parser's first error.
func TestReviewGoParses(t *testing.T) {
	parsesStandalone(t, reviewFile, "#297 and PR #391", func(raw []byte, perr error) string {
		const span = 8
		errLine := errorLine(perr)
		var near []string
		if errLine > 0 {
			for _, n := range backtickLines(raw) {
				if n >= errLine-span && n <= errLine+span {
					near = append(near, fmt.Sprintf("line %d", n))
				}
			}
		}
		switch {
		case len(near) > 0:
			return fmt.Sprintf("Almost certainly a pasted backtick terminated a raw string (most likely the fmt.Sprintf review template in buildReviewPrompt). Suspect backtick(s) near the parser's first error at line %d: %s.", errLine, strings.Join(near, ", "))
		case errLine > 0:
			return fmt.Sprintf("Almost certainly a pasted backtick into a raw string (most likely the fmt.Sprintf review template in buildReviewPrompt), but no backtick sits within %d lines of the parser's first error at line %d — match the syntax error against that template.", span, errLine)
		default:
			return "Almost certainly a pasted backtick into a raw string (most likely the fmt.Sprintf review template in buildReviewPrompt), but the parse error carries no line."
		}
	})
}

// TestDrainpromptGoParses extends the external backtick guard to the
// template's new home (#1248): promptTemplate moved to
// internal/queue/drainprompt/template.go, still one raw string, so one
// pasted backtick terminates it and the leaf stops parsing — the file
// must hold exactly two backticks, the delimiters.
func TestDrainpromptGoParses(t *testing.T) {
	parsesStandalone(t, drainFile, "#1248 — promptguard follows the moved template", func(raw []byte, _ error) string {
		var named []string
		for _, n := range backtickLines(raw) {
			named = append(named, fmt.Sprintf("line %d", n))
		}
		hint := "no backtick found, so check the syntax error itself"
		if len(named) == 2 {
			hint = "two backticks at " + strings.Join(named, ", ") + " — confirm they still delimit drainprompt's PromptTemplate only; the raw template cannot contain a backtick"
		} else if len(named) != 0 {
			hint = "exactly two backticks (the raw-string delimiters) are expected, found " + fmt.Sprint(len(named)) + " (" + strings.Join(named, ", ") + ")"
		}
		return "Almost certainly a pasted backtick terminated the PromptTemplate raw string in " + drainFile + ". " + hint + "."
	})
}
