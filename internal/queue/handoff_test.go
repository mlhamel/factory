package queue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// handoffSetup stands a lean gh+git-stub env up for one
// ensurePrHandoffLabels scenario: the shared gh stub (with the closeref
// api shim out front — the sweep's `gh pr list` failure arm lives there),
// a git stub whose `rev-parse refs/remotes/origin/<branch>:<path>` blob
// probe answers from GIT_STUB_ORIGIN_BLOBS, and a bot user so the
// sweep's gates have something to match.
func handoffSetup(t *testing.T) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh", closerefEditShim)
	stubBin(t, bin, "git", gitStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "gh.log"))
	e := &Env{
		Repo:          "mlhamel/factory",
		RepoDir:       filepath.Dir(bin),
		DefaultBranch: "master",
		LogDir:        t.TempDir(),
		TokenBin:      tokenPath,
		Labels:        defaultLabels,
		BotUser:       "mlhamel-factory-agent[bot]",
	}
	return e, data
}

// handoffRow renders one open-PR row the way the sweep's jq lays it out:
// number, head branch, author login, body as a JSON string literal.
func handoffRow(t *testing.T, body string) string {
	t.Helper()
	return strings.Join([]string{"91", "agent-7-20261207-221412",
		"mlhamel-factory-agent[bot]", closerefBodyLiteral(t, body)}, "\t")
}

func handoffSeedLabels(t *testing.T, data, labels string) {
	t.Helper()
	writeStubData(t, data, "labels-91", labels)
}

func handoffLabelsRead(t *testing.T, data string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(data, "labels-91"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var (
	// handoffWorkSha is the blob sha the declared handoff demands; its
	// sibling handoffOtherSha is everything else on origin.
	handoffWorkSha  = strings.Repeat("a1b2c3d4", 5)
	handoffOtherSha = strings.Repeat("b2c3d4e5", 5)
)

func TestEnsurePrHandoffLabelsAddsWhileOutstanding(t *testing.T) {
	e, data := handoffSetup(t)
	marker := "Needs-human: .github/workflows/ci.yml@" + handoffWorkSha
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Summary\n\n"+marker))
	handoffSeedLabels(t, data, `{"labels":[{"name":"agent-working"}]}`)

	// Nothing on origin yet: the label must be added.
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")
	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "added needs-human to PR #91") {
		t.Fatalf("want the needs-human add, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); !strings.Contains(got, "needs-human") {
		t.Fatalf("the transactional edit must persist needs-human, got: %s", got)
	}

	// On origin with different content: the handoff is not satisfied —
	// the label stays and the sweep reports the divergence.
	frozen := handoffLabelsRead(t, data)
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", ".github/workflows/ci.yml="+handoffOtherSha)
	out = ensurePrHandoffLabels(e, "mlhamel/factory")
	if strings.Contains(out, "added") || strings.Contains(out, "removed") {
		t.Fatalf("a sha mismatch must not relabel, got:\n%s", out)
	}
	if !strings.Contains(out, "is on origin with different content") {
		t.Fatalf("want the sha-mismatch line, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); got != frozen {
		t.Fatalf("a sha mismatch keeps the label:\nwant: %s\ngot: %s", frozen, got)
	}
}

func TestEnsurePrHandoffLabelsRemovesWhenLanded(t *testing.T) {
	e, data := handoffSetup(t)
	manifest := func(sha string) string {
		return ".github/workflows/ci.yml=" + sha
	}

	// Bare declaration, path gone from origin: the deletion — the only
	// landing the bare form can ask for — has happened.
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Needs-human: .github/workflows/ci.yml"))
	handoffSeedLabels(t, data, `{"labels":[{"name":"needs-human"},{"name":"agent-working"}]}`)
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")
	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "removed needs-human from PR #91") {
		t.Fatalf("want the needs-human removal, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); strings.Contains(got, "needs-human") {
		t.Fatalf("the removal must persist, got: %s", got)
	}

	// Pinned declaration, exact blob on origin: also landed.
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t,
		"Needs-human: .github/workflows/ci.yml@"+handoffWorkSha+" — apply `git apply`"))
	handoffSeedLabels(t, data, `{"labels":[{"name":"needs-human"}]}`)
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", manifest(handoffWorkSha))
	out = ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "removed needs-human from PR #91") {
		t.Fatalf("want the pinned-landing removal, got:\n%s", out)
	}
}

func TestEnsurePrHandoffLabelsDeletionLifecycle(t *testing.T) {
	e, data := handoffSetup(t)
	// oh-patch emits the bare form when the branch deletes the file: the
	// handoff lands by ABSENCE from the origin tip, so a path still
	// present there keeps the label and a path gone relieves it.
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Needs-human: .github/workflows/sweep.yml"))
	handoffSeedLabels(t, data, `{"labels":[{"name":"agent-working"}]}`)
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", ".github/workflows/sweep.yml="+handoffWorkSha)
	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "added needs-human to PR #91") {
		t.Fatalf("a deletion whose file is still on origin is not landed, got:\n%s", out)
	}
	if !strings.Contains(out, "is still on origin") {
		t.Fatalf("want the bare-path outstanding reason, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); !strings.Contains(got, "needs-human") {
		t.Fatalf("the add must persist, got: %s", got)
	}

	// The deletion lands: the path stops resolving on the origin tip
	// and the label goes.
	handoffSeedLabels(t, data, `{"labels":[{"name":"needs-human"},{"name":"agent-working"}]}`)
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")
	out = ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "removed needs-human from PR #91") {
		t.Fatalf("want the removal once the deletion landed, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); strings.Contains(got, "needs-human") {
		t.Fatalf("the removal must persist, got: %s", got)
	}
}

func TestEnsurePrHandoffLabelsSkipsWhenLabelsUnreadable(t *testing.T) {
	e, _ := handoffSetup(t)
	// The label read is the row's first external call: with the
	// labels-91 fixture missing, issueLabels fails and the sweep skips
	// on the WARNING. The blob probe must never run before the labels
	// are known readable — the skip has to happen regardless of what
	// the probe would answer. That is why the manifest seeds the
	// *divergent* pin (the origin blob is the declared sha's sibling,
	// not the sha itself): a probe-first regression would answer
	// "on origin with different content" and ring the test's
	// "on origin" assertion, while a satisfied pin would let the
	// regression hide behind the warning alone (the ordering-critical
	// guard: nothing probes before the labels are known readable).
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t,
		"Needs-human: .github/workflows/ci.yml@"+handoffWorkSha))
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", ".github/workflows/ci.yml="+handoffOtherSha)
	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "labels are unreadable") {
		t.Fatalf("want the unreadable-labels skip, got:\n%s", out)
	}
	if strings.Contains(out, "on origin") || strings.Contains(out, "added") ||
		strings.Contains(out, "removed") {
		t.Fatalf("an unreadable label read must skip before the probe, got:\n%s", out)
	}
}

func TestEnsurePrHandoffLabelsWaitsForEveryDeclaredFile(t *testing.T) {
	e, data := handoffSetup(t)
	body := strings.Join([]string{
		"Needs-human: .github/workflows/ci.yml",
		"Needs-human: .github/workflows/release.yml@" + handoffWorkSha,
	}, "\n")
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, body))
	handoffSeedLabels(t, data, `{"labels":[{"name":"needs-human"}]}`)
	// Only the second declaration is still outstanding: the bare one
	// has landed (the deletion — its file is gone from origin) while
	// the pinned release.yml never made it; AND semantics keep the
	// label until both are satisfied.
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")
	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if strings.Contains(out, "removed") {
		t.Fatalf("an unsatisfied sibling file must hold the label, got:\n%s", out)
	}
	if !strings.Contains(out, "is not on origin yet") {
		t.Fatalf("want the outstanding line for release.yml, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); !strings.Contains(got, "needs-human") {
		t.Fatalf("the label must survive the partial landing, got: %s", got)
	}

	// Both landed: the deletion stays absent and the pinned blob
	// arrives — the relief goes through.
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", ".github/workflows/release.yml="+handoffWorkSha)
	out = ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "removed needs-human from PR #91") {
		t.Fatalf("want the removal once every file landed, got:\n%s", out)
	}
}

func TestEnsurePrHandoffLabelsNeverTouchesMarkerFreePrs(t *testing.T) {
	e, data := handoffSetup(t)

	// A marker-free queue PR: no add (AC2), and — decisive — no strip
	// of a needs-human a human applied by hand (the ownership rule).
	for _, labels := range []string{
		`{"labels":[{"name":"agent-working"}]}`,
		`{"labels":[{"name":"needs-human"},{"name":"agent-working"}]}`,
	} {
		t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Summary with a prose needs-human mention."))
		handoffSeedLabels(t, data, labels)
		frozen := handoffLabelsRead(t, data)
		if out := ensurePrHandoffLabels(e, "mlhamel/factory"); strings.Contains(out, "added") || strings.Contains(out, "removed") {
			t.Fatalf("a marker-free PR must never be relabelled, got:\n%s", out)
		}
		if got := handoffLabelsRead(t, data); got != frozen {
			t.Fatalf("the labels file changed on a marker-free PR:\nwant: %s\ngot: %s", frozen, got)
		}
	}

	// A PR off the agent- branch convention and a marker off the bot
	// login are out of scope even when they declare a handoff.
	nonQueue := strings.Join([]string{"91", "fix-typos", "human@example",
		closerefBodyLiteral(t, "Needs-human: .github/workflows/ci.yml")}, "\t")
	t.Setenv("GH_STUB_QUEUE_PRS", nonQueue)
	handoffSeedLabels(t, data, `{"labels":[{"name":"agent-working"}]}`)
	if out := ensurePrHandoffLabels(e, "mlhamel/factory"); out != "" {
		t.Fatalf("a human PR must never enter the sweep, got:\n%s", out)
	}
}

func TestEnsurePrHandoffLabelsIdempotent(t *testing.T) {
	e, data := handoffSetup(t)
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t,
		"Needs-human: .github/workflows/ci.yml@"+handoffWorkSha))
	handoffSeedLabels(t, data, `{"labels":[{"name":"needs-human"},{"name":"agent-working"}]}`)
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")

	// Label already present, handoff still outstanding: the sweep must
	// not touch the issue a second time.
	frozen := handoffLabelsRead(t, data)
	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if strings.Contains(out, "added") || strings.Contains(out, "removed") {
		t.Fatalf("an already-carrying PR must be left alone, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); got != frozen {
		t.Fatalf("the idempotent pass rewrote the labels:\nwant: %s\ngot: %s", frozen, got)
	}

	// Re-seed without the label, then two sweeps: the first adds once;
	// the second sees the persisted label (the transactional edit kept
	// it) and adds nothing — no accumulation across passes.
	handoffSeedLabels(t, data, `{"labels":[{"name":"agent-working"}]}`)
	if out := ensurePrHandoffLabels(e, "mlhamel/factory"); !strings.Contains(out, "added needs-human to PR #91") {
		t.Fatalf("want the add on the fresh pass, got:\n%s", out)
	}
	if out := ensurePrHandoffLabels(e, "mlhamel/factory"); strings.Contains(out, "added") || strings.Contains(out, "removed") {
		t.Fatalf("the persisted label must not be re-applied, got:\n%s", out)
	}
}

func TestEnsurePrHandoffLabelsSkipsWithoutCheckout(t *testing.T) {
	e, _ := handoffSetup(t)
	e.RepoDir = ""
	if out := ensurePrHandoffLabels(e, "mlhamel/factory"); out !=
		"queue: pr handoff: WARNING no checkout — the handoff labels are skipped this pass\n" {
		t.Fatalf("want the no-checkout warning, got: %q", out)
	}
}

func TestEnsurePrHandoffLabelsSkipsWhenListFails(t *testing.T) {
	e, _ := handoffSetup(t)
	t.Setenv("GH_STUB_QUEUE_LIST_RC", "1")
	want := "queue: pr handoff: WARNING could not list open pull requests — the pass continues\n"
	if out := ensurePrHandoffLabels(e, "mlhamel/factory"); out != want {
		t.Fatalf("want the list-failure warning, got: %q", out)
	}
}

func TestEnsurePrHandoffLabelsSkipsUnreadableBody(t *testing.T) {
	e, data := handoffSetup(t)
	// A fourth field that is no JSON string literal — the jq @json
	// encoding guarantees quotes in production; without them the row is
	// malformed and skipped, not guessed at.
	row := strings.Join([]string{"91", "agent-7-20261207-221412",
		"mlhamel-factory-agent[bot]", ".github/workflows/ci.yml"}, "\t")
	t.Setenv("GH_STUB_QUEUE_PRS", row)
	handoffSeedLabels(t, data, `{"labels":[{"name":"agent-working"}]}`)
	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "body is unreadable") {
		t.Fatalf("want the unreadable-body warning, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); strings.Contains(got, "needs-human") {
		t.Fatalf("a malformed body must never label, got: %s", got)
	}
}

// #975 mirror-compatibility gate: the sweep's PR-side needs-human flips
// land only when the cited issues' mirrored positions tolerate them. A
// non-working citation holds the add — the mirror would strip the label
// back every pass — while an agent-working citation pairs it, the bridge
// taking the hold onto the issue in the same move.

func TestHandoffMirrorGateHoldsAddForNonWorkingCitation(t *testing.T) {
	e, data := handoffSetup(t)
	marker := "Needs-human: .github/workflows/ci.yml@" + handoffWorkSha
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Summary\n\n"+marker+"\n\nCloses #42."))
	writeStubData(t, data, "labels-91", `{"labels":[{"name":"agent-working"}]}`)
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-ready"}]}`)
	writeStubData(t, data, "state-42", "OPEN")
	// Nothing on origin yet: without the gate the add would be due.
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")

	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "PR 91 holds the needs-human flip this pass — cited issue #42 stands at agent-ready") {
		t.Fatalf("want the mirror hold note, got:\n%s", out)
	}
	if strings.Contains(out, "added needs-human to PR") ||
		strings.Contains(out, "to issue #42") || strings.Contains(out, "from issue #42") {
		t.Fatalf("a held flip moves nothing and pairs nothing:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); strings.Contains(got, "needs-human") {
		t.Fatalf("the PR keeps its pre-flip labels this pass, got: %s", got)
	}
}

func TestHandoffMirrorGateAddPairsWithWorkingCitation(t *testing.T) {
	e, data := handoffSetup(t)
	marker := "Needs-human: .github/workflows/ci.yml@" + handoffWorkSha
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Summary\n\n"+marker+"\n\nCloses #42."))
	writeStubData(t, data, "labels-91", `{"labels":[{"name":"agent-working"}]}`)
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-working"}]}`)
	writeStubData(t, data, "state-42", "OPEN")
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")

	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "added needs-human to PR #91") {
		t.Fatalf("want the PR-side add, got:\n%s", out)
	}
	if !strings.Contains(out, "added needs-human to issue #42") {
		t.Fatalf("the bridge must pair the flip onto the working issue, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); !strings.Contains(got, "needs-human") {
		t.Fatalf("the transactional edit must persist needs-human, got: %s", got)
	}
}

func TestHandoffMirrorGateClosedCitationKeepsOldBehavior(t *testing.T) {
	e, data := handoffSetup(t)
	marker := "Needs-human: .github/workflows/ci.yml@" + handoffWorkSha
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Summary\n\n"+marker+"\n\nCloses #42."))
	writeStubData(t, data, "labels-91", `{"labels":[{"name":"agent-working"}]}`)
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-ready"}]}`)
	// A closed citation is the mirror's blind side — the flip keeps the
	// pre-#975 behavior instead of guessing at its position.
	writeStubData(t, data, "state-42", "CLOSED")
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", "")

	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "added needs-human to PR #91") {
		t.Fatalf("a closed citation must not gate the flip, got:\n%s", out)
	}
	if strings.Contains(out, "holds the needs-human") {
		t.Fatalf("closed citations emit no hold note, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); !strings.Contains(got, "needs-human") {
		t.Fatalf("the transactional edit must persist needs-human, got: %s", got)
	}
}

func TestHandoffMirrorGateHoldsRemovalWhileHoldLivesOnIssue(t *testing.T) {
	e, data := handoffSetup(t)
	marker := "Needs-human: .github/workflows/ci.yml@" + handoffWorkSha
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Summary\n\n"+marker+"\n\nCloses #42."))
	writeStubData(t, data, "labels-91", `{"labels":[{"name":"agent-working"},{"name":"needs-human"}]}`)
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"needs-human"}]}`)
	writeStubData(t, data, "state-42", "OPEN")
	// The pinned blob landed on origin: the removal is otherwise due.
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", ".github/workflows/ci.yml="+handoffWorkSha)

	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "PR 91 holds the needs-human removal this pass — cited issue #42 carries needs-human without agent-working") {
		t.Fatalf("want the mirror hold note, got:\n%s", out)
	}
	if strings.Contains(out, "removed needs-human from PR") ||
		strings.Contains(out, "removed needs-human from issue") {
		t.Fatalf("a held removal moves nothing on either side:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); !strings.Contains(got, "needs-human") {
		t.Fatalf("the PR keeps the hold this pass, got: %s", got)
	}
}

func TestHandoffMirrorGateRemovalPairsWithWorkingHold(t *testing.T) {
	e, data := handoffSetup(t)
	marker := "Needs-human: .github/workflows/ci.yml@" + handoffWorkSha
	t.Setenv("GH_STUB_QUEUE_PRS", handoffRow(t, "Summary\n\n"+marker+"\n\nCloses #42."))
	writeStubData(t, data, "labels-91", `{"labels":[{"name":"agent-working"},{"name":"needs-human"}]}`)
	writeStubData(t, data, "labels-42", `{"labels":[{"name":"agent-working"},{"name":"needs-human"}]}`)
	writeStubData(t, data, "state-42", "OPEN")
	t.Setenv("GIT_STUB_ORIGIN_BLOBS", ".github/workflows/ci.yml="+handoffWorkSha)

	out := ensurePrHandoffLabels(e, "mlhamel/factory")
	if !strings.Contains(out, "removed needs-human from PR #91") {
		t.Fatalf("want the PR-side removal, got:\n%s", out)
	}
	if !strings.Contains(out, "removed needs-human from issue #42") {
		t.Fatalf("the bridge must lift the hold from the working issue, got:\n%s", out)
	}
	if got := handoffLabelsRead(t, data); strings.Contains(got, "needs-human") {
		t.Fatalf("both sides land on the working state, got: %s", got)
	}
}

func TestParseHandoffMarkers(t *testing.T) {
	sha := strings.Repeat("0a1b2c3d", 5)
	items := parseHandoffMarkers(strings.Join([]string{
		"Needs-human: .github/workflows/ci.yml",
		"needs-human: .github/workflows/release.yml@" + sha + " — apply the patch",
		"Needs-human: .github/workflows/deploy.yml@0000 — truncated sha declares nothing",
		"Needs-human:",
		"Needs-human",
		"  Needs-human: .github/workflows/indented.yml",
		"prose: Needs-human is discussed below",
	}, "\n"))
	var got []string
	for _, item := range items {
		got = append(got, item.path+"@"+item.blob)
	}
	want := []string{
		".github/workflows/ci.yml@",
		".github/workflows/release.yml@" + sha,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("marker parse drifted:\nwant: %v\ngot: %v", want, got)
	}

	// A body with no declaration parses to nothing.
	if parseHandoffMarkers("Summary\n\n- a bullet") != nil {
		t.Error("a marker-free body must parse to zero items")
	}
}
