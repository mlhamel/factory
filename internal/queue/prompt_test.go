package queue

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite golden files from current output instead of comparing")

func TestBuildPromptGolden(t *testing.T) {
	bodyRaw, err := os.ReadFile("testdata/prompt-body.txt")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimRight(string(bodyRaw), "\n")
	got := buildPrompt(&Env{Labels: defaultLabels}, "github.com/mlhamel/factory", "42", body, "20261207-150405")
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

// TestBuildPromptSessionLogbook pins the logbook scoping for queue sessions:
// the prompt points the session at its own .opencode/STATE-<issue>-<stamp>.md
// logbook — the stamp flowing through from the session log's stamp — and it
// keeps the shared .opencode/STATE.md of interactive sessions off-limits.
func TestBuildPromptSessionLogbook(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")
	if !strings.Contains(got, ".opencode/STATE-7-20260102-031204.md") {
		t.Fatalf("prompt must point the session at its per-session logbook .opencode/STATE-7-20260102-031204.md")
	}
	for _, phrase := range []string{
		"The shared .opencode/STATE.md",
		"never create, edit, or overwrite it",
	} {
		if !strings.Contains(got, phrase) {
			t.Fatalf("prompt must keep the shared logbook off-limits, missing %q", phrase)
		}
	}
	got = buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-170001")
	if !strings.Contains(got, ".opencode/STATE-7-20260102-170001.md") {
		t.Fatalf("prompt ignores the session stamp: the logbook path is not per-session")
	}
}

func TestBuildPromptNoEstimateSidecar(t *testing.T) {
	env := &Env{Labels: defaultLabels, LogDir: "/qlogs"}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")
	// The estimate is host-side now: the drainer parses the session log,
	// so the prompt must not ask the agent (which cannot write the queue
	// log dir anyway) to maintain a sidecar beside it.
	if strings.Contains(got, "estimate.json") || strings.Contains(got, "{{ESTIMATE}}") {
		t.Fatalf("prompt must not mention an estimate sidecar")
	}
	for _, phrase := range []string{
		"tracker milestones (todowrite) drive it",
		"no sidecar write is asked of you",
		"advisory display only",
	} {
		if !strings.Contains(got, phrase) {
			t.Errorf("prompt missing %q", phrase)
		}
	}

	bare := buildPrompt(&Env{Labels: defaultLabels}, "acme/widgets", "7", "the issue body", "20260102-031204")
	if strings.Contains(bare, "estimate.json") {
		t.Fatalf("empty LogDir must not resurrect a sidecar path")
	}
}

func TestBuildPromptTaskTracker(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")
	for _, phrase := range []string{
		// The tracker contract (#337): headless sessions manage their plan
		// in the exposed tracker tool, with the same state rules the
		// planning skill keeps for interactive sessions.
		"Plan in the task tracker, not in prose alone",
		"todowrite",
		"experimental todo on",
		"exactly one item in_progress at any time",
		"flips to completed only when its work is implemented and verified",
		"marked in_progress again immediately",
		// The no-tool fallback stays reachable.
		"fall back to the planning skill's prose plan and the logbook",
	} {
		if !strings.Contains(got, phrase) {
			t.Errorf("prompt missing %q", phrase)
		}
	}
}

func TestBuildPromptFilingBar(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")

	want := []string{
		// One combined cap across discovery + reflection + PO review.
		"Filing a new GitHub issue is the exception, never the default",
		"at most 2 new issues — discovery + reflection + PO review combined",
		"All three draw from one budget: at most 2 new issues per session, total",
		// The filing bar's three prongs.
		"the finding blocks the current work",
		"a bug with a reproduction (steps to reproduce, observed vs expected behavior)",
		"the human explicitly asked for it to be filed",
		// Non-filed findings never vanish: the PR body Observations section.
		"it goes to the Observations section of the pull request body, one line each stating what it is and why it was not filed",
		"a single None. line keeps the section auditable",
		"The PR body carries an Observations section",
		// Sub-issues are decomposition (#270), not observations; no relabel escape hatch.
		"Split sub-issues do not count toward the combined cap",
		"an observation is never relabeled as a split sub-issue to evade the cap",
		// In doubt, do not file: Observations route.
		"If in doubt whether it meets the bar, do not file it",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	forbidden := []string{
		// The removed per-mechanism caps must not come back ("at most 3
		// bullets" is a kept list limit, not a filing cap).
		"at most 3 new issues",
		"at most 3 issues",
		"3 reflection issues",
		"3 PO-review issues",
		"3 discovery issues",
	}
	for _, f := range forbidden {
		if strings.Contains(got, f) {
			t.Errorf("prompt regressed to a removed per-mechanism cap: %q", f)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptCompileGate(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")
	for _, phrase := range []string{
		// The compile gate (#664): the merge-base recheck answers whether
		// the baseline moved, not whether it builds. A red fetched tip is
		// a parallel merge still in flight, so the answer is a rebase onto
		// the next merge-batch tip — never a drafted reconcile commit on
		// the red tip.
		"Gate on a compiling tip before committing",
		"red means rebase onto a newer tip, not reconcile",
		"The merge-base recheck answers whether master moved; it does not answer whether it builds (#656)",
		"PATH=/usr/local/go/bin:$PATH go build ./...",
		"go vet via the make runner",
		"throwaway detached checkout of origin/master",
		"git worktree add <dir> origin/master",
		"git worktree remove <dir> when done",
		"drop the drafted reconcile commit",
		"rebase onto the next merge-batch tip",
		"never patch the red tip yourself",
		"never commit on it",
	} {
		if !strings.Contains(got, phrase) {
			t.Errorf("prompt missing %q", phrase)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptPRBodyPatch(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")
	for _, phrase := range []string{
		// The REST PATCH fallback (#750): gh pr edit dies on this box's
		// gh (2.46) — the projects-classic GraphQL sunset fails the edit
		// before the mutation — while the pull-request PATCH endpoint is
		// plain REST (the closeref staging precedent; the bullet's
		// view/create-unaffected boundary is asserted below).
		"Editing a pull request's body after creation — the REST PATCH, never gh pr edit",
		"Post-creation PR-body corrections",
		"stripping a draft-file marker that leaked into the body (#749)",
		"cannot use gh-app-token gh pr edit on this box",
		"Projects (classic) is being deprecated error before mutating (#750)",
		"gh-app-token gh pr view <n> --json body and gh-app-token gh pr create --body-file are unaffected",
		// The round-trip discipline carries over from the issue-body
		// edits: jq strips one terminator byte, and the fetch/patch spell
		// out the REST fallback with the rendered repo slug.
		"gh-app-token gh pr view <n> --repo acme/widgets --json body -q .body",
		"strip exactly the one jq terminator byte (head -c -1)",
		"stage a JSON payload around it",
		"jq -Rs '{body: .}'",
		"gh-app-token gh api -X PATCH repos/acme/widgets/pulls/<n> --input payload.json",
		// -f "body=$(cat …)" strips all trailing newlines, byte discipline
		// the prompt keeps restating; and a rewrite must re-inject the
		// closing reference (rendered here as #7).
		"command substitution drops all trailing newlines",
		"prefer the --input payload",
		"re-injects the Closes #7 line verbatim",
	} {
		if !strings.Contains(got, phrase) {
			t.Errorf("prompt missing %q", phrase)
		}
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptClosesBelt(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")
	for _, phrase := range []string{
		// The #884 belt: right after gh pr create the session re-views
		// the fresh body and requires the verbatim closing line, because
		// the drainer's post-run delivery check keys on the PR body.
		"Belt right after gh pr create",
		"the body carries Closes #7 verbatim, verified from the live PR",
		"The drainer's post-run delivery check keys on the PR body",
		"gh-app-token gh pr view <n> --repo acme/widgets --json body -q .body",
		"stripping the one jq terminator byte (head -c -1)",
		"require the exact Closes #7 line (grep -F) in it",
		// A missing line is patched through the REST PATCH bullet, never
		// gh pr edit, and the round-trip is re-verified first.
		"patch it in at once via the REST PATCH discipline of the next bullet — never gh pr edit",
		"re-verify the round-trip before posting the PR URL on the issue (#884)",
		"GitHub's own closing-reference evaluation needs the same line at merge time",
	} {
		if !strings.Contains(got, phrase) {
			t.Errorf("prompt missing %q", phrase)
		}
	}
	// The belt points at "the next bullet" — it must sit before the
	// REST PATCH editing bullet in the rendered prompt.
	belt := strings.Index(got, "Belt right after gh pr create")
	patch := strings.Index(got, "Editing a pull request's body after creation")
	if belt < 0 || patch < 0 || belt > patch {
		t.Errorf("belt bullet out of order relative to the REST PATCH bullet (belt: %d, patch: %d)", belt, patch)
	}
}

func TestBuildPromptReflection(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-150000")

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
		// Friction goes to Observations by default, not to new issues.
		"friction alone does not clear the filing bar",
		// Only bar-clearing friction files, under the one session-wide budget.
		"When a friction item also blocks the work or is a bug with a reproduction (or the human explicitly asked)",
		"and the session-wide budget still has room",
		"gh-app-token gh issue create --repo acme/widgets --label zz-triage",
		"using the agent-task template like a discovery issue",
		"the observed friction, the concrete cost, and the concrete improvement",
		// Per-session filing cap: 1 discovery + 1 friction, overflow rides the digest.
		"at most one discovery issue and at most one friction issue",
		"is recorded on the passed-on list",
		"marked with its kind (discovery or friction, never re-branded)",
		"where the weekly triage digest will rank it",
		// Search-first, no duplicates, triage owns the labels.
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

	// The ONE summary comment carries the reflection section and waits for the issues to exist.
	if !strings.Contains(got, "a reflection section — the went-well and friction lists from the self-reflection pass, plus links to any issues you filed") {
		t.Errorf("summary comment rule lacks the reflection section")
	}
	if !strings.Contains(got, "When this session filed issues, post the ONE summary comment only after those issues exist, so the links resolve") {
		t.Errorf("summary comment rule must be posted after the filed issues exist")
	}
}

func TestBuildPromptDedupAndCap(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")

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
		"Before every issue this session files — gh issue create, the connector's sub_issue_write, or the REST sub_issues endpoint",
		// The search command, with near-miss keywords and a bounded page.
		"gh-app-token gh issue list --repo acme/widgets --state open -S \"<keywords>\" -L 20",
		// The filed issue carries the search record: query + near-misses.
		"in the issue you file paste the query you ran plus the near-misses you considered and rejected",
		"the search record lives in the filed issue itself",
		"where the weekly triage digest will rank these",
		"records its query with \"no near-misses\"",
		"the search happens before the filing or there is no filing",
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

func TestBuildPromptIssueDraftReview(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")

	// The review rule itself, in one place.
	header := strings.Index(got, "Issue-draft review — every new issue this session files clears it first, in one place")
	dedup := strings.Index(got, "Dedup step — hard, mechanical")
	discovery := strings.Index(got, "A discovery issue follows")
	if header < 0 || dedup < 0 || discovery < 0 {
		t.Fatalf("draft-review anchors missing (header %d, dedup %d, discovery %d)", header, dedup, discovery)
	}
	// The rubric sits between the dedup step that feeds it and the
	// per-kind body templates it disciplines.
	if !(dedup < header && header < discovery) {
		t.Fatalf("issue-draft review must sit between the dedup step and the discovery template (dedup %d, header %d, discovery %d)", dedup, header, discovery)
	}

	want := []string{
		// The rule is a gate, not advice: no reviewed draft, no filed issue.
		"an un-reviewed draft is never filed",
		"clearing the filing bar earns the draft a review, not the issue",
		// Dedup is part of the review flow, not a parallel step.
		"The dedup step above is part of this review, not a parallel formality",
		// The rubric's six points, aimed at comprehensibility.
		"**First sentence is the problem or the want**",
		"**Why now** — at most two lines",
		"**Bounded scope** — what is in and what is explicitly out",
		"**Testable acceptance criteria** — verifiable outcomes, never intentions",
		"`returns X`, not `should be better`",
		"**Links resolve** — parent, blockers, related issues all named and existing; no orphan references",
		"**Length** — one screen maximum; past that the draft splits or summarizes",
		// Two passes in order: the session's self-review, then the second agent.
		"**self-review against the six points**",
		"**second-agent review**",
		"the reviewer–builder pairing of #284/#375 applied to issue drafts",
		"the @review agent where the harness exposes it",
		"returns APPROVE or REQUEST CHANGES before the issue exists",
		"REQUEST CHANGES is fixed in the draft and re-reviewed",
		"only approved drafts are filed",
		"Human pre-approval is not the mechanism",
		// Agent-filed issues land needs-triage: never directly drainable.
		"an agent-filed issue never enters the drainable queue directly",
		"it is created with zz-triage and no other label on every filing path in this prompt",
		"the weekly digest (#300) is the safety net behind this review, not the first read",
		// Every issue-creation instruction points at the rule: split, hybrid,
		// filing bar, discovery, friction, PO review.
		"The drafts clear the issue-draft review below — self-review against its six points, then the second-agent verdict on the whole batch — before anything the split creates is filed",
		"its draft clears the issue-draft review below before it is filed",
		"it is created with zz-triage and no other label (triage relabels it drainable)",
		"Clearing the bar earns a draft the issue-draft review below — nothing is created until the review clears",
		"a draft shaped to the rubric and cleared by the issue-draft review above before it is filed",
		"clearing the issue-draft review above first",
		"its draft cleared by the issue-draft review above",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
	// One rubric definition, and exactly the six pointers to it: the
	// header plus split, hybrid, filing bar, discovery, friction and PO
	// review — no second copy, no orphan instruction.
	if n := strings.Count(strings.ToLower(got), "issue-draft review"); n != 7 {
		t.Errorf("want exactly 7 issue-draft-review mentions (1 definition + 6 pointers), got %d", n)
	}
}

func TestBuildPromptPOReview(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-150000")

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
		// Makes sense: Observations is the default route; an issue only on
		// bar + budget, triage-labeled, PO-review origin, dedup kept.
		"it still does not become an issue by default",
		"it goes to the Observations section of the pull request body as one line",
		"what it is, why it fits the goal, and why it was not filed",
		"Only when it also clears the filing bar above AND the session-wide budget",
		"does it become an issue in the same repo from the agent-task template",
		"WITH zz-triage and no other label",
		"marked as coming from the PO review of #7",
		"one line: what it is + why it fits the goal",
		"Search the open issues first and link an existing issue from the summary comment instead of filing a duplicate",
		// The one budget: at most 2 new issues per session across all three lenses.
		"at most 2 new issues still has room",
		"All three draw from one budget: at most 2 new issues per session, total",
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
		"a PO section — the dropped ideas with their one-line reasons, links to any PO-review issues you filed, and the goal-fit note on the pull request",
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

func TestBuildPromptPassedOnPersisted(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")

	// The contract sits between the list-keeping rule and the PO review.
	keep := strings.Index(got, "Keep a passed-on list while you work")
	persist := strings.Index(got, "persist it in the issue body, not just in the session")
	load := strings.Index(got, "A resumed session loads the list")
	po := strings.Index(got, "PO review (final wrap-up step, next to the reflection)")
	if keep < 0 || persist < 0 || load < 0 || po < 0 || !(keep < persist && persist < load && load < po) {
		t.Fatalf("persistence and load-and-continue must sit between the keeper and the PO review (keep %d, persist %d, load %d, PO %d)", keep, persist, load, po)
	}

	want := []string{
		// Why: a timed-out or needs-human session only leaves the body.
		"only the issue body survives",
		// The durable store: a dedicated section, edited (not commented).
		"## Passed-on features (PO queue)",
		// Refresh on every change — timeouts hit before any final wrap-up.
		"rewritten each time the list changes",
		// Never disturb the operator note a resume appends at the body end.
		"just above any operator's ## Note for the retry section",
		"never move or remove that operator note",
		// The same body-editing byte discipline as the checkbox flips.
		"gh-app-token gh issue view 7 --json body -q .body",
		"(head -c -1)",
		"gh-app-token gh issue edit 7 --body-file <file>",
		"never --body with command substitution",
		// ONE summary comment rule still holds: body edits add no comments.
		"Body edits add no comments",
		"the ONE summary comment rule still holds",
		// Load-and-continue: the resumed session adopts the section.
		"if the body already carries the ## Passed-on features (PO queue) section",
		"hit its 1-hour timeout or was stopped q-human",
		"load those items as your running list",
		"instead of starting empty",
		"triages the whole list, loaded or fresh, exactly once",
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
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-150000")

	splitCheck := strings.Index(got, "Split check first")
	branch := strings.Index(got, "dated topic branch")
	planning := strings.Index(got, "Load the planning skill")
	whenSplitting := strings.Index(got, "When splitting")
	link := strings.Index(got, "Link from the parent")
	verify := strings.Index(got, "Verify the parent shows the children before finishing")
	complete := strings.Index(got, "Completeness check")
	parentEnd := strings.Index(got, "Parent end state after a split")
	if splitCheck < 0 || branch < 0 || planning < 0 || whenSplitting < 0 || link < 0 || verify < 0 || complete < 0 || parentEnd < 0 {
		t.Fatalf("split rules missing (split check %d, branch %d, planning %d, when splitting %d, link %d, verify %d, completeness %d, parent end %d)", splitCheck, branch, planning, whenSplitting, link, verify, complete, parentEnd)
	}
	// The split check runs first, at pickup, before any branch or planning;
	// the split procedure runs in order and the parent end state comes last.
	if !(splitCheck < branch && splitCheck < planning && splitCheck < whenSplitting && whenSplitting < link && link < verify && verify < complete && complete < parentEnd) {
		t.Fatalf("split check must come first and split steps must run in order (split check %d, branch %d, planning %d, when splitting %d, link %d, verify %d, completeness %d, parent end %d)", splitCheck, branch, planning, whenSplitting, link, verify, complete, parentEnd)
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
		// Sub-issues are decomposition (#270), not observations: outside the
		// filing cap, and never a label used to dodge it.
		"Sub-issues are the parent task decomposed into trackable work (#270), not observations: they do not draw from the session-wide filing cap",
		"an observation is never relabeled as a sub-issue to evade it",
		// Sub-issues from the agent-task template, in the same repo.
		"agent-task template",
		".github/ISSUE_TEMPLATE/agent-task.md",
		"Context, Task, Acceptance criteria, Constraints, Out of scope",
		// Real sub-issues: attached to the parent in the same operation,
		// via the connector path or the REST fallback — not text-only mentions.
		"attached to the parent in the same operation",
		"real sub-issue links, not text-only mentions",
		"sub_issue_write",
		"parent_issue_number #7",
		"gh-app-token gh api repos/acme/widgets/issues/7/sub_issues --input",
		"a plain gh issue create leaves the parent without a sub-issue link (no has_children)",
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
		// Mapping recorded in the same edit: trailing (#N…) ref groups on
		// mapped box lines.
		"and in the same edit record the parent→child acceptance-box mapping",
		"trailing parenthesized ref group appended at the end of the line",
		"(#612, #613)",
		"LAST parenthesized group on the line",
		"- [ ] AC text. (#612)",
		"unmapped box lines change nothing",
		"refs are never duplicated, never removed",
		"recorded only in the split comment, no invented boxes",
		"the same body-edit discipline as the checkbox-flip rules applies",
		"touch only the mapped box lines, never unrelated parts of the body",
		// Verify the parent shows the children before finishing.
		"Verify the parent shows the children before finishing",
		"the parent state must read has_children: true",
		"must return the number of sub-issues filed",
		"a split without real sub-issue links is not a split (the #590 defect)",
		// Completeness check: every task/promise mapped or explicitly deferred.
		"map every task in the parent body and every promised follow-up",
		"record an explicit deferral in the parent link comment",
		"orphaned promises, filed nowhere and deferred by nobody",
		// Parent end state after a split — the parent stays open.
		"the parent stays open; never close it",
		"is the tracker for its children and closes only after its children close",
		"a later call, never the splitting session's",
		"closing a parent whose children are still open is a bug, not a completion",
		"Remove q-working",
		"do NOT apply q-done",
		"pull request is opened on the parent for a split",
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

func TestBuildPromptHybridRestructure(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-150000")

	parentEnd := strings.Index(got, "Parent end state after a split")
	hybrid := strings.Index(got, "Hybrid shape — restructure it, never a sequencing question")
	steps := strings.Index(got, "Create one new work sub-issue carrying the spec")
	tracker := strings.Index(got, "Rewrite the parent body as a pure tracker")
	repoint := strings.Index(got, "Re-point the blockers")
	record := strings.Index(got, "Record the restructure")
	claim := strings.Index(got, "Claim re-check")
	if parentEnd < 0 || hybrid < 0 || steps < 0 || tracker < 0 || repoint < 0 || record < 0 || claim < 0 {
		t.Fatalf("hybrid restructure rules missing (parent end %d, hybrid %d, steps %d, tracker %d, re-point %d, record %d, claim %d)", parentEnd, hybrid, steps, tracker, repoint, record, claim)
	}
	// The hybrid rule sits after the parent end state it hands off to and
	// before the claim re-check; its four steps run in order.
	if !(parentEnd < hybrid && hybrid < steps && steps < tracker && tracker < repoint && repoint < record && record < claim) {
		t.Fatalf("hybrid rule must sit after the parent end state and run its steps in order, before the claim re-check (parent end %d, hybrid %d, steps %d, tracker %d, re-point %d, record %d, claim %d)", parentEnd, hybrid, steps, tracker, repoint, record, claim)
	}

	want := []string{
		// The pre-flight routes the #597 avoidable stop here instead of asking.
		"the restructure rule below resolves it without a question (the #597 avoidable stop)",
		// The #587 shape: work spec in own body AND parent of step sub-issues.
		"a work spec living in its own body AND a real parent of sub-issues that are steps/parts of that same work (the #587 shape; #611)",
		"the reshape itself is the sequencing answer (steps in order, A: one sub-issue per step)",
		// Inherited state moves with the spec; WIP is referenced, never moved or applied.
		"plus the inherited state — the session history, the blocked status, and a reference to any salvaged WIP snapshot (never moved, never applied — referenced only)",
		// One new issue, against the #455 filing cap.
		"One new issue max, and it counts toward the filing cap of 2 below",
		// Parent rewritten as a pure tracker: the spec exists in exactly one place.
		"no work spec left in the parent's body; after the move the spec exists in exactly one place",
		// Labels stay with the human.
		"Leave labels untouched — the human moves them",
		// Scope guards: only the unambiguous shape, no scope change.
		"Restructure only when the hybrid shape is unambiguous",
		"a parent whose body is already a pure tracker is not restructured",
		"its own split decision stays with the split check",
		"No scope change: the new sub-issue carries the parent's existing spec, nothing invented",
		// Handoff: tracker parent ends per the parent end state; stop only on the real blocker.
		"a parent that became a tracker ends per the parent end state above (stays open, q-working removed, no PR, no Closes #7)",
		"the step's work itself not being done — never on a clarifying question about shape or sequence",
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

func TestBuildPromptVerificationIssue(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-150000")

	start := strings.Index(got, "Separate verification issue")
	end := strings.Index(got, "Toolchain probe")
	if start < 0 || end < 0 || end < start {
		t.Fatalf("verification-issue rule out of place (start %d, toolchain probe %d)", start, end)
	}
	hybrid := strings.Index(got, "Hybrid shape")
	if hybrid < 0 || hybrid > start {
		t.Errorf("verification-issue rule sits outside the hybrid→toolchain window (hybrid %d, start %d)", hybrid, start)
	}
	rule := got[start:end]

	want := []string{
		// trigger: manual human verification, beyond reviewing/merging
		"beyond reviewing/merging the PR",
		"listening, hardware testing, visual validation",
		"access to a machine or account the agent does not have",
		// dedup: search first, reuse an existing verification issue
		"search the open issues first",
		"link an existing verification issue instead of filing a duplicate",
		// shape: sub-issue of the parent, needs-human only, blocked, checklist + evidence
		"real sub-issue to the parent when one exists",
		"created with q-human and no other label",
		"blocked by the work issue or its PR",
		"blocked by #N (reason)",
		"a short checklist of what the human must do",
		"the evidence expected",
		"(#N)",
		// the work issue is never the carrier
		"must not carry the manual criterion",
		"must not stay q-human for that reason",
		"rewritten to the agent-verifiable remainder",
		"never retroactive",
		// merge-only exception
		"PR review and merge alone are not manual verification",
	}
	for _, w := range want {
		if !strings.Contains(rule, w) {
			t.Errorf("verification-issue rule missing %q", w)
		}
	}
	if strings.Contains(rule, "{{") {
		t.Errorf("verification-issue rule carries an unresolved placeholder: %q", rule[strings.Index(rule, "{{"):strings.Index(rule, "{{")+20])
	}
}

func TestBuildPromptToolchainProbe(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")
	for _, phrase := range []string{
		// The toolchain probe (#1050): a slot without cc cannot link any
		// Rust crate with C dependencies, and the failure only surfaced at
		// the first cargo test. The probe runs up front — right after the
		// split check verdict, before the branch, the plan, or any build —
		// and a missing piece is a session-blocker stop, not a filing.
		// #1118 widened the unit set from the single alsa precedent to the
		// bevy C-dep units, derived per repo from the targeted subset's
		// bevy features, and made a miss fail preflight with a repo-aware
		// remediation hint at zero cost instead of a 214-crate death.
		"Toolchain probe — verify the slot can build before planning a build.",
		"Right after the split check verdict, before the dated branch, the plan, or any build attempt",
		"Rust crates with C dependencies need a C compiler and linker, not only rustc and cargo",
		"command -v cc gcc ld cargo go pkg-config",
		"pkg-config --exists alsa wayland-client xkbcommon libudev x11 xcursor xrandr xinerama xi && echo pkg-ok",
		"one zero-cost call over the units a bevy default-feature build links through its -sys crates",
		"the list is derived per repo from the targeted subset's bevy features",
		"the pkg-config units those features' -sys crates pass",
		"Package 'wayland-client', required by 'virtual:world', not found",
		"the exact missing binary, header, or unit",
		"the comment's remediation hint is repo-aware (#1098)",
		"wayland-client→libwayland-dev",
		"x11→libx11-dev",
		"xi→libxi-dev",
		"that package joins the per-repo image bake's install list",
		"A missing piece is a session blocker found in minutes instead of at the first link",
		"post ONE comment on issue #7 with the exact probe, the exact missing binary, header, or unit, and the failure shape it predicts",
		"the #1050 shape: `error: linker 'cc' not found`",
		"libc6-dev absent",
		"gh-app-token gh issue edit 7 --remove-label agent-working --add-label needs-human",
		"stop per the cannot-finish rule below",
		"analysis-only work (reads, reviews, docs) stays possible, builds do not",
		"Search the open issues first and link any existing toolchain or image issue instead of filing a duplicate",
		"never file a new one from this stop",
		"docker/projects/<project>.Dockerfile",
		"sync.sh converges their drift",
		"a missing piece means a stale or never-built image on this slot",
		"Never spend the session on a build that cannot link.",
	} {
		if !strings.Contains(got, phrase) {
			t.Errorf("prompt missing %q", phrase)
		}
	}
	// Ordering anchor: the probe sits after the split/hybrid rules and
	// before the claim re-check.
	probe := strings.Index(got, "Toolchain probe — verify the slot can build")
	hybrid := strings.Index(got, "Hybrid shape — restructure it, never a sequencing question")
	claim := strings.Index(got, "Claim re-check — re-fetch the issue live")
	if probe < 0 {
		t.Fatalf("prompt missing the toolchain probe rule")
	}
	if hybrid < 0 || claim < 0 {
		t.Fatalf("prompt missing the hybrid rule or the claim re-check")
	}
	if hybrid > probe || probe > claim {
		t.Errorf("toolchain probe out of order: hybrid %d, probe %d, claim %d", hybrid, probe, claim)
	}
	if strings.Contains(got, "{{") {
		t.Errorf("prompt still carries an unresolved placeholder: %q", got[strings.Index(got, "{{"):strings.Index(got, "{{")+20])
	}
}

func TestBuildPromptClarificationPreflight(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-150000")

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
		"options as numbered keycap emoji",
		// Emoji answers: what the human may reply with, and that the
		// queue parses whatever lands.
		"the keycap emoji, the plain option number",
		"Q1: 2️⃣, Q2: 1️⃣",
		"the queue parses whatever lands",
		// Fold-back: numbered picks are restated parsed in the body and
		// the note comment starts with the 📝 receipt.
		"**Chosen (parsed):**",
		"starting with 📝",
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

func TestBuildPromptBodyVerifyGuards(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")

	want := []string{
		// The round-trip runs from the checkout or passes -R explicitly:
		// outside it gh resolves no repo and the capture comes back empty.
		"Run this round-trip's gh-app-token calls from the repo checkout, or pass -R acme/widgets",
		"the capture comes back empty",
		// Empty and failed captures must never compare as equal: exit
		// status before cmp, non-empty staged file first.
		"run the verify under set -e (or chain the capture with &&) so a failing gh never reaches cmp",
		"assert [ -s <staged-file> ] first",
		"a zero-byte staged file is a failed capture, not a match",
		"an empty capture is a failed run to redo",
		// The already-documented distinctions stay: jq terminator vs drift,
		// no --body command substitution.
		"the one-byte EOF difference against a raw capture is jq's terminator and not drift",
		"never --body with command substitution",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
}

func TestBuildPromptTimingMethodology(t *testing.T) {
	env := &Env{Labels: Labels{Ready: "r-ready", Working: "q-working", Done: "q-done", NeedsHuman: "q-human", Triage: "zz-triage"}}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-150000")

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

func TestBuildPromptReviewOrdering(t *testing.T) {
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")

	// The rule sits with the verification rule, before the
	// timing-methodology and checkbox rules.
	subset := strings.Index(got, "documented test subset")
	review := strings.Index(got, "Review runs parallel to verification")
	timing := strings.Index(got, "measure timings or counts")
	if subset < 0 || review < 0 || timing < 0 || !(subset < review && review < timing) {
		t.Fatalf("review-ordering rule must sit between the test-subset rule and the timing rule (subset %d, review %d, timing %d)", subset, review, timing)
	}

	want := []string{
		// Parallel, never serialized after the green run.
		"launch the review of the changes at the same time as the verification runs above",
		// The @review agent first, the #314 fallback spelled out.
		"spawn the review — the @review agent where the harness exposes it, otherwise the fallback",
		"pointed at the plain git diff of the uncommitted work",
		// The verdict gates the commit.
		"Hold the first commit until the verdict is in and addressed",
		"an APPROVE unblocks the commit",
		"a REQUEST CHANGES is fixed, the verification re-run, and the re-review green (or the waiver recorded with its reason)",
		// The #284/#375 pairing: one owner per concern.
		"the reviewer–builder pairing (#284/#375)",
		"the reviewer reasons over the diff's files, read-only",
		"the build agent owns the verification",
		// Mechanical verification is attached, not recomputed.
		"attached to the review prompt as recorded output instead of left for the reviewer to recompute",
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt missing %q", w)
		}
	}
}

// TestBuildPromptInlineCodeSpan pins the {{BT}} escape hatch: the template
// author writes {{BT}} around a code span — a Go raw string cannot hold a
// real backtick — and buildPrompt expands it into the backtick byte, so the
// built prompt carries the rendered span while promptTemplate stays free of
// any backtick character (TestPromptTemplateHasNoBacktick below still holds).
func TestBuildPromptInlineCodeSpan(t *testing.T) {
	if !strings.Contains(promptTemplate, "{{BT}}") {
		t.Fatal("promptTemplate carries no {{BT}} placeholder: wrap an inline-code span in {{BT}} where the author wants a rendered backtick")
	}
	env := &Env{Labels: defaultLabels}
	got := buildPrompt(env, "acme/widgets", "7", "the issue body", "20260102-031204")

	const span = "keep a `## Passed-on features (PO queue)` section"
	if !strings.Contains(got, span) {
		t.Errorf("prompt missing inline-code span %q", span)
	}
	if idx := strings.Index(got, "{{BT}}"); idx >= 0 {
		t.Errorf("prompt carries an unexpanded {{BT}} at byte %d (context %q)", idx, got[idx:idx+40])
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
	t.Fatalf("promptTemplate contains a backtick at byte %d (template line %d, context %q): it is a Go raw string, so one backtick terminates it and leaves prompt.go unparseable — write the {{BT}} placeholder where a rendered backtick is wanted instead (buildPrompt expands it; see internal/queue/promptguard)", idx, line, promptTemplate[start:end])
}

func TestBuildPromptPhaseBudgets(t *testing.T) {
	got := buildPrompt(&Env{Labels: defaultLabels}, "github.com/mlhamel/factory", "42", "body", "20261207-150405")
	for _, want := range []string{
		"**Phase budgets",
		"Phases: explore → implement → verify",
		"phase: explore (7/15m)",
		"about 15 minutes unless the issue's body states another budget",
		"choose ONE visible exit",
		"run the split check and split the issue",
		"ask a human question and stop",
		"file a bounded diagnosis through the filing bar",
		"declares itself in the logbook before launch",
		"is never killed or abandoned to enforce the budget",
		"the green-verdict checkpoint still precedes it",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

// The prompt carries the autopsy only when the issue's record exists —
// the golden covers the recordless shape; this seeds one and checks
// the bullet lands and the placeholder never leaks. (Tests the root
// prompt assembly; the record itself is telemetry's.)
func TestAutopsyPromptInjection(t *testing.T) {
	e := &Env{UnproductiveStateFile: filepath.Join(t.TempDir(), "unproductive-state.json")}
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
