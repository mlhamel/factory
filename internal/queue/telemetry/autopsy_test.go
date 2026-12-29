package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAutopsyVerdictNaming(t *testing.T) {
	for _, tc := range []struct {
		rc      int
		first   string
		runErr  string
		verdict string
	}{
		{runErr: "boom", verdict: "session error"},
		{rc: 124, first: "", verdict: "timeout"},
		{rc: 0, first: "", verdict: "no pull request"},
		{rc: 3, first: "", verdict: "exit 3"},
	} {
		if got := autopsyVerdict(tc.rc, tc.first, tc.runErr); got != tc.verdict {
			t.Errorf("verdict(rc=%d, first=%q, err=%q) = %q, want %q", tc.rc, tc.first, tc.runErr, got, tc.verdict)
		}
	}
}

// The classifier ladder, one case per class plus the precedence edges
// the ladder's order encodes.
func TestAutopsyClassify(t *testing.T) {
	for _, tc := range []struct {
		name     string
		info     AutopsyInfo
		expected string
		evidence string
	}{
		{"a deliberate park outranks everything", AutopsyInfo{ParkStop: "the chosen fix is to pin the retry budget"},
			AutopsyClassNeedsHumanStop, "the chosen fix is to pin the retry budget"},
		{"a park outranks even a run error", AutopsyInfo{ParkStop: "paused for the human", RunErr: "boom"},
			AutopsyClassNeedsHumanStop, "paused for the human"},
		{"run error outranks the work-trail rungs", AutopsyInfo{RunErr: "boom", Unpushed: 3, Logbook: true},
			AutopsyClassInfrastructure, "session error: boom"},
		{"run error evidence is clamped", AutopsyInfo{RunErr: strings.Repeat("x", 300)},
			AutopsyClassInfrastructure, "session error: " + strings.Repeat("x", 200) + "..."},
		{"an exit-3 launcher death with no transcript is infrastructure", AutopsyInfo{Verdict: "exit 3", LogEmpty: true},
			AutopsyClassInfrastructure, "exit 3 with an empty pass log"},
		{"an exit-3 end with a transcript keeps the trail's own class", AutopsyInfo{Verdict: "exit 3", Logbook: true, Phase: "implement (1/30m)"},
			AutopsyClassAmbiguity, "the logbook advanced but left no branch"},
		{"empty pass is a stall", AutopsyInfo{},
			AutopsyClassProviderStall, "no logbook and no work trail"},
		{"unpushed un-salvaged work is a lost checkpoint",
			AutopsyInfo{Unpushed: 2, Branch: "queue/wip/issue-42-s1"},
			AutopsyClassMissingCheckpoint, "2 unpushed commit(s) on `queue/wip/issue-42-s1`"},
		{"unpushed on the base branch names the base",
			AutopsyInfo{Unpushed: 1},
			AutopsyClassMissingCheckpoint, "1 unpushed commit(s) on the base branch"},
		{"salvage keeps a lost checkpoint from claiming saturated dirty files",
			AutopsyInfo{Unpushed: 1, SalvageBranch: "queue/wip/issue-42-s1-salvaged"},
			AutopsyClassImplementation, "salvaged WIP branch"},
		{"saturated dirty files are oversize", AutopsyInfo{Files: []string{"a", "b", "c", "d", "e"}},
			AutopsyClassOversize, "at least 5 dirty files"},
		{"oversize outranks a verify-phase timeout", AutopsyInfo{Verdict: "timeout", Phase: "verify golden", Files: []string{"a", "b", "c", "d", "e"}},
			AutopsyClassOversize, "at least 5 dirty files"},
		{"a verify-phase timeout is slow verification", AutopsyInfo{Verdict: "timeout", Phase: "verify golden", Files: []string{"a.go"}, Duration: 22 * time.Minute},
			AutopsyClassSlowVerification, "timed out in the `verify golden` phase after 22m0s"},
		{"unsaved checkpoint outranks a verify-phase timeout", AutopsyInfo{Verdict: "timeout", Phase: "verify golden", Unpushed: 4},
			AutopsyClassMissingCheckpoint, "4 unpushed commit(s)"},
		{"a pushed checkpoint with unpushed commits shipped nothing", AutopsyInfo{Unpushed: 1, Pushed: true, Branch: "feat/x"},
			AutopsyClassImplementation, "1 unpushed commit(s); a pushed checkpoint; session branch `feat/x`"},
		{"one saved dirty file is implementation", AutopsyInfo{Files: []string{"cmd/x.go"}},
			AutopsyClassImplementation, "1 salvaged dirty file(s)"},
		{"a logbook with no output is a premise that never materialized", AutopsyInfo{Logbook: true, Phase: "implement (3/30m)"},
			AutopsyClassAmbiguity, "the logbook advanced but left no branch, artifact or dirty files"},
		// classify's unknown is the residual for a trail that names
		// something (here: a session branch) without any of the
		// shapes the named classes cover.
		{"a branch with nothing on or around it says so", AutopsyInfo{Branch: "queue/wip/issue-42-s1"},
			AutopsyClassUnknown, "no recognizable failure signal — no logbook"},
	} {
		class, evidence := AutopsyClassify(tc.info)
		if class != tc.expected {
			t.Errorf("%s: class = %q, want %q", tc.name, class, tc.expected)
		}
		if tc.evidence != "" && !strings.Contains(evidence, tc.evidence) {
			t.Errorf("%s: evidence %q lacks %q", tc.name, evidence, tc.evidence)
		}
	}
}

func TestAutopsyClamp(t *testing.T) {
	if got := AutopsyClamp("  short  "); got != "short" {
		t.Fatalf("clamp of a short phrase = %q, want trimmed", got)
	}
	long := strings.Repeat("y", 220)
	got := AutopsyClamp(long)
	if got != strings.Repeat("y", 200)+"..." {
		t.Fatalf("clamp of a long phrase = %d chars, want 200+ellipsis", len(got))
	}
}

// The material walk: next untried rung per class, human override at
// the end, an off-ladder lastTried restarting from the top.
func TestAutopsyPickMaterial(t *testing.T) {
	for _, tc := range []struct {
		class, last, next string
	}{
		{AutopsyClassImplementation, "", "narrower scope/split"},
		{AutopsyClassImplementation, "narrower scope/split", "different verification plan"},
		{AutopsyClassImplementation, "different verification plan", autospHuman()},
		{AutopsyClassImplementation, autospHuman(), autospHuman()},
		{AutopsyClassOversize, "different verification plan", "narrower scope/split"},
		{AutopsyClassUnknown, "narrower scope/split", "different verification plan"},
		{AutopsyClassNeedsHumanStop, "", "the human's chosen fix lands"},
		{AutopsyClassNeedsHumanStop, "the human's chosen fix lands", autospHuman()},
		{"hand-edited state file", "narrower scope/split", autospHuman()},
	} {
		if got := autopsyPickMaterial(tc.class, tc.last); got != tc.next {
			t.Errorf("pick(%s, %q) = %q, want %q", tc.class, tc.last, got, tc.next)
		}
	}
}

func autospHuman() string { return UnproductiveMaterialHuman }

// An observed pass records its autopsy but must not move the tally:
// the count and the pinned material stand exactly as the advance left
// them, so a no-requeue path neither shortcuts the park nor skips a
// ladder rung (#1021 boundary).
func TestAutopsyObserveDoesNotAdvance(t *testing.T) {
	e := unprodEnv(t)
	// A disabled tracker stays inert.
	UnproductiveObserve(nil, "42", UnproductivePass{Stamp: "s0"})
	if rec := ReadUnproductive(e)["42"]; rec != nil {
		t.Fatalf("observe on a fresh issue must not pre-create a record, got %+v", rec)
	}
	if _, err := os.Stat(e.UnproductiveStateFile); !os.IsNotExist(err) {
		t.Fatal("a disabled observe must not write a state file")
	}
	// The advance pins the walk; the observe appends beside it.
	if _, ok := UnproductiveAdvance(e, "42", UnproductivePass{Stamp: "s1", Verdict: "exit 1", Class: AutopsyClassImplementation}); !ok {
		t.Fatal("advance failed")
	}
	rec := ReadUnproductive(e)["42"]
	if rec.NextMaterial != "narrower scope/split" {
		t.Fatalf("first advance pin = %q, want the implementation ladder's first rung", rec.NextMaterial)
	}
	UnproductiveObserve(e, "42", UnproductivePass{
		Stamp: "s2", Verdict: "no pull request", Class: AutopsyClassAmbiguity, Evidence: "the logbook advanced but left no branch",
	})
	rec = ReadUnproductive(e)["42"]
	if rec.Count != 1 {
		t.Fatalf("count after observe = %d, want it unchanged at 1", rec.Count)
	}
	if rec.NextMaterial != "narrower scope/split" {
		t.Fatalf("pin after observe = %q, want it unchanged", rec.NextMaterial)
	}
	if len(rec.Passes) != 2 {
		t.Fatalf("pass history after observe = %d passes, want 2", len(rec.Passes))
	}
	last := rec.Passes[1]
	if last.Class != AutopsyClassAmbiguity || last.Material != "" {
		t.Fatalf("observed pass = %+v, want the ambiguity class and an empty material", last)
	}
}

// The advance carries its rung: pass one tries nothing, later passes
// try what the previous advance pinned, and the pin walks the class's
// ladder — resetting from the top when the class changes.
func TestUnproductiveAdvancePinsMaterialWalk(t *testing.T) { //nolint:dupl
	e := unprodEnv(t)
	_, ok := UnproductiveAdvance(e, "42", UnproductivePass{Stamp: "s1", Class: AutopsyClassImplementation})
	if !ok {
		t.Fatal("first advance failed")
	}
	count, ok := UnproductiveAdvance(e, "42", UnproductivePass{Stamp: "s2", Class: AutopsyClassImplementation})
	if !ok {
		t.Fatal("second advance failed")
	}
	rec := ReadUnproductive(e)["42"]
	if rec.Passes[1].Material != "narrower scope/split" {
		t.Fatalf("second pass declared %q, want the first pin", rec.Passes[1].Material)
	}
	if rec.NextMaterial != "different verification plan" {
		t.Fatalf("pin after pass two = %q, want the second rung", rec.NextMaterial)
	}
	count, _ = UnproductiveAdvance(e, "42", UnproductivePass{Stamp: "s3", Class: AutopsyClassOversize})
	if count != 3 {
		t.Fatalf("third advance count = %d, want 3", count)
	}
	rec = ReadUnproductive(e)["42"]
	if rec.Passes[2].Material != "different verification plan" {
		t.Fatalf("third pass declared %q, want the pin it inherited", rec.Passes[2].Material)
	}
	// The class change restarts the walk from the oversize ladder's top.
	if rec.NextMaterial != "narrower scope/split" {
		t.Fatalf("pin after the class change = %q, want the oversize ladder's top", rec.NextMaterial)
	}
}

func TestAutopsyRenderPrompt(t *testing.T) {
	empty := &Env{}
	if got := AutopsyRenderPrompt(empty, "42"); got != "" {
		t.Fatalf("disabled tracker renders %q, want empty", got)
	}
	e := unprodEnv(t)
	if got := AutopsyRenderPrompt(e, "42"); got != "" {
		t.Fatalf("issue without a record renders %q, want empty", got)
	}
	// A walked ladder: two implementation passes, third pinned to the
	// second rung, threshold one pass away.
	st := UnproductiveState{
		"42": {Count: 2, Passes: []UnproductivePass{
			{Stamp: "s1", Verdict: "exit 1", Class: AutopsyClassImplementation, Evidence: "2 salvaged dirty file(s)",
				Material: "", LogFile: "log1"},
			{Stamp: "s2", Verdict: "timeout", Class: AutopsyClassImplementation,
				Material: "narrower scope/split"},
		}, NextMaterial: "different verification plan"},
	}
	if err := WriteUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got := AutopsyRenderPrompt(e, "42")
	for _, want := range []string{
		"- **Autopsy of your previous passes on this issue**",
		"pass s1: exit 1 — failed as `implementation`: 2 salvaged dirty file(s)",
		"pass s2: timeout — failed as `implementation` — tried `narrower scope/split`",
		"try the ONE material change no previous pass tried: `different verification plan`",
		"This is the final automated pass",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("render lacks %q, got:\n%s", want, got)
		}
	}
	if !strings.HasSuffix(got, "This is the final automated pass: a finish without an open PR parks the issue for a human.") {
		t.Errorf("render must end on the parking warning, got:\n%s", got)
	}
	// An exhausted ladder repeats the human override rung and says so.
	st["42"].NextMaterial = UnproductiveMaterialHuman
	if err := WriteUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	if got = AutopsyRenderPrompt(e, "42"); !strings.Contains(got, "The fix ladder for your last failure class is exhausted") {
		t.Errorf("exhausted render lacks the override line, got:\n%s", got)
	}
	if strings.Contains(got, "try the ONE material change") {
		t.Errorf("exhausted render must not pin a mechanical rung, got:\n%s", got)
	}
	// An observe-only tally carries history but pins nothing.
	st["43"] = &unproductiveRecord{Count: 0, Passes: []UnproductivePass{
		{Stamp: "s9", Verdict: "no pull request", Class: AutopsyClassAmbiguity},
	}}
	if err := WriteUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got = AutopsyRenderPrompt(e, "43")
	if !strings.Contains(got, "pass s9: no pull request — failed as `ambiguity`") {
		t.Errorf("observe-only render lacks its pass, got:\n%s", got)
	}
	if strings.Contains(got, "try the ONE material change") || strings.Contains(got, "final automated pass") {
		t.Errorf("observe-only render pins nothing and parks nothing, got:\n%s", got)
	}
}

func TestUnproductiveAutopsySublineAndNextLine(t *testing.T) {
	if got := unproductiveAutopsySubline(UnproductivePass{Stamp: "s1", Verdict: "exit 1"}); got != "" {
		t.Fatalf("a pass without autopsy fields renders %q, want empty", got)
	}
	got := unproductiveAutopsySubline(UnproductivePass{
		Stamp: "s1", Verdict: "timeout", Class: AutopsyClassSlowVerification,
		Evidence: "timed out in the `verify golden` phase", Material: "different verification plan",
	})
	if got != "  - failed as `slow-verification` — timed out in the `verify golden` phase — tried `different verification plan`" {
		t.Fatalf("subline = %q", got)
	}
	if unproductiveAutopsyNextLine(nil) != "" {
		t.Fatal("nil record renders no next line")
	}
	if unproductiveAutopsyNextLine(&unproductiveRecord{}) != "" {
		t.Fatal("a record with no pin renders no next line")
	}
	got = unproductiveAutopsyNextLine(&unproductiveRecord{NextMaterial: "narrower scope/split"})
	if !strings.Contains(got, "`narrower scope/split`") || !strings.Contains(got, "human override is yours to make") {
		t.Fatalf("next line = %q", got)
	}
}

// The park diagnosis spells each pass's class and the pinned rung, so
// a parked issue reads as a decision, not a tally.
func TestUnproductiveDiagnosisCarriesAutopsy(t *testing.T) {
	e := unprodEnv(t)
	rec := &unproductiveRecord{Count: 2, Passes: []UnproductivePass{
		{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1",
			Class: AutopsyClassProviderStall, Evidence: "no logbook and no work trail"},
		{Stamp: "s2", Verdict: "timeout", LogFile: "log2", Worktree: "wt2",
			Class: AutopsyClassSlowVerification, Evidence: "timed out in the `verify` phase",
			Material: "different verification plan"},
	}, NextMaterial: "narrower scope/split"}
	_, text := unproductiveDiagnosis(e, "42", rec, "- [ ] split A")
	for _, want := range []string{
		"failed as `provider-stall` — no logbook and no work trail",
		"failed as `slow-verification` — timed out in the `verify` phase — tried `different verification plan`",
		"The last pass declared it would try `different verification plan`.",
		"The next attempt is pinned to the one material change not yet tried: `narrower scope/split`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("park diagnosis lacks %q, got:\n%s", want, text)
		}
	}
}

// The gather reads the slot's logbook and phase while folding the
// salvage sweep through; a bare temp dir gathers no checkpoint.
func TestAutopsyGatherReadsSlot(t *testing.T) {
	dir := t.TempDir()
	stamp := "20261222-090000"
	path := LogbookPathFor(dir, "42", stamp)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("phase: verify golden (9/30m)\n\n## Current Progress\n- x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "issue-42-20261222-090000.log")
	e := &Env{UnproductiveStateFile: filepath.Join(t.TempDir(), "s.json"), DefaultBranch: "main"}
	info := AutopsyGather(e, "42", dir, stamp, 124, "", "", logPath, SalvageInfo{}, time.Now().Add(-22*time.Minute-3*time.Second))
	if !info.Logbook {
		t.Fatal("gather missed the written logbook")
	}
	if !info.LogEmpty {
		t.Fatal("gather missed the missing pass log")
	}
	if info.Phase != "verify golden (9/30m)" {
		t.Fatalf("gathered phase = %q", info.Phase)
	}
	if info.Verdict != "timeout" || info.Branch != "" || info.Unpushed != 0 {
		t.Fatalf("gathered core = %+v, want a timeout verdict and no checkpoint", info)
	}
	class, evidence := AutopsyClassify(info)
	if class != AutopsyClassSlowVerification || !strings.Contains(evidence, "after 22m3s") {
		t.Fatalf("a bare-slot timeout classifies as %q (%q), want slow-verification", class, evidence)
	}
	// The salvage fold rides on the gather; a written pass log is not
	// an empty one, and a zero-byte log still counts as empty.
	if err := os.WriteFile(logPath, []byte("transcript tail\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	salvaged := AutopsyGather(e, "42", dir, stamp, 1, "", "", logPath, SalvageInfo{Branch: "wb", Artifact: "issues/42.md", Files: []string{"a.go"}}, time.Now())
	if salvaged.LogEmpty {
		t.Fatal("gather read a non-empty pass log as empty")
	}
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !AutopsyGather(e, "42", dir, stamp, 3, "", "", logPath, SalvageInfo{}, time.Now()).LogEmpty {
		t.Fatal("gather read a zero-byte pass log as non-empty")
	}
	if salvaged.SalvageBranch != "wb" || salvaged.Artifact != "issues/42.md" || len(salvaged.Files) != 1 {
		t.Fatalf("salvage fold = %+v", salvaged)
	}
}

// ---- #1089: infra-death wording ----

// AC1 (#1089): for a pre-container death with breaker state present,
// the {{AUTOPSY}} bullet names the substrate failure and the launcher
// evidence, and the strategy ladder stays out entirely. The exact
// block is pinned — including the worst case where the rung walk had
// already pinned the human override before the substrate died.
func TestAutopsyRenderPromptInfraDeath(t *testing.T) {
	dir := t.TempDir()
	e := &Env{
		UnproductiveStateFile: filepath.Join(dir, "unproductive-state.json"),
		// The AC's "breaker state present": the fixture carries a
		// live breaker state file, closed — the trip resolved
		// before this prompt build.
		BreakerStateFile: filepath.Join(dir, "breaker.json"),
	}
	if err := os.WriteFile(e.BreakerStateFile, []byte(`{"state":"closed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := UnproductiveState{
		"42": {Count: 2, Passes: []UnproductivePass{
			{Stamp: "s1", Verdict: "session error", Class: AutopsyClassInfrastructure,
				Evidence: "session error: context deadline exceeded"},
			{Stamp: "s2", Verdict: "exit 3", Class: AutopsyClassInfrastructure,
				Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript"},
		}, NextMaterial: UnproductiveMaterialHuman},
	}
	if err := WriteUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got := AutopsyRenderPrompt(e, "42")
	want := "- **Autopsy of your previous passes on this issue** — the drain classified them from recorded evidence alone; the last pass died on the substrate before a session could run, so no strategy was tried and none is pinned; fix the substrate failure first:\n" +
		"  - pass s1: session error — a substrate failure as `infrastructure`: session error: context deadline exceeded\n" +
		"  - pass s2: exit 3 — a substrate failure as `infrastructure`: exit 3 with an empty pass log — the launcher died before docker run wrote a transcript\n" +
		"  The last pass was killed by the substrate, not by the work: restore the substrate first, and treat none of the history above as implementation guidance or as a strategy that was tried.\n" +
		"  This is the final automated pass: a finish without an open PR parks the issue for a human."
	if got != want {
		t.Fatalf("infra prompt block diverged from the golden:\ngot:  %s\nwant: %s", got, want)
	}
	// A mixed record keeps the ordinary rendering for the real pass's
	// line and still pins nothing: the record's last pass decides.
	st["43"] = &unproductiveRecord{Count: 2, Passes: []UnproductivePass{
		{Stamp: "s1", Verdict: "timeout", Class: AutopsyClassSlowVerification,
			Evidence: "timed out in the `verify` phase", Material: "different verification plan"},
		{Stamp: "s2", Verdict: "exit 3", Class: AutopsyClassInfrastructure,
			Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript"},
	}, NextMaterial: "infra fix"}
	if err := WriteUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got = AutopsyRenderPrompt(e, "43")
	if !strings.Contains(got, "pass s1: timeout — failed as `slow-verification`: timed out in the `verify` phase — tried `different verification plan`") {
		t.Errorf("mixed record must keep the real pass's ordinary line, got:\n%s", got)
	}
	if !strings.Contains(got, "pass s2: exit 3 — a substrate failure as `infrastructure`") {
		t.Errorf("mixed record must render the infra pass in the substrate shape, got:\n%s", got)
	}
	if strings.Contains(got, "try the ONE material change") || strings.Contains(got, "fix ladder") {
		t.Errorf("mixed record with a final infra pass must pin no rung, got:\n%s", got)
	}
}

// The park comment for an infra-death record: the per-pass sublines
// claim no strategy, and the whole tail — declared-try line, pinned
// next-line, split proposal, legacy `--issue` re-arm — is replaced by
// the infra tail with the positional re-arm.
func TestAutopsyInfraParkComment(t *testing.T) {
	e := unprodEnv(t)
	rec := &unproductiveRecord{Count: 2, Passes: []UnproductivePass{
		{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1",
			Class: AutopsyClassImplementation, Evidence: "2 salvaged dirty file(s)", Material: "narrower scope/split"},
		{Stamp: "s2", Verdict: "exit 3", LogFile: "log2", Worktree: "wt2",
			Class:    AutopsyClassInfrastructure,
			Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript; the launcher's own output is in the log's .diag.sh sidecar"},
	}, NextMaterial: UnproductiveMaterialHuman}
	_, text := unproductiveDiagnosis(e, "42", rec, "- [ ] split A\n- [ ] split B")
	wantTail := "\nThe last pass died on the substrate before a session could run — launcher evidence: exit 3 with an empty pass log — the launcher died before docker run wrote a transcript; the launcher's own output is in the log's .diag.sh sidecar. No strategy was tried, and none is pinned — restore the substrate, then re-arm with `factory resume 42`, which drops the tally and the next pass claims fresh."
	if !strings.HasSuffix(text, wantTail) {
		t.Fatalf("infra park tail diverged from the golden:\n%s", text)
	}
	for _, want := range []string{
		"a substrate failure as `infrastructure` — exit 3 with an empty pass log — the launcher died before docker run wrote a transcript; the launcher's own output is in the log's .diag.sh sidecar — no strategy was tried",
		"failed as `implementation` — 2 salvaged dirty file(s) — tried `narrower scope/split`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("park comment lacks %q, got:\n%s", want, text)
		}
	}
	for _, banned := range []string{
		"If this looks oversized", "scope-split it manually", "Re-arm with", "--issue",
		"The last pass declared", "The next attempt is pinned",
	} {
		if strings.Contains(text, banned) {
			t.Errorf("infra park comment carries %q — the tail must be the infra shape, got:\n%s", banned, text)
		}
	}
}

// AC2: the rendered infra-death blocks carry no invented strategy and
// no strategy-ladder advice — the audit greps the infra wordings, not
// the legacy non-infra block.
func TestAutopsyInfraDeathNoLadderAdvice(t *testing.T) {
	dir := t.TempDir()
	e := &Env{
		UnproductiveStateFile: filepath.Join(dir, "unproductive-state.json"),
		BreakerStateFile:      filepath.Join(dir, "breaker.json"),
	}
	rec := &unproductiveRecord{Count: 2, Passes: []UnproductivePass{
		{Stamp: "s1", Verdict: "session error", Class: AutopsyClassInfrastructure,
			Evidence: "session error: context deadline exceeded", Material: "infra fix"},
		{Stamp: "s2", Verdict: "exit 3", Class: AutopsyClassInfrastructure,
			Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript",
			Material: UnproductiveMaterialHuman},
	}, NextMaterial: UnproductiveMaterialHuman}
	if err := WriteUnproductive(e, UnproductiveState{"42": {Count: 2, Passes: rec.Passes, NextMaterial: rec.NextMaterial}}); err != nil {
		t.Fatal(err)
	}
	blocks := map[string]string{
		"prompt bullet": AutopsyRenderPrompt(e, "42"),
		"park comment":  unproductiveAutopsyInfraSubline(rec.Passes[1]) + "\n" + unproductiveAutopsyInfraNextLine("42", rec),
	}
	for name, block := range blocks {
		for _, banned := range []string{
			"— tried `",
			"try the ONE material change",
			"human override is yours to make",
			"fix ladder",
			"split smaller",
			"different verification plan",
			"If this looks oversized",
			"Re-arm with",
			"--issue",
		} {
			if strings.Contains(block, banned) {
				t.Errorf("%s carries the banned phrase %q:\n%s", name, banned, block)
			}
		}
	}
	// The audit is keyed to the infra wording, not vacuous: the same
	// list hits on a rendered legacy (non-infra) block, whose wording
	// legitimately carries the ladder phrases for real unproductive
	// passes.
	legacy := unproductiveAutopsySubline(UnproductivePass{
		Stamp: "s1", Verdict: "timeout", Class: AutopsyClassSlowVerification,
		Evidence: "timed out in the `verify golden` phase", Material: "different verification plan",
	}) + "\n" + unproductiveAutopsyNextLine(&unproductiveRecord{NextMaterial: UnproductiveMaterialHuman})
	for _, hit := range []string{
		"— tried `", "human override is yours to make", "different verification plan",
	} {
		if !strings.Contains(legacy, hit) {
			t.Errorf("audit sanity: the legacy block was expected to carry %q, got:\n%s", hit, legacy)
		}
	}
}

// AC3: when the infra-death wording mentions resume, the mention is
// positional `factory resume <n>`, and the legacy non-positional
// re-arm outside the infra-death wording stays exactly as it was.
func TestAutopsyInfraResumePositional(t *testing.T) {
	dir := t.TempDir()
	e := &Env{UnproductiveStateFile: filepath.Join(dir, "unproductive-state.json")}
	rec := &unproductiveRecord{Count: 1, Passes: []UnproductivePass{
		{Stamp: "s1", Verdict: "exit 3", Class: AutopsyClassInfrastructure,
			Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript"},
	}}
	_, infra := unproductiveDiagnosis(e, "42", rec, "- [ ] split A")
	if !strings.Contains(infra, "`factory resume 42`") {
		t.Fatalf("infra park comment lacks the positional re-arm:\n%s", infra)
	}
	if strings.Contains(infra, "factory resume --issue") {
		t.Errorf("infra park comment must not carry the legacy non-positional re-arm:\n%s", infra)
	}
	// Negative control: a real unproductive death keeps the legacy
	// re-arm wording untouched (byte-for-byte the pre-existing line).
	noreal := &unproductiveRecord{Count: 1, Passes: []UnproductivePass{
		{Stamp: "s1", Verdict: "exit 1", Class: AutopsyClassImplementation, Evidence: "boom"},
	}}
	_, legacy := unproductiveDiagnosis(e, "42", noreal, "")
	if !strings.Contains(legacy, "Re-arm with `factory resume --issue 42` or by relabeling") {
		t.Errorf("legacy park comment lost the untouched re-arm line:\n%s", legacy)
	}
}

// #1089 (review finding #8): a mixed record whose LAST pass is a real
// unproductive pass routes to the ordinary bullet — and the ordinary
// loop must still shield an OLDER infrastructure pass: it never ran,
// so its pinned rung may not render as "— tried", and the pass renders
// the substrate shape instead. The record's routing (last pass decides)
// is unchanged: the real last pass keeps the ordinary ladder.
func TestAutopsyPromptOlderInfraPassSubstrateShape(t *testing.T) {
	dir := t.TempDir()
	e := &Env{UnproductiveStateFile: filepath.Join(dir, "unproductive-state.json")}
	if err := WriteUnproductive(e, UnproductiveState{
		"42": {Count: 1, Passes: []UnproductivePass{
			{Stamp: "s1", Verdict: "exit 3", Class: AutopsyClassInfrastructure,
				Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript",
				Material: "infra fix"},
			{Stamp: "s2", Verdict: "exit 1", Class: AutopsyClassImplementation,
				Evidence: "2 salvaged dirty file(s)", Material: "narrower scope/split"},
		}, NextMaterial: "smaller blast radius"},
	}); err != nil {
		t.Fatal(err)
	}
	got := AutopsyRenderPrompt(e, "42")
	if !strings.Contains(got, "pass s1: exit 3 — a substrate failure as `infrastructure`: exit 3 with an empty pass log") {
		t.Errorf("older infra pass must render the substrate shape, got:\n%s", got)
	}
	if strings.Contains(got, "— tried `infra fix`") {
		t.Errorf("older infra pass's pinned rung must never render as tried, got:\n%s", got)
	}
	if !strings.Contains(got, "pass s2: exit 1 — failed as `implementation`: 2 salvaged dirty file(s) — tried `narrower scope/split`") {
		t.Errorf("the real last pass keeps its ordinary line, got:\n%s", got)
	}
	if !strings.Contains(got, "This pass, try the ONE material change no previous pass tried: `smaller blast radius`") {
		t.Errorf("last pass non-infra: the ordinary routing still applies, got:\n%s", got)
	}
}
