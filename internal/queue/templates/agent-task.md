---
name: Agent task
about: A task for an agent session, picked up from the queue (see docs/agent-queue.md)
title: ""
---

## Context

<!-- Why this task exists. Background, links to related issues, docs, or code. -->

## Task

<!-- What the agent should do, concretely. One task per issue. If the task asks to measure timings or counts, name the method here: bash `SECONDS` arithmetic around the run, the tool's own summary line (e.g. cargo's `Finished 'test' profile ... in Xs`), suite counts via `grep -c`, totals via `cargo test ... -- --list`. Never assume `/usr/bin/time` — it is absent on the drainer host (exits 127). -->

## Dependencies

<!-- Hard ordering between issues: ONE machine-readable line per
     blocker, "Blocked by #N (reason)". Only that phrasing registers —
     the drainer and `factory show --tree` parse exactly "blocked by #N"
     (case-insensitive) through ParseBlockedBy; "depends on #N" or a
     bare "relates to #N" is invisible to them. Pickup skips an issue
     whose blocker is still open; a blocker counts as landed once the
     issue is closed or the PR is merged. -->

## Acceptance criteria

<!-- The definition of done. Checkboxes the reviewer ticks at the PR.
     When a criterion pins expected CLI output, express positions as relative
     order or ranges ("tagline before usage", "within a few lines") — never
     absolute line numbers, which drift on render changes. A criterion only
     a human can verify — listening, hardware, visual checks, or access to
     a machine or account the agent does not have — does not belong in this
     list: file it as a separate verification issue (a `needs-human`
     sub-issue of the parent, blocked by this issue, carrying a short
     checklist and the evidence expected) and keep only what the agent can
     verify here. Reviewing and merging the PR is not manual verification. -->

- [ ]
- [ ]

## Constraints

<!-- Files in scope, files out of scope, commands to run, tests to add or keep green. -->

## Out of scope

<!-- What the agent must NOT do. -->
