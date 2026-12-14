package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// closerefEditShim stands in front of the shared gh stub: it handles the
// one call the sweep makes that the shared body has no arm for —
// `gh api repos/R/pulls/N -X PATCH --input F` — by recording the PATCH
// payload GitHub receives (into closeref-body-<n>) and exiting 0, the
// flipSetup capture pattern. Everything else falls through to the shared
// body — including `gh api graphql`, whose documents (the #815 ready
// scan, the blocker state query) the shared body replays and a REST-only
// api arm would answer with an empty body, decoding as a JSON error.
var closerefEditShim = `if [ "$1" = "api" ] && [ "${2:-}" != "graphql" ]; then
  n="${2##*/pulls/}"
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--input" ]; then
      cat "$a" > "${GH_STUB_DATA:?}/closeref-body-$n"
    fi
    prev="$a"
  done
  if [ -n "$GH_STUB_LOG" ]; then echo "gh $*" >> "$GH_STUB_LOG"; fi
  if [ "${GH_STUB_QUEUE_PR_PATCH_RC:-0}" != "0" ]; then
    echo "gh: the patch failed" >&2
    exit "$GH_STUB_QUEUE_PR_PATCH_RC"
  fi
  exit 0
fi
if [ "$1" = "pr" ] && [ "${2:-}" = "list" ] && [ "${GH_STUB_QUEUE_LIST_RC:-0}" != "0" ]; then
  if [ -n "$GH_STUB_LOG" ]; then echo "gh $*" >> "$GH_STUB_LOG"; fi
  echo "gh: the pr list read failed" >&2
  exit "$GH_STUB_QUEUE_LIST_RC"
fi
` + ghStubBody

// closerefSetup stands a lean gh-stub env up for one ensurePrClosingRefs
// scenario: no git/opencode calls, the edit-capture shim, and a bot user
// so the sweep's gate has something to match.
func closerefSetup(t *testing.T) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh", closerefEditShim)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "gh.log"))
	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		Labels:   defaultLabels,
		BotUser:  "mlhamel-factory-agent[bot]",
	}
	return e, data
}

// closerefBodyLiteral encodes one body the way the sweep's jq does — as a
// JSON string literal — so a seeded row travels exactly the format the
// real `gh pr list --jq` lays out.
func closerefBodyLiteral(t *testing.T, body string) string {
	t.Helper()
	literal, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(literal)
}

// closerefBodyReadsBack returns the body the sweep staged for PR <n>,
// parsed back out of the recorded PATCH payload.
func closerefBodyReadsBack(t *testing.T, data, n string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(data, "closeref-body-"+n))
	if err != nil {
		t.Fatalf("PR #%s was never edited: %v", n, err)
	}
	var payload struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("the PATCH payload for PR #%s is unreadable: %v", n, err)
	}
	return payload.Body
}

func TestEnsurePrClosingRefsAppendsMissingRef(t *testing.T) {
	e, data := closerefSetup(t)
	rows := []string{
		strings.Join([]string{"91", "agent-7-20261207-221412", "mlhamel-factory-agent[bot]",
			closerefBodyLiteral(t, "Summary\n\n- item\n")}, "\t"),
		strings.Join([]string{"92", "agent-11-20261208-101010", "mlhamel-factory-agent[bot]",
			closerefBodyLiteral(t, "")}, "\t"),
		// A human PR on a queue branch: never edited.
		strings.Join([]string{"93", "agent-7-20261207-221412", "mlhamel",
			closerefBodyLiteral(t, "hand-rolled")}, "\t"),
		// A bot PR on a branch that carries no issue: never edited.
		strings.Join([]string{"94", "sync-gvisor-20261210", "app/mlhamel-factory-agent",
			closerefBodyLiteral(t, "off-convention")}, "\t"),
		// A malformed row: the branch gate skips it quietly.
		"   ",
	}
	t.Setenv("GH_STUB_QUEUE_PRS", strings.Join(rows, "\n"))
	out := ensurePrClosingRefs(e, "mlhamel/factory")
	want := strings.Join([]string{
		"queue: pr closing refs: appended Closes #7 to PR #91",
		"queue: pr closing refs: appended Closes #11 to PR #92",
		"",
	}, "\n")
	if out != want {
		t.Fatalf("want only the on-convention bot PRs appended, got:\n%s", out)
	}
	if got := closerefBodyReadsBack(t, data, "91"); got != "Summary\n\n- item\n\n\nCloses #7" {
		t.Errorf("the multi-line body must survive to the edit, got:\n%s", got)
	}
	if got := closerefBodyReadsBack(t, data, "92"); got != "Closes #11" {
		t.Errorf("an empty body just gains the reference, got:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(data, "closeref-body-93")); err == nil {
		t.Error("a human PR must never be edited")
	}
	if _, err := os.Stat(filepath.Join(data, "closeref-body-94")); err == nil {
		t.Error("a PR off the agent- branch convention must never be edited")
	}
}

func TestEnsurePrClosingRefsIdempotent(t *testing.T) {
	e, data := closerefSetup(t)
	row := func(body string) string {
		return strings.Join([]string{"91", "agent-7-20261207-221412",
			"mlhamel-factory-agent[bot]", closerefBodyLiteral(t, body)}, "\t")
	}
	for _, body := range []string{"Resolves #7.", "fixes #7 tomorrow", "Closed #7.", "FIXED #7"} {
		t.Setenv("GH_STUB_QUEUE_PRS", row(body))
		if out := ensurePrClosingRefs(e, "mlhamel/factory"); out != "" {
			t.Fatalf("a body already carrying %q must be left alone, got:\n%s", body, out)
		}
		if _, err := os.Stat(filepath.Join(data, "closeref-body-91")); err == nil {
			t.Fatalf("a body already carrying %q must never be edited", body)
		}
	}

	// A reference to a different issue is not coverage: the sweep still
	// appends the row's own issue.
	t.Setenv("GH_STUB_QUEUE_PRS", row("Fixes #9, not ours."))
	if out := ensurePrClosingRefs(e, "mlhamel/factory"); out == "" {
		t.Fatal("want an append for the PR's own issue")
	}
	if got := closerefBodyReadsBack(t, data, "91"); got != "Fixes #9, not ours.\n\nCloses #7" {
		t.Errorf("want the own-issue append, got:\n%s", got)
	}

	// And a second pass over the edited body adds nothing: the capture
	// file stays frozen at the first append.
	frozen, err := os.ReadFile(filepath.Join(data, "closeref-body-91"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_STUB_QUEUE_PRS", row("Fixes #9, not ours.\n\nCloses #7"))
	if out := ensurePrClosingRefs(e, "mlhamel/factory"); out != "" {
		t.Fatalf("the second pass must be a no-op, got:\n%s", out)
	}
	again, err := os.ReadFile(filepath.Join(data, "closeref-body-91"))
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(frozen) {
		t.Fatalf("the second pass rewrote the body:\nfirst: %q\nsecond: %q",
			string(frozen), string(again))
	}
}

func TestEnsurePrClosingRefsSkipsWhenBotUserUnset(t *testing.T) {
	e, data := closerefSetup(t)
	e.BotUser = ""
	t.Setenv("GH_STUB_QUEUE_PRS", strings.Join([]string{
		strings.Join([]string{"91", "agent-7-20261207-221412", "mlhamel-factory-agent[bot]",
			closerefBodyLiteral(t, "no ref")}, "\t"),
	}, "\n"))
	if out := ensurePrClosingRefs(e, "mlhamel/factory"); out != "" {
		t.Fatalf("an unset bot user must disable the sweep, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(data, "closeref-body-91")); err == nil {
		t.Error("an unset bot user must disable the sweep")
	}
}

func TestEnsurePrClosingRefsListFailsDegraded(t *testing.T) {
	e, data := closerefSetup(t)
	t.Setenv("GH_STUB_QUEUE_LIST_RC", "3")
	out := ensurePrClosingRefs(e, "mlhamel/factory")
	if out != "queue: pr closing refs: WARNING could not list open pull requests — the pass continues\n" {
		t.Fatalf("want the degraded-read warning, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(data, "closeref-body-91")); err == nil {
		t.Error("a failed list must not edit anything")
	}
}

func TestEnsurePrClosingRefsUnreadableBodyDegraded(t *testing.T) {
	e, data := closerefSetup(t)
	t.Setenv("GH_STUB_QUEUE_PRS", strings.Join([]string{
		strings.Join([]string{"91", "agent-7-20261207-221412",
			"mlhamel-factory-agent[bot]", "not json"}, "\t"),
	}, "\n"))
	out := ensurePrClosingRefs(e, "mlhamel/factory")
	if out != "queue: pr closing refs: WARNING PR #91 body is unreadable — skipping\n" {
		t.Fatalf("want the unreadable-body warning, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(data, "closeref-body-91")); err == nil {
		t.Error("an unreadable body must not be edited")
	}
}

func TestEnsurePrClosingRefsEditFailsDegraded(t *testing.T) {
	e, data := closerefSetup(t)
	t.Setenv("GH_STUB_QUEUE_PR_PATCH_RC", "4")
	t.Setenv("GH_STUB_QUEUE_PRS", strings.Join([]string{
		strings.Join([]string{"91", "agent-7-20261207-221412", "mlhamel-factory-agent[bot]",
			closerefBodyLiteral(t, "no ref")}, "\t"),
	}, "\n"))
	out := ensurePrClosingRefs(e, "mlhamel/factory")
	if out != "queue: pr closing refs: WARNING PR #91 could not be edited with Closes #7 — the pass continues\n" {
		t.Fatalf("want the edit-failure warning, got:\n%s", out)
	}
	if _, err := os.ReadFile(filepath.Join(data, "closeref-body-91")); err != nil {
		t.Fatalf("the shim still captures the body it was offered: %v", err)
	}
}

// TestClosingRefsE2EHappy drives the whole Run pass and finds the sweep
// sitting in its housekeeping slot: the verbose line, the append, the
// pass output.
func TestClosingRefsE2EHappy(t *testing.T) {
	clone, pathDir, data := e2eSetup(t)
	e2eBranchAgent(t, clone, false)
	// Swap the plain shared gh stub for the capture shim: identical
	// behavior everywhere except the sweep's REST PATCH, whose payload is
	// recorded instead of erroring out at the shared body's fall-through.
	stubBin(t, pathDir, "gh", closerefEditShim)
	rows := []string{
		strings.Join([]string{"91", "agent-7-20261211-0900", "mlhamel-factory-agent[bot]",
			closerefBodyLiteral(t, "No closing ref yet.")}, "\t"),
	}
	t.Setenv("GH_STUB_QUEUE_PRS", strings.Join(rows, "\n"))

	e := drainEnv(t, pathDir)
	e.BotUser = "mlhamel-factory-agent[bot]"
	e.RepoDir = clone
	e.LogDir = filepath.Dir(clone)
	e.Verbose = true
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "queue: run pass: housekeeping — ensure the open queue PRs carry Closes #N\n") {
		t.Fatalf("want the verbose housekeeping line, got:\n%s", out)
	}
	if !strings.Contains(out, "queue: pr closing refs: appended Closes #7 to PR #91") {
		t.Fatalf("want the append line, got:\n%s", out)
	}
	if got := closerefBodyReadsBack(t, data, "91"); got != "No closing ref yet.\n\nCloses #7" {
		t.Errorf("the PR body GitHub received is wrong:\n%s", got)
	}
}
