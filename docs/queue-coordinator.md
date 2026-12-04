# per-issue coordinator spike (V1)

Issue #169 asks whether a queued issue should get its own coordinator
session — one that partitions the work, spawns N coders in parallel,
integrates their output, then hands the integrated diff to a reviewer —
instead of the drainer's fixed one-session-per-issue prompt template
(`internal/queue/prompt.go`). This document records the V1 mechanics as
exercised on a real issue rather than a synthetic one, the measurements
taken during the run, what the layered gates caught, when the mode
helps, the V2 sketch and the go/no-go call. It follows the format of
the earlier drainer spike (#98 → `docs/queue-drain-go.md`).

## The trial

Issue #158 — the GitHub App cannot push commits touching
`.github/workflows/*` (GH006 403), so agent sessions must hand those
commits to a human — was chosen as the trial because it behaves like
the issues this mode is meant for: it partitions into four genuinely
independent chunks with disjoint file ownership, the products are docs
and a tooling helper (no production code at risk), and each chunk has a
one-sentence interface the coordinator could fix before any code was
written.

## What the trial delivered

Five commits on `feat/agent-ci-handoff-2026-12-03`, one per chunk plus
the changelog fragment:

| commit    | subj                                                      | product                                             |
| --------- | --------------------------------------------------------- | --------------------------------------------------- |
| `107b872` | docs(github-app): document the workflow-file handoff      | +29, GH006 section + rejected-alternative rationale |
| `b9fdccc` | docs(packaging-skill): add the handoff recipe             | +39, recipe + fenced-diff exception note            |
| `5066fb1` | docs(threat-model): record the no-workflow-scope boundary | +15, security property                              |
| `d712f2f` | feat(oh-patch): emit the human handoff block              | 95 lines, mode 100755, shellcheck-clean             |
| `58db348` | docs(changelog): fragment for d712f2f                     | fragment                                            |

The trial's work product ships as its own PR (`Closes #158`); this
document ships as the spike PR (`Closes #169`). Neither is merged by
the agent.

## How V1 works

- **Coordinator** is the session itself. The mode lives entirely in the
  trial issue's body ("prompt variant, zero infra") — the drainer's
  shared prompt template and the queue binary are untouched.
- **Coders** are four `general` sub-agents spawned in parallel in the
  same checkout, each owning strictly disjoint files. Interfaces were
  fixed upfront by the coordinator: section names, the cross-references
  between chunks, and the CLI contract
  `oh-patch <branch> [--base <ref>] [--patch-only]` with its exit
  codes.
- **Reviewer** is a `review` sub-agent run over the integrated diff
  once all chunks were accepted.
- **Integration** is coordinator-authored: per-chunk diff review, the
  executable bit the helper's new file needed, smoke checks of the
  helper's exit contract, `prek`, `make test`, then one commit per
  chunk in `<type>(<scope>): <subject>` form.

## Measurements

- **Wall-clock, coding phase:** 22:38:29 → 22:41:37 = 3 m 08 s for all
  four chunks, spawned concurrently.
- **Conflicts:** zero across the partition — the only integration moves
  beyond review were the executable bit on the helper and the
  coordinator fixes from the reviewer's findings.
- **Suite-first-try:** `make test` green on its first run after
  integration, zero iterations: 147 node tests (83 + 48 + 16), 171
  shell tests, 9 helper unit tests, Go 4/4 packages. The only
  first-try failure anywhere was a lint hook (see the gates).
- **Tokens** (via `oc-tokens --days 1`, the trial's day): the coder
  role is cleanly isolable — the four `general` sub-agents total
  125,068 input / 79,980 output / 933,568 cache-read tokens. The
  reviewer session cannot be isolated from the 45 `review` sessions of
  the same day (day average 30k in / 11k out), and the coordinator sits
  inside the day's `build` aggregate — per-session attribution is a V2
  item.
- **Comparator** (the same session's immediately preceding
  single-agent change, PR #219, comparable scale):

| metric     | coordinator trial (#158)              | single agent (PR #219) |
| ---------- | ------------------------------------- | ---------------------- |
| commits    | 5 (4 chunks + fragment)               | 4                      |
| files      | 4                                     | 3                      |
| diff       | +185 / −0                             | +26 / −6               |
| wall-clock | coding 3 m 08 s, 4 chunks in parallel | not reconstructable    |

An ironic datapoint: PR #219's own diff includes
`.github/workflows/changelog.yml` — the single-agent reference run
collided with the exact subject of the trial issue.

## What the gates caught

Two catches, one on each axis — the strongest signal of the spike:

1. **Deterministic hook over model.** The first `prek` run failed
   MD018: chunk D produced a paragraph line starting `#154 —`, which
   markdown parses as an ATX heading. Neither the coder nor the
   coordinator's per-chunk review saw it. The hook is the net that
   does not blink, and it is cheap.
2. **Model review can be plausible and be wrong.** The reviewer
   proposed hardening the ref validation to
   `git rev-parse --verify --quiet -- "${1}^{commit}"`. That form makes
   git treat the argument after `--` as a pathspec: the helper's smoke
   test for a valid branch returned "unknown ref" (exit 2) where the
   original returned the commit. The adopted fix is
   `--end-of-options`. The reviewer's reasoning was sound-sounding and
   empirically wrong — the smoke gate caught it in seconds.

A third catch rounds the picture: chunk B self-intercepted its fenced
diff block against the packaging skill's no-triple-backticks rule and
added the exception note unprompted. Net reading: per-chunk model
review, coordinator integration, deterministic hooks and the suite are
four non-subsumable nets; in this trial each demonstrably caught at
least one miss the others let through.

## Known limitations

- Per-role token attribution is incomplete (above); per-session capture
  is the first V2 item.
- Two reviewer nits were accepted, not fixed: the helper's banner
  lookup resolves its root via `BASH_SOURCE`, so invoking it from a
  subdirectory can miss the banner (cosmetic), and the default base
  `master` is hard-coded in the usage/diagnostic string.
- The comparator's wall-clock is not reconstructable, so the latency
  claim stays qualitative.
- Nothing automates partition-and-spawn: writing the partition and the
  interfaces by hand is the coordinator's real work in V1.

## When it helps

The mode earns its overhead when, before any code is written, an issue
meets all of: at least three independent chunks; disjoint file
ownership possible; interfaces expressible in one sentence each; and a
product that tolerates a coordinator-authored integration pass (docs,
tooling, multi-file features). It does not pay for single-chunk fixes
(the drainer's current template), changes that cross the same files, or
work whose chunks need each other's live context.

## Effort estimate for V2

Grounded by this spike (the trial ran with zero infra changes):

| work                                                                                 | estimate |
| ------------------------------------------------------------------------------------ | -------- |
| opt-in detection + adaptive template selection in `internal/queue/prompt.go`         | 0.5 d    |
| coordinator role wiring in the drainer (spawn, integrate, reviewer) + hermetic tests | 1.0 d    |
| per-role observability (per-session token/time capture, #144 status hooks)           | 0.5 d    |
| docs, flags and shell-parity tests                                                   | 0.5 d    |

Total ≈ 2.5 d opt-in only, with the production queue contract
unchanged.

## Recommendation

**Conditional go.** Not as the drainer's default — the queue's fixed
template stays for the single-chunk majority (the spike's own
constraint: coordinator mode never becomes the default). As an opt-in
variant the trial showed real value: four chunks landed in parallel
with zero conflicts, the suite was green on the first try, and the
layered gates caught two independent classes of miss — a deterministic
hook that outran both a coder and the coordinator, and a smoke contract
that outran a plausible-but-wrong reviewer fix. Keep V1 as the
prompt-variant ritual for partitionable issues, run two to three more
opt-in trials to test the "when it helps" criteria, and only then
decide whether the ~2.5-day V2 (adaptive selection in the queue prompt
plus per-role observability) is worth building. The merge authority
stays with the human in every mode.
