package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	want := "| 20261222-221747 | opencode | ollama/glm-5.3-flash:cloud | ollama | 1200 in / 340 out | 41.5s | none |\n"
	if got := provenanceRow(provSession); got != want {
		t.Fatalf("row = %q — want %q", got, want)
	}
}

func TestProvenanceRowRendersUnknownForEmptyCells(t *testing.T) {
	ps := provenanceSession{session: "s1", duration: 0}
	want := "| s1 | opencode | unknown | unknown | unknown | 0s | none |\n"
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
	// The consult trail read (#1242) is anchored in the log dir; the
	// default is an empty one — a session that rode with no consults.
	e.LogDir = t.TempDir()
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

	ps := provenanceSessionFor(e, "7", provSession.session, provSession.duration, provSession.usage)
	if ps.model != pins.ModelDefault {
		t.Fatalf("model = %q — want the versions.env default %q", ps.model, pins.ModelDefault)
	}
	if ps.provider != "ollama" {
		t.Errorf("provider = %q — want ollama, derived from the resolved model", ps.provider)
	}

	// A queue-known model keeps winning over the default.
	e.Model = "other/m:tag"
	if got := provenanceSessionFor(e, "7", "s", 0, sessionUsage{}).model; got != "other/m:tag" {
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

// — #1242: the consult trail —

// seedConsultRecord drops one consult record into the log dir the tag
// harness anchors the trail read in, under the base name the consult
// hooks mint (issue-<issue>-<stamp>-<trigger>consult[<seq>].json).
func seedConsultRecord(t *testing.T, logDir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(logDir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
}

// TestConsultSessionTrailsReadsAppliedOnly: the reader takes every
// trigger's record under the session's (issue, stamp) key, keeps only
// the applied ones — a failed consult or one whose reply lost the
// parse gate never rode the prompt, so it did not influence the
// session — and skips records it cannot decode. The write side's
// ".consult-*.tmp" spool files sit outside the issue-anchored glob by
// construction; a non-consult file does too.
func TestConsultSessionTrailsReadsAppliedOnly(t *testing.T) {
	dir := t.TempDir()
	e := &Env{LogDir: dir}
	const stamp = "20261231-100000"
	seedConsultRecord(t, dir, "issue-7-"+stamp+"-planconsult.json",
		`{"trigger": "plan", "model": "zai-coding-plan/glm-4.6:480b-cloud",
		  "outcome": "applied", "tokens_in": 101, "tokens_out": 202,
		  "duration_s": 5.5, "question": "q", "transcript": "t"}`)
	seedConsultRecord(t, dir, "issue-7-"+stamp+"-requeueconsult-2.json",
		`{"trigger": "requeue", "model": "ollama/glm-5.3-flash:cloud",
		  "outcome": "applied", "duration_s": 1}`)
	seedConsultRecord(t, dir, "issue-7-"+stamp+"-planconsult-3.json",
		`{"trigger": "plan", "model": "zai-coding-plan/glm-4.6:480b-cloud",
		  "outcome": "failed", "error": "advisor unreachable"}`)
	seedConsultRecord(t, dir, "issue-7-"+stamp+"-reviewconsult-4.json",
		`{"trigger": "review", "model": "zai-coding-plan/glm-4.6:480b-cloud",
		  "outcome": "parse-failed"}`)
	seedConsultRecord(t, dir, "issue-7-"+stamp+"-cmdconsult-5.json",
		`{"trigger": "cmd", "model": "", "outcome": "applied"}`)
	seedConsultRecord(t, dir, "issue-7-"+stamp+"-cmdconsult-6.json", "{not json")
	seedConsultRecord(t, dir, ".consult-"+stamp+".tmp", `{}`)
	seedConsultRecord(t, dir, "issue-8-"+stamp+"-planconsult.json", `{}`)

	trails := consultSessionTrails(e, "7", stamp)
	if len(trails) != 2 {
		t.Fatalf("want exactly the two applied trails, got %d: %+v", len(trails), trails)
	}
	if trails[0].trigger != "plan" || trails[0].model != "zai-coding-plan/glm-4.6:480b-cloud" {
		t.Fatalf("trail[0] = %+v — want the plan consult's", trails[0])
	}
	if trails[0].tokensIn == nil || *trails[0].tokensIn != 101 ||
		trails[0].tokensOut == nil || *trails[0].tokensOut != 202 {
		t.Fatalf("trail[0] billing = %+v — want 101/202", trails[0])
	}
	if trails[0].seconds != 5.5 {
		t.Fatalf("trail[0] seconds = %v — want 5.5", trails[0].seconds)
	}
	if trails[1].trigger != "requeue" || trails[1].tokensIn != nil || trails[1].tokensOut != nil {
		t.Fatalf("trail[1] = %+v — want the requeue consult's, billing unknown", trails[1])
	}

	// An empty trail for a key nothing mints — the shape stays total.
	if got := consultSessionTrails(e, "7", "20991231-000000"); got != nil {
		t.Fatalf("unknown key read %d trails — want nil", len(got))
	}
}

// TestConsultTrailCell: per applied consult — the trigger that minted
// it, the raw model that answered, the known billing, the seconds —
// "none" without a trail, "; "-joined for the multi-consult shape.
func TestConsultTrailCell(t *testing.T) {
	cases := []struct {
		name   string
		trails []consultTrail
		want   string
	}{
		{"no trail", nil, "none"},
		{"single with billing", []consultTrail{
			{trigger: "plan", model: "zai-coding-plan/glm-4.6:480b-cloud", tokensIn: ptr64(101), tokensOut: ptr64(202), seconds: 5.5},
		}, "plan (zai-coding-plan/glm-4.6:480b-cloud, 101 in / 202 out, 5.5s)"},
		{"billing unknown", []consultTrail{
			{trigger: "plan", model: "ollama/glm-5.3-flash:cloud"},
		}, "plan (ollama/glm-5.3-flash:cloud)"},
		{
			"duration unknown", []consultTrail{
				{trigger: "plan", model: "m", tokensIn: ptr64(1), tokensOut: ptr64(2)},
			}, "plan (m, 1 in / 2 out)",
		},
		{"multi", []consultTrail{
			{trigger: "plan", model: "a/m", tokensIn: ptr64(1), tokensOut: ptr64(2), seconds: 3},
			{trigger: "review", model: "b/n"},
		}, "plan (a/m, 1 in / 2 out, 3s); review (b/n)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := consultTrailCell(tc.trails); got != tc.want {
				t.Fatalf("cell = %q — want %q", got, tc.want)
			}
		})
	}
}

// TestProvenanceRowCarriesConsultCell: the trail rides the row's final
// column, exactly where the header names it — the cells before it are
// provSession's untouched shape.
func TestProvenanceRowCarriesConsultCell(t *testing.T) {
	ps := provSession
	ps.consults = []consultTrail{{
		trigger:   "plan",
		model:     "zai-coding-plan/glm-4.6:480b-cloud",
		tokensIn:  ptr64(101),
		tokensOut: ptr64(202),
		seconds:   5.5,
	}}
	want := "| 20261222-221747 | opencode | ollama/glm-5.3-flash:cloud | ollama | 1200 in / 340 out | 41.5s | plan (zai-coding-plan/glm-4.6:480b-cloud, 101 in / 202 out, 5.5s) |\n"
	if got := provenanceRow(ps); got != want {
		t.Fatalf("row = %q — want %q", got, want)
	}
}

// TestTagSessionProvenanceCarriesAdvisorTrail: one tag lands the whole
// trail — the advisor model labels mint beside the worker pair and
// attach add-only, while the body's Consult cell rows the raw model
// and billing. A consult on the worker's own model stays out of the
// labels: that one is already riding.
func TestTagSessionProvenanceCarriesAdvisorTrail(t *testing.T) {
	e, log, patchLog := provTagHarness(t)
	const stamp = "20261231-100000"
	seedConsultRecord(t, e.LogDir, "issue-7-"+stamp+"-planconsult-2.json",
		`{"trigger": "plan", "model": "zai-coding-plan/glm-4.6:480b-cloud",
		  "outcome": "applied", "tokens_in": 101, "tokens_out": 202, "duration_s": 5.5}`)
	seedConsultRecord(t, e.LogDir, "issue-7-"+stamp+"-requeueconsult.json",
		`{"trigger": "requeue", "model": "ollama/glm-5.3-flash:cloud", "outcome": "applied"}`)
	seedConsultRecord(t, e.LogDir, "issue-7-"+stamp+"-reviewconsult-2.json",
		`{"trigger": "review", "model": "github-copilot/gpt-5.1", "outcome": "applied"}`)

	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7,
		provenanceSessionFor(e, "7", stamp, 12, provSession.usage),
		func(s string) { warns = append(warns, s) })
	if len(warns) != 0 {
		t.Fatalf("happy path must stay silent, warnings:\n%s", strings.Join(warns, "\n"))
	}

	// Mint and attach order: the worker pair, then the advisor labels
	// in first-seen order, each with the pinned colors; the body write
	// rides after them, its PATCH matched by prefix (random
	// CreateTemp name) and pinned through the payload instead.
	lines := stubLines(t, log)
	if len(lines) != 11 || !strings.HasPrefix(lines[10], "api repos/mlhamel/factory/pulls/7 -X PATCH --input ") {
		t.Fatalf("want 10 label/fetch calls plus the PATCH, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !equalLines(lines[:10], []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"label create agent:opencode --repo mlhamel/factory --color 7057ff",
		"label create model:glm-5.3-flash --repo mlhamel/factory --color bfd4f2",
		"label create model:glm-4.6 --repo mlhamel/factory --color bfd4f2",
		"label create model:gpt-5.1 --repo mlhamel/factory --color bfd4f2",
		"issue edit 7 --repo mlhamel/factory --add-label agent:opencode",
		"issue edit 7 --repo mlhamel/factory --add-label model:glm-5.3-flash",
		"issue edit 7 --repo mlhamel/factory --add-label model:glm-4.6",
		"issue edit 7 --repo mlhamel/factory --add-label model:gpt-5.1",
		"api repos/mlhamel/factory/pulls/7 --jq .body",
	}) {
		t.Fatalf("label/fetch sequence drifted:\n%s", strings.Join(lines[:10], "\n"))
	}

	// The body's Consult cell rows the whole trail — trigger, raw
	// model, known billing — under the session's fresh row.
	var row struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(stubLines(t, patchLog)[0]), &row); err != nil {
		t.Fatalf("patch payload: %v", err)
	}
	wantCell := "plan (zai-coding-plan/glm-4.6:480b-cloud, 101 in / 202 out, 5.5s); " +
		"requeue (ollama/glm-5.3-flash:cloud); review (github-copilot/gpt-5.1)"
	if !strings.Contains(row.Body, wantCell) {
		t.Fatalf("consult cell missing:\n%s", row.Body)
	}
	if n := strings.Count(row.Body, provBlockHeader); n != 1 {
		t.Fatalf("header re-rendered once, got %d:\n%s", n, row.Body)
	}
}

// TestTagSessionProvenanceAccumulatesAdvisorLabels: labels never come
// off — a repeat tag over fully minted provenance mints nothing — yet
// a later consult on a new model still lands. Accumulate by
// construction, remove by never.
func TestTagSessionProvenanceAccumulatesAdvisorLabels(t *testing.T) {
	e, log, _ := provTagHarness(t)
	const stamp = "20261231-100000"
	seedConsultRecord(t, e.LogDir, "issue-7-"+stamp+"-planconsult.json",
		`{"trigger": "plan", "model": "zai-coding-plan/glm-4.6:480b-cloud",
		  "outcome": "applied", "tokens_in": 9, "tokens_out": 10}`)
	// The repo already carries the worker pair and the first advisor.
	t.Setenv("PROV_LABEL_LIST_JSON",
		`[{"name":"agent:opencode"},{"name":"model:glm-5.3-flash"},{"name":"model:glm-4.6"}]`)

	// The repo already carries the worker pair and the first advisor,
	// so the first tag mints nothing: a plain list, the re-attach of
	// all three labels, then the body write — its PATCH matched by
	// prefix (random CreateTemp name).
	tagSessionProvenance(e, "mlhamel/factory", 7,
		provenanceSessionFor(e, "7", stamp, 12, sessionUsage{}), func(string) {})
	lines := stubLines(t, log)
	const patchPrefix = "api repos/mlhamel/factory/pulls/7 -X PATCH --input "
	if len(lines) != 6 || !strings.HasPrefix(lines[5], patchPrefix) {
		t.Fatalf("want list, 3 attaches, fetch, PATCH — got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !equalLines(lines[:5], []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"issue edit 7 --repo mlhamel/factory --add-label agent:opencode",
		"issue edit 7 --repo mlhamel/factory --add-label model:glm-5.3-flash",
		"issue edit 7 --repo mlhamel/factory --add-label model:glm-4.6",
		"api repos/mlhamel/factory/pulls/7 --jq .body",
	}) {
		t.Fatalf("the minted set must never be re-minted or dropped:\n%s", strings.Join(lines[:5], "\n"))
	}

	// A later consult on a new model joins the next tag — one create
	// for the new canonical, all four labels re-attached, the earlier
	// advisor label untouched.
	seedConsultRecord(t, e.LogDir, "issue-7-"+stamp+"-reviewconsult-2.json",
		`{"trigger": "review", "model": "github-copilot/gpt-5.1", "outcome": "applied"}`)
	tagSessionProvenance(e, "mlhamel/factory", 7,
		provenanceSessionFor(e, "7", stamp, 15, sessionUsage{}), func(string) {})
	rest := stubLines(t, log)[len(lines):]
	if len(rest) != 8 || !strings.HasPrefix(rest[7], patchPrefix) {
		t.Fatalf("want list, 1 create, 4 attaches, fetch, PATCH — got %d:\n%s", len(rest), strings.Join(rest, "\n"))
	}
	if !equalLines(rest[:7], []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"label create model:gpt-5.1 --repo mlhamel/factory --color bfd4f2",
		"issue edit 7 --repo mlhamel/factory --add-label agent:opencode",
		"issue edit 7 --repo mlhamel/factory --add-label model:glm-5.3-flash",
		"issue edit 7 --repo mlhamel/factory --add-label model:glm-4.6",
		"issue edit 7 --repo mlhamel/factory --add-label model:gpt-5.1",
		"api repos/mlhamel/factory/pulls/7 --jq .body",
	}) {
		t.Fatalf("the second tag's sequence drifted:\n%s", strings.Join(rest[:7], "\n"))
	}
}

// TestTagSessionProvenanceAdvisorMintFailureWarns: a real advisor
// create failure rides the #1066 warn lane — visible, best-effort, the
// drain's outcome untouched.
func TestTagSessionProvenanceAdvisorMintFailureWarns(t *testing.T) {
	e, log, _ := provTagHarness(t)
	seedConsultRecord(t, e.LogDir, "issue-7-s-planconsult.json",
		`{"trigger": "plan", "model": "zai-coding-plan/glm-4.6:480b-cloud", "outcome": "applied"}`)
	t.Setenv("PROV_CREATE_RC", "1")
	t.Setenv("PROV_CREATE_MSG", `HTTP 404: Not Found (https://api.github.com/repos/mlhamel/factory/labels)`)
	var warns []string
	tagSessionProvenance(e, "mlhamel/factory", 7,
		provenanceSessionFor(e, "7", "s", 0, sessionUsage{}),
		func(s string) { warns = append(warns, s) })
	if len(warns) != 1 {
		t.Fatalf("want the label step's warning, got %d:\n%s", len(warns), strings.Join(warns, "\n"))
	}
	if !strings.Contains(strings.Join(warns, "\n"), "WARNING could not tag PR #7") {
		t.Fatalf("warning must carry the tag shape:\n%s", strings.Join(warns, "\n"))
	}
	// The label phase stops at the first mint failure — the advisor
	// create and every attach never happen — but the body step is its
	// own best-effort artifact (#1066): it fetches and writes the row
	// regardless. The PATCH rides the prefix-matched CreateTemp path.
	lines := stubLines(t, log)
	if len(lines) != 4 || !strings.HasPrefix(lines[3], "api repos/mlhamel/factory/pulls/7 -X PATCH --input ") {
		t.Fatalf("want list, one create, fetch, PATCH — got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for _, line := range []string{"model:glm-4.6", "issue edit"} {
		if strings.Contains(strings.Join(lines, "\n"), line) {
			t.Fatalf("the failed mint must stop its whole phase, %q seen:\n%s", line, strings.Join(lines, "\n"))
		}
	}
}
