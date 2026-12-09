# SSSM execution rules

Short-context discipline modeled on the Semantic State Space Model concept
("You don't need long context", NVIDIA, arXiv:2611.05306): keep the live
window short and carry the state outside the transcript. The context window
is capped at 65536 tokens and compaction fires around 49152, so context is a
scarce, deliberately budgeted resource. These rules are always in effect.

## 1. Persistent logbook (`STATE.md` / `STATE-*.md`)

Two logbook namespaces live in `.opencode/`, one per session kind, so
concurrent sessions in one workspace never clobber each other:

- **Interactive sessions** own the shared file `.opencode/STATE.md` —
  maintain it in the active workspace across the whole task.
- **Queue sessions** (the agent task-queue drainer) must never touch that
  shared file: their logbook is per-session, `.opencode/STATE-<issue>-<ts>.md`
  (for example `.opencode/STATE-7-20261207-221412.md`), where `<issue>` is
  the GitHub issue number and `<ts>` is the same `20060102-150405` stamp the
  queue mints for the session log (`issue-<issue>-<ts>.log`), so logbook and
  session log pair up. The drain prompt injects the exact path with the
  `{{STATE}}` placeholder.

Whatever the namespace, create the logbook on the first action of a
substantive task and update it at every milestone. It carries, kept current
at all times:

- **Goal** — the task's main objective and acceptance criteria
- **Current Progress** — the state of the code and tests
- **Relevant Artifacts** — the relevant files and their exact paths
- **Next Immediate Action** — the exact next action to execute
- **Blockers** — open obstacles

Never presume the previous transcript persists: every architectural decision
and key result must land in the logbook the moment it happens. On creation,
also add its path to the project's git ignores — for queue sessions the
whole family (`.opencode/STATE.md` plus `.opencode/STATE-*.md`) — so it
never shows in `git status` and never enters a commit.

Worktree-safe, idempotent recipe. Resolve the ignore file from git itself,
never from the literal `.git/info/exclude` path: a worktree checkout (the
queue's `slot-N` slots) carries a `.git` stub file rather than a directory
— the literal append dies with `bash: .git/info/exclude: Not a directory`
— and `info/exclude` is common gitdir state, so the only file to write is
the shared exclude at the common gitdir: a slot's private gitdir is never
read for ignores, so an append there would silently no-op. Guard the
append so reruns never duplicate lines (`grep -qxF` matches the exact
line):

```sh
exclude="$(git rev-parse --path-format=absolute --git-common-dir)/info/exclude"
grep -qxF '.opencode/STATE.md' "$exclude" ||
  echo '.opencode/STATE.md' >> "$exclude"
```

Guard-append the remaining family pattern the same way —
`.opencode/STATE-*.md` for queue sessions — and never the per-session
filename itself: the glob covers every session, and an unguarded
append — one more copy each time a session runs the recipe — is exactly
how duplicates pile up. Already-accumulated duplicate lines in a shared
exclude are harmless (one matching line is enough — extra copies are dead
weight); the optional one-line cleanup, when the file is open anyway, is
`sort -u "$exclude" > "$exclude.tmp" && mv "$exclude.tmp" "$exclude"` —
no migration beyond that.

## 2. Selective reads — zero context flooding

- Never read a whole file longer than 80 lines: locate with ripgrep first,
  then read targeted slices (for example, a ±20-line range around the match).
- Do NOT redirect in foreground runs: let OpenCode auto-truncate large
  output — the full copy is saved to a file whose path comes back in the
  tool result, and only a short preview enters the transcript. The human
  watches the output stream live in the UI; inspect the saved file with
  `grep`, `head`, or `tail`.
- A redirect to `/tmp/opencode/` exists only for `background: true` jobs,
  where a stable log path is needed to poll — never for foreground runs.

## 3. Atomicity of actions

- Keep the loop at one action followed by observation and a logbook
  update (rule 1's namespace for your session kind), instead of stacking
  dozens of actions in one window without logging state.
- Write key decisions and outcomes to the logbook as they happen: a fresh
  session must be able to resume from the file alone.

## 4. Always-visible progress

- Long commands — anything past ~1 minute, or any verbose runner (tests,
  builds) — launch in the background (`background: true`) with output
  redirected to a named log under `/tmp/opencode/`; proceed on the
  completion notification.
- Never redirect command output to `/dev/null` (or `-o /dev/null`, `> &-`):
  silence hides a hung, crashed, or failed run. If output must live in a
  file (background jobs) redirect into `/tmp/opencode/` and name the path.
- Do not wait blind until completion: poll the log at short intervals
  (`sleep N; grep`/`tail`) and report interim progress in each reply — e.g.
  `make bench` redirected to a log is polled with
  `grep -c '^\[' /tmp/opencode/bench.log` against the known work total, a
  test log with `grep -c '^test '` (and totals from a `-- --list` run). A verdict with no
  interim observations means you were not actually watching the run.
- Every status about a live run is one quantified line:
  `<cmd> · <log> · <done>/<total> <unit> · elapsed <T> · next check <N>s`.
  Counts come from a fresh grep of the log in the same turn — "on the
  final suites" is not a count — and the log path is always named so the
  human can `tail -f` it directly. If the runner has no per-item output,
  rerun with a verbose/list option or wrap it so the log gains countable
  stage markers.
- On any turn triggered by a background notification, poll the logs of
  ALL live background jobs before writing — not only the job that woke
  you.
- If a long step cannot be backgrounded and must block the transcript,
  announce before launching — the command, why it is slow — and leave its
  output un-redirected (section 2).
- Once it finishes, ingest a tail/grep verdict line: what ran, counts or key
  metric, exit code, wall time, e.g.
  `pytest: 214 passed, 3 failed, exit 1, 96s (fails in /tmp/opencode/test.log)`.
  A run is not "verified" because the shell returned — the log must show the
  summary line. Short commands stay unchanged.

## 5. Scratch space and cleanup

- `/tmp/opencode/` is pre-created and approved for external access —
  reads **and writes**, headless sessions included. Use it first; it is
  the sanctioned scratch home. Fall back to the git-ignored
  `.opencode/tmp/` only for scratch that must sit beside the repo (e.g.
  a path a test resolves relative to the worktree).
- `rm` is denied outright (`rm *`), and one denied segment denies the
  whole compound command line: `cd /tmp/opencode && rm -rf work && …`
  dies on the `rm` segment, not on the path. This has been misread as
  "/tmp/opencode writes are denied" — that is wrong; do not relocate
  scratch or stop using the sanctioned location over a permission error.
  When a compound is denied, isolate the offending segment (run the
  pieces separately) before blaming a path, and never bury `rm` inside a
  larger command.
- Sanctioned cleanup without `rm`: keep each task's scratch in one
  disposable directory and move it into a trash dir with
  `mkdir -p /tmp/opencode/trash && mv DIR /tmp/opencode/trash/`; remove
  tracked in-repo files with `git rm` (allowed — `rm *` does not match
  it); stale drainer worktrees and session logs are reaped with
  `factory queue clean` (list; add `--apply`).
