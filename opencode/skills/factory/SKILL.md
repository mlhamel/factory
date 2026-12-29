---
name: factory
description: Maintenance playbook for this repo — regenerate the Aptfile, refresh the Brewfile, bump hook revisions, and the lint/commit flow for every change
---

# factory maintenance playbook

The repo lives at `~/src/github.com/mlhamel/factory` (deployed to
`~/.config/opencode` via symlink). Load this skill when working on the repo
itself.

## Repo map

- `opencode/` — opencode config (agents, commands, skills, plugins); `README.md` there documents architecture
- `apt/` — Debian/Ubuntu packages; `homebrew/` — macOS packages
- `test/` — node:test suites for the plugins + bash harness for the bootstrap scripts (see `test/README.md`)
- `setup.sh` — fresh-machine bootstrap; `opencode/setup-director.sh` — Director install
- `CHANGELOG.md` — dated change log.
- `docs/agent-queue.md` — the agent task queue protocol (one GitHub issue = one task).
- `.pre-commit-config.yaml` — hooks (markdownlint, shellcheck, prettier, hygiene)

## Every change: the flow

1. Edit files.
2. Run hooks: `prek run --files <changed>` (fast) or `prek run --all-files`.
   Missing prek? `uv tool install prek` — setup.sh does the same at bootstrap.
3. Commit — the pre-commit hook runs the same hooks; if a hook auto-fixes a
   file, the commit aborts → `git add` the fixes → commit again.
4. Add the changelog fragment — never hand-edit `CHANGELOG.md`; the
   changelog GHA folds the `changelog.d/` fragments into it on every
   push to `master` (`.github/workflows/changelog.yml`), so parallel
   PRs cannot conflict on the changelog. Commit the change first, then
   add its fragment as a second commit on the same branch: the file is
   `changelog.d/YYYY-MM-DD-<short-hash>.md` — the change commit's local
   date and short hash — and its body is the entry block exactly as it
   should appear in `CHANGELOG.md`: a leading dash, the hash in
   backticks, then an em dash — the lead ``"- `<hash>` — "`` — wrapped
   at 80 columns, with no `##` heading (the fold derives the date
   section from the filename). Mint the hash in the
   rebase-then-hash-then-fragment order: rebase onto the latest
   `master` before the change commit, commit it, then take the hash —
   a rebase changes a short hash, so a fragment minted before the
   final commit names a dead commit. Stale-fragment repair rules and
   the fold's reachability warning live in `opencode/AGENTS.md`
   ("Changelog fragments"). Prettier and markdownlint both lint
   `changelog.d/*.md` through the pre-commit hooks; `make changelog`
   folds locally as a fallback only.
5. PR flow: push the dated topic branch and open the PR with `gh pr create` when the
   human asks to ship; pushing/merging `master` directly is always the user's action.
   When later editing an existing PR body, preserve the issue-closing keywords
   from the current body (`Closes #N` / `Fixes #N`) — GitHub evaluates them only
   at merge time, so dropping them leaves the issue open after the merge.

## Agent task queue

Work enters through GitHub issues: one issue =
one task, template `.github/ISSUE_TEMPLATE/agent-task.md`, lifecycle
labels `agent-ready` → `agent-working` → `agent-done` → PR (`Closes #N`) plus ONE
short summary comment on the issue → `needs-human` when blocked.
Manual human verification is never hidden inside agent work: a
criterion the agent cannot check (listening, hardware, visual
validation, or access to a machine or account it lacks) becomes a
separate verification issue — search first and reuse an existing
verification issue instead of filing a duplicate — a `needs-human`
sub-issue of the parent when one exists, blocked by the work issue
or its PR, carrying a short checklist and the evidence expected —
and the work issue keeps only what the agent can verify. PR review
and merge alone are not manual verification.
Questions block differently: sessions are headless, so the interactive
question tool never runs — at the bar (the answer materially changes
the work and cannot be assumed), ONE `**Question for the human:**`
comment + WIP branch push + `needs-human` + stop; the human answers in
the thread (keycap emoji `2️⃣`, plain option number, compact
`Q1: 2️⃣, Q2: 1️⃣` form or prose) and a resume session continues on
the same branch (`docs/agent-queue.md`, "Questions").
Out-of-scope discoveries that meet the bar (real bugs, security
issues, broken invariants, things that will bite later) become new
GitHub issues in the same repo — search the open issues first, file
unlabeled at wrap-up, and when in doubt mention it in the summary
comment instead (`docs/agent-queue.md`, see #77). Every queue session
ends with a short self-reflection pass: once the PR is open, list what
went well (≤3 bullets) and the friction (≤3 bullets, each naming a
concrete place and cost; nothing to report → say so in one line).
Friction alone does not clear the filing bar: a whole session files
at most 2 new issues — discovery + reflection + PO review combined —
and only findings that clear the bar (work blocked, bug with a
reproduction, or the human explicitly asked); everything else goes
to the PR body's `Observations` section, one line each stating what
it is and why it was not filed. A friction item that also clears
the bar files a triage-labeled issue
(`--label needs-triage`, agent-task template: friction + cost +
improvement) — search the open issues first, and an item that
qualifies as both discovery and reflection counts as a discovery,
filed once. The ONE summary comment gains a reflection section with
links to the filed issues and is posted only after they exist;
the reflection never delays the `agent-working` → `agent-done` swap.
The same wrap-up runs the PO review: the passed-on list (issue
out-of-scope items + adjacent ideas, one-line why each) is judged
against the worked repo's own goal (explicit `## Goal`/`Goal:` statement
first, else the README + AGENTS.md inference, never a hardcoded factory
goal); worthy items go to the PR body's `Observations` section
unless they also clear the filing bar and the session-wide budget
still has room — only then they file `needs-triage` backlog issues
from the agent-task template, marked as PO-review
origin with the goal-fit line, deduped search-first, while dropped
ideas and a short goal-fit note on the PR land in the summary's PO
section. Advisory only: it never blocks the PR or the label swap, and
it does not double-file with discovery or reflection.
The protocol lives in
`docs/agent-queue.md` — read it before taking a queue task. Stage 2 is
live: the drainer (`factory run`, a systemd timer every 5
min on the PC) claims the oldest `agent-ready` issues into free slots
(up to `QUEUE_MAX_PARALLEL`, default 2) and runs one headless
`opencode run` session per slot in its own detached git worktree —
the main checkout never leaves `master` — then attaches the session
log to the issue as an artifact (`Agent session log <stamp>`; needs
gh >= 2.103.0); before claiming, each pass also watches the open queue
PRs for new human review input and launches a review session on the
PR head branch (address, push to the same branch, reply to every
thread, never merge — one comment processed exactly once via a
watermark); re-run every human review input on an open PR by hand
with `factory review N` (see `docs/queue-drainer.md`,
"Review loop"); an opt-in signal responder
(`factory respond install`, ~60s loop on the PC) reuses the
same check and watermarks to pick review input up in about a minute
— the drain pass's default interval — and reacts to merge conflicts
and failing CI checks on the open queue PRs the same way
(see `docs/queue-drainer.md`, "Signal responder");
install it with `factory install`, observe it with
`factory status / list / logs / show` (see
`docs/queue-drainer.md`); hand a human-blocked
issue back to the queue with `factory resume N [MESSAGE…]` —
relabels `needs-human` → `agent-ready`, folds answered clarification
rounds into the body (parsed picks restated, one 👍 reaction per
answer comment, `📝` receipts posted), and,
with a message, appends it as a retry note to the end of the issue
body (`docs/queue-drainer.md`, "Resume a blocked issue"). The App has
`issues: read` + `issues: write`, so an agent session can read, claim,
and label issues itself (`gh-app-token gh issue ...`).

## Tests

Run both suites before committing a change to a plugin or a script:

```bash
node --test test/plugins/*.test.js   # plugin suites (node 18+)
bash test/shell/run.sh               # bootstrap scripts (scratch HOME + stubs)
```

New plugin behaviour gets a case in `test/plugins/` on the mock ctx;
new bootstrap-script behaviour gets a case in `test/shell/run.sh`
(stub the new binary, never the real HOME). See `test/README.md` for
what is covered and what is deliberately not.

## Regenerate the Aptfile (after apt install/remove on this machine)

```bash
~/factory/apt/generate.sh    # dump + filter (base/essential, lib* runtime, exclude.txt)
~/factory/apt/generate.sh --check   # verify no drift
```

Review the diff — the filters are heuristic (dpkg priority/essential,
`^lib` without `-dev`, `apt/exclude.txt`). Add machine-specific packages to
`exclude.txt`, not by hand-editing the Aptfile.

New third-party apt repo needed? Add it to `apt/sources.sh` (deb822
`.sources` preferred; idempotent guards; keyrings to `/etc/apt/keyrings`).

## Refresh the Brewfile (on the Mac)

```bash
cd ~/factory && make brew-bundle-update   # = brew bundle dump --file=homebrew/Brewfile --force
```

## Bump hook revisions

Edit `.pre-commit-config.yaml` `rev:` fields to the latest tags, then:

```bash
prek run --all-files   # recreates envs; fix any fallout the bumps surface
```

## CI

`.github/workflows/lint.yml` runs `prek run --all-files` on push/PR via
`j178/prek-action`, plus a `test` job (`node --test test/plugins/*.test.js`
and `bash test/shell/run.sh`). Do NOT add `apt/generate.sh --check` to CI — it diffs
against the machine's installed packages and would always fail on a runner.

## Conventions

- Shell scripts: bash, `set -euo pipefail`, `--dry-run` mode where the action
  is invasive, idempotent guards for anything re-runnable.
- Docs: READMEs explain why/how for humans; agents' behavior lives in
  `opencode/AGENTS.md` + skills, not duplicated into READMEs.
- No comments in code unless the user asks (existing comment blocks explain
  non-obvious design — leave them).
- Never commit secrets; vendor keyrings are fetched at runtime, never stored.
