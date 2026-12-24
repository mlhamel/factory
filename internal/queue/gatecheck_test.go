package queue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// GateCheck is #1110's read-only detection pass over the open issues:
// these fixture tests pin the two report shapes (mixed issues, gate
// children) with their evidence, the already-marked and quiet lanes,
// the advisory sub-issue failure, and — the acceptance criterion the
// pass exists to prove — that a run touches nothing: the invocation
// log must show only reads, and a second run must not change the
// report or the logged shape (no label set mutation is possible when
// no mutating gh call ever runs).
func gateCheckEnv(t *testing.T, bin, tokenPath, logDir string) *Env {
	t.Helper()
	return &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   logDir,
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}
}

// gateCheckLog reads the stub invocation log — the no-mutation probe.
func gateCheckLog(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatalf("the gh invocation log should exist after a run: %v", err)
	}
	return string(raw)
}

// gateCheckAssertReadOnly refuses every mutating gh shape the pass
// could ever reach for: issue edits (the label vector), comments,
// closes, creates, and raw API writes.
func gateCheckAssertReadOnly(t *testing.T, log string) {
	t.Helper()
	for _, forbidden := range []string{
		"issue edit", "issue comment", "issue close", "issue create",
		"--add-label", "--remove-label", "--method POST", "PATCH", "DELETE",
	} {
		if strings.Contains(log, forbidden) {
			t.Fatalf("gatecheck must never write — found %q in the gh log:\n%s", forbidden, log)
		}
	}
	if strings.Contains(log, "issue list") {
		return
	}
	t.Fatalf("the pass should read the open listing, none logged:\n%s", log)
}

func TestGateCheckMixedAndQuiet(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()

	// #10 is a tracker with two children: #11 the #166/#178 mixed
	// shape (work checkboxes + the owner's listening check in one
	// body) and #13 a plain child the pass must leave quiet.
	writeStubData(t, data, "rows-tracker", "#10 ride the waves\n")
	writeStubData(t, data, "rows-agent-ready", "#11 mixed shape\n")
	writeStubData(t, data, "subissues-10", `[{"number":11,"state":"open"},{"number":13,"state":"open"}]`+"\n")
	writeStubData(t, data, "body-10", "Track every wave.\n")
	writeStubData(t, data, "body-11", "- [x] ship the audio\n- [ ] ship the next cut\nThe owner's FR/EN listening check is still pending.\n")
	writeStubData(t, data, "body-13", "plain prose work item — no acceptance criteria here\n")

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := gateCheckEnv(t, bin, tokenPath, logDir)

	out, err := GateCheck(e)
	if err != nil {
		t.Fatal(err)
	}

	// The mixed shape flags under the mixed heading, with both the
	// work evidence and the quoted check line.
	if !strings.Contains(out, "mixed — agent work and the owner's verification check share one body (1)") {
		t.Fatalf("the mixed section should flag exactly one issue:\n%s", out)
	}
	if !strings.Contains(out, "#11 mixed shape") {
		t.Fatalf("the mixed report should name the issue:\n%s", out)
	}
	if !strings.Contains(out, `"The owner's FR/EN listening check is still pending." (body line 3)`) {
		t.Fatalf("the mixed report should quote the check line:\n%s", out)
	}
	if !strings.Contains(out, "2 acceptance checkbox(es)") {
		t.Fatalf("the mixed report should quote the work evidence:\n%s", out)
	}
	if !strings.Contains(out, `"agent-ready" state label`) {
		t.Fatalf("the state label is work evidence too:\n%s", out)
	}
	// suggested mapping names the check's own gate issue
	if !strings.Contains(out, "suggest file the check as its own human-verification issue") {
		t.Fatalf("the mixed report should suggest mapping the check out:\n%s", out)
	}
	// the two kinds never share a heading
	if strings.Contains(out, "gates — tracker children") {
		t.Fatalf("a mixed report should not grow a gates section here:\n%s", out)
	}
	// #13 and #10 stay quiet, counted not named
	if !strings.Contains(out, "quiet 1 issue(s) with no verification signals") {
		t.Fatalf("quiet issues are counted, never named:\n%s", out)
	}
	if !strings.Contains(out, "scanned 2 open issues · 1 trackers · 2 children · 0 already marked") {
		t.Fatalf("the scan counts should read the fixture:\n%s", out)
	}
	if !strings.Contains(out, "read-only pass — no issue, label or body was changed") {
		t.Fatalf("the report should carry the read-only promise:\n%s", out)
	}

	gateCheckAssertReadOnly(t, gateCheckLog(t))

	// The label set is unchanged because the pass cannot change it:
	// a second run re-reads the same fixtures and reports the same
	// words, with no new mutatable call in the log.
	out2, err := GateCheck(e)
	if err != nil {
		t.Fatal(err)
	}
	if out2 != out {
		t.Fatalf("gatecheck is idempotent — two reads, one report:\n1st %s\n2nd %s", out, out2)
	}
	gateCheckAssertReadOnly(t, gateCheckLog(t))
}

func TestGateCheckGatesAndMarked(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()

	// #20 is a tracker with three children: #21 talks verification
	// (no work signal — the gate-candidate shape), #23 already
	// carries the #1106 marker (counted marked, never a candidate),
	// and #22 is closed (outside the open universe, still a child).
	// The children carry a plain domain label — never one of the six
	// state labels, which would read as work evidence.
	writeStubData(t, data, "rows-tracker", "#20 ride the waves\n")
	writeStubData(t, data, "rows-audio", "#21 listen for the cut\n#23 watch the gate\n")
	writeStubData(t, data, "subissues-20", `[{"number":22,"state":"closed"},{"number":21,"state":"open"},{"number":23,"state":"open"}]`+"\n")
	writeStubData(t, data, "body-20", "Track every wave.\n")
	writeStubData(t, data, "body-21", "The owner must check by ear — the FR cut is online.\n")
	writeStubData(t, data, "body-23", "human verification: the owner listens before this can close.\n")
	// One quiet issue with no signals at all.
	writeStubData(t, data, "rows-agent-done", "#24 landed the thing\n")
	writeStubData(t, data, "body-24", "ordinary finished work\n")

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := gateCheckEnv(t, bin, tokenPath, logDir)

	out, err := GateCheck(e)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out, "gates — tracker children that look like verification work (1)") {
		t.Fatalf("the gates section should flag one child:\n%s", out)
	}
	if !strings.Contains(out, "#21 listen for the cut (child of tracker #20)") {
		t.Fatalf("the gate row names its parent tracker:\n%s", out)
	}
	if !strings.Contains(out, `"The owner must check by ear — the FR cut is online." (body line 1)`) {
		t.Fatalf("the gate row quotes the verification evidence:\n%s", out)
	}
	if !strings.Contains(out, "suggest mark it a human-verification gate of tracker #20 — add the marker, never drain it") {
		t.Fatalf("the gate row suggests the mapping:\n%s", out)
	}
	// The marked child is counted distinct from both candidate kinds —
	// it names no heading and appears in no suggestion.
	if !strings.Contains(out, "· 3 children · 1 already marked") {
		t.Fatalf("the marked lane is a count, not a candidate:\n%s", out)
	}
	if strings.Contains(out, "#23 watch the gate") {
		t.Fatalf("an already-marked child is not a candidate:\n%s", out)
	}
	if !strings.Contains(out, "quiet 2 issue(s) with no verification signals") {
		t.Fatalf("the tracker and the plain worker stay quiet:\n%s", out)
	}

	gateCheckAssertReadOnly(t, gateCheckLog(t))
}

func TestGateCheckNoCandidates(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()

	writeStubData(t, data, "rows-agent-ready", "#31 ordinary work\n")
	writeStubData(t, data, "body-31", "- [ ] ship the thing\nno verification language anywhere\n")

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := gateCheckEnv(t, bin, tokenPath, logDir)

	out, err := GateCheck(e)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no verification-gate candidates — nothing suggests a mapping") {
		t.Fatalf("an empty pass says so in one line:\n%s", out)
	}
	if strings.Contains(out, "mixed —") || strings.Contains(out, "gates —") {
		t.Fatalf("neither candidate section renders without candidates:\n%s", out)
	}
	if !strings.Contains(out, "scanned 1 open issues · 0 trackers") {
		t.Fatalf("the counts still read the fixture:\n%s", out)
	}
	gateCheckAssertReadOnly(t, gateCheckLog(t))
}

func TestGateCheckSubIssueListingFails(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()

	writeStubData(t, data, "rows-tracker", "#30 ride the waves\n")
	writeStubData(t, data, "body-30", "Track every wave.\n")

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("GH_STUB_SUBISSUES_RC", "4")
	defer t.Setenv("GH_STUB_SUBISSUES_RC", "0")
	e := gateCheckEnv(t, bin, tokenPath, logDir)

	out, err := GateCheck(e)
	if err != nil {
		t.Fatalf("a failed sub-issue read is a note, never an abort: %v", err)
	}
	if !strings.Contains(out, "#30: WARNING sub-issue listing failed") {
		t.Fatalf("the degradation is warned in the report:\n%s", out)
	}
	if !strings.Contains(out, "no verification-gate candidates") {
		t.Fatalf("whose children the pass could not read, none flagged:\n%s", out)
	}
	gateCheckAssertReadOnly(t, gateCheckLog(t))
}

func TestGateCheckRepoUnresolvable(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	logDir := t.TempDir()

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{
		LogDir:   logDir,
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}

	out, err := GateCheck(e)
	if err == nil {
		t.Fatalf("a pass with no repo to read spells it out, got:\n%s", out)
	}
	if !strings.Contains(err.Error(), "cannot resolve the repo") {
		t.Fatalf("the error names the resolution failure: %v", err)
	}
	if out != "" {
		t.Fatalf("no report without a repo: %s", out)
	}
}
