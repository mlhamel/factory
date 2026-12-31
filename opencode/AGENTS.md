# Global rules

These rules apply to every session, on every project. Keep this file lean.

## Working style

- Plan first, then build. For anything non-trivial, load the `planning` skill and follow it: plan in the task tracker, then wait for my approval before building. Attended sessions always wait; sessions driven by the agent task-queue drainer are the exception — see the planning skill's headless-queue clause.
- Show me diffs before committing. Never commit unless I explicitly ask.
- Ship via PRs: put work on a dated topic branch (`<type>/<slug>-<YYYY-MM-DD>`); pushing
  the branch and opening the PR (`gh pr create`) is part of shipping when I ask to ship —
  load the `packaging` skill for the exact end-of-task command block. When a task's work
  is done and the diff is shown, suggest shipping it yourself — offer to commit, push
  the branch and open the PR — don't wait to be asked. Pushing or merging
  `master` directly is always the human's action.
- Run the repo's documented test subset and linter after changes; the full suite is CI's gate (project AGENTS.md takes precedence). Never claim done without verifying.
- Prefer the ecosystem's official tooling over hand-rolled equivalents.
- No comments in code unless I ask.
- After substantive edits, run `@review` on the changes and report its
  verdict (APPROVE / REQUEST CHANGES) — or say why review is waived. The
  review-enforcer plugin will remind you; don't make it. Its nudge is
  advisory only — a session that loads no plugins (some queue/container
  sessions) still owes the review. Pre-stage the review artifacts in
  the invocation: paste the full diff (`git diff <base>...HEAD`, plain
  `git diff` for uncommitted work), the touched test files, any
  fixtures the diff depends on, and measurement output for mechanical
  claims — the reviewer verifies against the pasted artifacts only.
  If the `@review` agent itself is not exposed, fall back: spawn a
  `general` subagent and pass it the instructions from
  `opencode/agents/review.md` with the same artifacts pasted into its
  prompt, and report the verdict it returns.
- Measure mechanical claims (line lengths, counts, ordering,
  formatting) in the parent session and paste the output into the
  review prompt, together with any lint/test results the diff already
  has; the reviewer runs no shell (its tool contract denies bash), so
  a measurement the prompt does not carry cannot be verified.

## File ownership

- If you run as a different uid than the workspace owner (sandbox/canvas
  agents), anything you create — files, directories, and paths git writes
  under `.git/` — inherits your uid and later breaks host-side tools
  (pre-commit hooks, git writes). Hand ownership back at creation time, not
  at commit time: capture the workspace owner once (`stat` on the repo root),
  then `sudo chown -hR <u>:<g> <new path>` right after creating it; in the
  canvas sudo is passwordless, and on the host you are already the owner so
  skip the chown quietly. `opencode/bin/oh-fix` is the manual host-side
  repair for sessions that leaked ownership.

## Context

- If the project has its own AGENTS.md, its rules take precedence over these.

## GitHub auth

HTTPS pushes and PRs authenticate via the GitHub App — the App serves
opencode directly on the host and the queue docker sessions.
`GITHUB_APP_ID` + `GITHUB_APP_KEY_FILE` are pre-set in the container (the
key is mounted read-only); on the host the helper reads them from
`~/.config/openhands/github-app.conf` / `github-app.pem` when the env vars
are unset. The private key is the only long-lived credential; tokens are
1-hour, installation-scoped.

- The helper is `~/.local/bin/gh-app-token` on the host (fallback
  `/usr/local/bin`; the checkout path is never needed) and
  `/usr/local/bin/gh-app-token` in a queue docker session (same
  script, baked by the image). No helper installed at all: the queue
  mints in process — the release binary's helper modes live under
  `factory ghapp` (jwt|token|credential|gh).
  `gh-app-token gh pr create …` runs `gh` with a fresh token;
  drop the `gh` to print one (`token --repo OWNER/NAME`).
- `git push` works out of the box: the helper is wired as the global git
  credential helper. If it prompts for a username, the helper is missing —
  mint a token and push inline as user `x-access-token`
  (`git -c credential.helper= push https://x-access-token:"$TOKEN"@github.com/…`),
  then restore the remote URL.
- Mint fresh per session; never echo, log, or persist the token (guard
  against `set -x`). Treat `/tmp/opencode/gh_token` as always stale —
  never use it, always mint again.
- If App auth fails, say so plainly and hand over the packaging block
  unchanged — never fall back to plain `gh` on this machine, it would use
  my personal token.

## Egress

Queue sessions run behind an egress fence: docker sessions tunnel
through a CONNECT allow-list proxy (`docker/egress-proxy.py`) whose
allow-list lives in `docker/egress-allow-hosts.txt`, overridable via
the `egress_allow_hosts` config key or `QUEUE_EGRESS_ALLOW_HOSTS`
(`docs/queue-docker.md`). The fence admits the control hosts
(api.github.com, github.com) and the package registries the toolchains
need; it denies, among others, the GitHub artifact hosts —
raw.githubusercontent.com, objects.githubusercontent.com,
release-assets.githubusercontent.com — so pinned toolchain and release
downloads answer `403 Forbidden` (issue #1227).

`factory egress` preflights the box a session runs on: five probes (the
two control hosts plus the three artifact hosts), run concurrently, 4s
timeout apiece, rendered as a per-host table with a verdict — `full`
(exit 0, everything reachable), `restricted` (exit 1: artifacts fenced
or a lone control-host failure) or `offline` (exit 2, nothing
answered). `--json` renders the same report as JSON with the proxy URL
redacted. The drainer probes at claim time and pins the verdict into
the claim context as an `- egress:` line, so a session reads its box's
shape before the first fetch, never from a 403 mid-task.

When an artifact fetch is blocked on a restricted box, do not fake
success and do not silently degrade. Skip the step, document the skip,
and carry on with what needs no egress:

- Give every documented-skip its own bullet in the final report —
  wrap-up comment or PR body — naming the refused host and the failing
  step (like: skipped the pinned-toolchain fetch because
  release-assets.githubusercontent.com is egress-fenced here), never
  buried in prose.
- State the residual risk: what the skipped step would have verified,
  and who gates it instead — usually CI, which is not fenced. If the
  skip invalidates the task's acceptance criteria, stop and report
  rather than ship a half-verified change.
- Re-runnable on an unrestricted box: prefer skip wording that tells a
  reviewer exactly which command to re-run.

The `make lint` stages that download pinned binaries (zizmor,
hadolint, gitleaks) already follow this shape — warn-and-skip with
`exit 0` when the fetch fails (#689), CI as the gate; the mechanics in
`docs/policy.md`.

## Markdown prose wrapping

Repository markdown is hand-wrapped prose under prettier
`proseWrap: preserve`, scoped to `**/*.md` in `.prettierrc`: the
prettier hook in `.pre-commit-config.yaml` (prek/pre-commit, prettier
3.10.2) does not rewrap prose, so hand-wrapped docs survive it
deterministically. Wrap prose at 80 columns, keep continuation lines
aligned with the surrounding list-item indent, and never break an
inline code span across a line break — prettier re-emits a span split
across lines with its second line at column 0 and reflows the paragraph.
Check before committing docs with
`npx -y prettier@3.10.2 --check <files>` (or
`prek run prettier --files <files>`). Two deliberate exceptions are
already codified in `.prettierrc` and reflowed by prettier on purpose:
`CHANGELOG.md` (`proseWrap: always`, `printWidth: 80`) and the
changelog-fragment reflow (see "Changelog fragments" below).

`make lint` also runs `opencode/bin/lint-blockquotes` (issue #663),
which fails any markdown file where a prose wrap left a continuation
line starting with `>`: that shape parses as a blockquote,
`prettier --check` passes it and `--write` reflows the tail of the
clause into the quote. Wrap so a word leads every continuation line —
spell comparators out ("at least 5 points"), never break a line right
before a leading `>` or `>=` — and stand a deliberate blockquote on
its own line after a blank one. Indented code (>= 4 spaces) and
fenced code are exempt.

## Changelog fragments

Every change to this repo adds one changelog fragment; CHANGELOG.md itself
is never edited by hand — the changelog GitHub Action folds the fragments
in and deletes them on every push to `master` and on manual dispatch
(`.github/workflows/changelog.yml` runs `factory changelog aggregate`,
reflows the result with `npx -y prettier@3.10.2 --write`, and commits the
fold as github-actions[bot]), so parallel PRs cannot conflict on the
changelog. Hand-wrapped fragments are normalized by that reflow; the fold
also completes, with a warning, when prettier is not on PATH locally.
`make changelog` does the same fold and reflow locally.

- The fragment is `changelog.d/YYYY-MM-DD-<short-hash>.md`: the local commit
  date and the short hash of the change it describes. Its content is the
  entry block exactly as it should appear in CHANGELOG.md — a leading dash,
  the short hash in backticks, an em dash — wrapped at 80 columns. It carries
  no `##` heading; the fold derives the date section from the filename.
- Commit the change, then add its fragment in a second commit in the same
  branch referencing the change's short hash. Mint the hash in the order
  rebase-then-hash-then-fragment: rebase the branch onto the latest
  `master` before the change commit is created, then commit the change,
  then take the hash, then write the fragment — a short hash changes
  under a rebase, so a fragment minted earlier names a dead commit. If
  `master` moved after the fragment commit, re-create the fragment
  under the new hash (filename and the entry's ``"- `<hash>` — "`` lead).
  Detect the move with the merge-based predicate — `git merge-base HEAD
origin/master` no longer equals `origin/master`; probing `HEAD~1`
  false-positives when the branch tip is the fragment commit, because
  `HEAD~1` is then the change commit itself. Which fix is legal depends
  on whether the fragment commit is already pushed —
  `git merge-base --is-ancestor <fragment-sha> origin/<branch>` exits
  zero when it is — because a pushed branch is frozen: every
  force-push flavor is denied by `opencode/opencode.json`, leaving no
  sanctioned force push at all, not even `--force-with-lease`. While
  the fragment commit is unpushed, rewrite it locally: rebase onto the
  moved `master`, amend the branch-tip fragment commit with the
  re-mint, then push — an unpushed history makes that push a plain
  fast-forward. Once the fragment commit is on `origin/<branch>`, fix
  forward instead of amending: `git reset --soft origin/<branch>` (a
  no-op when the pushed tip already is the fragment commit), then
  `git mv` the fragment to the new hash name and `sed` the entry's
  lead — the sed edit is unstaged, so `git add` the renamed fragment —
  and commit + push the re-mint as plain commits, as the #1099 detour
  did when its fragment commit was already pushed: a plain fixup
  renamed the stale `2026-12-23-73db767.md` to
  `2026-12-23-a0f7667.md`.
  The fold guards you here: a fragment whose hash is not reachable from
  `origin/master` or `HEAD` still folds, but with one warning per stale
  fragment — a well-formed branch should fold with a silent log. The fold
  runs on master after the merge, done by the changelog GHA — no hand-run
  needed; use `make changelog` locally only as a fallback.

## Toolkit index

Global commands available anywhere:

- `/bless` — bootstrap the current repo for agent-driven work (analyze, generate AGENTS.md + opencode.json); uses the `workflow` skill
- `/new <language> <name>` — scaffold a new project from scratch with official tooling; uses the `workflow` and `scaffolding` skills
- `/grill-me <idea>` — stress-test an idea through a stateless interview; uses `grill-me` and `grilling`, only when explicitly requested
- `/director-adopt`, `/director-complete`, `/director-handoff` — Director state workflow (needs the `director` binary)
- `/diagrams` — update architecture diagrams in `docs/diagrams/` after structural code changes; `/diagrams audit` for a full consistency check
- `/session-handoff` — checkpoint the conversation into an Obsidian session note (needs the vault's `log_session.py`; set `OBSIDIAN_VAULT` if the vault isn't at `~/Dropbox/obsidian/general`)
- `/progress` — live progress of everything running on the opencode server: background jobs (shells, subagents) + active sessions, one S4-quantified line per item; `/progress <filter>` deep-dives the matches (needs `jq`)

Commands, agents and skills resolve from the repo's `opencode/` config
dir; some queue/container sessions load a different or no config and see
only a subset. In such a session reproduce the commands' documented steps
by hand, and load in-repo skills by reading
`opencode/skills/<name>/SKILL.md` directly instead of the skill tool.

Skills: `planning` (plan-first protocol with the task tracker — load it
before any non-trivial work), `workflow`, `scaffolding`,
`token-optimization` (token-efficiency playbook), `packaging`
(end-of-task push + PR-creation block — load it when shipping), `factory`
(maintenance playbook for this repo itself). Load via the skill
tool when relevant; `grill-me` and `grilling` are opt-in interview skills,
not an automatic planning step.
