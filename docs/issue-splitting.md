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
2. **Create each sub-issue as a real GitHub sub-issue, attached to the
   parent in the same operation** — real sub-issue links, not
   text-only mentions: with the session's GitHub MCP connector, create
   each one with the connector's `sub_issue_write` passing
   `parent_issue_number` #N so the attach happens at creation;
   otherwise use the REST sub-issues endpoint — stage the payload in
   a file (a JSON object: title, body, labels: [`needs-triage`]) and
   run
   `gh-app-token gh api repos/OWNER/NAME/issues/N/sub_issues --input <file>`.
   Either path ends with #N attached as the parent; a plain
   `gh issue create` leaves the parent without a sub-issue link (no
   `has_children`) — the #590 defect, not a split. Same repo, from the
   agent-task template (`.github/ISSUE_TEMPLATE/agent-task.md`,
   installed by `factory setup`; Context, Task, Acceptance
   criteria, Constraints, Out of scope); bodies are staged in files,
   never shell command substitution that silently drops trailing
   newlines.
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
   then reference the assigned numbers). The parser reads exactly that
   phrasing — case-insensitive, a parenthesized reason allowed
   ("Blocked by #809 (must land first)"); "Depends on #N" does not
   parse — and the drainer's pickup is dependency-aware: a sub-issue
   whose blocker is still open is skipped (each hold logged; an
   unresolvable blocker state holds too, fail closed) until the
   blocker lands as a closed issue or a merged PR
   (`docs/queue-drainer.md`, pickup step). Triage still orders
   sub-issues (blockers first) and labels them `agent-ready`;
   `blocked by #N` lines are the safety net that keeps a
   wrongly-ordered `agent-ready` claim from starting early.
5. **File with the triage label only** (`needs-triage`, the queue's
   `{{LABEL_TRIAGE}}`; every other label stays triage's). **Triage
   orders** the sub-issues and labels them `agent-ready`. Splitting is
   not auto-prioritizing: nothing is labeled `agent-ready` by the
   splitting session.
6. **Link from the parent**: after creating all sub-issues, a checklist
   in the parent body or a comment lists every sub-issue (number +
   title + `blocked by #N` edges). In the same edit, record the
   parent→child acceptance-box mapping in the parent body: a mapped
   checkbox line ends with one trailing parenthesized ref group —
   `(#612)` for one child, `(#612, #613)` for several — `#` + digits,
   comma-space separated, nothing else inside the parens, and it is
   the LAST parenthesized group on the line (example:
   `- [ ] AC text. (#612)`). Unmapped box lines are untouched; an
   existing ref group is updated only when the mapping changes — refs
   are never duplicated, never removed. A parent task that matches no
   checkbox is recorded only in the split comment — no invented boxes.
   The mapping edit follows the body-edit discipline: fetch the
   current body with
   `gh-app-token gh issue view N --json body -q .body`, strip exactly
   the one jq terminator byte (`head -c -1`), stage the rewrite in a
   file, and write back with
   `gh-app-token gh issue edit N --body-file <file>` — never `--body`
   with command substitution — touching only the mapped box lines. The
   respond watcher (#633, the flip half) then reads these ref groups: a
   parent box flips to checked only when every issue referenced in its
   ref group is closed.
7. **Verify the parent shows the children before finishing.** With the
   connector, the parent state must read `has_children: true`; with
   REST, re-read the parent —
   `gh-app-token gh api repos/OWNER/NAME/issues/N/sub_issues --jq 'length'`
   must return the number of sub-issues filed. A zero count, or fewer
   than filed, means the attach failed: fix it before ending the
   session — a split without real sub-issue links is not a split (the
   #590 defect).
8. **Completeness check.** Before ending the session, map every task
   in the parent body and every promised follow-up (a separate issue,
   a follow-up, a next step elsewhere) to a sub-issue number, or
   record an explicit deferral in the parent link comment — naming
   the item and why it is deferred. A task or promise with neither a
   child nor a deferral means the split is not done: file the missing
   child or defer it deliberately — orphaned promises, filed nowhere
   and deferred by nobody, are the #587 defect this check exists to
   prevent.

## Parent end state after a split

The session **leaves the parent open — it never closes the
parent**. The parent is the tracker for its children and closes only
after its children close — a later call, never the splitting
session's; closing a parent whose children are still open is a bug,
not a completion (the #590 defect). It removes `agent-working`, does
**not** apply `agent-done` (no PR exists for the parent), does **not**
re-queue it, and opens **no pull request on the parent** (no
`Closes #N`), and **parent acceptance-criteria boxes are not checked
off** in the splitting session — nothing was implemented here; the
sub-issues carry the verifiable criteria. The open parent is not
re-picked: `agent-ready` was removed at claim, and pickup requires
open + `agent-ready`.

A `teamplan`-eligible tracker — an eligible `team-verdict` plus a
parseable `teamplan` fence on its ledger — renders as a team tracker
instead of the plain marker: the roles, who acts next, and one line
per slice with the state its matched sub-issue sits in
(`docs/team-mode.md`, #1134). The read is display-only: the children
are the ordinary drainable sub-issues this section governs, and any
detection miss renders the plain markers above.

The parent's own end state comes later, from the drainer's
completion lane — never from the splitting session. On completion
evidence (the parent open, at least one direct sub-issue, none
open), the pass flips every mapped `(#N)` box whose children have
closed — the #633 flip half reads the same ref groups — and the
fate then follows the parent's acceptance checklist: every AC line
mapped (a trailing `(#N)` group, exactly the format above) and
checked closes the parent as `completed` with `agent-done` as
provenance. An unmapped box (no ref group — its text is never
guessed, never auto-mapped) or a mapped-but-unchecked one parks the
parent OPEN as `agent-done` + `needs-human`, the completion comment
naming the unfinished criterion — the visible blocked reason — and
auto-closes on a later pass once checked. An AC line whose text
declares human verification is the explicit human-verification
criterion: even a fully mapped, fully checked parent stays open on
that one box, the verification named in the comment, and it closes
only after the box is checked (#1040; its lane does the checking
itself — the #633 flip tick is the optional twin covering the same
ref groups). Reopen runs the
lifecycle backwards: a child reopening — or a new child attaching —
after the terminal state un-completes the parent back to OPEN,
`tracker` restored, `agent-done` removed (#1039); nested parents
settle bottom-up, a grandparent completing only once its child
parent is itself closed.

**Known V1 limitation (no drainer change).** The stage-2 drainer
(`internal/queue/run.go`, `runDrainTask`) applies `needs-human` when a
session finishes without an open PR whose body contains `Closes #N`;
it cannot tell a split from an unfinished session. Under the drainer a
split session may therefore also get `needs-human` on the parent.
Triage can clear the label on the open parent; drainer awareness of
splits is V2. The splitting session itself follows the prompt
contract and applies nothing beyond removing `agent-working`.

## The hybrid shape: restructure, don't ask

Sometimes the claimed issue — or a hard dependency the session is
blocked by — is already a parent of step sub-issues **and** still
carries the work spec in its own body: the #587 **hybrid**. The #597
session stopped to ask how to sequence the steps when the shape alone
answered it — the steps run in order, one per sub-issue — and the
human restructured by hand: #587 became a pure tracker, the step-1
work moved to the new sub-issue #610 with the spec and session
history, the blockers on #597/#598 re-pointed to #610, and the
sequencing question was answered A (steps in order). The stop was
avoidable. A session that finds this shape restructures it instead of
stopping to ask — the reshape itself is the sequencing answer:

1. **Create one work sub-issue carrying the spec**: the title names
   the step/part; the body carries the parent's task / acceptance
   criteria / constraints verbatim, adapted only to point at the new
   home, plus the inherited state — session history, blocked status,
   and a reference to any WIP snapshot (referenced only, never moved
   or applied). Same real-sub-issue linking as a split above
   (`sub_issue_write` with `parent_issue_number`, or the REST
   endpoint). One new work sub-issue max — and this one counts
   toward the session-wide filing cap of 2 new issues (#455), unlike
   the split-rule sub-issues above.
2. **Rewrite the parent body as a pure tracker**: its context, the
   steps/parts with links, the sequence, status per step — no work
   spec left in the parent body; after the move the spec exists in
   exactly one place.
3. **Re-point the blockers**: every other sub-issue's
   `blocked by #parent` line names the new work sub-issue.
4. **Record the restructure**: comments on the parent and on every
   affected sub-issue describing what moved where; answer any
   pending sequencing question on the new sub-issue consistently
   with the restructure (steps in order, one sub-issue per step).
   Labels stay untouched — the human moves them; the comment notes
   where the active-state label belongs.

Restructure only the unambiguous shape: a work spec in the parent
body **plus** real sub-issues that are steps of that same work. A
parent whose body is already a pure tracker is not restructured, and
a plain work issue is never reshaped by this rule — its own split
decision stays with the split check. No scope change: the new
sub-issue carries the parent's existing spec, nothing invented.
After the restructure the normal rules take over unchanged: the
parent ends per "Parent end state after a split" above, and the
session stops only on the real blocker — the step's work itself not
being done — never on a clarifying question about shape or sequence.

## Manual verification criteria: a separate verification issue

The split bar is agent-verifiability, and a manual criterion does not
split across a mix of agents and humans: it moves out whole. When an
acceptance criterion — at pickup or revealed mid-flight — requires
manual human verification beyond reviewing/merging the PR (listening,
hardware testing, visual validation, or access to a machine or
account the agent does not have), it is filed as a separate
verification issue: search the open issues first and link an existing
verification issue instead of filing a duplicate. It attaches as a
real sub-issue to the parent when one exists (referenced from the
work issue's body alongside its blocker when there is none), it is
created with `needs-human` and no other label, and it records its
`blocked by #N` line against the work issue or, once open, the PR,
plus a short checklist of what the human must do and the evidence
expected — and, when the parent carries acceptance-criteria boxes, a
trailing `(#N)` ref to the box it verifies. The work issue must not
carry the manual criterion and must not stay `needs-human` for that
reason: a mixed issue is split with its criteria rewritten to the
agent-verifiable remainder (the manual criterion moves verbatim into
the verification issue) and the work proceeds on that subset. A
rewrite is never retroactive — an already-open mixed issue stays as
it landed. PR review and merge alone are not manual verification:
reviewing and merging a diff needs no human ears, eyes, or hardware,
so a diff with only such criteria asks for no verification issue.

Once the human applies `human-verification` at triage, the filed
verification issue is a verification gate (#1106): the drainer never
picks it up, never parks, arms or relabels it — `factory ready` and
`factory resume` refuse a gate outright — and the label reconciler
keeps stray queue-state labels off it. The gate is a normal
sub-issue of the tracker when one exists (the reconcile pass attaches
the exact-cited gate to its parent once, idempotently), and the
parent answers to it (#1108): an open gate parks the parent on
`agent-done` + `needs-human` and holds the tracker's auto-close the
same way an unchecked acceptance box does, so the parent stays open
on the human's verification until the gate closes — closing it
releases the parent's #1036/#633 auto-close, reopening it re-blocks
the parent. The gate's own lifecycle (wait on the cited work, the
rendered checklist, the failed-Outcome reopen) is in
[the agent queue doc](agent-queue.md#human-verification-gates).

## Coordination

- **#169** (per-issue coordinator): shares the
  partition-into-independent-chunks thinking, but the execution
  differs — #169 is parallel coders inside one job, this is sequential
  queue items. No overlap, no double-filing.
- **#261** (PO review): triages passed-on features; this triages the
  issue's own scope. No overlap.

## Trial

Real trial, headless `opencode run` sessions on second-velocity with
the exact V1 prompt (built by `buildPrompt`, `main` branch, default
labels), no drainer involved. Artifacts left for triage on
second-velocity.

**Trial 1 — #56 "More comets per system", base V1 contract.** The
session did NOT split: it proceeded to implement #56 directly in
`sv-client` (no sub-issues, no verdict line; the contract then did not
require one). #56 is one crate with one coherent change; whether
"several independently verifiable acceptance criteria" / "long
build/test" should override that was exactly what the trial measures.
It ran long (killed at my 1500 s shell timeout while still working;
this issue had previously hit the drainer's full 3600 s session
timeout in full-session mode — see second-velocity #56 history) and
left only local edits in a scratch clone. Honest reading: **not every
large-sounding issue is splittable; the split check can correctly
decline.** The contract was then strengthened to require a stated
one-line verdict (SPLIT FIRST vs DO DIRECTLY + deciding criteria)
before any action, so the judgment is observable.

**Trial 2 — #58 "Protect mission-reserved cargo", strengthened
contract.** Verdict line: **SPLIT FIRST — multi-part; touches several
crates/modules; several independently verifiable acceptance criteria;
verification needs a long full-suite cycle** (workspace
clippy/test + scenario bench + `cog check`). Wall-clock **409 s** for
the splitting session itself (vs second-velocity #58's previously
recorded full-session **3600 s timeout** in full-session mode; see its
history) and **zero code change**. Produced three sub-issues, filed in
triage order, blockers first, each `needs-triage`, from the agent-task
template, linked from the parent checklist + a parent comment, with
`blocked by #N` edges and no duplicates found:

- second-velocity #63 shared `quest_reserved_cargo`
  (blocked by: none; blocks #64, #65);
- second-velocity #64 server `SellCommodity` reservation guard +
  notice + tests/scenario (blocked by #63);
- second-velocity #65 Trade UI held-vs-reserved + Sell disabled when
  nothing sellable (blocked by #63, complements #64).

Parent closed with a comment listing the sub-issues + edges +
parent-criteria coverage; `agent-working` removed; `agent-done` not
applied; no PR on the parent; no parent acceptance-criteria box
checked. (The parent already carried `needs-human` from a previous
full-session timeout; a split session does not remove unrelated
pre-existing labels. Under the stage-2 drainer, V1 would additionally
apply `needs-human` for the no-PR check — see known limitation.)

**Was the split useful?** Yes for #58: it converted one timeout-prone
monolith into three small, independently testable, ordered queue items
in ~7 minutes instead of a 60-minute full-session timeout; feedback is
smaller per PR. The children are the right size (one concern each; own
AC incl. the subset-test rule; merged-alone-keeps-green; a dependency
chain #63→#64→#65 that triage ordering satisfies). **Not** useful when
the issue is genuinely one slice (trial 1, #56): the split check
correctly says DO DIRECTLY, which is the point of judging first.
Caveats: only split quality was measured, not the children's later
execution; trial session model and my own kill timeouts bound
trial-1's numbers; the V1 drainer no-PR caveat is a known limitation,
not a measured drainer run. PR #270 records the recommendation and the
alternative parent end state.

## V1 limits and V2 sketch (design-only; NOT built here)

V1 adds no drainer code. Known gaps, as candidate V2 work:

- **drainer no-PR check**: skip the "no open PR with Closes #N" →
  `needs-human` verdict for split sessions, and/or clear `needs-human`
  on an open parent (the known limitation above).
- **dependency awareness** — landed (the drainer's claim walk skips
  candidates whose `blocked by #N` target is open; see
  `docs/queue-drainer.md`, pickup step). Ordering sub-issues
  automatically instead of relying on triage ordering remains a
  sketch.
- **dedicated decompose session type**: a drainer session type whose
  contract is only splitting (nothing else), with measurement of
  split quality per trial.
- **sub-issue shape checks**: validate sub-issues conform to the
  agent-task template before filing.

## The parked relabel-back: enforcement (#1034)

The split check above stays prompt-level, but its verdict is now
enforced at one seam: the unproductive park. When an issue parks
unproductive, the #1033 autopsy classifies each pass from host
evidence; #1034 makes the `oversize` class the one whose relabel
back to `agent-ready` cannot be a bare requeue. The class has two
faces: the split check's agent-side signals — multiple independent
surfaces, several unrelated acceptance criteria, a long render-test
verification chain, a missing seam, or a prior unproductive
autopsy — and the one host signal that stamps it, the autopsy's
saturated dirty-file list. The gate arms on the stamp:

- **Probe**: the drainer reads the sub-issue listing — the same read
  the #922 parent reconciliation trusts. The split must exist as
  linked sub-issues, never as prose in the body: a rewritten body
  does not count.

- **Lift**: sub-issues on the listing drop the parked tally and the
  queue claims the issue fresh ("parked unproductive tally lifted —
  N sub-issues carry the split").

- **Hold**: an empty listing, or one the API will not read, keeps
  the park fail-closed. The drainer relabels the issue back to
  `needs-human` and posts one comment — a distinct first line, so
  the comment dedup never folds it into a park episode — naming the
  pass count and latest session, the probe note, the oversize
  evidence, and the two ways forward: split first, then relabel
  `agent-ready`, or `factory resume --issue N` as the recorded
  override.

The park diagnosis's re-arm line is replaced for oversize records:
it names the override instead of promising the bare relabel the
gate will refuse. The pickup split check and its AC4 still stand
unchanged — a single-surface issue passes with a one-line verdict
and no ceremony, and the gate never touches records whose passes
autopsied as anything else. The gate judges nothing: it only
refuses to lift a parked oversize whose split evidence is not in
place.

## Verification

- `go test ./internal/queue` — `TestBuildPromptGolden` (byte-exact
  golden) + `TestBuildPromptSplitFirst` (criteria, ordering, template,
  sub-issue attach, verify, completeness, label, dependency,
  parent-end-state and honesty strings; no unresolved placeholders).
- The parked-relabel-back gate (#1034):
  `TestUnproductiveGateOversizeHoldsWithoutSplit` and
  `TestUnproductiveGateOversizeHoldsWhenListingUnreadable` hold the
  park (comment + `needs-human` relabel),
  `TestUnproductiveGateOversizeLiftsOnSubIssues` lifts and drops the
  tally, and `TestUnproductiveDiagnosisOversizeReArm` swaps the
  re-arm line to the override wording while the plain record keeps
  the bare-relabel line.
- `make test`, `make lint` (gofmt + go vet + the rename-residue lint,
  which fails on stale pre-rename `queue-drain` names — keep issue text
  on the current names), prettier on touched files, shell + node suites.
