---
type: Spec
title: Measurement v1 — team mode vs single-agent trial on a real large issue
description: Pre-registered trial protocol and metrics for the first measured team-mode episode (opt-in → scout → verdict → slices → integrator) run through the assembled drainer loop against a single-agent baseline on the same issue.
tags:
  - team-mode
  - measurement
  - queue
  - trial
timestamp: 2026-12-28T14:52:00Z
generated:
  at: 2026-12-28T14:52:00Z
  by: agent:queue-1137
status: draft
sources:
  - id: parent
    resource: https://github.com/mlhamel/factory/issues/1128
    title: Phase 4 epic — team mode (acceptance box quoted in Goal)
    last_modified: 2026-12-28T00:00:00Z
  - id: task
    resource: https://github.com/mlhamel/factory/issues/1137
    title: Measured team-mode trial on a real large issue
    last_modified: 2026-12-28T00:00:00Z
  - id: team-mode-doc
    resource: ../docs/team-mode.md
    title: Team mode operating model
    last_modified: 2026-12-27T00:00:00Z
  - id: drainer-doc
    resource: ../docs/queue-drainer.md
    title: Queue drainer — one pass, step by step
    last_modified: 2026-12-27T00:00:00Z
---

# Measurement v1 — team mode vs single-agent trial

## Context

Team mode went through the queue as #1132 (opt-in trigger + scout
eligibility, explicit fallback), #1133 (worker slices as drainable
sub-issues + tracker guard), #1136 (failed-slice repair), and #1134
(status/list team roles). The machinery is landed and merged, but no
issue has ever carried the `team-mode` label: a `gh search issues
--repo mlhamel/factory team-verdict` on 2026-12-28 returns only the
issues that built the machinery, never a recorded episode. The parent
#1128 acceptance box this trial answers is, verbatim:

> A measured trial on a real large issue reports team vs single-agent
> time, cost when known, conflicts, retries, and human interventions.
> (#1137)

This spec is written and committed BEFORE the first pass of either
arm. Metrics are named here; they are not redefined after results
exist. A failed or partial team run is a valid reported result, not a
reason to reshape the protocol mid-flight.

## Goal

Run the first real opt-in team-mode episode through the assembled
queue loop (label opt-in → scout session → drainer team-verdict →
worker slices → integrator) and a single-agent baseline on the same
issue, and report both arms' stage timings plus the counters listed
under Metrics. The trial measures the pipeline, not the agent: the
corpus issue is chosen for having genuinely disjoint surfaces, not for
being easy.

## Corpus (pre-registered)

**Issue #1191 — "PR review-signal: risk classification + invariant
summary + evidence links"**. Real, large, and three plausibly
disjoint surfaces: (a) risk classifier + tests on representative
diffs, (b) PR body generation/template carrying the class + invariant
summary + evidence links, (c) docs and fixtures. Near-misses, checked
2026-12-28 and rejected: the `Extract internal/queue/*` batch
(#1183–#1188) is single-concern mechanical file moves with no disjoint
slices; #1170 and #1190 sit `needs-human`; #1171 closed 2026-12-27
(merged #1204); #1167 is the `tracker` epic; #1128 itself is the
parent and must never drain.

Constraint recorded honestly: upstream, #1191 sits `needs-triage` and
cites the Phase 3 epic #1174. The trial never claims it and never
touches its labels, comments, or state on `mlhamel/factory`. The issue
body is mirrored verbatim (fetched read-only; body hash recorded in
the trial log) into a sandbox queue seeded `agent-ready` — plus
`team-mode` for the team arm. The trial measures pipeline mechanics,
not the dependency calendar, and no work product from either arm is
merged, pushed upstream, or filed. The mirror fidelity is part of the
report.

## Method

**Sandbox loop, fully assembled drainer.** The PC's timers are not
running for this slot, so the loop is driven one pass at a time by the
real drainer binary built from the merged tree:

- `build/factory` (dev stamp, from the pinned go 1.26.0 toolchain)
  is the drainer; passes are one-shot `factory run` invocations
  ticked by a wrapper script that also stamps every stage boundary.
  The wrapper replaces the timer; it changes nothing the pass does.
- The GitHub layer is a sandbox `gh` shim, PATH-first, backed by a
  local JSON store (issues, labels, comments, PRs) — every `gh` call's
  argv is logged to the trial logs. Factory code is unmodified; the
  shim is test-harness, lives entirely outside the repo, and is
  identical for both arms.
- The loop's checkout is a fresh clone of a local bare mirror seeded
  from one frozen upstream snapshot (`origin/master` at trial-freeze
  sha); the mirror is the only `git remote`, so pushes never reach
  GitHub. `QUEUE_REPO_DIR` points at that checkout, never at the
  session's own working copy.
- Sessions are real: the drainer's own session path
  (`internal/queue/run.go` `SessionRun`, `opencode run`) spawns
  genuine agent sessions with the factory-configured model. A one
  prompt preflight probe verifies the CLI spawns before the arms
  start; its result is reported.

**Arms, order pre-registered (baseline first):**

- **ARM-B (single-agent):** mirror state reset; corpus issue
  `agent-ready` only. Passes tick until the arm's PR is opened in the
  store (or the trial clock ends first — the arm is then reported as
  partial at its deepest reached stage).
- **ARM-T (team):** mirror state reset to the same snapshot; corpus
  issue `agent-ready` + `team-mode`. Passes tick through scout plan →
  drainer team-verdict fence → expansion into slice sub-issues →
  worker sessions → integrator PR (or the trial clock ends first —
  reported as partial at the deepest reached stage).

**Stages pre-registered** (per arm; both arms reported at whatever
depth they reach, each stage timing its own):

- ARM-B: B1 claim recorded → B2 agent session complete → B3 PR opened.
- ARM-T: T1 scout plan posted → T2 verdict + expansion done →
  T3 all slices done → T4 integrator PR opened.

**Timeboxes and knobs (pre-registered):** every stage runs until it
completes or the total trial clock ends; the total trial clock is ≤ 120
minutes; drainer stall/attempt knobs stay at defaults; nothing about
the loop, shim, or metrics changes once ARM-B's first pass starts —
defects seen inside the loop are recorded as findings, not fixed
mid-trial.

## Metrics (named before the first pass; portable capture only)

No `/usr/bin/time`, no non-portable clocks — every number below comes
from bash `SECONDS` arithmetic, `date +%s` epoch pairs stamped at
stage boundaries, printable drainer/tool summary lines, or `grep -c`
over the named trial logs. Raw logs live under
`/tmp/opencode/teamtrial/logs/` and are quoted, not paraphrased, in
the report.

- **M1 stage wall time (seconds)** — wrapper stamps
  `STAGE <arm> <stage> start|end <epoch>` lines around each pass and
  session; per-stage seconds are the stamped deltas (epoch pairs
  across processes), while per-pass elapsed uses bash `SECONDS`
  inside the same wrapper.
- **M2 sessions spawned** — `grep -c 'opencode run'` over the pass
  logs per arm, cross-checked against the drainer session-log file
  count.
- **M3 conflicts** — `grep -ci conflict` over the arm's pass + session
  logs (keyword line-count; the report quotes the matching lines so
  mention-vs-event stays visible).
- **M4 retries** — count of drainer-recorded requeue/stall/infra
  event lines over the arm's pass logs, pattern
  `grep -icE 'requeue|stall|infra'` (line-level keyword count, fixed
  here before any pass runs; matching lines quoted in the report).
- **M5 human interventions** — count of operator actions that mutate
  trial state from outside the loop while an arm runs (each one
  stamped with its reason, as it happens, into the same canonical
  trial log `/tmp/opencode/teamtrial/logs/trial.log` that carries
  every numeric source; shim bootstrap before the first pass is
  excluded by definition).
- **M6 token/cost** — per-session token usage from the drainer's own
  oc-tokens/cost plumbing when it emits usable summaries; otherwise
  the report says `n/a`. Never estimated, never extrapolated.
- **M7 PR/CI result** — per arm: PR opened in the store yes/no; CI is
  absent in the sandbox and is recorded as "no CI (sandbox mirror)",
  never as a pass.

## Honesty rules

1. A failed or partial arm is a valid headline result: reported as
   `partial at <stage>` with the numbers captured up to that stage.
2. Every reported number comes from the named logs under
   `/tmp/opencode/teamtrial/logs/`; no value is recomputed or
   re-derived after the fact.
3. The report on #1128 states exactly what ran — machinery, shim
   scope, session model — and does not extrapolate beyond n=1 per arm.
4. `mlhamel/factory` is only ever read (issue bodies for the mirror,
   state re-checks); label changes, comments, sub-issues, and PRs
   happen exclusively in the stub store.
5. The trial touches no factory code: the only repo artifacts are
   this spec (and the report that lands on #1128).

## Out of scope

- No changes to team machinery, slot pool defaults, or who reviews.
- No team-mode opt-in upstream — the trial's opt-in is sandbox-only.
- No merging of either arm's PR, anywhere.
- No statistics: n=1 per arm, a smoke measurement with explicit
  uncertainty, not a performance claim.

## Report

One comment on #1128 carrying: the headline table (M1 per stage, M2,
M3, M4, M5, M6, M7 per arm), the mirror fidelity note, the preflight
probe result, and pointer lines to the raw logs. The trial PR carries
only this spec and closes #1137.
