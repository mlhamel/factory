package queue

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/prompt.golden from current buildPrompt output")

func TestBuildPromptGolden(t *testing.T) {
	bodyRaw, err := os.ReadFile("testdata/prompt-body.txt")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimRight(string(bodyRaw), "\n")
	got := buildPrompt(&Env{Labels: defaultLabels}, "github.com/mlhamel/factory", "42", body)
	if *updateGolden {
		if err := os.WriteFile("testdata/prompt.golden", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Log("updated testdata/prompt.golden from current buildPrompt output")
		return
	}
	golden, err := os.ReadFile("testdata/prompt.golden")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(golden) {
		i := 0
		for i < len(got) && i < len(golden) && got[i] == golden[i] {
			i++
		}
		start := i - 40
		if start < 0 {
			start = 0
		}
		endGot := i + 40
		if endGot > len(got) {
			endGot = len(got)
		}
		endGolden := i + 40
		if endGolden > len(golden) {
			endGolden = len(golden)
		}
		t.Fatalf("prompt mismatch at byte %d (%d vs %d bytes total)\nGOT:    %q\nGOLDEN: %q", i, len(got), len(golden), got[start:endGot], golden[start:endGolden])
	}
}

func TestBuildPromptReflection(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body")

	discovery := strings.Index(got, "A discovery issue follows")
	reflect := strings.Index(got, "run a short self-reflection pass on this session")
	neverMerge := strings.Index(got, "Never merge")
	if discovery < 0 || reflect < 0 || neverMerge < 0 || !(discovery < reflect && reflect < neverMerge) {
		t.Fatalf("reflection block must sit between the discovery rules and the never-merge rule (discovery %d, reflection %d, never merge %d)", discovery, reflect, neverMerge)
	}

	want := []string{
		// Two lists, capped, nothing invented: a quiet session says so in one line.
		"two lists, each at most 3 bullets",
		"a session with nothing to report writes one line saying so",
		"Vague \"could be improved\" thoughts are not friction",
		// Friction names a concrete place and cost.
		"which file, tool, doc, or step",
		// Discovery vs reflection: distinct, never double-filed.
		"Discovery (above) stays the rule for real bugs and broken invariants found during the work",
		"file it once — as a discovery issue — and do not list it as friction too",
		// Actionable friction becomes a triage-labeled agent-task issue with a concrete invocation.
		"gh-app-token gh issue create --repo acme/widgets --label zz-triage",
		"using the agent-task template like a discovery issue",
		"the observed friction, the concrete cost, and the concrete improvement",
		// Per-session filing cap: 1 discovery + 1 friction, overflow rides the digest.
		"at most one discovery issue and at most one friction issue",
		"is recorded on the passed-on list",
		"marked with its kind (discovery or friction, never re-branded)",
		"where the weekly triage digest will rank it",
		"Search the open issues first and link an existing issue from the summary instead of creating a duplicate",
		"carry only zz-triage and are never labeled agent-ready",
		// Reflection never blocks the label swap.
		"never delays removing q-working and adding q-done",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}

	// The ONE summary comment gains the reflection section and waits for the issues to exist.
	if !strings.Contains(got, "a reflection section — the went-well and friction lists from the self-reflection pass, with links to the friction issues you filed") {
		t.Errorf("summary comment rule lacks the reflection section")
	}
	if !strings.Contains(got, "Post the ONE summary comment only after the reflection and PO-review issues exist, so the links resolve") {
		t.Errorf("summary comment rule must be posted after the reflection and PO-review issues exist")
	}
}

func TestBuildPromptDedupAndCap(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body")

	bar := strings.Index(got, "The bar for a discovery issue")
	antiSpam := strings.Index(got, "Anti-spam:")
	dedup := strings.Index(got, "Dedup step — hard, mechanical")
	discovery := strings.Index(got, "A discovery issue follows")
	friction := strings.Index(got, "Each actionable friction item becomes a new issue")
	capIdx := strings.Index(got, "Per-session filing cap")
	passedOn := strings.Index(got, "Keep a passed-on list while you work")
	if bar < 0 || antiSpam < 0 || dedup < 0 || discovery < 0 || friction < 0 || capIdx < 0 || passedOn < 0 {
		t.Fatalf("dedup/cap anchors missing (bar %d, anti-spam %d, dedup %d, discovery %d, friction %d, capIdx %d, passed-on %d)", bar, antiSpam, dedup, discovery, friction, capIdx, passedOn)
	}
	// The dedup step is the last rule of the discovery section, before the
	// discovery-issue template; the cap sits inside the reflection wrap-up,
	// before the passed-on list it defers to.
	if !(bar < antiSpam && antiSpam < dedup && dedup < discovery && friction < capIdx && capIdx < passedOn) {
		t.Fatalf("dedup step must close the discovery section and the cap must sit between the friction rule and the passed-on list (bar %d, anti-spam %d, dedup %d, discovery %d, friction %d, capIdx %d, passed-on %d)", bar, antiSpam, dedup, discovery, friction, capIdx, passedOn)
	}

	want := []string{
		// The pre-create search is a hard step: no search run, no issue filed.
		"no search run, no issue filed",
		"Before every gh issue create this session runs (discovery, friction, PO review, a split's sub-issues)",
		// The search command, with near-miss keywords and a bounded page.
		"gh-app-token gh issue list --repo acme/widgets --state open -S \"<keywords>\" -L 20",
		// The filed issue carries the search record: query + near-misses.
		"in the issue you file paste the query you ran plus the near-misses you considered and rejected",
		"the search record lives in the filed issue itself",
		"where the weekly triage digest will rank these",
		"records its query with \"no near-misses\"",
		"the search happens before the create or there is no create",
		// The cap, verbatim: 1 discovery + 1 friction per drainer session.
		"a drainer session may file at most one discovery issue and at most one friction issue",
		// Overflow rides the passed-on list / summary comment, not more issues.
		"everything past the cap is recorded on the passed-on list",
		"marked with its kind (discovery or friction, never re-branded)",
		"rides in the summary comment on issue #7",
		"not as more issues",
		// The cap does not leak back through the PO review lens.
		"The PO review does not re-triage capped items: it is not a second route to filing them",
		"capped overflow from the filing cap above is the one addition",
		"the PO review skips them by design",
		"capped discovery/friction overflow (see the filing cap) is recorded with its kind and is never re-filed through the PO review",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	// The old passed-on-list definition flatly excluded discovery/reflection
	// items and double-counted with the cap; the reconciliation replaced it.
	if !strings.Contains(got, "its entries are neither discovery nor reflection items — capped overflow") {
		t.Errorf("prompt missing the reconciled passed-on-list definition")
	}
	for _, stale := range []string{"it is neither a discovery nor a reflection item.", "at most 3 reflection issues"} {
		if strings.Contains(got, stale) {
			t.Errorf("prompt still carries stale wording %q", stale)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptPOReview(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body")

	discovery := strings.Index(got, "A discovery issue follows")
	reflect := strings.Index(got, "run a short self-reflection pass on this session")
	po := strings.Index(got, "PO review (final wrap-up step, next to the reflection)")
	neverMerge := strings.Index(got, "Never merge")
	if discovery < 0 || reflect < 0 || po < 0 || neverMerge < 0 || !(discovery < reflect && reflect < po && po < neverMerge) {
		t.Fatalf("PO review must sit after discovery and reflection, before never-merge (discovery %d, reflection %d, PO %d, never merge %d)", discovery, reflect, po, neverMerge)
	}

	want := []string{
		// The running list: issue out-of-scope items + adjacent ideas, one-line why.
		"Keep a passed-on list while you work",
		"Every feature the issue puts out of scope and every adjacent idea you notice but set aside",
		"out of scope / too big / needs a human decision / conflicts with the goal",
		// Judged against the repo's own goal: explicit goal statement
		// first, README + AGENTS.md inference as fallback, never hardcoded.
		"Read the repo's explicit goal statement first",
		"a ## Goal section (one or two sentences) in its AGENTS.md",
		"a one-line Goal: near the top of its README.md",
		"fall back to inferring the goal from that repo's README + AGENTS.md",
		"factory's goal for factory, the game's goal for second-velocity",
		"never a hardcoded factory goal",
		"no central goal list: the goal stays owned by the repo",
		// Makes sense: triage-labeled agent-task issue, PO-review origin, goal-fit line, dedup, cap.
		"file a new issue in the same repo from the agent-task template",
		"WITH zz-triage and no other label",
		"marked as coming from the PO review of #7",
		"one line: what it is + why it fits the goal",
		"Search the open issues first and link an existing issue from the summary comment instead of filing a duplicate",
		"at most 3 PO-review issues per task",
		// Doesn't make sense: dropped, reason kept in the summary.
		"Doesn't make sense",
		"record its one-line reason in the summary comment's PO section",
		"so the reasoning is kept, not silently lost",
		// Goal-fit note on the PR, in the summary comment, advisory only.
		"one- or two-line goal-fit note about the pull request in the summary comment",
		"does this change serve the project's goal, or did the task drift",
		"Advisory only",
		// Three wrap-up lenses, filed once, never double-filed.
		"discovery = bugs found *during* the work, reflection = friction *about* the work, PO review = features passed on during the work",
		"an item is filed once and never double-filed",
		// Never blocks the PR or the label swap.
		"never blocks the q-working → q-done swap or the PR",
		// The summary carries the PO section too.
		"a PO section — the dropped ideas with their one-line reasons, links to the PO-review issues you filed, and the goal-fit note on the pull request",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptSplitFirst(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body")

	splitCheck := strings.Index(got, "Split check first")
	branch := strings.Index(got, "dated topic branch")
	planning := strings.Index(got, "Load the planning skill")
	whenSplitting := strings.Index(got, "When splitting")
	parentEnd := strings.Index(got, "Parent end state after a split")
	if splitCheck < 0 || branch < 0 || planning < 0 || whenSplitting < 0 || parentEnd < 0 {
		t.Fatalf("split rules missing (split check %d, branch %d, planning %d, when splitting %d, parent end %d)", splitCheck, branch, planning, whenSplitting, parentEnd)
	}
	// The split check runs first, at pickup, before any branch or planning.
	if !(splitCheck < branch && splitCheck < planning && splitCheck < whenSplitting && whenSplitting < parentEnd) {
		t.Fatalf("split check must come first (split check %d, branch %d, planning %d, when splitting %d, parent end %d)", splitCheck, branch, planning, whenSplitting, parentEnd)
	}

	want := []string{
		// Judge small-enough-to-do-directly vs split-first; criteria documented.
		"judge whether this issue is small enough to do directly in this session or should be split first",
		"not multi-part",
		"touches one module",
		"few independently verifiable acceptance criteria",
		"short build/test",
		"the issue is multi-part",
		"it touches several crates/modules",
		"it has several acceptance criteria that are independently verifiable",
		"verification needs a long build/test cycle",
		"When unsure, prefer splitting",
		"State your verdict first, in one line: SPLIT FIRST or DO DIRECTLY, naming which criteria decided it",
		// Coordination with #169 and #261; no double-filing.
		"sequential-queue counterpart of #169's partition-into-independent-chunks thinking",
		"distinct from #261 PO review",
		"splitting never double-files with either",
		// Splitting procedure.
		"split first and do no other work this session",
		"no pull request on the parent",
		// Sub-issues from the agent-task template, in the same repo.
		"agent-task template",
		".github/ISSUE_TEMPLATE/agent-task.md",
		"Context, Task, Acceptance criteria, Constraints, Out of scope",
		"gh-app-token gh issue create --repo acme/widgets --label zz-triage",
		// No duplicates.
		"check existing open issues first",
		// Small + independently testable + own acceptance criteria + subset-test rule.
		"Each sub-issue is small and independently testable",
		"its own acceptance criteria that can be checked on its own",
		"merged alone it keeps everything green",
		"include the subset-test rule",
		"targeted subset green locally; full suite green in CI",
		// Dependencies: blocked by #N, triage ordering, no drainer awareness in V1.
		"record them in the sub-issue body as blocked by #N",
		"create blockers first",
		"No drainer dependency awareness in V1",
		"triage orders sub-issues (blockers first)",
		"Triage can order because sub-issues are filed in dependency order and say blocked by #N",
		// Triage label only; triage orders and labels agent-ready.
		"File with the triage label only",
		"never agent-ready",
		"triage orders the sub-issues and labels them agent-ready",
		// Linked from the parent: checklist in body or comment.
		"Link from the parent",
		"a checklist in the parent body or a comment listing every sub-issue",
		// Parent end state after a split.
		"close the parent with a comment listing the sub-issues",
		"its purpose is fulfilled by the split; the children are the trackable work",
		"Remove q-working",
		"do NOT apply q-done",
		"no pull request is opened on the parent for a split",
		"do not check off parent acceptance-criteria boxes in the splitting session",
		// V1 prompt-level, no drainer change; drainer no-PR note honest; V2.
		"V1 is prompt-level with no drainer change",
		"q-human applied by the drainer because no open PR with Closes #7 exists",
		"not re-picked",
		"drainer awareness of splits is V2",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptClarificationPreflight(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body")

	preflight := strings.Index(got, "Clarification pre-flight")
	splitCheck := strings.Index(got, "Split check first")
	branch := strings.Index(got, "dated topic branch")
	if preflight < 0 || splitCheck < 0 || branch < 0 {
		t.Fatalf("pre-flight rules missing (pre-flight %d, split check %d, branch %d)", preflight, splitCheck, branch)
	}
	// The pre-flight is the first act at pickup: before the split check,
	// before any branch, before any work.
	if !(preflight < splitCheck && splitCheck < branch) {
		t.Fatalf("clarification pre-flight must come before the split check (pre-flight %d, split check %d, branch %d)", preflight, splitCheck, branch)
	}

	want := []string{
		// It reads the issue body AND the comment threads at pickup.
		"Read the issue body and all its comment threads",
		// Ambiguity criteria are documented, not vibes.
		"unclear requirements",
		"missing or vague acceptance criteria",
		"contradictory requirements",
		"undefined scope",
		"missing blocking context",
		// Only what blocks the work; a cap, and sane defaults over questions.
		"Ask only what blocks the work",
		"at most a few questions per issue",
		"assume it, state it in the summary",
		// Clear issues pass in silence.
		"no comment, no noise",
		// Fold-back: answers live in the body, byte discipline, one note comment.
		"fold them back into the issue body, the source of truth",
		"head -c -1",
		"--body-file",
		"never --body with command substitution",
		"## Clarifications",
		"Post ONE short comment noting the folded resolution",
		"re-run the ambiguity check on the folded body",
		// Asking: #104's format, exact markers, needs-human semantics.
		"ONE comment starting **Question for the human:**",
		"options (A/B, with what each implies) where possible",
		"gh-app-token gh issue edit 7 --remove-label q-working --add-label q-human",
		"link it instead of re-asking",
		"No branch, no planning, no PR, no split until the answers land",
		// Answers revealing parts reuse #270's split mechanism.
		"Answers reveal distinct parts",
		"agent-task template",
		"blocked by #N",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptTimingMethodology(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body")

	// The rule sits with the test-subset rule, before the body-checkbox work.
	subset := strings.Index(got, "documented test subset")
	timing := strings.Index(got, "measure timings or counts")
	checkbox := strings.Index(got, "acceptance-criteria checkboxes")
	if subset < 0 || timing < 0 || checkbox < 0 || !(subset < timing && timing < checkbox) {
		t.Fatalf("timing-methodology rule must sit between the test-subset rule and the checkbox rule (subset %d, timing %d, checkbox %d)", subset, timing, checkbox)
	}

	want := []string{
		// The method is named, not left to the agent.
		"the method must be named in the prompt or issue, not left to the agent",
		// Portable techniques, named per the #282 fix.
		"bash SECONDS arithmetic around the run",
		"Finished 'test' profile",
		"suite counts via grep -c",
		"-- --list",
		// /usr/bin/time explicitly avoided, with the observed failure mode.
		"Never rely on /usr/bin/time",
		"absent on the drainer host (invocation exits 127)",
		// An unnamed method falls back to the portable ones, surfacing the choice.
		"fall back to these portable ones",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
}

// TestPromptTemplateHasNoBacktick only catches a backtick that still parses;
// one that breaks the raw string stops this package from compiling, which is
// why internal/queue/promptguard parses prompt.go from its own package.
func TestPromptTemplateHasNoBacktick(t *testing.T) {
	idx := strings.IndexByte(promptTemplate, '`')
	if idx < 0 {
		return
	}
	line := 1 + strings.Count(promptTemplate[:idx], "\n")
	start := idx - 40
	if start < 0 {
		start = 0
	}
	end := idx + 40
	if end > len(promptTemplate) {
		end = len(promptTemplate)
	}
	t.Fatalf("promptTemplate contains a backtick at byte %d (template line %d, context %q): it is a Go raw string, so one backtick terminates it and leaves prompt.go unparseable — remove the backtick and its surrounding inline-code spans (see internal/queue/promptguard)", idx, line, promptTemplate[start:end])
}
