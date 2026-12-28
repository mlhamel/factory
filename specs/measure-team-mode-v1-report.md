# Measurement report: team-mode vs single-agent (v1)

- **Spec (frozen pre-run):** [specs/measure-team-mode-v1.md](measure-team-mode-v1.md), committed `50c50be5` before any leg dispatched
- **Corpus:** mlhamel/factory#1198 — "Run reproducibility: record model+digest and skill/prompt version per run"
- **Base:** `9f9cf245` (= origin/master tip at trial start), both legs, throwaway worktrees under `/tmp/opencode/trial1137/`
- **Date:** 2026-12-28 · **Run by:** agent-queue drainer session (issue #1137)

## Method (as executed)

- **Leg T (team):** scout (read-only survey → one ` ```teamplan ` fence) → gate judgment by the drainer applying `internal/teamplan/validate.go`'s schema + error classes → worker per slice in its own worktree/branch (owned paths only, frozen field-name contract) in the plan's DAG order → integrator (merge in plan order, conflict count via `git diff --name-only --diff-filter=U`, build + scoped tests). Timeboxes per spec: scout ≤25m, worker ≤75m, integrator ≤30m.
- **Leg B (baseline):** one agent, whole issue, one worktree, issue text verbatim, no plan/contract/field-name leakage. Box ≤120m.
- Legs run strictly sequentially, never merged anywhere — **trial-discard policy** (scratch branches `scratch/trial1137-*`, deleted work; no PR from either leg).

## Headline numbers

| Metric (frozen pre-run)                                            | Leg T — team                                                                                                                                         | Leg B — single agent                                                                                                                                            |
| ------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Wall time (dispatch → last phase done, incl. notification latency) | **1348 s** (scout 104 · s1 ~522 · s2 645 · integrator 56)                                                                                            | **923 s**                                                                                                                                                       |
| Wall ratio                                                         | 1.46× baseline                                                                                                                                       | 1.0× (reference)                                                                                                                                                |
| Cost / tokens                                                      | **n/a** — legs ran as drainer-subagent sessions, not factory queue runs; no `costs.jsonl` records, no token meter exposed                            | **n/a** (same)                                                                                                                                                  |
| Merge conflicts (integrator)                                       | **0 files** (both merges fast-forward; partly by construction — plan DAG `blocked_by: s1` forced sequential lineage)                                 | n/a (no integration phase)                                                                                                                                      |
| Retries                                                            | **1** (gate parse-fail on raw fence: `roles` as strings, `acceptance` as string → schema-conformance re-emit, content unchanged)                     | **0**                                                                                                                                                           |
| Human interventions (drainer as surrogate)                         | **2** (gate parse-fail reroute; s1 stop-condition-(a) deviation ratified by planner)                                                                 | **0**                                                                                                                                                           |
| PR/CI result                                                       | **n/a** — trial-discard policy by construction                                                                                                       | **n/a**                                                                                                                                                         |
| Diff size                                                          | +775/−54 (11 files; ~448 lines are tests)                                                                                                            | +371/−124 (10 files)                                                                                                                                            |
| Tests                                                              | 9/9 new (s1) + 4/4 identity fns (s2) + integrator 17/17 scoped; full `make test-go PKG=./internal/queue` green per worker                            | 27/27 targeted + full package suite `ok 124.9s` exit 0; build/vet/gofmt clean                                                                                   |
| #1198 acceptance criteria (self-assessed)                          | all three met: record fields on both structs; footer + per-issue `--json` + rollup surfaces; `sha256:<12hex>` prompt identity comparable across runs | all three met: record fields set at terminal record sites; stats prompt row + first-12-hex cell + live inference; sha256 template digest comparable across runs |

## Findings (honest)

1. **Single agent won wall time, 923 s vs 1348 s.** Team overhead was real but modest in absolute terms (~7 min): scout 104 s + integrator 56 s + one gate retry + two notification handoffs. Under this orchestration team mode paid for separation of record-side/read-side with ~1.46× wall.
2. **Team mode produced cleaner separation, same functional outcome.** The team leg confined each slice to disjoint owned paths (s1: cost/run/review/teamgate/prompt; s2: stats/rollup) with a frozen field-name contract; the baseline freely edited 10 files including broad `review.go` (+86/−) and a new `respond.go` path. Both self-report meeting all three acceptance criteria; neither invented a model digest (none obtainable — honest `n/a` on both sides).
3. **The gate caught a real defect class.** The scout's first fence was semantically sound but failed `teamplan.Plan` unmarshalling (two JSON type drifts) — exactly the fallback case `validate.go`/fallback machinery exists for. One counted retry fixed it. This is the strongest pro-team signal: decomposition errors are visible and repairable, but each repair is a wall-time + intervention cost single agents never pay.
4. **Conflicts 0, but partly by construction.** The plan's `blocked_by: s1` made s2 code on top of s1's tip, so integration fast-forwarded with zero conflict files. A parallel-worker plan with disjoint ownership might not integrate this cheaply. Recorded, not hidden.
5. **Two deviations/notes for future runs:** (a) s1's worker consulted stop-condition (a) and continued with package-state capture inside owned files instead of stopping for a re-slice — planner ratified it (no ownership breach); the stop-condition's threshold ("more than plumbing one value") is softer than a validator and needs a sharper rule. (b) The plain aggregate `--json` has no per-session lens (per-issue doc only) — a contract the scout could not have known; workers discovered it, plan did not predict it.

## Limitations (material)

- **Surrogate orchestration:** legs ran as drainer-session subagents mirroring queue routing, not the real scheduler + teamgate binary path. The gate was the drainer applying `Plan.Validate`'s classes, not the shipped `factory` command. Scheduler/teamgate binary behavior is untested by this trial.
- **Wall times include notification/latency between subagent handoffs** — a per-phase constant cost the real loop may amortize differently in either direction.
- **Sequential legs; workers sequential per the plan's DAG.** No parallel-worker wall benefit was measured (or promised by the chosen plan).
- **n = 1** per leg, one issue, one model, one host. Directional, not conclusive; do not extrapolate to the scheduler's routing.
- Cost n/a: the trial could not meter tokens for either leg.
- Drainer acted as human surrogate: "human interventions" here counts drainer decisions, not real human time.

## Artifacts

- Spec: `specs/measure-team-mode-v1.md` @ `50c50be5` (frozen before dispatch)
- Raw metrics: `/tmp/opencode/trial1137/metrics.tsv` (append-only, both legs, format `leg/phase/metric/value/note`); scout fence + verdict: `/tmp/opencode/trial1137/legT-plan.md`; conflict probes: `int-conflicts-m{1,2}.txt`
- Branches (trial-discard, never merged): `trial/measure-team-mode-v1-20261228` (spec + this report), `scratch/trial1137-s1` (`1151ed45`), `scratch/trial1137-s2` (`ccf6b1f7`, contains s1), `scratch/trial1137-base` (`ffa7d24f`)
