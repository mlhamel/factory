# PO review (V1, prompt-level)

Issue #261: agents accumulate notes about features they decided to pass
on — the issue's own "Out of scope" items and adjacent ideas noticed
while working — and the pile dies with the session. The PO review is the
final wrap-up step that triages that pile against the project's goal so
real backlog candidates are not lost.

V1 follows the #169 / #270 pattern: **prompt-level, no drainer change**.
The contract lives in the drainer's session prompt template
(`internal/queue/prompt.go`, `promptTemplate`); the same session switches
to a PO lens at the end. This document records the mechanics, trial 1,
and a provisional V2 sketch.

## The passed-on list

While working, the session keeps a running list of features considered
and passed on, each with a one-line why:

- every feature the issue puts **out of scope**;
- every **adjacent idea** noticed while working and set aside.

The why is one of: out of scope / too big / needs a human decision /
conflicts with the goal. The list is not a discovery and not a
reflection item; it feeds the PO review only.

## Durability of the list (#279)

The list lives only in the session until the persistence contract runs
(#279): the session keeps the body in sync while it works, so a timed-out
or needs-human session leaves the list behind and a resumed session can
finish the PO review.

- **Where**: a `## Passed-on features (PO queue)` section at the end of
  the issue body, edited — never commented. The retry prompt is built
  from the body (`internal/queue/resume.go` feeds it to `buildPrompt`;
  comments never reach a retry run), so the body is the one store that
  the resume path already reads, and body edits add no comments — the ONE
  summary comment rule holds.
- **How**: the same body-editing byte discipline as the
  acceptance-criteria checkbox flips (`gh issue view --json body`,
  `head -c -1`, `--body-file`, never `--body` with command
  substitution), every time the list changes — the 1-hour timeout can
  hit before any final wrap-up.
- **Rejected options**: a file on the WIP branch — a session's worktree
  is re-cut from the default branch on every pickup, so a fresh dated
  branch never sees the old file; the session log artifact — attached
  only at session end and it would need new `gh issue artifact`
  plumbing (V2 reads it for the separate PO session, a bigger lift).
- **The resume contract**: at pickup, if the body already carries the
  section, the prompt tells the session to load those items as its
  running list and finish the PO review from them instead of starting
  empty; the review triages the whole list, loaded or fresh, exactly
  once. Rewrites stay above the operator note a resume appends
  (`## Note for the retry`), never moving it. No drainer change in V1.

## The review

Once the PR is open and before the ONE summary comment, next to the
post-PR reflection (#142), the session judges each item against the goal
of the repo it is working in, as stated by that repo's README +
AGENTS.md (factory's goal for factory, the game's goal for
second-velocity, and so on) — never a hardcoded factory goal.

- **Makes sense against the goal** → one line in the PR body's
  `Observations` section: what it is, why it fits the goal, and why
  it was not filed. Only when it also clears the filing bar and the
  session-wide budget still has room does it file: a new issue in
  the same repo from the agent-task template with `needs-triage`
  only, marked as coming from the PO review of #N, one line on what
  it is and why it fits the goal. Search the open issues first; an
  existing issue is linked from the summary instead of duplicated.
- **Doesn't make sense** → drop it, with the one-line reason recorded in
  the summary comment's PO section, so the reasoning is kept.

The PO section also carries a one- or two-line **goal-fit note** about
the PR: does this change serve the project's goal, or did the task
drift? Advisory only. The PO review never holds the PR hostage: it runs
after the PR is open, and it never blocks the `agent-working` →
`agent-done` swap or the PR.

## Coordination

The three wrap-up lenses never double-file: **#85 discovery** is bugs
found _during_ the work, **#142 reflection** is friction _about_ the
work, **PO review** is features passed on during the work. An item is
filed once, by exactly one of the three.

## Trial 1

Trial 1 is this task (#261) itself: the contract was applied by hand
because the prompt change ships in the same PR, so the review ran just
before the PR opened instead of after it. Further trials run on the next
real queue tasks once this merges.

Ten items were passed on: three from the issue's Out of scope section,
seven noticed while working. **Two were filed** with `needs-triage`:

- #278 — read an explicit per-repo goal statement before inferring it
  from README + AGENTS.md (why it fits: consistent goal-fit verdicts,
  goal stays repo-owned);
- #279 — persist the passed-on list so a resumed session can finish the
  triage (why it fits: timeouts are exactly when the most items are
  passed on).

**Eight were dropped**, each with its reason:

- **Build the V2 separate PO session now** — too big; contingent on trial
  value, and this PR already carries the sketch.
- **Change the triage label flow / who triages** — conflicts with the
  goal: triage is the human's gate.
- **Auto-prioritize the backlog** — conflicts with the goal: ordering
  stays with triage.
- **Drainer enforcement of the PO section** — conflicts with the goal:
  the review is advisory; enforcement would gate.
- **Move the wrap-up contracts into a skill** — refactor without a
  measured problem; the template is the authority.
- **Run the PO review in review sessions too** — too big; the review
  loop has its own contract (#91); V1 is task sessions.
- **Put the goal-fit note in the PR body instead** — conflicts with the
  constraint: one wrap-up, one summary comment.
- **Measure PO-review usefulness over time (filed vs promoted)** — too
  big for V1; the trial measures it by human judgment for now.

The verdicts look right for a first trial: two candidates are concrete,
small, and tied to the goal; the rest either conflict with the human's
triage role or are already captured. Caveat: one self-referential
session, so filing quality is not yet measured against later triage.

## V2 sketch (provisional, design-only; NOT built here)

Trial 1 suggests value (two plausible backlog candidates), so here is the
sketch; it stays unbuilt until more trials confirm value:

- **Separate PO session** chained by the drainer after the task session
  opened its PR. It gets its own slot/worktree/log and its own summary
  comment, so the task session's critical path stays short and the PO
  work can use a different model/effort.
- **Inputs**: the issue body (Out of scope), the passed-on list (needs
  #279's persistence or a read of the task session log artifact), the PR
  diff/body, and the repo's explicit goal statement — its `## Goal`
  section in AGENTS.md or its one-line README `Goal:` — falling back to
  README + AGENTS.md when neither exists.
- **Outputs**: `needs-triage` issues only while the session-wide
  filing budget of 2 (shared with discovery and reflection) still
  has room, the PR body's `Observations` lines (the items not
  filed), the dropped items with reasons, and the goal-fit note.
- **Effort estimate**: roughly 1–2 days of Go work on the drainer
  (session type + prompt builder ~0.5–1 d, chaining after the task
  session ~0.5 d, golden/unit tests ~0.5 d) plus a trial window on real
  tasks. No new labels; reuse the slot lock. The tricky part is the
  handoff artifact and keeping the issue at ONE summary comment per
  session.

Decision gate: run V1 on ~5 real tasks, count how many filed issues
triage later promotes versus closes, and build V2 only if the useful ones
outweigh the noise.

## Verification

- `go test ./internal/queue` — `TestBuildPromptGolden` (byte-exact
  golden), `TestBuildPromptPOReview` (goal source, filing rules, cap,
  dedup, dropped reasons, goal-fit note, no double-filing, non-blocking,
  summary section), `TestBuildPromptPassedOnPersisted` (the #279
  persistence store and the load-and-continue contract),
  `TestBuildPromptReflection` (ordering and summary contract).
- `make test` (node + shell + Go under the CI runner env), `make lint`
  (gofmt + go vet + the rename-residue lint — the lint fails on stale
  pre-rename `queue-drain` names, so keep issue text on the current
  names), prettier on the touched markdown.
