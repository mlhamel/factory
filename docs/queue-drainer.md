# Queue drainer

The drainer is stage 2 of the agent task queue
(`docs/agent-queue.md`): it picks `agent-ready` issues up on its own
and runs one headless `opencode run` session per task, on the PC, on
a timer. The human still triages, reviews, and merges — the drainer
only moves work from the queue into a session and ships the PR.

## Install (on the PC)

Prerequisites, in order: the PC checkout is the repo
(`~/src/github.com/mlhamel/factory`), opencode is installed (`make
opencode-install`), and the GitHub App is wired (`make
gh-app-install` — the drainer calls `gh` only through
`gh-app-token`, never with a personal token).

```bash
make queue-drain-install   # installs the service + timer, enables the timer
make queue-drain-status    # timer state + queue counts
```

The timer runs a pass every 15 minutes (`OnCalendar=*:0/15`), plus
one catch-up pass when it is enabled (`Persistent=true`). Enable
linger so the timer survives logout on this always-on PC (`sudo
loginctl enable-linger <user>` — the install prints the reminder).

## One pass, step by step

1. Lock (`flock`, `~/.local/share/factory/queue-drain.lock`). A pass
   that finds the lock held exits quietly — the next tick retries.
2. Checkout check: the repo must be on `master`, up to date with
   `origin`, with a clean tree. Anything else skips the pass (a dirty
   tree or a checkout left on a topic branch never starts a session).
3. Oldest `agent-ready` issue (by `createdAt`, capped at the 100 most
   recent — a longer queue is a triage problem). Empty queue: the pass
   ends.
4. Claim: remove `agent-ready`, add `agent-working`, comment that the
   drainer picked it up.
5. The agent session: `opencode run --standalone --auto --archived`
   with the issue body plus the drainer's contract (dated topic
   branch, plan first, tests + linter, check off each acceptance
   criterion in the issue as it is implemented and verified, PR with
   `Closes #N`, comment the PR URL on the issue, swap
   `agent-working` for `agent-done` at PR open — never before;
   if blocked, comment what is missing,
   label `needs-human`, stop). Timeout: 1 hour
   (`QUEUE_DRAIN_TIMEOUT_SECONDS`). Output goes to one log file per
   issue under `~/.local/share/factory/queue-drain/`.
6. Back to `master`, so the next pass starts from a known branch.
7. Verify: an open PR whose body says `Closes #N` must exist. If the
   session failed, timed out, or finished without one, the issue goes
   to `needs-human` with a comment naming the reason and the log
   file. Otherwise the issue carries `agent-done` (the session
   swapped it in when the PR opened) and closes at merge.

`make queue-drain` runs one pass in the foreground — the way to test
a change to the script, or to drain one task right now without
waiting for the timer.

`queue-drain.sh` execs a temporary snapshot of itself before every
run: the agent session it spawns edits the working tree, and bash
parsing a script that changes underneath it is what crashed the
drainer on 2026-11-30. The snapshot is byte-identical, removes itself
on exit, and the original path travels in `QUEUE_DRAIN_SCRIPT` so unit
templates and the banner keep resolving inside the real checkout.

## Operate

```bash
make queue-drain-status    # timer state, last run result, queue counts
journalctl --user -u opencode-queue-drain.service -f   # the drainer's own lines
journalctl --user -u opencode-queue-drain.service -n 50 --no-pager
ls ~/.local/share/factory/queue-drain/   # one log file per drained issue
gh issue list --label agent-working     # in progress
gh issue list --label agent-done        # PR open — awaiting review/merge
gh issue list --label needs-human       # blocked — see the issue comments
```

`make sync` covers the drainer like the web UI: it refreshes the
service + timer units from the repo templates, restarts the timer
when it drifted, and skips the whole section when the drainer is not
installed (`SKIP_QUEUE_DRAIN=1`). `make status` has a `queue drain`
row.

## When something is stuck

- **Issue sits in `agent-working` with no PR.** Read the drainer's
  log file for that issue: a session that exited 0 without opening a
  PR is blocked by the drainer itself (see step 7). If the log shows
  the session died another way, the issue carries the reason in its
  comments.
- **Issue sits in `agent-done` with no open PR.** Its PR was closed
  without merging — review it and move the issue back to
  `agent-ready` if rework is needed (see `docs/agent-queue.md`).
- **Passes keep skipping.** `journalctl` says why: dirty tree, checkout
  not on `master`, or `git fetch` failing. Fix the checkout (commit
  or stash the stray change, `git checkout master`), and the next tick
  picks the queue up again.
- **Timer down.** `make queue-drain-status`, then `make sync` (or
  `make queue-drain-install` again) — the timer restarts from the
  repo templates.
- **The drainer drained the wrong thing.** It only ever takes the
  oldest `agent-ready` issue. Triage is the control: an issue that is
  not ready must not carry the label.

## Knobs

| Variable                      | Default                                   | Meaning                         |
| ----------------------------- | ----------------------------------------- | ------------------------------- |
| `QUEUE_DRAIN_REPO`            | origin remote                             | `owner/repo` the queue lives in |
| `QUEUE_DRAIN_REPO_DIR`        | this repo                                 | checkout the agent works in     |
| `QUEUE_DRAIN_TIMEOUT_SECONDS` | `3600`                                    | cap on the agent session        |
| `QUEUE_DRAIN_MODEL`           | (opencode default)                        | `-m` passed to `opencode run`   |
| `QUEUE_DRAIN_LOCK_FILE`       | `~/.local/share/factory/queue-drain.lock` | the one-at-a-time lock          |
| `QUEUE_DRAIN_LOG_DIR`         | `~/.local/share/factory/queue-drain`      | per-issue session logs          |
| `QUEUE_DRAIN_GH_APP_TOKEN`    | `~/.local/bin/gh-app-token`               | the App helper                  |

## Known limits

- One repo per drainer: the timer drains the repo it is installed
  from. A second repo gets its own install (same script, different
  checkout — set `QUEUE_DRAIN_REPO_DIR` and `QUEUE_DRAIN_REPO`).
- The `opencode run` flags (`--standalone --auto --archived`) are the
  eval harness's verified set (opencode 2.3.0); re-check with
  `opencode run --help` on a new opencode version.
- A session that exits 0 is not proof the task is done — that is why
  the drainer verifies the closing PR instead of trusting the exit
  code (same caveat as the eval harness).
- Log files accumulate under `QUEUE_DRAIN_LOG_DIR`; prune them by
  hand when they get old.
