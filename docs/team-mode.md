# team mode (opt-in structured multi-agent work, display first)

`#1128` asks for an opt-in structured team mode for large issues: parallelize
exploration and disjoint implementation slices, serialize decisions and
integration, and measure whether it beats one coding agent plus review — instead
of free-form agent chat, which would add tokens, conflicting edits, and unclear
ownership. This document records the model the factory's team machinery
implements, what has shipped versus what is still open, and the explicit
"when not to use" boundary.

## The opt-in trigger

Team mode never runs by default. The drainer's team gate evaluates the scout's
draft: the `teamplan` validator must pass outright (roles, an owned slice set,
disjoint ownership unless a frozen interface covers the boundary, an acyclic
slice DAG and a DAG-consistent integration order) and the plan must carry at
least two genuinely disjoint slices — one slice is single-agent work in a
team-plan costume (#1132, `internal/teamplan`, `internal/queue/teamgate.go`).
An ineligible plan is a recorded fallback decision, not a silent downgrade: the
drainer posts the reason on the issue and the work rides the ordinary
single-agent path (`docs/agent-queue.md`).

## The plan artifact

The team plan is a fenced JSON artifact on the tracker thread — a `teamplan`
fence the scout posts, parsed and validated by `internal/teamplan`. It carries:

- **roles** — the assignment table: `scout`, `planner-integrator` and `worker`
  roles, each pinned to an agent id and an optional note.
- **slices** — each with an `id`, a human `title`, what it `owns` (files or
  modules), its `acceptance` criteria, and its `blocked_by` edge list.
- **frozen_interfaces** — the boundaries where two slices may touch code; only
  a frozen interface makes shared ownership legal.
- **integration_order** — the order the integrator assembles the slices.
- **stop_conditions** — the triggers that abort the team run: a second conflict
  on the same file, wall time past the single-agent baseline, and so on.

The drainer records its judgment as a `team-verdict` fence on the same thread —
`{"judgment": "eligible"}` plus the slice set it accepted — so the ledger is the
single place a later session reads to reconstruct what was decided and why.

## The blackboard model

Coordination is structured shared state, never free-form chat. Three surfaces
compose the blackboard:

1. **The tracker** — the parent issue. Its comment ledger carries the plan and
   the verdict fences, fallback decisions and per-role records; the tracker
   label keeps it out of the drainable queue (`docs/agent-queue.md` — "the
   ladder keeps `tracker` riding alone").
2. **The sub-issues** — worker slices are ordinary drainable issues with the
   standard queue labels, attached to the tracker under the same one-level
   sub-issue contract `docs/issue-splitting.md` describes; the tracker is never
   drained, only its children are.
3. **The plan artifact** — the validated `teamplan` JSON: the authority for
   ownership, blocking edges, and integration order.

Decisions, contracts, checkpoints and blockers land on one of those surfaces —
a label a renderer reads, a fence a parser reads, a logbook entry (`STATE-*.md`)
a later session reads — rather than in a chat channel. The scout is read-only:
it posts no code, only the map. There is no deliberation mechanism: the
planner-integrator owns the contract and its decisions, the reviewer reviews
the integrated diff as today, and nothing replaces the human review pass.

## Reading the team tracker (`factory status` / `factory list`)

The renderers show the blackboard instead of a plain work row
(`internal/queue/teamstatus.go`, #1134). A tracker renders as a team tracker
when its ledger carries both an eligible newest `team-verdict` fence and a
newest parseable `teamplan` fence; any miss — no ledger, no fences, an
ineligible verdict, a broken plan, an unterminated fence — degrades quietly to
the plain tracker render, the same `docs/issue-splitting.md` parent-end-state
marker as before (#1039, #1042).

A team tracker shows:

- the roles line — every role and the agent id that owns it;
- who acts next — `scout`, `planner-integrator` or the worker of a specific
  slice, with the number of the matched sub-issue, plus the next action
  (`assemble`, `waiting on X`, `unblock`, `expand remaining slices`,
  `expand plan into worker slices`, or no action for a plain "keep working")
  in the display precedence: a failed slice names its repair first, a running
  slice's worker is on deck, an all-done plan points at `assemble`, then ready
  slices, then the blocked and pending leftovers;
- one line per slice — the slice id with its matched sub-issue's number and the
  queue state that sub-issue sits in: `running` (`agent-working`), `ready`
  (`agent-ready` or unlabeled-open), `blocked` (`agent-blocked` or a body edge),
  `failed` (`needs-human`), `done` (`agent-done` or closed). A slice no child
  matches renders `pending` — it awaits the planner's remaining expansion.
  Matching is best-effort by title (the slice id in the sub-issue's title, else
  the exact slice title); #1133 fixes no convention here, so an unmatched slice
  is a display state, not an error.

The palette follows `docs/theme-styleguide.md`: `running` in the accent, `done`
in laiton, `blocked` in cuivre, `failed` in brique, `ready`/`pending` plain, ids
in bronze and the meta tail in fer. The counts tail on the status line lists the
non-zero slice states in a fixed order (running, ready, blocked, failed, done,
pending).

## Failure handling and fallback

A failed worker does not silently block the team forever: `needs-human` on a
worker slice renders `failed` and the tracker's next action becomes that
slice's repair, so the stall is visible on every render instead of buried in a
log (#1136 — the behavior work: autopsy, retry differently, shrink the slice,
or fall back to single-agent with the reason recorded). The stop_conditions
block of the plan names the abort triggers in advance; the fallback decision is
recorded on the ledger the same way an eligibility fallback is. A blocked slice
renders what it is waiting on — the parsed body edges, else the plan's own
`blocked_by` ids — so "unblock" is an answerable next action, not a mood.

## Integration and provenance

The planner-integrator assembles the worker output: when every slice reads
`done`, the next action is `assemble`. The integrator session produces one
coherent PR and records provenance for every contributing agent/model under the
ordinary session-provenance contract (`docs/agent-queue.md`, "Session
provenance") (#1135 — the merge/cherry-pick semantics are open sibling work;
the display here already points at the assembly step).

## When not to use team mode

Team mode is opt-in precisely because most work is worse off under it. #1128's
out-of-scope list stands verbatim:

- **Team mode for small issues.** One agent plus review wins at this size; the
  coordination overhead — plan, verdict, slices, integration — is pure loss
  when a single slice would do. The eligibility bar (at least two genuinely
  disjoint slices) exists to enforce this.
- **Free-form agent-to-agent chat.** Tokens, conflicting edits, unclear
  ownership — the model is the blackboard above, or nothing.
- **Personalities.** Roles are jobs, not personas; there is no dramatis
  personae.
- **Voting/consensus architecture decisions.** There is no vote: the
  planner-integrator owns the contract and decides.
- **Raising global parallelism by default.** Team mode does not change the
  slot pool's defaults — it shapes work that already fits the queue, never a
  way to turn the parallelism knob up.
- **Replacing the reviewer.** The integrated diff still takes the ordinary
  review pass; team mode changes who builds, never who checks.

If an issue's slices are not genuinely disjoint, or the plan cannot validate,
the gate records the fallback and the issue drains single-agent — that is the
normal, expected outcome for most issues.

## Status

- Shipped (on master): the plan artifact + validator (#1131), the eligibility
  gate and recorded verdicts (#1132).
- Shipped by this changeset (#1134): the team tracker display above.
- Open siblings: sub-issue expansion under the plan (#1133), integrator
  semantics (#1135), failure behavior (#1136), the measured trial (#1137).
  Everything above the display is design contract, not built behavior, until
  its issue closes.

## Verification

- `make test-go PKG=./internal/queue` — `TestTeamTrackerViewDegrades` (every
  detection miss degrades to the plain tracker render),
  `TestTeamSliceStates` (label → slice state map, precedence inside one child),
  `TestTeamTrackerViewOf` (matching, the used-set, next-actor precedence and
  counts), `TestTeamMatchChildUsedSet` (first come, first served across
  slices; the exact-title second pass), `TestTeamStatusListDetail` /
  `TestTeamStatusLine` / `TestTeamStatusListRowTracker` (byte-exact zero and
  full palette renders, plain rows unchanged),
  `TestTeamStatusTrackerLines` (the renderer is pure: a tracker whose inline
  snapshot data carries a team renders the team line, a zero-decoded entry
  and a tracker with no entry keep the plain marker — no gh call inside the
  render). The data rides the batched snapshot: the status query carries the
  per-tracker comment ledger and one-level sub-issue page inline
  (`TestStatusGraphql` still counts exactly one graphql round-trip, and its
  rider subtest decodes the fixture tracker's `subIssues` + `comments` pair
  into `trackerKids`), and the
  list path's children scan selects the same fields plus the ledger
  (`TestListFull`, `TestListTrackerWaitingOnOpenChildren`); a scan miss or a
  ledger without the fences degrades to the plain tracker marker, so the REST
  fallback branch of the status tracker lines prints plain markers only.
- `make test`, `make lint`, `make test-shell`.
