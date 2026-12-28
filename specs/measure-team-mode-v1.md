---
type: Spec
title: Team-mode trial v1 — measured team vs single-agent on a real issue
description: Pre-registered method and metrics for the #1137 measured trial — team-mode loop vs single-agent baseline on one real factory issue, portable timing only, honest result recording incl. partial/failed legs.
tags:
  - team-mode
  - measurement
  - trial
  - queue
timestamp: 2026-12-28T15:10:00-05:00
generated:
  at: 2026-12-28T15:10:00-05:00
  by: agent:mlhamel-factory (queue drainer session for #1137)
status: active
sources:
  - id: team-mode-doc
    resource: ../docs/team-mode.md
    title: Team mode — the assembled loop
  - id: issue-1137
    resource: https://github.com/mlhamel/factory/issues/1137
    title: Team mode VII — measured trial vs single-agent on a real large issue
  - id: issue-1128
    resource: https://github.com/mlhamel/factory/issues/1128
    title: Structured team mode — scout, disjoint workers, integrator (parent tracker)
  - id: teamplan-validate
    resource: ../internal/teamplan/validate.go
    title: teamplan Plan.Validate — the gate's plan classes
  - id: measure-eval-v1
    resource: measure-eval-v1.md
    title: Prior measurement-spec convention
trial_base: 9f9cf245
---

# Spec: Team-mode trial v1 — team vs single-agent on a real issue

This is the pre-registered protocol for factory #1137's measured trial.
Method and metrics below were **frozen before any leg ran**; no metric is
redefined after the fact, and a failed or partial team run is reported as
such — it is a valid result. The trial is measurement only: it produces
this spec, one report file, and comments; any code it exercises lives in
throwaway worktrees that are never merged (trial-branch discard policy).

## Context

Factory #1128's assembled loop is live: the `team-mode` label routes a
read-only scout whose drafted `teamplan` fence is judged by the gate
(`internal/teamplan/Plan.Validate` semantics — ≥2 slices with declared
ownership, overlaps only under a frozen interface, acyclic DAG with a
consistent integration order), eligible issues expand into real worker
sub-issues, and once every slice lands the tracker arms the integrator
that assembles the branch. What nobody has measured is whether that
assembly beats one agent on the same work.

## Corpus — recorded choice (made before the run)

**Issue #1198 — "Run reproducibility: record model+digest and skill/prompt version per run."**

Why this one: it is a real, open, zero-dependency factory issue of
measurable size, and its surfaces decompose the way team mode assumes —
a record side (per-session emission of model+digest and the
skill/prompt version into existing session/cost records) and a read
side (an existing surface such as `factory stats` / the costs.jsonl lens
showing those fields), which meet at a narrow contract (the field names)
that a frozen interface can cover. Alternatives were rejected for
cause: the extraction family (#1183–#1189) is large but its slices
collide on shared package boundaries — the gate would most likely record
a fallback verdict and the trial would never exercise workers; #1191 is
blocked by a tracker; #1200/#1199 are single-surface install/architecture
work; #1202 is a human ops task.

## Method (frozen before the run)

Two legs, both starting at the same `trial_base` commit (9f9cf245),
each in its own throwaway git worktree (slice isolation mirrors the
queue's slot worktrees):

- **Leg T — team leg.** Mirrors the assembled loop phase-by-phase with
  each phase timed separately:
  1. *Scout* — one read-only session surveys the corpus issue and
     drafts one team plan in a ` ```teamplan ` fence (slice ids, title,
     owned paths, blocked-by edges, frozen interface, integration
     order).
  2. *Gate* — the drainer session judges the drafted plan exactly by
     the shipped validator classes (roles, slice ids, ownership claims,
     overlap only under a frozen interface naming exactly two slices,
     no cycles, integration order consistent with the DAG) and records
     an eligibility verdict with the reason. A not-eligible verdict
     ends leg T there and is itself the reported result.
  3. *Expansion/workers* — each eligible slice is dispatched to one
     worker session in its own worktree/branch, instructed to implement
     only its owned paths and honor the frozen interface contract.
  4. *Integrator* — slice branches merge in the plan's integration
     order into a trial-integration branch; conflicts resolved there;
     build + scoped targeted tests run (never the full suite — trial
     discard policy); integrated diff recorded.

- **Leg B — baseline.** One single agent session, whole issue, one
  worktree, no decomposition, same acceptance criteria of #1198.

Sessions are dispatched by the drainer session's subagent orchestration —
a mirror of the queue's routing, not the scheduler itself. That
limitation is recorded verbatim in the report: phase routing, claim and
relabel mechanics were not exercised.

### Timeboxes (named before the run)

A phase exceeding its box is stopped and the leg reported up to that
point: scout ≤ 25 min; each worker ≤ 75 min; integrator ≤ 30 min
(including conflict resolution); baseline ≤ 120 min. Retries are
counted, not hidden: a failed dispatch may be re-dispatched once and
the retry is recorded.

## Metrics (frozen before the run)

Captured per leg, and per team-phase where marked:

1. **Wall time** — portable integer-second arithmetic only (the drainer
   host has no `/usr/bin/time`): for phases the drainer session wraps
   in the shell, bash `SECONDS`; for tool-dispatched phases, `date +%s`
   deltas between dispatch and completion timestamps. Both are
   bash-native integer arithmetic; nothing else is used.
2. **Token/cost** — only when a leg emits a cost record the drainer can
   read (`factory stats` / `costs.jsonl` after the leg); when not
   readable for a leg, reported as `n/a` (the issue mandates "when
   known", never estimated).
3. **Merge conflicts** — count of conflicted files at integrator merge
   (`git diff --name-only --diff-filter=U` during the merge step);
   `n/a` for the baseline leg by construction.
4. **Retries** — count of re-dispatched or re-executed phases per leg.
5. **Human interventions** — count of drainer-session corrections to a
   leg beyond a counted retry (the drainer session acts as the human
   surrogate; every intervention is logged and counted).
6. **PR/CI result** — `no PR/CI — trial-discard policy` by construction;
   recorded as such rather than skipped, since the trial never merges
   (trial acceptance criterion: the trial touches no code).
7. **Diff quality (self-assessed, labeled as such)** — `git diff --stat`
   per phase and per leg, plus a pass/fail checklist against #1198's
   three acceptance criteria on the integrated (T) and baseline (B)
   diffs; the assessor is the drainer session and the report marks it
   self-assessed.

Capture plumbing: a per-trial scratch directory `/tmp/opencode/trial1137/`
holds `metrics.tsv` (append-only, one line per observation:
`leg<TAB>phase<TAB>metric<TAB>value<TAB>note`) and leg transcripts; the
report file transcribes it.

## What gets published

- Full results + honest accounting → `specs/measure-team-mode-v1-report.md`
  (this repo), linked from the #1137 PR.
- Headline numbers (the 7 metrics condensed, both legs) → one comment on
  #1128 linking the report.

## Out of scope

Automating recurring measurement runs; changing team-mode semantics to
fix whatever the numbers show (that is a separately filed defect);
exercising the scheduler/relabel machinery itself.
