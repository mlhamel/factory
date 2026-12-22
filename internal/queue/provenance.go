package queue

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Provenance label colors, as bare hex — gh label commands take the
// color without the '#' (see setupLabels). Deliberately code constants
// and NOT entries in .github/labels.yml (#1065): provenance labels
// mint on demand per runner/model, and a catalog mirror would drift
// the moment a new runner or model shows up in a session ahead of a
// catalog edit.
const (
	provenanceAgentLabelColor = "7057ff"
	provenanceModelLabelColor = "bfd4f2"
)

// CanonicalizeProvenanceModel reduces a runner model reference to the
// canonical model label suffix (#1065): the provider prefix (everything
// up to the first "/") and the tag (everything from the last ":" after
// that cut) are dropped; the middle survives. `ollama/glm-5.3-flash:cloud`
// lands on `glm-5.3-flash`, `zai-coding-plan/glm-4.6:480b-cloud` on
// `glm-4.6`, `github-copilot/gpt-5.1` on `gpt-5.1`; a bare name and the
// empty string pass through. The cut is unconditional and the function
// is total: unknown shapes come back in label form rather than
// erroring — a label can never fail a session.
func CanonicalizeProvenanceModel(ref string) string {
	if i := strings.Index(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	if i := strings.LastIndex(ref, ":"); i >= 0 {
		ref = ref[:i]
	}
	return ref
}

// provenanceLabel is one label EnsureProvenanceLabels guarantees on an
// issue: its name, and — when minting is called for — its color.
type provenanceLabel struct {
	name, color string
}

// provenanceLabels pairs the provenance labels for a session:
// `agent:<runner>`, the runner that claims the issue, and
// `model:<canonical>`, the canonicalized model ref. Empty components
// are skipped — a label must carry a real name.
func provenanceLabels(runner, model string) []provenanceLabel {
	var labels []provenanceLabel
	if runner != "" {
		labels = append(labels, provenanceLabel{"agent:" + runner, provenanceAgentLabelColor})
	}
	if canon := CanonicalizeProvenanceModel(model); canon != "" {
		labels = append(labels, provenanceLabel{"model:" + canon, provenanceModelLabelColor})
	}
	return labels
}

// EnsureProvenanceLabels lands the provenance labels (#1065) on an
// issue: `agent:<runner>` and `model:<canonical-model>`, minted on
// demand and attached add-only. Idempotent by construction:
//
//   - a label missing from the repo is created with the pinned color
//     above. A mint lost to a concurrent creator is success: the
//     "already exists" reply — however gh spells it, stderr case
//     differences included, the 422 `already_exists` API shape too —
//     says the label is there, which is all the guarantee asks for;
//   - a label that already exists is left untouched — provenance never
//     rewrites an existing label's color;
//   - the attachments never remove anything (#405's add-only
//     discipline): the issue's pre-existing labels, the queue-state
//     set included, stay untouched; the edit only ever carries
//     --add-label, and an attach whose label the issue already carries
//     is a gh no-op.
//
// Every other gh failure returns to the caller wrapped — provenance is
// best-effort by wiring (#1066), never by swallowing.
func EnsureProvenanceLabels(e *Env, repo string, number int, runner, model string) error {
	want := provenanceLabels(runner, model)
	if len(want) == 0 {
		return nil
	}
	listed, err := GhApp(e, "label", "list", "--repo", repo, "--json", "name", "--limit", "1000")
	if err != nil {
		return fmt.Errorf("provenance: gh label list failed for %s — %w", repo, err)
	}
	var rows []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(listed), &rows); err != nil {
		return fmt.Errorf("provenance: gh label list returned unexpected output — %v", err)
	}
	existing := make(map[string]bool, len(rows))
	for _, row := range rows {
		existing[row.Name] = true
	}
	for _, label := range want {
		if existing[label.name] {
			continue
		}
		// Combined stream: the tolerance sniff reads gh's own reply,
		// which rides stderr when a create misfires.
		out, err := ghAppCombined(e, "label", "create", label.name, "--repo", repo, "--color", label.color)
		if err != nil && !labelAlreadyExists(out) {
			return fmt.Errorf("provenance: gh label create %s failed — %w", label.name, err)
		}
	}
	for _, label := range want {
		if _, err := GhApp(e, "issue", "edit", strconv.Itoa(number), "--repo", repo, "--add-label", label.name); err != nil {
			return fmt.Errorf("provenance: gh issue edit %d (--add-label %s) failed — %w", number, label.name, err)
		}
	}
	return nil
}

// labelAlreadyExists reports whether a gh label create rejection is
// the benign "the label is already there" outcome rather than a real
// failure. gh's friendly miss spells it `label with name %q already
// exists`; a mint lost to a concurrent creator surfaces the API's 422
// `already_exists`. Lower-case and underscore-normalized so both
// spellings — and every casing in between — land on the same
// tolerance.
func labelAlreadyExists(combined string) bool {
	return strings.Contains(
		strings.ReplaceAll(strings.ToLower(combined), "_", " "),
		"already exist")
}
