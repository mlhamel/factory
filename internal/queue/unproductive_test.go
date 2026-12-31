package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func unprodEnv(t *testing.T) *Env {
	t.Helper()
	return &Env{UnproductiveStateFile: filepath.Join(t.TempDir(), "unproductive-state.json")}
}

func TestUnproductiveAdvanceReachesThreshold(t *testing.T) {
	e := unprodEnv(t)
	count, ok := unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1"})
	if !ok || count != 1 {
		t.Fatalf("first advance: ok=%v count=%d, want true/1", ok, count)
	}
	if unproductiveReached(e, "42") {
		t.Fatal("one unproductive pass must not reach the threshold")
	}
	count, ok = unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2", Verdict: "timeout", LogFile: "log2"})
	if !ok || count != 2 {
		t.Fatalf("second advance: ok=%v count=%d, want true/2", ok, count)
	}
	if !unproductiveReached(e, "42") {
		t.Fatal("two unproductive passes must reach the threshold")
	}
	// A third issue lands unharmed beside one at the threshold.
	if _, ok := unproductiveAdvance(e, "43", unproductivePass{Stamp: "s3"}); !ok {
		t.Fatal("advance for a second issue failed")
	}
	if unproductiveReached(e, "43") {
		t.Fatal("one pass on issue 43 must not reach the threshold")
	}
	// Evidence caps at the newest three records.
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s4"})
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s5"})
	rec := readUnproductive(e)["42"]
	if rec == nil || len(rec.Passes) != unproductivePassesKept {
		t.Fatalf("pass history: %d records, want %d", len(rec.Passes), unproductivePassesKept)
	}
	if rec.Passes[0].Stamp != "s2" || rec.Passes[2].Stamp != "s5" {
		t.Fatalf("trimmed history starts at s2 ends at s5, got %s..%s", rec.Passes[0].Stamp, rec.Passes[2].Stamp)
	}
}

func TestUnproductiveInertWithoutStateFile(t *testing.T) {
	e := &Env{}
	if _, ok := unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1"}); ok {
		t.Fatal("zero Env must fail the advance (fail-closed to the plain block)")
	}
	if unproductiveReached(e, "42") {
		t.Fatal("zero Env must never report the threshold reached")
	}
	unproductiveDrop(e, "42") // must no-op, not panic
	if unproductiveSetParked(e, "42", true) {
		t.Fatal("zero Env must not set the parked flag")
	}
	parked, _, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(string) {})
	if parked || err != nil {
		t.Fatalf("zero Env gate: parked=%v err=%v, want false/nil", parked, err)
	}
}

func TestUnproductiveDropResets(t *testing.T) {
	e := unprodEnv(t)
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1"})
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2"})
	if !unproductiveReached(e, "42") {
		t.Fatal("setup: two passes should have reached the threshold")
	}
	unproductiveDrop(e, "42")
	if unproductiveReached(e, "42") {
		t.Fatal("drop must clear the tally")
	}
	data, err := os.ReadFile(e.UnproductiveStateFile)
	if err != nil {
		t.Fatalf("state file after drop: %v", err)
	}
	if strings.Contains(string(data), `"42"`) {
		t.Fatalf("issue record still in the state file: %s", data)
	}
	unproductiveDrop(e, "99") // missing issue: silent no-op
}

func TestUnproductiveReadToleratesGarbage(t *testing.T) {
	e := unprodEnv(t)
	if err := os.WriteFile(e.UnproductiveStateFile, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A corrupt file reads as an empty tally and a fresh pass starts over.
	count, ok := unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1"})
	if !ok || count != 1 {
		t.Fatalf("advance over garbage: ok=%v count=%d, want true/1", ok, count)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 1 {
		t.Fatalf("record after recovery: %+v", rec)
	}
}

func TestUnproductiveSetParked(t *testing.T) {
	e := unprodEnv(t)
	if unproductiveSetParked(e, "42", true) {
		t.Fatal("no tally yet — the flag must not set")
	}
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1"})
	if !unproductiveSetParked(e, "42", true) {
		t.Fatal("parked flag failed to set on an existing tally")
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || !rec.Parked {
		t.Fatalf("parked flag not persisted: %+v", rec)
	}
}

func TestUnproductiveGrantRedemption(t *testing.T) {
	// A granted redemption is written back to the ledger: read bump
	// save round-trips, later reads see the raised counter.
	e := unprodEnv(t)
	if unproductiveGrantRedemption(e, "42") {
		t.Fatal("no tally yet — the grant must refuse")
	}
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1"})
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2"})
	if !unproductiveGrantRedemption(e, "42") {
		t.Fatal("the grant must succeed on a live tally")
	}
	if rec := readUnproductive(e)["42"]; rec == nil || rec.Redeemed != 1 {
		t.Fatalf("granted redemption not persisted: %+v", rec)
	}
	// An unwritable ledger denies the grant fail-closed: the arm
	// caller parks on a false, it never grants blind.
	e = unprodEnv(t)
	e.UnproductiveStateFile = filepath.Join(filepath.Dir(e.UnproductiveStateFile)+"-ro", "unproductive-state.json")
	if err := os.MkdirAll(filepath.Dir(e.UnproductiveStateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.UnproductiveStateFile, []byte(`{"42":{"count":2}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(e.UnproductiveStateFile), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(e.UnproductiveStateFile), 0o755) })
	if unproductiveGrantRedemption(e, "42") {
		t.Fatal("an unwritable ledger must deny the grant")
	}
	if rec := readUnproductive(e)["42"]; rec == nil || rec.Redeemed != 0 {
		t.Fatalf("the denied grant must leave the ledger untouched: %+v", rec)
	}
}

func TestUnproductiveGateApprovalDrop(t *testing.T) {
	e := unprodEnv(t)
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1", LogFile: "log1"})
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2", LogFile: "log2"})
	unproductiveSetParked(e, "42", true)
	var said []string
	parked, _, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(m string) { said = append(said, m) })
	if err != nil || parked {
		t.Fatalf("gate on a re-armed issue: parked=%v err=%v, want false/nil", parked, err)
	}
	if unproductiveReached(e, "42") {
		t.Fatal("the relabel-back approval must drop the tally")
	}
	if len(said) != 1 || !strings.Contains(said[0], "#42") {
		t.Fatalf("gate said %q, want one issue-42 line", said)
	}
}

func TestUnproductiveSplitProposal(t *testing.T) {
	body := "# Title\nintro\n- [ ] part one\n- [x] part two\n## Part three\nplain prose\n- [ ] part four\n- [ ] part five\n- [ ] part six"
	parts := unproductiveSplitProposal(body)
	want := []string{"part one", "part two", "Part three", "part four"}
	if !reflect.DeepEqual(parts, want) {
		t.Fatalf("split proposal %+v, want %+v", parts, want)
	}
	if parts := unproductiveSplitProposal("no lists, no headings"); parts != nil {
		t.Fatalf("unstructured body must name no parts, got %+v", parts)
	}
}

// #1034 size gate: a parked record carrying an oversize autopsy lifts
// only on split evidence — the sub-issue listing — and holds
// fail-closed otherwise. The gate tests drive unproductiveGate
// directly on the drain harness's gh stub.

// unprodOversizeRecord is the parked shape the human's relabel back
// hands the gate: two passes, the newer autopsied as oversized.
func unprodOversizeRecord() *unproductiveRecord {
	return &unproductiveRecord{
		Count:  2,
		Parked: true,
		Passes: []unproductivePass{
			{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1"},
			{Stamp: "s2", Verdict: "timeout", LogFile: "log2", Worktree: "wt2",
				Class: autopsyClassOversize, Evidence: "six independently checkable acceptance criteria"},
		},
	}
}

func TestUnproductiveGateOversizeHoldsWithoutSplit(t *testing.T) {
	// No sub-issues fixture: the listing reads back empty, so the
	// relabel back to agent-ready holds the park instead of lifting.
	pathDir, data := drainSetup(t)
	e := unprodE2EEnv(t, pathDir)
	// The parked record's relabel back carries the removal of the
	// agent-ready label the human's relabel left on the issue — the
	// transactional edit only names removals #325 sees present.
	seedLabels(t, data, "42", "agent-ready")
	if err := writeUnproductive(e, map[string]*unproductiveRecord{"42": unprodOversizeRecord()}); err != nil {
		t.Fatal(err)
	}
	var said []string
	parked, _, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(m string) { said = append(said, m) })
	if err != nil || !parked {
		t.Fatalf("gate on a parked oversize with no split: parked=%v err=%v, want true/nil", parked, err)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || !rec.Parked || rec.Count != 2 {
		t.Fatalf("the hold must leave the parked tally standing, got %+v", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	first := unproductiveCommentOversizeHoldPrefix + "2 unproductive passes (latest session s2) — the oversize park held on relabel back"
	if n := strings.Count(ghLog, unproductiveCommentOversizeHoldPrefix); n != 1 {
		t.Fatalf("want exactly one hold comment, got %d, gh log:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, first) || !strings.Contains(ghLog, "the sub-issue listing is empty") {
		t.Fatalf("want the hold comment with the empty-listing note, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "The oversize autopsy: six independently checkable acceptance criteria") {
		t.Fatalf("the hold comment must carry the oversize evidence, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "factory resume --issue 42") {
		t.Fatalf("the hold comment must name the recorded override, gh log:\n%s", ghLog)
	}
	if !containsWholeLine(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-ready --add-label needs-human") {
		t.Fatalf("the hold must relabel back to needs-human, gh log:\n%s", ghLog)
	}
	if len(said) != 1 || !strings.Contains(said[0], "no split in place") {
		t.Fatalf("gate said %v, want one hold line", said)
	}
}

func TestUnproductiveGateOversizeAnyPassGates(t *testing.T) {
	// #1034 any-pass semantics: an oversize pass from an earlier
	// session still gates behind a newer plain one.
	pathDir, data := drainSetup(t)
	e := unprodE2EEnv(t, pathDir)
	seedLabels(t, data, "42", "agent-ready")
	rec := unprodOversizeRecord()
	rec.Passes = []unproductivePass{
		{Stamp: "s1", Verdict: "timeout", Class: autopsyClassOversize, Evidence: "six independently checkable acceptance criteria"},
		{Stamp: "s2", Verdict: "exit 1"},
	}
	if err := writeUnproductive(e, map[string]*unproductiveRecord{"42": rec}); err != nil {
		t.Fatal(err)
	}
	parked, _, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(string) {})
	if err != nil || !parked {
		t.Fatalf("an older oversize pass must still gate: parked=%v err=%v, want true/nil", parked, err)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, unproductiveCommentOversizeHoldPrefix+"2 unproductive passes (latest session s2)") {
		t.Fatalf("the hold comment must name the count and the latest stamp, gh log:\n%s", ghLog)
	}
}

func TestUnproductiveGateOversizeLiftsOnSubIssues(t *testing.T) {
	// The split evidence the gate probes: sub-issues on the listing —
	// the same read the #922 parent reconciliation trusts.
	pathDir, data := drainSetup(t)
	e := unprodE2EEnv(t, pathDir)
	reconSeedSubs(t, data, "42", reconSub(101, "open"), reconSub(102, "open"))
	if err := writeUnproductive(e, map[string]*unproductiveRecord{"42": unprodOversizeRecord()}); err != nil {
		t.Fatal(err)
	}
	var said []string
	parked, _, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(m string) { said = append(said, m) })
	if err != nil || parked {
		t.Fatalf("gate with split evidence: parked=%v err=%v, want false/nil", parked, err)
	}
	if rec := readUnproductive(e)["42"]; rec != nil {
		t.Fatalf("the lift drops the tally, got %+v", rec)
	}
	if len(said) != 1 || !strings.Contains(said[0], "2 sub-issues carry the split") {
		t.Fatalf("gate said %v, want one split-evidence lift line", said)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, unproductiveCommentOversizeHoldPrefix) || strings.Contains(ghLog, "gh issue edit 42") {
		t.Fatalf("a lifted relabel posts no comment and relabels nothing, gh log:\n%s", ghLog)
	}
}

func TestUnproductiveGateOversizeHoldsWhenListingUnreadable(t *testing.T) {
	// Fail-closed: an unreadable sub-issue listing cannot lift the
	// park — the hold comment notes why instead.
	pathDir, data := drainSetup(t)
	e := unprodE2EEnv(t, pathDir)
	seedLabels(t, data, "42", "agent-ready")
	t.Setenv("GH_STUB_SUBISSUES_RC", "403")
	if err := writeUnproductive(e, map[string]*unproductiveRecord{"42": unprodOversizeRecord()}); err != nil {
		t.Fatal(err)
	}
	parked, _, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(string) {})
	if err != nil || !parked {
		t.Fatalf("gate with an unreadable listing: parked=%v err=%v, want true/nil", parked, err)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || !rec.Parked {
		t.Fatalf("the failed read must leave the park standing, got %+v", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "the sub-issue listing could not be read") {
		t.Fatalf("the hold comment must note the failed read, gh log:\n%s", ghLog)
	}
	if !containsWholeLine(ghLog, "gh issue edit 42 --repo mlhamel/factory --remove-label agent-ready --add-label needs-human") {
		t.Fatalf("the failed read must relabel back to needs-human, gh log:\n%s", ghLog)
	}
}

func TestUnproductiveDiagnosisOversizeReArm(t *testing.T) {
	// #1034: a park whose record carries an oversize class must not
	// promise the bare relabel lift the gate will refuse — the
	// replacing re-arm line names the override instead.
	e := unprodEnv(t)
	e.Labels = defaultLabels
	rec := &unproductiveRecord{Count: 2, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 1"},
		{Stamp: "s2", Verdict: "timeout", Class: autopsyClassOversize},
	}}
	_, text := unproductiveDiagnosis(e, "42", rec, "prose only")
	if strings.Contains(text, "or by relabeling") {
		t.Fatalf("the oversize re-arm must not offer the bare relabel, got:\n%s", text)
	}
	if !strings.Contains(text, "A bare relabel of an oversized issue back to agent-ready no longer lifts the park") ||
		!strings.Contains(text, "factory resume --issue 42") {
		t.Errorf("oversize re-arm lacks the override line, got:\n%s", text)
	}
	// A record without an oversize class keeps the plain line.
	plain := &unproductiveRecord{Count: 2, Passes: []unproductivePass{{Stamp: "s1", Verdict: "exit 1"}}}
	_, text = unproductiveDiagnosis(e, "42", plain, "prose only")
	if !strings.Contains(text, "or by relabeling needs-human → agent-ready") {
		t.Errorf("plain re-arm lost the bare relabel line, got:\n%s", text)
	}
}

func TestUnproductiveDiagnosis(t *testing.T) {
	e := unprodEnv(t)
	rec := &unproductiveRecord{Count: 2, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1"},
		{Stamp: "s2", Verdict: "timeout", LogFile: "log2", Worktree: "wt2",
			Branch: "queue/wip/issue-42-s2", Files: []string{"a.go", "b.go"}},
	}}
	first, text := unproductiveDiagnosis(e, "42", rec, "- [ ] split A\n- [ ] split B")
	if !strings.HasPrefix(first, unproductiveCommentPrefix) {
		t.Fatalf("first line %q lacks the prefix", first)
	}
	if !strings.Contains(first, "2 unproductive passes") || !strings.Contains(first, "(latest session s2)") {
		t.Fatalf("first line %q lacks count and latest stamp", first)
	}
	for _, want := range []string{
		"pass s1: exit 1 — log log1, worktree wt1",
		"queue/wip/issue-42-s2",
		"(dirty: a.go, b.go)",
		"1. split A",
		"2. split B",
		"factory resume --issue 42",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnosis text missing %q", want)
		}
	}
	_, text = unproductiveDiagnosis(e, "42", rec, "unstructured prose only")
	if !strings.Contains(text, "scope-split it manually") {
		t.Errorf("unstructured body must say the split is manual, got:\n%s", text)
	}
}

// unprodErrorLog writes a one-line opencode error event at a scratch
// path: the shape #943 died with, quoted by #952 at the first pass
// and by #964 at the park.
func unprodErrorLog(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(`{"type":"error","error":{"type":"provider.no-route","message":"Model unavailable: no route to model"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// #964: the park comment quotes the newest pass's session-log error —
// the cap pass is the parking attempt, whose transcript carries the
// reason the park was deferred — and stays silent, without failing,
// when the cap pass's log is missing or unparseable.
func TestUnproductiveDiagnosisQuotesCapPassLogError(t *testing.T) {
	e := unprodEnv(t)
	dir := t.TempDir()
	rec := &unproductiveRecord{Count: 2, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 1", LogFile: filepath.Join(dir, "issue-42-s1.log"), Worktree: "wt1"},
		{Stamp: "s2", Verdict: "timeout", LogFile: filepath.Join(dir, "issue-42-s2.log"), Worktree: "wt2"},
	}}
	unprodErrorLog(t, rec.Passes[0].LogFile)
	unprodErrorLog(t, rec.Passes[1].LogFile)
	_, text := unproductiveDiagnosis(e, "42", rec, "prose only")
	var quoted int
	for _, ln := range strings.Split(text, "\n") {
		quoteInLine := strings.Contains(ln, "— the session log reports provider.no-route: Model unavailable: no route to model")
		switch {
		case strings.HasPrefix(ln, "- pass s2:"):
			if !quoteInLine {
				t.Errorf("cap pass line must quote its session error, got:\n%s", ln)
			}
			quoted++
		case strings.HasPrefix(ln, "- pass s1:"):
			if quoteInLine {
				t.Errorf("only the cap pass quotes, got on the earlier pass line:\n%s", ln)
			}
		}
	}
	if quoted != 1 {
		t.Fatalf("quoted pass lines: %d, want 1, text:\n%s", quoted, text)
	}

	// A missing cap-pass log quotes nothing and does not fail the
	// build of the comment.
	rec.Passes[1].LogFile = filepath.Join(dir, "absent.log")
	_, text = unproductiveDiagnosis(e, "42", rec, "prose only")
	if strings.Contains(text, "— the session log reports") {
		t.Errorf("a missing log must not quote, got:\n%s", text)
	}

	// An unparseable cap-pass log (stderr interlace, no error event,
	// truncated file) reads the same: best effort, no quote.
	rec.Passes[1].LogFile = filepath.Join(dir, "garbage.log")
	if err := os.WriteFile(rec.Passes[1].LogFile, []byte("interlaced stderr\n{\"type\":\"session\"\n\nboom\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, text = unproductiveDiagnosis(e, "42", rec, "prose only")
	if strings.Contains(text, "— the session log reports") {
		t.Errorf("an unparseable log must not quote, got:\n%s", text)
	}
}

// unprodE2EEnv mirrors stallE2EEnv for the #919 claim-path tests: the
// drain harness plus a live unproductive state file — parked tallies
// must survive restarts, so this file sits in the scratch base beside
// the run logs, not inside the stub PATH dir.
func unprodE2EEnv(t *testing.T, pathDir string) *Env {
	t.Helper()
	e := drainEnv(t, pathDir)
	e.UnproductiveStateFile = filepath.Join(filepath.Dir(pathDir), "unproductive-state.json")
	return e
}

// unprodReclaim opens the listing again between passes: the stub hides
// numbers already in the claimed file, and the next Run may claim the
// issue a fresh session's worth (#919 re-runs each claim for real).
func unprodReclaim(t *testing.T, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(data, "claimed"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func unprodE2EFirstPass(t *testing.T, pathDir, data string) *Env {
	// The shared pass-one shape: the session exits 1 with no open PR —
	// unproductive, but under threshold, so the pass requeues.
	t.Helper()
	drainQueue(t, data, "")
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("STUB_OPENCODE_RC", "1")
	return unprodE2EEnv(t, pathDir)
}

func TestUnproductiveE2EFirstPassRequeues(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: unproductive pass 1 of 2 — requeued for a fresh session") {
		t.Fatalf("want the requeue line, got:\n%s", out)
	}
	if strings.Contains(out, "parking it for a human") {
		t.Fatalf("one unproductive pass must not park, got:\n%s", out)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 1 || rec.Parked {
		t.Fatalf("state after pass one: %+v, want count 1 unparked", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	// The failed session still posts its exit commentary, and the
	// requeue lands as its own comment naming the pass tally.
	if !strings.Contains(ghLog, "Claim state at exit") || !strings.Contains(ghLog, requeueCommentPrefix) {
		t.Fatalf("want the exit note and the requeue comment, gh log:\n%s", ghLog)
	}
	// reason carries a "— see <log>" suffix before the tally, so pin
	// the two halves separately instead of one joined string.
	if !strings.Contains(ghLog, "the agent session exited 1") || !strings.Contains(ghLog, "(unproductive pass 1 of 2)") {
		t.Fatalf("want the tally named on the requeue comment, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("under threshold the issue must stay claimable, gh log:\n%s", ghLog)
	}
}

// #952: the first unproductive pass reads its own transcript and, when
// the log carries an opencode error event, blocks needs-human on the
// event's verdict instead of requeueing to hit the same wall again.
func TestUnproductiveE2EFirstPassDiagnosesLogError(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, "")
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"error","error":{"type":"provider.no-route","message":"Model unavailable: no route to model"}}`)
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := unprodE2EEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: unproductive pass 1 of 2 — the session log reports provider.no-route: Model unavailable: no route to model") {
		t.Fatalf("want the diagnosis line, got:\n%s", out)
	}
	if strings.Contains(out, "requeued for a fresh session") {
		t.Fatalf("a diagnosed pass must not requeue, got:\n%s", out)
	}
	// The tally stands at the diagnosis count: a human re-approval
	// re-enters the episode with one unproductive pass still recorded.
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 1 || rec.Parked || len(rec.Passes) != 1 {
		t.Fatalf("a count-1 diagnosis must leave the tally standing: %+v", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	// #1033: the block reason carries the autopsy clause — class and
	// evidence exactly as the observe path recorded them.
	if !strings.Contains(ghLog, blockCommentPrefix+"exit 1: provider.no-route: Model unavailable: no route to model"+
		autopsyReasonClause(rec.Passes[0].Class, rec.Passes[0].Evidence)+" — see "+rec.Passes[0].LogFile) {
		t.Fatalf("want the diagnosed block comment naming the log, gh log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, blockCommentPrefix); n != 1 {
		t.Errorf("diagnosis comments: %d, want exactly 1, gh log:\n%s", n, ghLog)
	}
	if n := strings.Count(ghLog, requeueCommentPrefix); n != 0 {
		t.Errorf("a diagnosed pass must not requeue, got %d requeue comments, gh log:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want the relabel to needs-human, gh log:\n%s", ghLog)
	}
}

// #952 best effort: an error-typed line whose error object refuses to
// parse is not a diagnosis — the pass keeps the plain requeue.
func TestUnproductiveE2EUnrecognizedLogErrorRequeues(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"error"}`)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: unproductive pass 1 of 2 — requeued for a fresh session") {
		t.Fatalf("want the requeue line, got:\n%s", out)
	}
	if strings.Contains(out, "the session log reports") {
		t.Fatalf("an unparseable error line must not diagnose, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "the agent session exited 1") || !strings.Contains(ghLog, "(unproductive pass 1 of 2)") {
		t.Fatalf("want the tally named on the requeue comment, gh log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, blockCommentPrefix); n != 0 {
		t.Errorf("an undiagnosed pass must not block, got %d block comments, gh log:\n%s", n, ghLog)
	}
}

func TestUnproductiveE2EThresholdQueuesPark(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	if out, err := Run(e); err != nil {
		t.Fatalf("pass one Run: %v\n%s", err, out)
	}
	// Pass two times the session out at 1s — a timeout counts exactly
	// like an exit when no open PR landed.
	unprodReclaim(t, data)
	t.Setenv("STUB_OPENCODE_RC", "")
	t.Setenv("STUB_OPENCODE_SLEEP", "2")
	e.TimeoutSeconds = "1"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("pass two Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: the agent session timed out after 1s") {
		t.Fatalf("want the timeout line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #42: unproductive pass 2 of 2 — requeued; the next claim attempt parks it for a human") {
		t.Fatalf("want the threshold line, got:\n%s", out)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 2 || rec.Parked {
		t.Fatalf("state after pass two: %+v, want count 2 unparked", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "the agent session timed out after 1s") || !strings.Contains(ghLog, "(the next claim attempt parks it)") {
		t.Fatalf("want the park-warning named on the requeue comment, gh log:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("the threshold pass itself only requeues, gh log:\n%s", ghLog)
	}
}

// #952: the diagnosis is first-pass only — a recognizable opencode
// error at the cap pass keeps the legacy requeue with its
// deferred-park warning, no block comment on top.
func TestUnproductiveE2ECapPassDiagnosisStaysRequeue(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	if out, err := Run(e); err != nil {
		t.Fatalf("pass one Run: %v\n%s", err, out)
	}
	unprodReclaim(t, data)
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"error","error":{"type":"provider.no-route","message":"Model unavailable: no route to model"}}`)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("pass two Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: unproductive pass 2 of 2 — requeued; the next claim attempt parks it for a human") {
		t.Fatalf("want the unchanged threshold requeue, got:\n%s", out)
	}
	if strings.Contains(out, "the session log reports") {
		t.Fatalf("the cap pass must not diagnose, got:\n%s", out)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 2 || rec.Parked {
		t.Fatalf("state after pass two: %+v, want count 2 unparked", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "(the next claim attempt parks it)") {
		t.Fatalf("want the park-warning named on the requeue comment, gh log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, blockCommentPrefix); n != 0 {
		t.Errorf("the cap pass must not block, got %d block comments, gh log:\n%s", n, ghLog)
	}
	if strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("the threshold pass itself only requeues, gh log:\n%s", ghLog)
	}
}

func TestUnproductiveE2EParksWithOneComment(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	if out, err := Run(e); err != nil {
		t.Fatalf("pass one Run: %v\n%s", err, out)
	}
	unprodReclaim(t, data)
	t.Setenv("STUB_OPENCODE_RC", "")
	t.Setenv("STUB_OPENCODE_SLEEP", "2")
	e.TimeoutSeconds = "1"
	if out, err := Run(e); err != nil {
		t.Fatalf("pass two Run: %v\n%s", err, out)
	}
	// Pass three claims a tallied issue: the gate parks it before any
	// slot prep. MaxParallel pins the pool at one slot — in production
	// the relabel to needs-human takes the issue out of the label-
	// filtered listing, but the stub lists by number only, so without
	// the pin a second claim round would meet the freshly parked flag.
	unprodReclaim(t, data)
	t.Setenv("STUB_OPENCODE_RC", "1")
	t.Setenv("STUB_OPENCODE_SLEEP", "")
	e.MaxParallel = "1"
	out, err := Run(e)
	if err != nil {
		t.Fatalf("park Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: draining issue #42") {
		t.Fatalf("want the gate to run on a claim round, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #42: 2 unproductive passes with no open PR — parking it for a human") {
		t.Fatalf("want the parking line, got:\n%s", out)
	}
	if strings.Contains(out, "Claim state at exit") || strings.Contains(out, "failed:") {
		t.Fatalf("the park pass launches no session, got:\n%s", out)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 2 || !rec.Parked {
		t.Fatalf("state after the park: %+v, want count 2 parked", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	// Exactly one diagnosis comment across the whole episode: the
	// earlier passes posted exit notes and requeues only.
	if n := strings.Count(ghLog, unproductiveCommentPrefix); n != 1 {
		t.Fatalf("park comments: %d, want exactly 1, gh log:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want the relabel to needs-human, gh log:\n%s", ghLog)
	}
	for _, want := range []string{
		"2 unproductive passes with no open PR (latest session ",
		": exit 1 — log ",
		": timeout — log ",
		"No parseable part list in the issue body",
		"factory resume --issue 42",
	} {
		if !strings.Contains(ghLog, want) {
			t.Errorf("diagnosis comment missing %q, gh log:\n%s", want, ghLog)
		}
	}
	// #964 fail-open: neither pass's transcript carries a recognizable
	// opencode error event (echoed "boom", then a timeout), so the
	// park comment quotes nothing.
	if strings.Contains(ghLog, "— the session log reports") {
		t.Errorf("error-free caps must park without a quote, gh log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, "- pass "); n != 2 {
		t.Errorf("per-pass evidence lines: %d, want 2, gh log:\n%s", n, ghLog)
	}
}

// #964: the park pass quotes the cap pass's own session-log error in
// the park comment — a deferred park needs no manual log opening —
// while the cap pass itself keeps the legacy requeue (#952).
func TestUnproductiveE2EParkQuotesCapPassLogError(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	if out, err := Run(e); err != nil {
		t.Fatalf("pass one Run: %v\n%s", err, out)
	}
	// Pass two is the cap: its transcript carries a recognizable
	// opencode error event, but the cap pass stays on the legacy
	// threshold requeue with its deferred-park warning (#952).
	unprodReclaim(t, data)
	t.Setenv("STUB_OPENCODE_ECHO", `{"type":"error","error":{"type":"provider.no-route","message":"Model unavailable: no route to model"}}`)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("pass two Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: unproductive pass 2 of 2 — requeued; the next claim attempt parks it for a human") {
		t.Fatalf("want the unchanged threshold requeue, got:\n%s", out)
	}
	if strings.Contains(out, "the session log reports") {
		t.Fatalf("the cap pass must not diagnose, got:\n%s", out)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 2 || rec.Parked {
		t.Fatalf("state after pass two: %+v, want count 2 unparked", rec)
	}
	// Pass three claims a tallied issue: the gate parks it before any
	// slot prep. MaxParallel pins the pool at one slot (see
	// ParksWithOneComment for why).
	unprodReclaim(t, data)
	e.MaxParallel = "1"
	out, err = Run(e)
	if err != nil {
		t.Fatalf("park Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: 2 unproductive passes with no open PR — parking it for a human") {
		t.Fatalf("want the parking line, got:\n%s", out)
	}
	rec = readUnproductive(e)["42"]
	if rec == nil || rec.Count != 2 || !rec.Parked {
		t.Fatalf("state after the park: %+v, want count 2 parked", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, unproductiveCommentPrefix); n != 1 {
		t.Fatalf("park comments: %d, want exactly 1, gh log:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want the relabel to needs-human, gh log:\n%s", ghLog)
	}
	var passLines []string
	for _, ln := range strings.Split(ghLog, "\n") {
		if strings.HasPrefix(ln, "- pass ") {
			passLines = append(passLines, ln)
		}
	}
	if len(passLines) != 2 {
		t.Fatalf("per-pass evidence lines: %d, want 2, gh log:\n%s", len(passLines), ghLog)
	}
	const quote = "— the session log reports provider.no-route: Model unavailable: no route to model"
	if !strings.Contains(passLines[1], quote) {
		t.Errorf("the cap pass line must quote its transcript's error, got:\n%s", passLines[1])
	}
	if strings.Contains(passLines[0], quote) {
		t.Errorf("the error-free earlier pass must not quote, got:\n%s", passLines[0])
	}
}

func TestUnproductiveE2EProductionPassResets(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	if out, err := Run(e); err != nil {
		t.Fatalf("pass one Run: %v\n%s", err, out)
	}
	if _, ok := readUnproductive(e)["42"]; !ok {
		t.Fatal("pass one must leave a tally")
	}
	// Pass two opens a PR: production, whatever else went sideways —
	// the pass done-blocks in the legacy shape and the tally drops
	// instead of being re-created at 1.
	unprodReclaim(t, data)
	t.Setenv("STUB_OPENCODE_RC", "")
	t.Setenv("STUB_OPENCODE_ECHO", "")
	t.Setenv("GH_STUB_PR_URL", drainPRURL)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("pass two Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want the done line, got:\n%s", out)
	}
	if strings.Contains(out, "unproductive pass") {
		t.Fatalf("a crash that opened a PR must not tally, got:\n%s", out)
	}
	if _, ok := readUnproductive(e)["42"]; ok {
		t.Fatal("a productive pass must drop the tally")
	}
	// Pass three crashes again with the PR still open: the advance is
	// skipped so no new tally appears, and #1276 classifies the pass
	// delivered — done with the PR, never legacy-blocked.
	unprodReclaim(t, data)
	t.Setenv("STUB_OPENCODE_RC", "1")
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	out, err = Run(e)
	if err != nil {
		t.Fatalf("pass three Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want the delivered done line, got:\n%s", out)
	}
	if strings.Contains(out, "unproductive pass") {
		t.Fatalf("a crash-but-PR pass must skip the advance, got:\n%s", out)
	}
	if _, ok := readUnproductive(e)["42"]; ok {
		t.Fatal("a crash-but-PR pass must not re-create the tally")
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, blockCommentPrefix) {
		t.Fatalf("an open PR must never block the issue, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Queue drainer: done — "+drainPRURL) {
		t.Fatalf("want the done comment citing the PR, gh log:\n%s", ghLog)
	}
	if n := strings.Count(ghLog, "(unproductive pass"); n != 1 {
		t.Errorf("pass-one requeue must be the only tally-named comment, got %d, gh log:\n%s", n, ghLog)
	}
}

func TestUnproductiveE2ERearmAfterPark(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, "")
	t.Setenv("STUB_OPENCODE_ECHO", "boom")
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := unprodE2EEnv(t, pathDir)
	// Seed the parked episode directly: two tallied passes and the
	// parked flag standing — the shape a human relabels back to
	// agent-ready. The listing fixture ignores labels, so the claim
	// reaches the parked issue without a relabel simulation.
	st := map[string]*unproductiveRecord{"42": {Count: 2, Parked: true, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1"},
		{Stamp: "s2", Verdict: "timeout", LogFile: "log2", Worktree: "wt2"},
	}}}
	if err := writeUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42: parked unproductive tally lifted after the relabel back — claiming fresh") {
		t.Fatalf("want the lift line, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #42: unproductive pass 1 of 2 — requeued for a fresh session") {
		t.Fatalf("want the fresh pass-one tally line, got:\n%s", out)
	}
	rec := readUnproductive(e)["42"]
	if rec == nil || rec.Count != 1 || rec.Parked {
		t.Fatalf("state after the re-arm pass: %+v, want count 1 unparked", rec)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, unproductiveCommentPrefix) {
		t.Fatalf("the re-arm posts no fresh diagnosis, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, requeueCommentPrefix) {
		t.Fatalf("the fresh pass one still requeues, gh log:\n%s", ghLog)
	}
}

func TestUnproductiveE2EUntrackablePassBlocks(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EFirstPass(t, pathDir, data)
	// The state file cannot be written (its parent is a regular file):
	// fail-closed — an untrackable pass still must not requeue forever.
	base := filepath.Dir(pathDir)
	blocker := filepath.Join(base, "u-blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.UnproductiveStateFile = filepath.Join(blocker, "unproductive-state.json")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 failed: the agent session exited 1") {
		t.Fatalf("want the failure line, got:\n%s", out)
	}
	if !containsFragment(out, "WARNING could not record the unproductive pass — fail-closed to needs-human") {
		t.Fatalf("want the fail-closed warning, got:\n%s", out)
	}
	// The WARNING line itself says "unproductive pass" — pin the
	// requeue wording, which only the ok path can print.
	if strings.Contains(out, "unproductive pass 1 of") {
		t.Fatalf("an untrackable pass must not requeue, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, blockCommentPrefix+"the agent session exited 1") {
		t.Fatalf("want the legacy block comment, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want issue #42 blocked, gh log:\n%s", ghLog)
	}
}

// #1136: the park's team autopsy routes only a material last pass —
// the #1086/#1089 rule that an infrastructure death never advances
// the ladder. The newest pass' class decides: a material→infra
// episode parks without reaching the parent's ledger, while a
// material→material one records its first rung. Everything else about
// the park — the diagnosis comment, the relabel, the parked flag — is
// identical in both variants.
func TestUnproductiveParkAutopsyRoutesMaterialOnly(t *testing.T) {
	body := "## Context\n\nTeam slice `slice-1` of the validated team plan recorded on #1039: the scout draft and the drainer's eligibility verdict are in the parent's comment ledger.\n\n## Task\n\nDo the thing.\n"
	cases := []struct {
		name      string
		lastClass string
		autopsy   bool
	}{
		{"material last pass", autopsyClassImplementation, true},
		{"infra last pass", autopsyClassInfrastructure, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pathDir, data := drainSetup(t)
			e := drainEnv(t, pathDir)
			e.UnproductiveStateFile = filepath.Join(t.TempDir(), "unproductive-state.json")
			// The parent tracker's ledger: the eligibility verdict the
			// autopsy plan's guard reads before any rung is counted.
			ledger, err := json.Marshal([]reconComment{
				{Body: fenceRecord(teamverdictFence, []byte(teamStatusVerdictEligible))},
			})
			if err != nil {
				t.Fatal(err)
			}
			writeStubData(t, data, "issuecomments-1039", string(ledger))
			rec := &unproductiveRecord{Count: 2, Passes: []unproductivePass{
				{Stamp: "s1", Verdict: "exit 1", Class: autopsyClassImplementation, Evidence: "changed the wrong file"},
				{Stamp: "s2", Verdict: "timeout", Class: tc.lastClass, Evidence: "the runner never came up"},
			}}
			// Seed the tally so the park's parked flag lands: the
			// record must already carry the issue key when the park
			// writes through.
			if err := writeUnproductive(e, unproductiveState{"1041": rec}); err != nil {
				t.Fatal(err)
			}
			var said strings.Builder
			parked, err := unproductivePark(e, e.Repo, "1041", rec, body, func(s string) { said.WriteString(s) })
			if err != nil || !parked {
				t.Fatalf("park: parked=%v err=%v\n%s", parked, err, said.String())
			}
			if got := readUnproductive(e)["1041"]; got == nil || !got.Parked {
				t.Fatalf("state after the park: %+v, want parked", got)
			}
			ghLog, err := envLog(t, "GH_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(ghLog, "--add-label needs-human") {
				t.Errorf("the park's relabel must stand in both variants, gh log:\n%s", ghLog)
			}
			if !tc.autopsy {
				// The parent ledger is never read, never posted: no
				// teamComments walk, no autopsy comment at all.
				if strings.Contains(ghLog, "issues/1039/comments?") || strings.Contains(ghLog, "issue comment 1039") || strings.Contains(ghLog, "```team-autopsy") {
					t.Errorf("an infra last pass must record no autopsy, gh log:\n%s", ghLog)
				}
				if strings.Contains(said.String(), "autopsy") {
					t.Errorf("an infra last pass must say nothing about an autopsy, said:\n%s", said.String())
				}
				return
			}
			if !strings.Contains(ghLog, "issue comment 1039 --repo") || !strings.Contains(ghLog, "```team-autopsy") {
				t.Errorf("a material last pass must record the autopsy on the parent, gh log:\n%s", ghLog)
			}
			wantLine := "failed as `" + autopsyClassImplementation + "`; next action: " + teamAutopsyNextRetry
			if !strings.Contains(ghLog, wantLine) {
				t.Errorf("the parent comment must carry the verdict line %q, gh log:\n%s", wantLine, ghLog)
			}
			if want := "slice autopsy recorded on tracker #1039 — class " + autopsyClassImplementation + ", next: " + teamAutopsyNextRetry; !strings.Contains(said.String(), want) {
				t.Errorf("say output missing %q, said:\n%s", want, said.String())
			}
		})
	}
}

// #1241: a tallied claim with a live escalation marker is the
// strong-model redemption pass, not the park — the caller marks the
// task escalated and runDrainTask consumes the marker when the pass
// starts, so the gate leaves both the marker and the tally in place.
// The gate only trusts a marker while the advisor pair is configured:
// the env below carries one on purpose (the stale-marker sibling
// covers the advisor-off shape).
func TestUnproductiveGateConsultEscalationPass(t *testing.T) {
	e := unprodEnv(t)
	e.LogDir = t.TempDir()
	e.Advisor, e.AdvisorModel = "stubadvisor", "advisor-large"
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1", LogFile: "log1"})
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2", LogFile: "log2"})
	writeEscalationMarker(e, "42", "s2", 2, 2, nil)

	var said []string
	parked, escalated, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(m string) { said = append(said, m) })
	if err != nil || parked || !escalated {
		t.Fatalf("gate under a live marker: parked=%v escalated=%v err=%v, want false/true/nil", parked, escalated, err)
	}
	if !escalationMarkerExists(e, "42") {
		t.Fatal("the redemption pass must not consume its own marker — runDrainTask does at session start")
	}
	if !unproductiveReached(e, "42") {
		t.Fatal("the tallied count must survive the escalated pass for the episode to end")
	}
	if len(said) != 1 || !strings.Contains(said[0], "redemption pass") {
		t.Fatalf("gate said %q, want one redemption line", said)
	}
	// The marker branch is the tallied-issue's special case only: an
	// under-threshold issue rides plain (no tally, no marker, no
	// escalation) without ever consulting the marker file.
	tallied := unprodEnv(t)
	tallied.LogDir = t.TempDir()
	unproductiveAdvance(tallied, "42", unproductivePass{Stamp: "s1", LogFile: "log1"})
	parked, escalated, err = unproductiveGate(tallied, "mlhamel/factory", "42", "body", func(string) {})
	if err != nil || parked || escalated {
		t.Fatalf("under-threshold gate: parked=%v escalated=%v err=%v, want false/false/nil", parked, escalated, err)
	}
}

// #1241 review fix: a marker left over from an episode whose advisor
// later disappeared must not steer a regular worker pass as the
// strong model — with no advisor pair the gate treats the marker as
// stale, clears it and parks the tallied issue like any other.
func TestUnproductiveGateStaleMarkerParksWithoutAdvisor(t *testing.T) {
	pathDir, data := drainSetup(t)
	e := unprodE2EEnv(t, pathDir)
	seedLabels(t, data, "42", "agent-ready")
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1", LogFile: "log1"})
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2", LogFile: "log2"})
	writeEscalationMarker(e, "42", "s2", 2, 2, nil)

	var said []string
	parked, escalated, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(m string) { said = append(said, m) })
	if err != nil || !parked || escalated {
		t.Fatalf("gate under a stale marker: parked=%v escalated=%v err=%v, want true/false/nil", parked, escalated, err)
	}
	if escalationMarkerExists(e, "42") {
		t.Fatal("the stale marker must be cleared, not consumed by a mis-modelled pass")
	}
	if len(said) != 2 ||
		!strings.Contains(said[0], "stale advisor escalation marker cleared") ||
		!strings.Contains(said[1], "parking it for a human") {
		t.Fatalf("gate said %v, want a stale-marker line then the park line", said)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(ghLog, unproductiveCommentPrefix) != 1 {
		t.Fatalf("the tallied issue must park, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("want the relabel to needs-human, gh log:\n%s", ghLog)
	}
}

// The human re-arm branch supersedes the episode: an approval on a
// parked tallied issue drops the tally AND consumes an escalation
// marker the redemption pass never got to — consult() would
// otherwise refuse the issue's consults forever.
func TestUnproductiveGateApprovalConsumesEscalationMarker(t *testing.T) {
	e := unprodEnv(t)
	e.LogDir = t.TempDir()
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1", LogFile: "log1"})
	unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2", LogFile: "log2"})
	unproductiveSetParked(e, "42", true)
	writeEscalationMarker(e, "42", "s2", 2, 2, nil)

	var said []string
	parked, escalated, err := unproductiveGate(e, "mlhamel/factory", "42", "body", func(m string) { said = append(said, m) })
	if err != nil || parked || escalated {
		t.Fatalf("re-arm gate: parked=%v escalated=%v err=%v, want false/false/nil", parked, escalated, err)
	}
	if escalationMarkerExists(e, "42") {
		t.Fatal("the relabel-back approval must consume the stale escalation marker")
	}
	if unproductiveReached(e, "42") {
		t.Fatal("the relabel-back approval must drop the tally")
	}
	if len(said) != 1 || !strings.Contains(said[0], "#42") {
		t.Fatalf("re-arm gate said %q, want one issue-42 line", said)
	}
}
