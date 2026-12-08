package testgh

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateLabelsFixture(t *testing.T) {
	cases := []struct {
		note    string
		fixture string
		wantErr string
	}{
		{
			note:    "gh view shape",
			fixture: `{"labels":[{"name":"agent-done"}]}`,
			wantErr: "",
		},
		{
			note:    "empty labels array stays valid",
			fixture: `{"labels":[]}`,
			wantErr: "",
		},
		{
			note:    "array-shaped root, the #325 mistake class",
			fixture: `[{"name":"agent-done"}]`,
			wantErr: "the root is not an object",
		},
		{
			note:    "missing labels key",
			fixture: `{"body":"hi"}`,
			wantErr: `"labels" is missing or null`,
		},
		{
			note:    "labels null",
			fixture: `{"labels":null}`,
			wantErr: `"labels" is missing or null`,
		},
		{
			note:    "labels object, not array",
			fixture: `{"labels":{"name":"agent-done"}}`,
			wantErr: `"labels" is not an array`,
		},
		{
			note:    "not JSON",
			fixture: `{`,
			wantErr: "the root is not an object",
		},
	}
	for _, tc := range cases {
		t.Run(tc.note, func(t *testing.T) {
			err := validateLabelsFixture("labels-12", tc.fixture)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("fixture %s should pass, got: %v", tc.fixture, err)
			case tc.wantErr != "" && err == nil:
				t.Fatalf("fixture %s should be rejected, got nil", tc.fixture)
			case tc.wantErr != "":
				if !strings.Contains(err.Error(), "labels-12") {
					t.Errorf("rejection must name the fixture file, got: %v", err)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("rejection %q missing substring %q", err, tc.wantErr)
				}
			}
		})
	}
}

// runGhGraphql replays the queue's real graphql call shape (gh api
// graphql -f query=DOC) against a fresh stub and returns the exit
// code, stdout and stderr. A temp fixture dir keeps the accept cases
// (status/timeline/rows branches) silent and clean.
func runGhGraphql(t *testing.T, doc string, kenv []string, extra ...string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	StubGh(t, dir)
	data := t.TempDir()
	for _, f := range []string{
		"status-gql.json", "rows-agent-ready",
		"gqltimeline-43", "gqltimeline-44", "gqltimeline-45",
	} {
		if err := os.WriteFile(filepath.Join(data, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := append([]string{"api", "graphql", "-f", "query=" + doc}, extra...)
	cmd := exec.Command(filepath.Join(dir, "gh"), args...)
	cmd.Env = append(append(os.Environ(), "GH_STUB_DATA="+data), kenv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		return ee.ExitCode(), stdout.String(), stderr.String()
	}
	return 0, stdout.String(), stderr.String()
}

// TestGraphqlStubValidatesQuery pins the #504 validation the stub runs
// before serving any graphql fixture: GitHub-rejected shapes exit 4
// with one exact stderr line naming the reason.
func TestGraphqlStubValidatesQuery(t *testing.T) {
	valid := []struct{ note, doc string }{
		{
			note: "status overview shape",
			doc:  `query($o: String!) { organization(login: $o) { pullRequests(first: 40) { totalCount nodes { number } } } }`,
		},
		{note: "anonymous selection", doc: `{ viewer { login } }`},
		{note: "no-space query{ form", doc: `query{viewer{login}}`},
		{
			note: "timeline alias shape",
			doc:  `query { repository(owner: "o", name: "r") { issue(number: 43) { timeline(first: 50) { nodes { createdAt } } } } }`,
		},
		{
			note: "orderBy nested braces",
			doc:  `query { repository(owner: "o", name: "r") { timeline(first: 50, orderBy: { field: CREATED_AT, direction: ASC }) { nodes { createdAt } } } }`,
		},
		{
			note: "node budget boundary at 500000",
			doc:  `query { repository(owner: "o", name: "r") { pullRequests(first: 500000) { nodes { number } } } }`,
		},
		{
			note: "comment and block string",
			doc: `# intro comment
query {
  repository(owner: "o", name: "r") {
    object(expression: """
      main " docs
      """) { ... on Blob { text } }
  }
}`,
		},
	}
	for _, tc := range valid {
		t.Run(tc.note, func(t *testing.T) {
			rc, _, stderr := runGhGraphql(t, tc.doc, nil)
			if rc != 0 {
				t.Fatalf("valid document must pass, exit %d, stderr: %s", rc, stderr)
			}
			if strings.Contains(stderr, "graphql query rejected") {
				t.Fatalf("valid document must not be rejected, stderr: %s", stderr)
			}
		})
	}

	rejected := []struct {
		note, doc, reason string
	}{
		{
			note:   "truncated #496-class document",
			doc:    `query($o: String!) { organization(login: $o) { pullRequests(first: 40) { nodes {`,
			reason: "unclosed { before end of document",
		},
		{
			note:   "node budget exceeded",
			doc:    `query { repository(owner: "o", name: "r") { pullRequests(first: 600000) { nodes { number } } } }`,
			reason: "the estimated node count exceeds the 500000 budget",
		},
		{
			note:   "non-keyword first token",
			doc:    `blah { viewer { login } }`,
			reason: "the first token must be { or query/mutation/subscription (got blah)",
		},
		{
			note:   "unterminated string literal",
			doc:    "query {\n  repository(owner: \"o\n\", name: \"r\") { viewer { login } }\n}",
			reason: "unterminated string literal",
		},
		{
			note:   "mismatched closing paren",
			doc:    `query { viewer { login } )`,
			reason: "unbalanced or mismatched closing paren",
		},
		{
			note:   "mismatched closing bracket",
			doc:    `query { viewer(first: 1] { login } }`,
			reason: "unbalanced or mismatched closing bracket",
		},
		{
			note:   "unclosed paren",
			doc:    `query( { viewer { login } }`,
			reason: "unclosed ( before end of document",
		},
		{
			note:   "empty document",
			doc:    ``,
			reason: "the document is empty",
		},
	}
	for _, tc := range rejected {
		t.Run(tc.note, func(t *testing.T) {
			rc, _, stderr := runGhGraphql(t, tc.doc, nil)
			if rc != 4 {
				t.Fatalf("rejected query must exit 4, got %d, stderr: %s", rc, stderr)
			}
			if want := "gh: graphql query rejected: " + tc.reason + "\n"; stderr != want {
				t.Fatalf("rejection must be one exact stderr line: %q", stderr)
			}
		})
	}

	// Review regression: only a query=… value following -f is the
	// document. A trailing variables blob is itself brace-balanced, so
	// an extractor that shadows the document with it would validate the
	// blob instead and miss the over-budget document below.
	t.Run("trailing -f fields do not shadow the query", func(t *testing.T) {
		extra := []string{"-f", `variables={"n": 9}`}

		good := `query { repository(owner: "o", name: "r") { pullRequests(first: 500000) { nodes { number } } } }`
		if rc, _, stderr := runGhGraphql(t, good, nil, extra...); rc != 0 {
			t.Fatalf("valid document with trailing field must dispatch, exit %d, stderr: %s", rc, stderr)
		}

		bad := `query { repository(owner: "o", name: "r") { pullRequests(first: 600000) { nodes { number } } } }`
		rc, _, stderr := runGhGraphql(t, bad, nil, extra...)
		if rc != 4 {
			t.Fatalf("rejected document with trailing field must exit 4, got %d, stderr: %s", rc, stderr)
		}
		if want := "gh: graphql query rejected: the estimated node count exceeds the 500000 budget\n"; stderr != want {
			t.Fatalf("rejection must be one exact stderr line: %q", stderr)
		}
	})
}

// TestGraphqlStubValidationPrecedence pins the ordering #504 imposes:
// the validator runs before the #499 knobs, and the knobs still hold
// once a document is clean.
func TestGraphqlStubValidationPrecedence(t *testing.T) {
	const truncated = `query($o: String!) { organization(login: $o) { pullRequests(first: 40) { nodes {`

	t.Run("malformed refused with errors knob armed", func(t *testing.T) {
		_, _, stderr := runGhGraphql(t, truncated,
			[]string{"GH_STUB_GQL_ERRORS=Selections can't be made directly on unions"})
		if !strings.Contains(stderr, "gh: graphql query rejected: unclosed {") {
			t.Fatalf("validation must run before GH_STUB_GQL_ERRORS, stderr: %q", stderr)
		}
	})

	t.Run("errors body delivered on a valid query", func(t *testing.T) {
		rc, out, _ := runGhGraphql(t, `{ viewer { login } }`,
			[]string{"GH_STUB_GQL_ERRORS=Selections can't be made directly on unions"})
		if rc != 0 {
			t.Fatalf("errors body must keep exit 0, got %d", rc)
		}
		if !strings.Contains(out, `"errors"`) || !strings.Contains(out, `can't be`) {
			t.Fatalf("errors body missing, stdout: %q", out)
		}
	})

	t.Run("rc knob fails a valid query", func(t *testing.T) {
		rc, _, stderr := runGhGraphql(t, `{ viewer { login } }`, []string{"GH_STUB_GQL_RC=1"})
		if rc != 1 || !strings.Contains(stderr, "server refused") {
			t.Fatalf("rc knob must fail the call, rc %d, stderr %q", rc, stderr)
		}
	})
}
