package queue

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// provTokenStubBody mints a throwaway token; token-refresh behavior is
// gh_token_test.go's turf — the provenance harness only needs a token
// helper that answers.
const provTokenStubBody = `echo v1.token`

// provGhStubBody logs every gh invocation to PROV_GH_LOG (the
// space-joined argv), answers `label list` from PROV_LABEL_LIST_JSON,
// and — when its knobs are set — rejects `label create` with
// PROV_CREATE_RC/PROV_CREATE_MSG and `issue edit` with
// PROV_EDIT_RC/PROV_EDIT_MSG.
//
// The `api` arm serves the #1066 body round-trip: a GET (no --input)
// answers PROV_API_BODY verbatim; a PATCH answers nothing but copies
// the --input payload — exactly what the caller staged — into
// PROV_PATCH_LOG (one JSON line per patch, newline-terminated) so
// tests assert the body that would have been written; PROV_API_FAIL_RC
// rejects every api call, exercising the body step's warning lane.
//
// The env names carry no "STUB" stem on purpose: these are invocation
// logs and misfire knobs, not seeded `*_OUT` outputs, so the
// stubbed-boundary claim list (opencode/stubs.list) stays untouched.
const provGhStubBody = `if [ -n "$PROV_GH_LOG" ]; then echo "$*" >> "$PROV_GH_LOG"; fi
if [ "$1" = "label" ] && [ "$2" = "list" ]; then
  if [ -n "$PROV_LABEL_LIST_JSON" ]; then
    printf '%s' "$PROV_LABEL_LIST_JSON"
  else
    echo '[]'
  fi
  exit 0
fi
if [ "$1" = "label" ] && [ "$2" = "create" ] && [ -n "$PROV_CREATE_RC" ]; then
  printf '%s' "$PROV_CREATE_MSG" >&2
  exit "$PROV_CREATE_RC"
fi
if [ "$1" = "issue" ] && [ -n "$PROV_EDIT_RC" ]; then
  printf '%s' "$PROV_EDIT_MSG" >&2
  exit "$PROV_EDIT_RC"
fi
if [ "$1" = "api" ]; then
  if [ "${PROV_API_FAIL_RC:-0}" != "0" ]; then
    printf '%s\n' "gh: api $2 failed" >&2
    exit "$PROV_API_FAIL_RC"
  fi
  patchfile=""; prev=""
  for a in "$@"; do
    case "$prev" in
      --input) patchfile="$a" ;;
    esac
    prev="$a"
  done
  if [ -n "$patchfile" ]; then
    if [ -n "$PROV_PATCH_LOG" ]; then
      cat "$patchfile" >> "$PROV_PATCH_LOG"
      echo >> "$PROV_PATCH_LOG"
    fi
    exit 0
  fi
  if [ -n "$PROV_API_BODY" ]; then
    printf '%s' "$PROV_API_BODY"
  fi
  exit 0
fi
exit 0`

// provHarness stubs gh the way the gh-token harness does: the stub
// rides PATH, the token helper is reached at its absolute TokenBin
// path and never needs PATH.
func provHarness(t *testing.T) (*Env, string) {
	t.Helper()
	dir := t.TempDir()
	stubBin(t, stubPath(t), "gh", provGhStubBody)
	log := filepath.Join(dir, "gh-log")
	t.Setenv("PROV_GH_LOG", log)
	e := &Env{TokenBin: stubTokenBody(t, dir, provTokenStubBody), Repo: "mlhamel/factory"}
	return e, log
}

// wantGhCalls asserts the exact gh invocation sequence.
func wantGhCalls(t *testing.T, log string, want []string) {
	t.Helper()
	if seen := stubLines(t, log); !equalLines(seen, want) {
		t.Fatalf("gh calls = %q — want %q", seen, want)
	}
}

// TestCanonicalizeProvenanceModel: the canonicalization table (#1065)
// — the provider/tag cuts, the pass-throughs, and the shapes that must
// survive error-free.
func TestCanonicalizeProvenanceModel(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"provider and tag", "ollama/glm-5.3-flash:cloud", "glm-5.3-flash"},
		{"cloud provider, numeric tag", "zai-coding-plan/glm-4.6:480b-cloud", "glm-4.6"},
		{"provider only", "github-copilot/gpt-5.1", "gpt-5.1"},
		{"bare name passes through", "glm-4.6", "glm-4.6"},
		{"empty passes through", "", ""},
		{"tag without provider", "glm-5.3-flash:cloud", "glm-5.3-flash"},
		{"registry host and middle segment", "registry.example:5000/acme/glm-4.6", "acme/glm-4.6"},
		{"several segments keep the tail", "a/b/c", "b/c"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CanonicalizeProvenanceModel(c.in); got != c.want {
				t.Fatalf("CanonicalizeProvenanceModel(%q) = %q — want %q", c.in, got, c.want)
			}
		})
	}
}

// TestEnsureProvenanceLabelsCreatesAttaches: both labels missing —
// mint with the pinned colors, then attach in provenance order,
// nothing else ever invoked.
func TestEnsureProvenanceLabelsCreatesAttaches(t *testing.T) {
	e, log := provHarness(t)
	if err := EnsureProvenanceLabels(e, "mlhamel/factory", 42, "opencode", "ollama/glm-5.3-flash:cloud"); err != nil {
		t.Fatalf("EnsureProvenanceLabels: %v", err)
	}
	wantGhCalls(t, log, []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"label create agent:opencode --repo mlhamel/factory --color 7057ff",
		"label create model:glm-5.3-flash --repo mlhamel/factory --color bfd4f2",
		"issue edit 42 --repo mlhamel/factory --add-label agent:opencode",
		"issue edit 42 --repo mlhamel/factory --add-label model:glm-5.3-flash",
	})
}

// TestEnsureProvenanceLabelsSkipsExisting: labels already on the repo
// are left alone — zero creates, never a rewrite — and the attach
// stays add-only: the only edit flags are --add-label, never
// --remove-label.
func TestEnsureProvenanceLabelsSkipsExisting(t *testing.T) {
	e, log := provHarness(t)
	t.Setenv("PROV_LABEL_LIST_JSON", `[{"name":"agent:opencode"},{"name":"model:glm-5.3-flash"}]`)
	if err := EnsureProvenanceLabels(e, "mlhamel/factory", 42, "opencode", "ollama/glm-5.3-flash:cloud"); err != nil {
		t.Fatalf("EnsureProvenanceLabels: %v", err)
	}
	wantGhCalls(t, log, []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"issue edit 42 --repo mlhamel/factory --add-label agent:opencode",
		"issue edit 42 --repo mlhamel/factory --add-label model:glm-5.3-flash",
	})
}

// TestEnsureProvenanceLabelsToleratesAlreadyExists: a mint that loses
// the create race is success — the label is there — across gh's
// friendly stderr miss, the 422 `already_exists` API shape, and case
// mangling; the attach still lands.
func TestEnsureProvenanceLabelsToleratesAlreadyExists(t *testing.T) {
	cases := []string{
		`label with name "agent:opencode" already exists; use ` + "`--force`" + ` to update its color and description`,
		`gh: HTTP 422: Validation Failed - already_exists (https://api.github.com/repos/mlhamel/factory/labels)`,
		`Label "agent:opencode" ALREADY EXISTS`,
	}
	for _, msg := range cases {
		t.Run(msg, func(t *testing.T) {
			e, log := provHarness(t)
			t.Setenv("PROV_CREATE_RC", "1")
			t.Setenv("PROV_CREATE_MSG", msg)
			if err := EnsureProvenanceLabels(e, "mlhamel/factory", 42, "opencode", ""); err != nil {
				t.Fatalf("EnsureProvenanceLabels tolerated the race: %v", err)
			}
			wantGhCalls(t, log, []string{
				"label list --repo mlhamel/factory --json name --limit 1000",
				"label create agent:opencode --repo mlhamel/factory --color 7057ff",
				"issue edit 42 --repo mlhamel/factory --add-label agent:opencode",
			})
		})
	}
}

// TestLabelAlreadyExists: the tolerance classifier itself — underscore
// and case normalized, anything else a real failure.
func TestLabelAlreadyExists(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{`label with name "model:glm-4.6" already exists; use ` + "`--force`" + ` to update its color and description`, true},
		{"gh: HTTP 422: already_exists (https://api.github.com/repos/factory/labels)", true},
		{"Label ALREADY EXISTS", true},
		{"", false},
		{"gh: HTTP 404: Not Found (https://api.github.com/repos/factory/labels)", false},
		{"gh: rate limit exceeded", false},
	}
	for _, c := range cases {
		if got := labelAlreadyExists(c.in); got != c.want {
			t.Fatalf("labelAlreadyExists(%q) = %v — want %v", c.in, got, c.want)
		}
	}
}

// TestEnsureProvenanceLabelsSurfacesCreateErrors: a create rejection
// that is not the benign race returns — wrapped, named for the label —
// and stops the remainder: no attach, no second create.
func TestEnsureProvenanceLabelsSurfacesCreateErrors(t *testing.T) {
	e, log := provHarness(t)
	t.Setenv("PROV_CREATE_RC", "1")
	t.Setenv("PROV_CREATE_MSG", `HTTP 404: Not Found (https://api.github.com/repos/mlhamel/factory/labels)`)
	err := EnsureProvenanceLabels(e, "mlhamel/factory", 42, "opencode", "ollama/glm-5.3-flash:cloud")
	if err == nil {
		t.Fatal("EnsureProvenanceLabels swallowed a real create failure")
	}
	if want := "gh label create agent:opencode failed"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v lacks %q", err, want)
	}
	wantGhCalls(t, log, []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"label create agent:opencode --repo mlhamel/factory --color 7057ff",
	})
}

// TestEnsureProvenanceLabelsSurfacesAttachErrors: an attach rejection
// is not absorbed either — wrapped with the number and the label — and
// the second attach never fires after the first fails.
func TestEnsureProvenanceLabelsSurfacesAttachErrors(t *testing.T) {
	e, log := provHarness(t)
	t.Setenv("PROV_EDIT_RC", "1")
	t.Setenv("PROV_EDIT_MSG", `HTTP 404: Not Found (https://api.github.com/repos/mlhamel/factory/issues/42)`)
	err := EnsureProvenanceLabels(e, "mlhamel/factory", 42, "opencode", "")
	if err == nil {
		t.Fatal("EnsureProvenanceLabels swallowed an attach failure")
	}
	if want := "gh issue edit 42 (--add-label agent:opencode) failed"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v lacks %q", err, want)
	}
	wantGhCalls(t, log, []string{
		"label list --repo mlhamel/factory --json name --limit 1000",
		"label create agent:opencode --repo mlhamel/factory --color 7057ff",
		"issue edit 42 --repo mlhamel/factory --add-label agent:opencode",
	})
}

// TestEnsureProvenanceLabelsSkipsEmpty: provenance parts without a
// real name earn no gh traffic at all — neither a mint nor an attach.
func TestEnsureProvenanceLabelsSkipsEmpty(t *testing.T) {
	e, log := provHarness(t)
	if err := EnsureProvenanceLabels(e, "mlhamel/factory", 42, "", ""); err != nil {
		t.Fatalf("EnsureProvenanceLabels: %v", err)
	}
	if seen := stubLines(t, log); len(seen) != 0 {
		t.Fatalf("gh ran %d times for empty provenance — %q", len(seen), seen)
	}
}

// TestAdvisorProvenanceLabels: the want-list extension (#1242) — one
// model:<canonical> label per distinct advisor model in first-seen
// order, the worker's own canonical deduped away (it already rides
// the worker pair), empty and unknown-model consults skipped.
func TestAdvisorProvenanceLabels(t *testing.T) {
	trails := []consultTrail{
		{trigger: "plan", model: "zai-coding-plan/glm-4.6:480b-cloud"},
		{trigger: "requeue", model: "ollama/glm-5.3-flash:cloud"},
		{trigger: "review", model: "ollama/glm-5.3-flash:cloud"},
		{trigger: "cmd", model: ""},
		{trigger: "review", model: "github-copilot/gpt-5.1"},
	}
	want := []provenanceLabel{
		{name: "model:glm-4.6", color: provenanceModelLabelColor},
		{name: "model:gpt-5.1", color: provenanceModelLabelColor},
	}
	if got := advisorProvenanceLabels(trails, "ollama/glm-5.3-flash:cloud"); !reflect.DeepEqual(got, want) {
		t.Fatalf("labels = %+v — want %+v", got, want)
	}

	// No trails, no labels — the extension is silent for a session
	// that rode with no consults, whatever the worker model.
	if got := advisorProvenanceLabels(nil, "ollama/glm-5.3-flash:cloud"); len(got) != 0 {
		t.Fatalf("no trail, no label: %+v", got)
	}

	// The same discipline at the want-list seam: a session whose
	// worker model is unnamed still dedupes nothing — every advisor
	// canonical is a candidate.
	trails = []consultTrail{{model: "zai-coding-plan/glm-4.6:480b-cloud"}}
	want = []provenanceLabel{{name: "model:glm-4.6", color: provenanceModelLabelColor}}
	if got := advisorProvenanceLabels(trails, ""); !reflect.DeepEqual(got, want) {
		t.Fatalf("labels = %+v — want %+v", got, want)
	}
}
