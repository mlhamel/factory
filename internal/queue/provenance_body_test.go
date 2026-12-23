package queue

import (
	"encoding/json"
	"strings"
	"testing"

	pins "github.com/mlhamel/factory"
)

// provSession is the fixture session: a plausible stamp, a full model
// reference with provider prefix and tag, and a token pair. The exact
// model string rides in the row — the canonical form is the model:
// label's business, never the block's.
var provSession = provenanceSession{
	session:  "20261222-221747",
	model:    "ollama/glm-5.3-flash:cloud",
	provider: "ollama",
	duration: 41.5,
	usage:    sessionUsage{tokensIn: ptr64(1200), tokensOut: ptr64(340)},
}

// wantProvBlock is the exact block provSession renders — one row,
// session id, exact model string, known token pair, one-decimal
// duration. Rendered through the splicer rather than duplicated by
// hand where the test asserts fragments only.
func wantProvBlock(t *testing.T) string {
	t.Helper()
	return renderProvBlock([]string{provenanceRow(provSession)})
}

func TestProvenanceRowRendersEveryKnownCell(t *testing.T) {
	want := "| 20261222-221747 | opencode | ollama/glm-5.3-flash:cloud | ollama | 1200 in / 340 out | 41.5s |\n"
	if got := provenanceRow(provSession); got != want {
		t.Fatalf("row = %q — want %q", got, want)
	}
}

func TestProvenanceRowRendersUnknownForEmptyCells(t *testing.T) {
	ps := provenanceSession{session: "s1", duration: 0}
	want := "| s1 | opencode | unknown | unknown | unknown | 0s |\n"
	if got := provenanceRow(ps); got != want {
		t.Fatalf("row = %q — want %q", got, want)
	}
}

func TestProvenanceProviderPrefersEnvThenPrefix(t *testing.T) {
	cases := []struct {
		name  string
		e     *Env
		model string
		want  string
	}{
		{"env wins", &Env{Provider: "zai-coding-plan"}, "ollama/glm-5.3-flash:cloud", "zai-coding-plan"},
		{"model prefix", &Env{}, "ollama/glm-5.3-flash:cloud", "ollama"},
		{"bare model", &Env{}, "glm-4.6", ""},
		{"nil env prefix", nil, "ollama/glm-5.3-flash:cloud", "ollama"},
		{"nil env bare", nil, "glm-4.6", ""},
	}
	for _, tc := range cases {
		if got := provenanceProvider(tc.e, tc.model); got != tc.want {
			t.Errorf("%s: provider = %q — want %q", tc.name, got, tc.want)
		}
	}
}

func TestPRNumberOfURL(t *testing.T) {
	cases := []struct {
		url  string
		want int
	}{
		{"https://github.com/mlhamel/factory/pull/7", 7},
		{"https://github.com/mlhamel/factory/pull/7/", 7},
		{"  https://github.com/mlhamel/factory/pull/7 \n", 7},
		{"https://github.com/mlhamel/factory/pull/abc", 0},
		{"not a url", 0},
		{"", 0},
	}
	for _, tc := range cases {
		if got := prNumberOfURL(tc.url); got != tc.want {
			t.Errorf("prNumberOfURL(%q) = %d — want %d", tc.url, got, tc.want)
		}
	}
}

func TestWithProvenanceBlockAppendsAfterBody(t *testing.T) {
	body := "# Drainer pass\n\nIt did the thing.\n\nCloses #42\n"
	want := body + "\n" + wantProvBlock(t) + "\n"
	if got := withProvenanceBlock(body, provSession); got != want {
		t.Fatalf("spliced = %q — want %q", got, want)
	}
}

func TestWithProvenanceBlockBlankBodyBecomesBlockOnly(t *testing.T) {
	for _, body := range []string{"", "\n", "  \n\t"} {
		want := wantProvBlock(t) + "\n"
		if got := withProvenanceBlock(body, provSession); got != want {
			t.Fatalf("spliced(%q) = %q — want %q", body, got, want)
		}
	}
}

func TestWithProvenanceBlockRefreshesSessionRowKeepsOthers(t *testing.T) {
	oldBlock := provBlockBegin + "\n" +
		"## Session provenance\n\n" +
		"| Session | Runner | Model | Provider | Tokens | Duration |\n" +
		"| --- | --- | --- | --- | --- | --- |\n" +
		"| 20261220-101112 | opencode | other/model:tag | other | 5 in / 6 out | 9s |\n" +
		"| 20261222-221747 | opencode | stale:old | stale | 1 in / 2 out | 1s |\n" +
		provBlockEnd
	body := "Closes #7\n\n" + oldBlock + "\n\nTrailing prose.\n"
	got := withProvenanceBlock(body, provSession)

	// The fresh row replaced the stale one exactly once.
	if n := strings.Count(got, "| 20261222-221747 |"); n != 1 {
		t.Fatalf("session id appears %d times — want 1, body:\n%s", n, got)
	}
	// A prior session's row survives verbatim.
	if !strings.Contains(got, "| 20261220-101112 | opencode | other/model:tag | other | 5 in / 6 out | 9s |\n") {
		t.Fatalf("prior session's row must survive verbatim, body:\n%s", got)
	}
	// Everything outside the block is byte-for-byte untouched, the
	// prior session's row survives, and the re-rendered block appends
	// the fresh row in place of the one dropped.
	want := "Closes #7\n\n" + renderProvBlock([]string{
		"| 20261220-101112 | opencode | other/model:tag | other | 5 in / 6 out | 9s |\n",
		provenanceRow(provSession),
	}) + "\n\nTrailing prose.\n"
	if got != want {
		t.Fatalf("refreshed body:\n%s\n— want:\n%s", got, want)
	}
}

func TestWithProvenanceBlockIgnoresUnmatchedBeginMarker(t *testing.T) {
	// A stray begin with no end is not a splice target — append a fresh
	// block rather than chewing the rest of the body.
	body := "prose " + provBlockBegin + " more prose\n"
	want := body + "\n" + wantProvBlock(t) + "\n"
	if got := withProvenanceBlock(body, provSession); got != want {
		t.Fatalf("spliced = %q — want %q", got, want)
	}
}

// provTagHarness is provHarness with the body round-trip knobs wired:
// an e with a model, the api GET answer and the patch log. The label
// arm (PROV_LABEL_LIST_JSON/PROV_*_RC) stays at the caller's disposal.
func provTagHarness(t *testing.T) (*Env, string, string) {
	t.Helper()
	e, log := provHarness(t)
	patchLog := t.TempDir() + "/patch.log"
	t.Setenv("PROV_PATCH_LOG", patchLog)
	t.Setenv("PROV_API_BODY", "Base body.\n\nCloses #42\n")
	e.Model = "ollama/glm-5.3-flash:cloud"
	return e, log, patchLog
}

// TestProvenanceSessionForFallsBackToSessionDefault: #1097 — a session
// no queue-known model (keyless carrier, older launcher) is billed as
// the versions.env default. provenanceSessionFor resolves the model
// where the block is built, so the minted label carries the canonical
// default tag and the row cell shows the real reference — no unknown,
// and the provider column follows the resolved model.
func TestProvenanceSessionForFallsBackToSessionDefault(t *testing.T) {
	e, log, patchLog := provTagHarness(t)
	e.Model = ""

	ps := provenanceSessionFor(e, provSession.session, provSession.duration, provSession.usage)
	if ps.model != pins.ModelDefault {
		t.Fatalf("model = %q — want the versions.env default %q", ps.model, pins.ModelDefault)
	}
	if ps.provider != "ollama" {
		t.Errorf("provider = %q — want ollama, derived from the resolved model", ps.provider)
	}

	// A queue-known model keeps winning over the default.
	e.Model = "other/m:tag"
	if got := provenanceSessionFor(e, "s", 0, sessionUsage{}).model; got != "other/m:tag" {
		t.Errorf("known model overridden: %q", got)
	}

	// End to end: the empty-model session tags its PR with the
	// default's label and rows the default's reference, not unknown.
	e.Model = ""
	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7, ps, func(s string) { warns = append(warns, s) })
	minted := false
	for _, line := range stubLines(t, log) {
		if strings.Contains(line, "label create model:glm-5.3-flash") {
			minted = true
		}
	}
	if !minted {
		t.Fatalf("no model:glm-5.3-flash label mint in the gh log:\n%s", strings.Join(stubLines(t, log), "\n"))
	}
	payload := stubLines(t, patchLog)
	if len(payload) != 1 {
		t.Fatalf("want one patch payload, got %d:\n%s", len(payload), strings.Join(payload, "\n"))
	}
	if !strings.Contains(payload[0], "| opencode | ollama/glm-5.3-flash:cloud | ollama |") {
		t.Fatalf("row must show the resolved model reference:\n%s", payload[0])
	}
	if strings.Contains(payload[0], "unknown") {
		t.Errorf("no unknown cells after the fallback:\n%s", payload[0])
	}
	if len(warns) != 0 {
		t.Fatalf("fallback must stay silent, warnings:\n%s", strings.Join(warns, "\n"))
	}
}

func TestTagSessionProvenanceHappyPath(t *testing.T) {
	e, log, patchLog := provTagHarness(t)
	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7, provSession, func(s string) { warns = append(warns, s) })

	// The label pair is minted (fresh repo) and attached, the body is
	// fetched plain — six deterministic calls — and the seventh is the
	// PATCH whose --input path is a random CreateTemp name, matched by
	// prefix and pinned through the payload it staged.
	lines := stubLines(t, log)
	patchPrefix := "api repos/mlhamel/factory/pulls/7 -X PATCH --input "
	if len(lines) != 7 || !strings.HasPrefix(lines[6], patchPrefix) {
		t.Fatalf("want 6 label/fetch calls plus the PATCH, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !equalLines(lines[:6], []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"label create agent:opencode --repo mlhamel/factory --color 7057ff",
		"label create model:glm-5.3-flash --repo mlhamel/factory --color bfd4f2",
		"issue edit 7 --repo mlhamel/factory --add-label agent:opencode",
		"issue edit 7 --repo mlhamel/factory --add-label model:glm-5.3-flash",
		"api repos/mlhamel/factory/pulls/7 --jq .body",
	}) {
		t.Fatalf("label/fetch sequence drifted:\n%s", strings.Join(lines[:6], "\n"))
	}

	// The payload the caller staged is exactly what the PR body would
	// have become.
	payload := stubLines(t, patchLog)
	if len(payload) != 1 {
		t.Fatalf("want one patch payload, got %d:\n%s", len(payload), strings.Join(payload, "\n"))
	}
	var row struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(payload[0]), &row); err != nil {
		t.Fatalf("patch payload %q: %v", payload[0], err)
	}
	if want := withProvenanceBlock("Base body.\n\nCloses #42\n", provSession); row.Body != want {
		t.Fatalf("patched body:\n%s\n— want:\n%s", row.Body, want)
	}

	if len(warns) != 0 {
		t.Fatalf("happy path must stay silent, warnings:\n%s", strings.Join(warns, "\n"))
	}
}

func TestTagSessionProvenanceMintsNothingWhenLabelsExist(t *testing.T) {
	e, log, patchLog := provTagHarness(t)
	t.Setenv("PROV_LABEL_LIST_JSON", `[{"name":"agent:opencode"},{"name":"model:glm-5.3-flash"}]`)
	tagSessionProvenance(e, "mlhamel/factory", 7, provSession, func(string) {})
	lines := stubLines(t, log)
	for _, line := range lines {
		if strings.Contains(line, "label create") {
			t.Fatalf("existing labels must never be re-minted:\n%s", strings.Join(lines, "\n"))
		}
	}
	if n := len(stubLines(t, patchLog)); n != 1 {
		t.Fatalf("want the body patched regardless, got %d payloads", n)
	}
}

func TestTagSessionProvenanceWarnsButContinuesOnLabelFailure(t *testing.T) {
	e, log, patchLog := provTagHarness(t)
	t.Setenv("PROV_EDIT_RC", "1")
	t.Setenv("PROV_EDIT_MSG", "gh: nope")
	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7, provSession, func(s string) { warns = append(warns, s) })
	if len(warns) != 1 {
		t.Fatalf("want exactly one label-side warning, got %d:\n%s", len(warns), strings.Join(warns, "\n"))
	}
	for _, frag := range []string{"WARNING could not tag PR #7", "gh issue edit"} {
		if !strings.Contains(warns[0], frag) {
			t.Fatalf("warning %q must carry %q", warns[0], frag)
		}
	}
	if n := len(stubLines(t, patchLog)); n != 1 {
		t.Fatalf("the body step must still land, got %d payloads", n)
	}
	if !strings.Contains(stubLines(t, log)[1], "label create agent:opencode") {
		t.Fatalf("the label attempt must be the second call:\n%s", strings.Join(stubLines(t, log), "\n"))
	}
}

func TestTagSessionProvenanceWarnsButContinuesOnBodyFailure(t *testing.T) {
	e, log, patchLog := provTagHarness(t)
	t.Setenv("PROV_API_FAIL_RC", "1")
	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7, provSession, func(s string) { warns = append(warns, s) })
	if len(warns) != 1 {
		t.Fatalf("want exactly one body-side warning, got %d:\n%s", len(warns), strings.Join(warns, "\n"))
	}
	if !strings.Contains(warns[0], "provenance block fetch") {
		t.Fatalf("warning %q must come from the fetch", warns[0])
	}
	if n := len(stubLines(t, patchLog)); n != 0 {
		t.Fatalf("a failed fetch must stage nothing, got %d payloads", n)
	}
	lines := stubLines(t, log)
	for _, frag := range []string{"label create agent:opencode", "label create model:glm-5.3-flash", "issue edit 7"} {
		if !strings.Contains(strings.Join(lines, "\n"), frag) {
			t.Fatalf("the label work must have landed despite the body failure:\n%s", strings.Join(lines, "\n"))
		}
	}
}

func TestTagSessionProvenanceWarnsTwiceWhenBothSidesFail(t *testing.T) {
	e, log, _ := provTagHarness(t)
	t.Setenv("PROV_EDIT_RC", "1")
	t.Setenv("PROV_EDIT_MSG", "gh: nope")
	t.Setenv("PROV_API_FAIL_RC", "1")
	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7, provSession, func(s string) { warns = append(warns, s) })
	if len(warns) != 2 {
		t.Fatalf("want one warning per failing step, got %d:\n%s", len(warns), strings.Join(warns, "\n"))
	}
	if !strings.Contains(strings.Join(warns, "\n"), "WARNING could not tag PR #7") {
		t.Fatalf("warnings must carry the tag shape:\n%s", strings.Join(warns, "\n"))
	}
	if lines := stubLines(t, log); len(lines) != 5 {
		t.Fatalf("each failing step stops at its own first failure — list, one create per label, the first edit, the GET:\n%s", strings.Join(lines, "\n"))
	}
}

func TestTagSessionProvenanceNilSayDoesNotPanic(t *testing.T) {
	e, _, _ := provTagHarness(t)
	t.Setenv("PROV_API_FAIL_RC", "1")
	tagSessionProvenance(e, "mlhamel/factory", 7, provSession, nil)
}

func TestTagSessionProvenanceEmptyModelSkipsLabels(t *testing.T) {
	e, log, patchLog := provTagHarness(t)
	ps := provSession
	ps.model = ""
	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7, ps, func(s string) { warns = append(warns, s) })
	// The runner label still mints — only the empty model half of the
	// pair is skipped (provenanceLabels skips a component only when it
	// is empty, not the pair).
	for _, line := range stubLines(t, log) {
		if strings.Contains(line, "model:") {
			t.Fatalf("an unnamed model must mint no model: label:\n%s", strings.Join(stubLines(t, log), "\n"))
		}
	}
	payload := stubLines(t, patchLog)
	if len(payload) != 1 {
		t.Fatalf("want the body patched regardless, got %d payloads", len(payload))
	}
	var row struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(payload[0]), &row); err != nil {
		t.Fatalf("patch payload %q: %v", payload[0], err)
	}
	if !strings.Contains(row.Body, "| "+provSession.session+" | opencode | unknown |") {
		t.Fatalf("the model cell must render unknown, body:\n%s", row.Body)
	}
	if len(warns) != 0 {
		t.Fatalf("a skipped label pair is not a failure:\n%s", strings.Join(warns, "\n"))
	}
}

func TestTagSessionProvenanceSkipsNonPositiveNumber(t *testing.T) {
	e, log, _ := provTagHarness(t)
	tagSessionProvenance(e, "mlhamel/factory", 0, provSession, func(string) {})
	if got := strings.Join(stubLines(t, log), "\n"); got != "" {
		t.Fatalf("number 0 must short-circuit, gh saw:\n%s", got)
	}
}

func TestUpsertProvenanceBodyRefreshesThroughStub(t *testing.T) {
	e, _, patchLog := provTagHarness(t)
	// A body already carrying the session's row — one stale, one
	// belonging to a prior session — plus a closing reference outside
	// the block.
	t.Setenv("PROV_API_BODY", "Closes #42\n\n"+provBlockBegin+"\n"+
		"## Session provenance\n\n"+
		"| Session | Runner | Model | Provider | Tokens | Duration |\n"+
		"| --- | --- | --- | --- | --- | --- |\n"+
		"| 20261220-101112 | opencode | other/model:tag | other | 5 in / 6 out | 9s |\n"+
		"| 20261222-221747 | opencode | stale:old | stale | 1 in / 2 out | 1s |\n"+
		provBlockEnd+"\n")
	if err := upsertProvenanceBody(e, "mlhamel/factory", 7, provSession); err != nil {
		t.Fatalf("upsertProvenanceBody: %v", err)
	}
	payload := stubLines(t, patchLog)
	if len(payload) != 1 {
		t.Fatalf("want one patch payload, got %d:\n%s", len(payload), strings.Join(payload, "\n"))
	}
	var row struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(payload[0]), &row); err != nil {
		t.Fatalf("patch payload %q: %v", payload[0], err)
	}
	if n := strings.Count(row.Body, "| 20261222-221747 |"); n != 1 {
		t.Fatalf("want the session's row replaced, got %d occurrences:\n%s", n, row.Body)
	}
	if !strings.Contains(row.Body, "Closes #42\n\n") {
		t.Fatalf("everything outside the block must survive:\n%s", row.Body)
	}
	if !strings.Contains(row.Body, provenanceRow(provSession)) {
		t.Fatalf("want the fresh row re-rendered in place:\n%s", row.Body)
	}
}

func TestUpsertProvenanceBodyWrapsFetchFailure(t *testing.T) {
	e, _, _ := provTagHarness(t)
	t.Setenv("PROV_API_FAIL_RC", "1")
	err := upsertProvenanceBody(e, "mlhamel/factory", 7, provSession)
	if err == nil {
		t.Fatal("want the fetch failure wrapped, got nil")
	}
	if !strings.Contains(err.Error(), "provenance block fetch for PR #7 failed") {
		t.Fatalf("error = %v — want the wrapped fetch failure", err)
	}
}
