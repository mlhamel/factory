package queue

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
		info     autopsyInfo
		expected string
		evidence string
	}{
		// #1276: the shipped-PR rung sits at the ladder's top — a
		// pass that opened its pull request is delivered behind any
		// exit, timeout, run error or park.
		{"a shipped PR outranks everything", autopsyInfo{PR: drainPRURL, ParkStop: "paused for the human", RunErr: "boom", Unpushed: 3},
			autopsyClassDelivered, "the pull request is open but unreviewed — review and CI checks are still pending"},
		{"a timed-out pass that opened its PR is delivered", autopsyInfo{PR: drainPRURL, Verdict: "timeout", Phase: "verify golden", Unpushed: 1},
			autopsyClassDelivered, "the pull request is open but unreviewed"},
		{"a plain non-zero exit behind a PR is delivered too", autopsyInfo{PR: drainPRURL, Verdict: "exit 1"},
			autopsyClassDelivered, "the pull request is open but unreviewed"},
		{"a deliberate park outranks the work-trail rungs", autopsyInfo{ParkStop: "the chosen fix is to pin the retry budget"},
			autopsyClassNeedsHumanStop, "the chosen fix is to pin the retry budget"},
		{"a park outranks even a run error", autopsyInfo{ParkStop: "paused for the human", RunErr: "boom"},
			autopsyClassNeedsHumanStop, "paused for the human"},
		{"run error outranks the work-trail rungs", autopsyInfo{RunErr: "boom", Unpushed: 3, Logbook: true},
			autopsyClassInfrastructure, "session error: boom"},
		{"run error evidence is clamped", autopsyInfo{RunErr: strings.Repeat("x", 300)},
			autopsyClassInfrastructure, "session error: " + strings.Repeat("x", 200) + "..."},
		{"an exit-3 launcher death with no transcript is infrastructure", autopsyInfo{Verdict: "exit 3", LogEmpty: true},
			autopsyClassInfrastructure, "exit 3 with an empty pass log"},
		{"an exit-3 end with a transcript keeps the trail's own class", autopsyInfo{Verdict: "exit 3", Logbook: true, Phase: "implement (1/30m)"},
			autopsyClassAmbiguity, "the logbook advanced but left no branch"},
		{"a cancelled-input death classifies with the tool named",
			autopsyInfo{TranscriptErr: "unknown: Cancelled a request for input this run cannot answer: bash"},
			autopsyClassToolUnavailable, "cancelled a request for input this run cannot answer (tool `bash`)"},
		{"a cancelled-input death without a tool still quotes the error",
			autopsyInfo{TranscriptErr: "unknown: Cancelled a request for input this run cannot answer"},
			autopsyClassToolUnavailable, "cannot answer: unknown: Cancelled a request for input this run cannot answer"},
		{"a cancelled-input death matches case-insensitively",
			autopsyInfo{TranscriptErr: "unknown: Cancelled A Request For Input This Run Cannot Answer: Bash"},
			autopsyClassToolUnavailable, "(tool `Bash`)"},
		{"a cancelled-input death outranks its own empty trail",
			autopsyInfo{TranscriptErr: "unknown: Cancelled a request for input this run cannot answer: WebFetch"},
			autopsyClassToolUnavailable, "(tool `WebFetch`)"},
		{"a cancelled-input death with a logbook is not ambiguity",
			autopsyInfo{TranscriptErr: "unknown: Cancelled a request for input this run cannot answer: Read", Logbook: true, Phase: "implement (1/30m)"},
			autopsyClassToolUnavailable, "(tool `Read`)"},
		{"an unrelated transcript error leaves the ladder untouched", autopsyInfo{TranscriptErr: "something else went wrong"},
			autopsyClassProviderStall, "no logbook and no work trail"},
		{"an empty log gathers no transcript signal", autopsyInfo{LogEmpty: true},
			autopsyClassProviderStall, "no logbook and no work trail"},
		{"empty pass is a stall", autopsyInfo{},
			autopsyClassProviderStall, "no logbook and no work trail"},
		{"unpushed un-salvaged work is a lost checkpoint",
			autopsyInfo{Unpushed: 2, Branch: "queue/wip/issue-42-s1"},
			autopsyClassMissingCheckpoint, "2 unpushed commit(s) on `queue/wip/issue-42-s1`"},
		{"unpushed on the base branch names the base",
			autopsyInfo{Unpushed: 1},
			autopsyClassMissingCheckpoint, "1 unpushed commit(s) on the base branch"},
		{"salvage keeps a lost checkpoint from claiming saturated dirty files",
			autopsyInfo{Unpushed: 1, SalvageBranch: "queue/wip/issue-42-s1-salvaged"},
			autopsyClassImplementation, "salvaged WIP branch"},
		{"saturated dirty files are oversize", autopsyInfo{Files: []string{"a", "b", "c", "d", "e"}},
			autopsyClassOversize, "at least 5 dirty files"},
		{"oversize outranks a verify-phase timeout", autopsyInfo{Verdict: "timeout", Phase: "verify golden", Files: []string{"a", "b", "c", "d", "e"}},
			autopsyClassOversize, "at least 5 dirty files"},
		{"a verify-phase timeout is slow verification", autopsyInfo{Verdict: "timeout", Phase: "verify golden", Files: []string{"a.go"}, Duration: 22 * time.Minute},
			autopsyClassSlowVerification, "timed out in the `verify golden` phase after 22m0s"},
		{"unsaved checkpoint outranks a verify-phase timeout", autopsyInfo{Verdict: "timeout", Phase: "verify golden", Unpushed: 4},
			autopsyClassMissingCheckpoint, "4 unpushed commit(s)"},
		{"a pushed checkpoint with unpushed commits shipped nothing", autopsyInfo{Unpushed: 1, Pushed: true, Branch: "feat/x"},
			autopsyClassImplementation, "1 unpushed commit(s); a pushed checkpoint; session branch `feat/x`"},
		{"one saved dirty file is implementation", autopsyInfo{Files: []string{"cmd/x.go"}},
			autopsyClassImplementation, "1 salvaged dirty file(s)"},
		{"a logbook with no output is a premise that never materialized", autopsyInfo{Logbook: true, Phase: "implement (3/30m)"},
			autopsyClassAmbiguity, "the logbook advanced but left no branch, artifact or dirty files"},
		// classify's unknown is the residual for a trail that names
		// something (here: a session branch) without any of the
		// shapes the named classes cover.
		{"a branch with nothing on or around it says so", autopsyInfo{Branch: "queue/wip/issue-42-s1"},
			autopsyClassUnknown, "no recognizable failure signal — no logbook"},
	} {
		class, evidence := autopsyClassify(tc.info)
		if class != tc.expected {
			t.Errorf("%s: class = %q, want %q", tc.name, class, tc.expected)
		}
		if tc.evidence != "" && !strings.Contains(evidence, tc.evidence) {
			t.Errorf("%s: evidence %q lacks %q", tc.name, evidence, tc.evidence)
		}
	}
}

func TestAutopsyClamp(t *testing.T) {
	if got := autopsyClamp("  short  "); got != "short" {
		t.Fatalf("clamp of a short phrase = %q, want trimmed", got)
	}
	long := strings.Repeat("y", 220)
	got := autopsyClamp(long)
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
		{autopsyClassImplementation, "", "narrower scope/split"},
		{autopsyClassImplementation, "narrower scope/split", "different verification plan"},
		{autopsyClassImplementation, "different verification plan", autospHuman()},
		{autopsyClassImplementation, autospHuman(), autospHuman()},
		{autopsyClassToolUnavailable, "", "infra fix"},
		{autopsyClassToolUnavailable, "infra fix", autospHuman()},
		{autopsyClassToolUnavailable, autospHuman(), autospHuman()},
		{autopsyClassOversize, "different verification plan", "narrower scope/split"},
		{autopsyClassUnknown, "narrower scope/split", "different verification plan"},
		{autopsyClassNeedsHumanStop, "", "the human's chosen fix lands"},
		{autopsyClassNeedsHumanStop, "the human's chosen fix lands", autospHuman()},
		{"hand-edited state file", "narrower scope/split", autospHuman()},
	} {
		if got := autopsyPickMaterial(tc.class, tc.last); got != tc.next {
			t.Errorf("pick(%s, %q) = %q, want %q", tc.class, tc.last, got, tc.next)
		}
	}
}

func autospHuman() string { return unproductiveMaterialHuman }

// An observed pass records its autopsy but must not move the tally:
// the count and the pinned material stand exactly as the advance left
// them, so a no-requeue path neither shortcuts the park nor skips a
// ladder rung (#1021 boundary).
func TestAutopsyObserveDoesNotAdvance(t *testing.T) {
	e := unprodEnv(t)
	// A disabled tracker stays inert.
	unproductiveObserve(nil, "42", unproductivePass{Stamp: "s0"})
	if rec := readUnproductive(e)["42"]; rec != nil {
		t.Fatalf("observe on a fresh issue must not pre-create a record, got %+v", rec)
	}
	if _, err := os.Stat(e.UnproductiveStateFile); !os.IsNotExist(err) {
		t.Fatal("a disabled observe must not write a state file")
	}
	// The advance pins the walk; the observe appends beside it.
	if _, ok := unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1", Verdict: "exit 1", Class: autopsyClassImplementation}); !ok {
		t.Fatal("advance failed")
	}
	rec := readUnproductive(e)["42"]
	if rec.NextMaterial != "narrower scope/split" {
		t.Fatalf("first advance pin = %q, want the implementation ladder's first rung", rec.NextMaterial)
	}
	unproductiveObserve(e, "42", unproductivePass{
		Stamp: "s2", Verdict: "no pull request", Class: autopsyClassAmbiguity, Evidence: "the logbook advanced but left no branch",
	})
	rec = readUnproductive(e)["42"]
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
	if last.Class != autopsyClassAmbiguity || last.Material != "" {
		t.Fatalf("observed pass = %+v, want the ambiguity class and an empty material", last)
	}
}

// The advance carries its rung: pass one tries nothing, later passes
// try what the previous advance pinned, and the pin walks the class's
// ladder — resetting from the top when the class changes.
func TestUnproductiveAdvancePinsMaterialWalk(t *testing.T) { //nolint:dupl
	e := unprodEnv(t)
	_, ok := unproductiveAdvance(e, "42", unproductivePass{Stamp: "s1", Class: autopsyClassImplementation})
	if !ok {
		t.Fatal("first advance failed")
	}
	count, ok := unproductiveAdvance(e, "42", unproductivePass{Stamp: "s2", Class: autopsyClassImplementation})
	if !ok {
		t.Fatal("second advance failed")
	}
	rec := readUnproductive(e)["42"]
	if rec.Passes[1].Material != "narrower scope/split" {
		t.Fatalf("second pass declared %q, want the first pin", rec.Passes[1].Material)
	}
	if rec.NextMaterial != "different verification plan" {
		t.Fatalf("pin after pass two = %q, want the second rung", rec.NextMaterial)
	}
	count, _ = unproductiveAdvance(e, "42", unproductivePass{Stamp: "s3", Class: autopsyClassOversize})
	if count != 3 {
		t.Fatalf("third advance count = %d, want 3", count)
	}
	rec = readUnproductive(e)["42"]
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
	if got := autopsyRenderPrompt(empty, "42"); got != "" {
		t.Fatalf("disabled tracker renders %q, want empty", got)
	}
	e := unprodEnv(t)
	if got := autopsyRenderPrompt(e, "42"); got != "" {
		t.Fatalf("issue without a record renders %q, want empty", got)
	}
	// A walked ladder: two implementation passes, third pinned to the
	// second rung, threshold one pass away.
	st := unproductiveState{
		"42": {Count: 2, Passes: []unproductivePass{
			{Stamp: "s1", Verdict: "exit 1", Class: autopsyClassImplementation, Evidence: "2 salvaged dirty file(s)",
				Material: "", LogFile: "log1"},
			{Stamp: "s2", Verdict: "timeout", Class: autopsyClassImplementation,
				Material: "narrower scope/split"},
		}, NextMaterial: "different verification plan"},
	}
	if err := writeUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got := autopsyRenderPrompt(e, "42")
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
	st["42"].NextMaterial = unproductiveMaterialHuman
	if err := writeUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	if got = autopsyRenderPrompt(e, "42"); !strings.Contains(got, "The fix ladder for your last failure class is exhausted") {
		t.Errorf("exhausted render lacks the override line, got:\n%s", got)
	}
	if strings.Contains(got, "try the ONE material change") {
		t.Errorf("exhausted render must not pin a mechanical rung, got:\n%s", got)
	}
	// An observe-only tally carries history but pins nothing.
	st["43"] = &unproductiveRecord{Count: 0, Passes: []unproductivePass{
		{Stamp: "s9", Verdict: "no pull request", Class: autopsyClassAmbiguity},
	}}
	if err := writeUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got = autopsyRenderPrompt(e, "43")
	if !strings.Contains(got, "pass s9: no pull request — failed as `ambiguity`") {
		t.Errorf("observe-only render lacks its pass, got:\n%s", got)
	}
	if strings.Contains(got, "try the ONE material change") || strings.Contains(got, "final automated pass") {
		t.Errorf("observe-only render pins nothing and parks nothing, got:\n%s", got)
	}
}

// The prompt carries the autopsy only when the issue's record exists —
// the golden covers the recordless shape; this seeds one and checks
// the bullet lands and the placeholder never leaks.
func TestAutopsyPromptInjection(t *testing.T) {
	e := unprodEnv(t)
	if err := writeUnproductive(e, unproductiveState{
		"42": {Count: 1, Passes: []unproductivePass{
			{Stamp: "s1", Verdict: "exit 1", Class: autopsyClassOversize, Evidence: "at least 5 dirty files sat uncommitted at the pass's end"},
		}, NextMaterial: "narrower scope/split"},
	}); err != nil {
		t.Fatal(err)
	}
	got := buildPrompt(e, "github.com/mlhamel/factory", "42", "body", "20261222-090000")
	for _, want := range []string{
		"- **Autopsy of your previous passes on this issue**",
		"pass s1: exit 1 — failed as `oversize`",
		"try the ONE material change no previous pass tried: `narrower scope/split`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Contains(got, "{{AUTOPSY}}") {
		t.Error("the placeholder leaked into the rendered prompt")
	}
	// A recordless issue keeps exactly the golden's blank-line shape.
	bare := buildPrompt(&Env{Labels: defaultLabels}, "github.com/mlhamel/factory", "42", "body", "20261222-090000")
	if strings.Contains(bare, "- **Autopsy of your previous passes") {
		t.Error("a recordless issue must not render the autopsy bullet")
	}
}

func TestUnproductiveAutopsySublineAndNextLine(t *testing.T) {
	if got := unproductiveAutopsySubline(unproductivePass{Stamp: "s1", Verdict: "exit 1"}); got != "" {
		t.Fatalf("a pass without autopsy fields renders %q, want empty", got)
	}
	got := unproductiveAutopsySubline(unproductivePass{
		Stamp: "s1", Verdict: "timeout", Class: autopsyClassSlowVerification,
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
	rec := &unproductiveRecord{Count: 2, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1",
			Class: autopsyClassProviderStall, Evidence: "no logbook and no work trail"},
		{Stamp: "s2", Verdict: "timeout", LogFile: "log2", Worktree: "wt2",
			Class: autopsyClassSlowVerification, Evidence: "timed out in the `verify` phase",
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
	path := logbookPathFor(dir, "42", stamp)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("phase: verify golden (9/30m)\n\n## Current Progress\n- x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "issue-42-20261222-090000.log")
	e := &Env{UnproductiveStateFile: filepath.Join(t.TempDir(), "s.json"), DefaultBranch: "main"}
	info := autopsyGather(e, "42", dir, stamp, 124, "", "", logPath, salvageInfo{}, time.Now().Add(-22*time.Minute-3*time.Second))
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
	class, evidence := autopsyClassify(info)
	if class != autopsyClassSlowVerification || !strings.Contains(evidence, "after 22m3s") {
		t.Fatalf("a bare-slot timeout classifies as %q (%q), want slow-verification", class, evidence)
	}
	// The salvage fold rides on the gather; a written pass log is not
	// an empty one, and a zero-byte log still counts as empty.
	if err := os.WriteFile(logPath, []byte("transcript tail\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	salvaged := autopsyGather(e, "42", dir, stamp, 1, "", "", logPath, salvageInfo{Branch: "wb", Artifact: "issues/42.md", Files: []string{"a.go"}}, time.Now())
	if salvaged.LogEmpty {
		t.Fatal("gather read a non-empty pass log as empty")
	}
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !autopsyGather(e, "42", dir, stamp, 3, "", "", logPath, salvageInfo{}, time.Now()).LogEmpty {
		t.Fatal("gather read a zero-byte pass log as non-empty")
	}
	if salvaged.SalvageBranch != "wb" || salvaged.Artifact != "issues/42.md" || len(salvaged.Files) != 1 {
		t.Fatalf("salvage fold = %+v", salvaged)
	}
}

func TestAutopsyGatherCancelledInput(t *testing.T) {
	dir := t.TempDir()
	stamp := "20261231-090000"
	logPath := filepath.Join(dir, "issue-42-"+stamp+".log")
	e := &Env{UnproductiveStateFile: filepath.Join(t.TempDir(), "s.json"), DefaultBranch: "main"}
	if err := os.WriteFile(logPath, []byte(`{"type":"error","error":{"type":"unknown","message":"Cancelled a request for input this run cannot answer: bash"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info := autopsyGather(e, "42", dir, stamp, 1, "", "", logPath, salvageInfo{}, time.Now())
	if info.Verdict != "exit 1" {
		t.Fatalf("gathered verdict = %q, want exit 1", info.Verdict)
	}
	class, evidence := autopsyClassify(info)
	if class != autopsyClassToolUnavailable || !strings.Contains(evidence, "(tool `bash`)") {
		t.Fatalf("a cancelled-input death classified as %q (%q), want tool-unavailable naming the tool", class, evidence)
	}
	if err := os.WriteFile(logPath, []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"working on it"}]}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	class, evidence = autopsyClassify(autopsyGather(e, "42", dir, stamp, 1, "", "", logPath, salvageInfo{}, time.Now()))
	if class != autopsyClassProviderStall {
		t.Fatalf("an unrelated transcript classified as %q (%q), want provider-stall", class, evidence)
	}
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if class, _ := autopsyClassify(autopsyGather(e, "42", dir, stamp, 1, "", "", logPath, salvageInfo{}, time.Now())); class != autopsyClassProviderStall {
		t.Fatalf("an empty pass log classified as %q, want provider-stall", class)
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
	st := unproductiveState{
		"42": {Count: 2, Passes: []unproductivePass{
			{Stamp: "s1", Verdict: "session error", Class: autopsyClassInfrastructure,
				Evidence: "session error: context deadline exceeded"},
			{Stamp: "s2", Verdict: "exit 3", Class: autopsyClassInfrastructure,
				Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript"},
		}, NextMaterial: unproductiveMaterialHuman},
	}
	if err := writeUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got := autopsyRenderPrompt(e, "42")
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
	st["43"] = &unproductiveRecord{Count: 2, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "timeout", Class: autopsyClassSlowVerification,
			Evidence: "timed out in the `verify` phase", Material: "different verification plan"},
		{Stamp: "s2", Verdict: "exit 3", Class: autopsyClassInfrastructure,
			Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript"},
	}, NextMaterial: "infra fix"}
	if err := writeUnproductive(e, st); err != nil {
		t.Fatal(err)
	}
	got = autopsyRenderPrompt(e, "43")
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
	rec := &unproductiveRecord{Count: 2, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 1", LogFile: "log1", Worktree: "wt1",
			Class: autopsyClassImplementation, Evidence: "2 salvaged dirty file(s)", Material: "narrower scope/split"},
		{Stamp: "s2", Verdict: "exit 3", LogFile: "log2", Worktree: "wt2",
			Class:    autopsyClassInfrastructure,
			Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript; the launcher's own output is in the log's .diag.sh sidecar"},
	}, NextMaterial: unproductiveMaterialHuman}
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
	rec := &unproductiveRecord{Count: 2, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "session error", Class: autopsyClassInfrastructure,
			Evidence: "session error: context deadline exceeded", Material: "infra fix"},
		{Stamp: "s2", Verdict: "exit 3", Class: autopsyClassInfrastructure,
			Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript",
			Material: unproductiveMaterialHuman},
	}, NextMaterial: unproductiveMaterialHuman}
	if err := writeUnproductive(e, unproductiveState{"42": {Count: 2, Passes: rec.Passes, NextMaterial: rec.NextMaterial}}); err != nil {
		t.Fatal(err)
	}
	blocks := map[string]string{
		"prompt bullet": autopsyRenderPrompt(e, "42"),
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
	legacy := unproductiveAutopsySubline(unproductivePass{
		Stamp: "s1", Verdict: "timeout", Class: autopsyClassSlowVerification,
		Evidence: "timed out in the `verify golden` phase", Material: "different verification plan",
	}) + "\n" + unproductiveAutopsyNextLine(&unproductiveRecord{NextMaterial: unproductiveMaterialHuman})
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
	rec := &unproductiveRecord{Count: 1, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 3", Class: autopsyClassInfrastructure,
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
	noreal := &unproductiveRecord{Count: 1, Passes: []unproductivePass{
		{Stamp: "s1", Verdict: "exit 1", Class: autopsyClassImplementation, Evidence: "boom"},
	}}
	_, legacy := unproductiveDiagnosis(e, "42", noreal, "")
	if !strings.Contains(legacy, "Re-arm with `factory resume --issue 42` or by relabeling") {
		t.Errorf("legacy park comment lost the untouched re-arm line:\n%s", legacy)
	}
}

// AC4: the pass-summary rendering (the diagnostic bundle a session log
// missing or empty leaves behind) is pinned for an infra pass — the
// classification line names the substrate class and the launcher
// evidence, and the launcher sidecar rides along.
func TestAutopsyInfraDiagBundle(t *testing.T) {
	dir := t.TempDir()
	e := &Env{Provider: "ollama", Model: "glm-5.3-flash", Sandbox: "docker"}
	logFile := filepath.Join(dir, "issue-42-20261224-090000.log")
	sidecar := "docker: Cannot connect to the Docker daemon"
	if err := os.WriteFile(logFile+".diag.sh", []byte(sidecar+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bundle.md")
	diag := passDiag{Exit: "exit 3", Class: autopsyClassInfrastructure,
		Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript"}
	if err := writeSessionDiag(path, "42", "session error", "20261224-090000", logFile, e, diag); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Agent session diagnostic 20261224-090000 (session error)\n\n" +
		"- issue: #42\n- outcome: session error — this attachment holds the pass diagnostics because the session log carried no output\n" +
		"- stamp: 20261224-090000\n- runner: provider ollama, model glm-5.3-flash, sandbox docker\n" +
		"- session log: " + logFile + " — missing (the runner never created it)\n" +
		"- launcher outcome: exit 3\n" +
		"- classification: infrastructure — exit 3 with an empty pass log — the launcher died before docker run wrote a transcript\n" +
		"\n## launcher output (session-run.sh stdout/stderr)\n\n```\n" + sidecar + "\n```\n"
	if string(data) != want {
		t.Fatalf("session diag bundle diverged from the golden:\ngot:  %s\nwant: %s", data, want)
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
	if err := writeUnproductive(e, unproductiveState{
		"42": {Count: 1, Passes: []unproductivePass{
			{Stamp: "s1", Verdict: "exit 3", Class: autopsyClassInfrastructure,
				Evidence: "exit 3 with an empty pass log — the launcher died before docker run wrote a transcript",
				Material: "infra fix"},
			{Stamp: "s2", Verdict: "exit 1", Class: autopsyClassImplementation,
				Evidence: "2 salvaged dirty file(s)", Material: "narrower scope/split"},
		}, NextMaterial: "smaller blast radius"},
	}); err != nil {
		t.Fatal(err)
	}
	got := autopsyRenderPrompt(e, "42")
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
