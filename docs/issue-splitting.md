# issue splitting (V1, prompt-level)

Issue #270 asks whether a queue session should first **judge** whether a
claimed issue is small enough to do directly or should be **split first**
into several small sub-issues worked as separate sequential queue items —
smaller sessions, faster feedback, smaller PRs. On second-velocity the
meaty issues (#56 "More comets per system", #58 "Protect mission-reserved
cargo") are multi-part and touch several crates; single sessions ran long
full suites in one go, hit the 1-hour session timeout, and produced large
PRs. This document records the V1 mechanics, following the #169 spike
pattern (`docs/queue-coordinator.md`): V1 ships **prompt-level, no
drainer change** — the contract lives in the drainer's session prompt
template (`internal/queue/prompt.go`, `promptTemplate`) — with a trial on
a real large issue, measurements, what stayed honest, and a V2 sketch.

## The split check (first thing at pickup)

When a session claims an issue, **before anything else** — before loading
the planning skill, creating a branch, or touching code — it judges
whether the issue is small enough to do directly or should be split
first. It does it **directly** only when ALL of these hold; otherwise it
**splits first**:

- **not multi-part** — one concern, one slice; no independently
  shippable pieces inside;
- **touches one module** — not several crates/modules that each need
  their own change and verification;
- **few independently verifiable acceptance criteria** — not a checklist
  of several independently checkable outcomes;
- **short build/test** — the project's checks for the touched area run
  within a reasonable session, not a long full-suite-only grind.

Split first when any holds: the issue is multi-part; it touches several
crates/modules; it has several acceptance criteria that are independently
verifiable; or verification needs a long build/test cycle. When unsure,
prefer splitting. The check happens once at pickup; a sub-issue is
judged fresh when picked up, and a sub-issue that still fails the bar
can be split again. The session states its verdict first, in one line —
SPLIT FIRST or DO DIRECTLY, naming which criteria decided it; when
splitting, that line plus the parent comment record the judgment.

## What splitting does

When splitting, the session **splits first and does no other work** — no
dated branch, no code change, no pull request on the parent, no pickup
of a sub-issue:

1. **No duplicates.** Search the open issues first; link an existing
   issue instead of re-filing it (the queue's anti-spam rule).
2. **Create each sub-issue in the same repo from the agent-task
   template** (`.github/ISSUE_TEMPLATE/agent-task.md`, installed by
   `factory queue setup`; Context, Task, Acceptance criteria,
   Constraints, Out of scope):
   `gh-app-token gh issue create --repo OWNER/NAME --label needs-triage
--title … --body-file …`. Bodies are staged in files, never shell
   command substitution.
3. **Each sub-issue is small and independently testable**: one concern;
   its own acceptance criteria checkable on its own; merged alone it
   keeps everything green; and its acceptance criteria **include the
   subset-test rule** — a targeted test subset for the touched area
   runs green locally and the full suite runs green in CI ("targeted
   subset green locally; full suite green in CI"; cover the touched
   modules and their direct dependents, or say why CI alone suffices;
   where the repo documents its own subset rule, follow it — defining
   that rule itself is out of scope, second-velocity #62 on that repo).
4. **Dependencies between sub-issues** are recorded in their bodies as
   `blocked by #N` (the sibling's issue number; create blockers first,
   then reference the assigned numbers). **No drainer dependency
   awareness in V1**: triage orders sub-issues (blockers first) and
   labels them `agent-ready`; the sequential queue picks them up in
   that order. Filing in dependency order plus `blocked by #N` lines is
   what gives ordering for free.
5. **File with the triage label only** (`needs-triage`, the queue's
   `{{LABEL_TRIAGE}}`; every other label stays triage's). **Triage
   orders** the sub-issues and labels them `agent-ready`. Splitting is
   not auto-prioritizing: nothing is labeled `agent-ready` by the
   splitting session.
6. **Link from the parent**: after creating all sub-issues, a checklist
   in the parent body or a comment lists every sub-issue (number +
   title + `blocked by #N` edges).

## Parent end state after a split

The session **closes the parent with a comment listing the
sub-issues** (numbers + titles + dependency edges): the parent's
purpose is fulfilled by the split; the children are the trackable
work. It removes `agent-working`, does **not** apply `agent-done`
(no PR exists for the parent), does **not** re-queue it, and opens
**no pull request on the parent** (no `Closes #N`), and **parent
acceptance-criteria boxes are not checked off** in the splitting
session — nothing was implemented here; the sub-issues carry the
verifiable criteria.

**Known V1 limitation (no drainer change).** The stage-2 drainer
(`internal/queue/run.go`, `runDrainTask`) applies `needs-human` when a
session finishes without an open PR whose body contains `Closes #N`;
it cannot tell a split from an unfinished session. Under the drainer a
split session may therefore also get `needs-human` on the parent. The
closed parent is not re-picked (it is not open + `agent-ready`), and
triage can clear the label; drainer awareness of splits is V2. The
splitting session itself follows the prompt contract and applies
nothing beyond removing `agent-working`.

**Alternative end state**, if the close-parent recommendation does not
hold in practice: **leave the parent open for Mathieu (triage) to
close** once the sub-issues are ordered. The recommendation is to
close; the alternative is noted in the PR for this feature.

## Coordination

- **#169** (per-issue coordinator): shares the
  partition-into-independent-chunks thinking, but the execution
  differs — #169 is parallel coders inside one job, this is sequential
  queue items. No overlap, no double-filing.
- **#261** (PO review): triages passed-on features; this triages the
  issue's own scope. No overlap.

## Trial

_See the measurements recorded in the PR for issue #270; summary TBD
after the trial._

## V1 limits and V2 sketch (design-only; NOT built here)

V1 adds no drainer code. Known gaps, as candidate V2 work:

- **drainer no-PR check**: skip the "no open PR with Closes #N" →
  `needs-human` verdict for split sessions, and/or clear `needs-human`
  on a closed parent (the known limitation above).
- **dependency awareness**: skip a sub-issue whose `blocked by #N`
  siblings aren't done, or order sub-issues automatically instead of
  relying on triage ordering (explicitly out of scope in V1).
- **dedicated decompose session type**: a drainer session type whose
  contract is only splitting (nothing else), with measurement of
  split quality per trial.
- **sub-issue shape checks**: validate sub-issues conform to the
  agent-task template before filing.

## Verification

- `go test ./internal/queue` — `TestBuildPromptGolden` (byte-exact
  golden) + `TestBuildPromptSplitFirst` (criteria, ordering,
  template, label, dependency, parent-end-state and honesty strings;
  no unresolved placeholders).
- `make test`, `make lint` (gofmt + go vet), prettier on touched
  files, shell + node suites.
