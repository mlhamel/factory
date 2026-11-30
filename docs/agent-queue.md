# Agent task queue

The queue is the set of open issues labeled `agent-ready` in the repo
where the work happens. One issue = one task. The agent picks a task
up, works it on a dated topic branch, and ships it as a PR that closes
the issue. The human triages, reviews, and merges — the agent never
merges.

This is stage 1 (manual pickup). Stage 2 — a drainer that picks tasks
up on its own — is sketched at the bottom and not built yet.

## Labels

| Label           | Meaning                                           | Moved by        |
| --------------- | ------------------------------------------------- | --------------- |
| `agent-ready`   | Triaged, in the queue, ready to be picked up      | human           |
| `agent-working` | A session has claimed it (prevents double pickup) | human (stage 1) |
| `needs-human`   | The agent is blocked — see its report             | human (stage 1) |

Labels are the queue's state. No other tracker: no TODOs.md entry per
task, no side list. The PR body says `Closes #N`, so the issue closes
at merge. The three labels live in `.github/labels.yml` and are synced
by `.github/workflows/labels.yml` (crazy-max/ghaction-github-labeler,
`skip-delete: true`) — edit the YAML, never the labels by hand in the
GitHub UI.

## Triage — what makes a good agent task

Good: small, well-specified, verifiable. One repo, one concern.
Acceptance criteria that can be checked (tests to add or keep green).
No secrets, no credentials, nothing that needs a human decision
halfway through.

Bad: vague exploration, open-ended design, multi-repo refactors,
anything whose "done" cannot be written down, work on `master`
itself. Park those or split them until they fit the shape above.

The human triages: an issue becomes `agent-ready` only when its
template is filled in and the task fits the shape above.

## Pickup (stage 1, manual)

1. List the queue: `gh issue list --label agent-ready` (or the
   GitHub UI), pick one, label it `agent-working`.
2. Start an opencode session in the repo and tell it to take the
   issue — paste the issue body into the session (the agent cannot
   read issues yet; see Permissions below).
3. The agent works the task: for anything non-trivial it loads the
   `planning` skill, plans in the task tracker, and waits for approval
   before building (see `opencode/AGENTS.md`). Then it implements,
   runs the tests and the linter, and shows the diff.
4. The agent suggests shipping (see `opencode/AGENTS.md`) and, when
   the human says yes, commits on a dated topic branch, pushes, and
   opens the PR with `Closes #N` in the body (see
   `opencode/skills/packaging/SKILL.md`).
5. The human reviews and merges. The issue closes at merge.

## Blocked

When the agent cannot finish — missing information, a failing test it
cannot fix within the task's scope, a decision only the human can
make — it stops and reports in the session exactly what it tried and
what is missing. It does not loop, does not force-push, does not
merge, and does not re-label anything. The human moves the issue to
`needs-human` (or back to `agent-ready` once the missing piece is
supplied).

## Permissions — the one open decision

The GitHub App today has repository `contents: write` and
`pull_requests: write` only. That covers pushing branches and opening
PRs, but not issues: reading an issue needs `issues: read`, and
claiming it, commenting on it, or moving its labels needs
`issues: write`.

Until that is granted (a human step, in the App's GitHub settings),
stage 1 runs with the human as the label mover and the issue body
pasted into the session — the agent never touches issue state. The
trade-off is deliberate: keep the App's permissions minimal until the
queue proves itself, then expand them for stage 2.

## Visibility

- `gh issue list --label agent-ready` — the queue
- `gh issue list --label agent-working` — in progress
- `gh issue list --label needs-human` — blocked

A `make queue` command across repos is a later step, once the queue
runs on more than this repo.

## Stage 2 (later): the drainer

A cron on the PC lists `agent-ready` issues, takes the oldest, marks
it `agent-working`, and launches one headless `opencode run` session in
the repo — one task at a time, behind a lock, with a timeout. On
failure the session reports and the issue goes to `needs-human`. Needs
`issues: read` + `issues: write` on the App, and a runner that starts
sessions on the PC. Not built yet; stage 1 has to prove the shape
first.

## Other repos

The template and the labels copy over as-is: add
`.github/ISSUE_TEMPLATE/agent-task.md` and the three labels to any
repo the App is installed on. The queue is per repo — the work stays
where the code lives.
