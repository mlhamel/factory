---
type: Spec
title: Team-mode measured trial v1 — team vs single-agent on a real large issue
description: Method and metrics pre-declared for the measured trial of the assembled team-mode loop (opt-in → scout → worker slices → integrator) against the single-agent baseline on one real large factory issue (#1137).
tags:
  - team-mode
  - measurement
  - queue
  - opencode
timestamp: 2026-12-28T18:30:00Z
generated:
  at: 2026-12-28T18:30:00Z
  by: agent:drainer (issue #1137, slot 1)
status: draft
sources:
  - id: issue-trial
    resource: 'mlhamel/factory#1137'
    title: Team mode VII — measured trial vs single-agent on a real large issue
  - id: issue-parent
    resource: 'mlhamel/factory#1128'
    title: Structured team mode — scout, disjoint workers, integrator (AC5)
  - id: issue-corpus
    resource: 'mlhamel/factory#1188'
    title: Extract internal/queue/render — the corpus issue
  - id: team-mode-doc
    resource: ../docs/team-mode.md
    title: The assembled team-mode loop (authoritative protocol)
  - id: drainer-doc
    resource: ../docs/queue-drainer.md
    title: Queue drainer — env contract and pass body
---

# Spec: Team-mode measured trial v1

Method and metrics named **before any run is started** (AC of #1137: no
post-hoc redefinition). The trial runs the assembled team-mode loop on
one chosen real large issue and the single-agent baseline on the same
issue, then reports honestly against the metrics below.

## Context

#1128's measurement AC asks for ground proof: team mode versus single
agent on a real task, not a synthetic benchmark. All team-mode blockers
(#1131–#1136) are closed, so the loop exists end to end on master
`9f9cf245`: `team-mode` label opt-in → read-only scout pass →
eligibility gate → expansion into tracker sub-issues → worker slice
sessions → integrator assembling one PR (#1154), with failed-slice
autopsy (#1153). This trial is a run + report — it touches no code.

## Corpus

**Chosen issue: mlhamel/factory#1188 — "Extract internal/queue/render
(status*.go, list.go, show*.go, watch.go, logrender.go, colorize.go,
help.go)".**

Rationale, fixed before running:

- Real production decomposition work, currently open (`needs-triage`,
  P3), no unresolved external dependency in its own task body.
- Largest named-file surface of any open single-issue extraction (7
  files), so at least two genuinely disjoint slices are plausible — the
  scout's eligibility check gets its honest best case.
- Pure-move scope (no behavior change, no interface redesigns) means
  both legs can realistically reach a reviewable PR; a failed leg is
  still a valid reported result.

Entry intervention: #1188 enters the queue by this trial's dispatcher
flipping `needs-triage → agent-ready` and, for the team leg, adding
`team-mode`. The family note "flip to agent-ready only in Phase 4" is
overridden by the trial because #1137 itself is a Phase-3 measurement
task and the corpus must be a real large issue now; this override is
recorded as a human intervention (counted, M5) and is the only
process-gate deviation. No issue body text is edited.

## Method (fixed before running)

Instrument: the `factory` binary built from the trial base commit
`9f9cf245` (master), `cmd/factory`, unmodified. State root:
`$HOME/.local/share/factory/queue/mlhamel--factory/`. Auth: the
`gh-app-token` helper as the installed GitHub App, per the drainer's
normal credential chain.

**Team leg (through the assembled loop).** With #1188 labeled
`team-mode` + `agent-ready`, drain passes run the production pass body
`factory run` (the same binary the timer dispatches); passes are
invoked back-to-back manually as the timer substitute. Expected
sequence and record points:

1. Pass 1 claims #1188, routes on the `team-mode` label to the scout
   session; scout writes the team-plan fence on the issue (or the gate
   writes the fallback record — that outcome is also reported). Log:
   `issue-1188-<stamp>.log`.
2. Gate verdict → expansion mints tracker sub-issues (count recorded).
3. One pass per work attempt; worker sessions claim the sub-issues;
   worker branches land on the tracker with provenance.
4. Integrator pass assembles one PR closing #1188. PR number and CI
   state recorded (M6).
5. Any failed slice renders autopsy + next action (#1153); recorded,
   not repaired (no loop changes mid-trial).

Wall time for the leg runs from the `factory run` invocation that
starts the scout to the integrator PR's creation timestamp.

**Baseline leg (single agent, same issue).** One headless session
spawned exactly the way the pass spawns an unlabeled claim — with the
claim prompt the code builds from #1188's body — in a fresh worktree at
the same base commit `9f9cf245`, same session timeout, same model
resolution. The baseline leg produces one PR (or honestly fails).
Rationale: one issue number cannot be claimed as two legs; reusing the
drainer's own prompt + runtime keeps the engine identical.

**Deviations ledger (pre-declared; immutable after the first run
starts):**

| # | Deviation from the production drainer host | Why | Mitigates |
|---|---|---|---|
| D1 | Passes invoked by direct `factory run` calls, no systemd dispatch | `systemd-run` absent on this box; pass body is the production code path either way | M1 unaffected (pass body wall time); M5 counts each manual invocation |
| D2 | `QUEUE_SANDBOX` unset → sessions run on the host opencode path (#699 opt-out) | Docker absent on this box; production uses gvisor | Isolation differs, loop logic identical; noted in report |
| D3 | Corpus enters via dispatcher label flips, overriding the family's phase-gating note | Trial is the Phase-3 measurement; corpus must run now | Counted in M5 with justification |
| D4 | Baseline spawned directly instead of via a claim | One issue cannot be claimed twice; engine + prompt identical otherwise | M1 comparable per leg; spawn overhead excluded for both legs |

## Metrics (named before any run)

| # | Metric | Capture mechanism (portable only; `/usr/bin/time` absent) |
|---|---|---|
| M1 | Wall time, per leg and per stage | bash `SECONDS` around each `factory run` invocation and each direct spawn; stage boundaries and inter-pass gaps from the log-file stamps `issue-<n>-<YYYYMMDD-HHMMSS>.log` and GitHub PR/issue timestamps (`gh --json createdAt`) |
| M2 | Tokens / cost | Token counts only where the tooling presents them (session usage records in transcripts, `oc-tokens` where the queue itself runs it); otherwise recorded as `n/a` — never estimated |
| M3 | Merge conflicts | Conflict verdicts from the pass's review/rebase reports and `grep -c` of conflict markers/`conflict` records in session logs, per leg |
| M4 | Retries | Count of pass re-attempts per stage (re-invocations after failure), session requeues visible in logs, and sub-issue re-claims |
| M5 | Human interventions | Every action taken by the dispatcher outside the loop: label flips, each manual pass invocation, each direct spawn, env setup — counted with one-line reasons |
| M6 | PR / CI result | Per leg: PR opened (URL), `gh pr checks` states at report time, review state; a missing PR is the honest result |
| M7 | Loop-stage completion (team leg) | Checklist: scout draft → gate verdict → sub-issues minted (count) → worker slices landed (count) → integrator PR; partial = reported as |

## Honesty rules

- Metrics above are fixed; no redefinition after the first run starts.
- No change to the loop, its code, or its configuration to improve the
  numbers mid-trial; findings are reported, fixes filed separately.
- A failed or partial leg is a valid reported result; causes recorded
  from the logs, not from memory.
- Cost is reported only when the tooling presents it; else `n/a`.

## Acceptance criteria

- [ ] This spec exists with method and metrics named before the run.
- [ ] Trial report exists comparing team vs single-agent wall time,
      tokens/cost (else `n/a`), conflicts, retries, human
      interventions, and the PR/CI result for #1188.
- [ ] Headline numbers are posted in a comment on #1128 linking the
      report.
- [ ] No code touched by the trial (run + report only).

## Out of scope

Automating recurring measurement runs (later), changing team-mode
semantics to fix trial findings (file separately from trial results).

## Citations

- #1137 — the trial task and its exact metrics list.
- #1128 — parent; headline-comment target (AC5).
- #1188 — corpus issue.
- docs/team-mode.md — loop protocol; docs/queue-drainer.md — env
  contract; specs/measure-eval-v1.md — spec convention.
