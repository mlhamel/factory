# Repository policy layers

Rules about agent behavior live in three layers (plus a per-task fourth,
pointer only below). Each layer has one home and a stated enforcement
strength — what it is, where it lives, what it can enforce, what it
cannot, and where to change a rule. Keeping the layers separate is the
point: guidance should not pretend to be enforcement, and enforcement
should not hide inside a markdown file.

## Layer 1 — Guidance (AGENTS.md)

- **What:** markdown the agent reads before working — commands,
  structure, conventions, what "done" means.
- **Home:** `AGENTS.md` (repo root), `opencode/AGENTS.md` (global,
  cross-project), and each blessed repo's own `AGENTS.md`.
- **Can do:** make the right behavior likely. Every session reads it.
- **Cannot do:** stop anything. It is a convention, not a constraint —
  nothing checks it mechanically; a confused or adversarial agent can
  ignore it silently.
- **Change:** edit the file in a PR. It must stay short (it costs tokens
  on every agent turn) and state that it is guidance only; enforced
  rules belong to Layer 2 or 3 and are never copied into it.

## Layer 2 — Tool permissions (opencode.json)

- **What:** opencode's permission engine — ordered `{ action, resource,
effect }` rules. The last matching rule wins; no match means `ask`;
  a `deny` blocks the operation and cannot be overridden by saved
  approvals (and headless sessions never get an approval prompt).
- **Home:** `opencode/opencode.json` — the global config, symlinked to
  `~/.config/opencode`. The never-list is also carried by the per-project
  templates `opencode/profiles/` (`explore`, `feature`, `infra`), which
  `/bless` installs as a repo's `opencode.json`.
- **Can do:** block the agent's own tools — shell commands, file reads
  (secrets), external directories, and more. Enforced at runtime by the
  binary on every action.
- **Cannot do:** reach GitHub. It does not touch branch protection,
  reviews, or merges — an agent that obeys every deny here can still
  open a PR, and GitHub decides what happens to it (Layer 3). And
  because project config is appended **after** global config, a later
  (project) `permissions` rule can loosen the global one — that is by
  design for trusted repos; the hole is covered by `policies`.
- **Verified semantics** (docs + `opencode debug config` on 2026-12-07,
  opencode v2.4.5 — the version pinned by `versions.env`):
  - rules combine in order and the **last match wins**; the blanket
    `shell *` allow sits first, the shell denies after it; a pattern
    ending in a space plus `*` also matches the command without
    arguments;
  - config sources load low-priority first — remote defaults, global
    config, custom config, project config; agent rules appended last —
    project config therefore overrides global `permissions`;
  - the top-level `policies` key hard-denies **after** permission rules
    and saved approvals: it turns `allow` or `ask` into `deny` and never
    grants; global policies override project configuration, which is
    what survives a hostile project config;
  - `opencode debug config` loads the file intact on v2.4.5: 52
    `permissions` rules and 28 `policies` rules survive parsing.
- **permissions vs policies:** the 28 shell denies (rm, sudo,
  pipe-to-shell, all force-push forms, branch deletion, push to
  `master`/`main`, bulk pushes, `eval`) are mirrored 1:1 as `tool.use` /
  `shell:<pattern>` `policies` denies — zero drift as of this commit.
  The `policies` array intentionally carries **no** `read` (secrets) or
  `external_directory` denies and **no** allow rules: the documented
  policies shape demonstrates only `shell:` resources, and a policy can
  never grant access, so the base `shell *` allow is a
  `permissions`-only rule by definition. The threat reasoning behind the
  never-list lives in `docs/threat-model.md`.
- **Change:** edit `opencode/opencode.json` (and the profiles when the
  never-list moves) in a PR; verify with `opencode debug config`.

## Layer 3 — GitHub enforcement

- **What:** what the forge actually enforces on `mlhamel/factory` — no
  trust in the agent assumed.
- **Recorded 2026-12-07** from the GitHub API: ruleset **`base`** (id
  28434192), `enforcement: active`, targeting `~DEFAULT_BRANCH`, with
  `current_user_can_bypass: never` for the token that read it and no
  bypass actors configured:
  - branch **deletion**: blocked;
  - **non-fast-forward (force-push)** to the default branch: blocked;
  - a **pull request is required** for every change landing on the
    default branch — direct pushes to `master` are blocked;
  - required approving reviews: **0** (and
    `require_last_push_approval`, `require_code_owner_review`,
    `required_review_thread_resolution`: all false) — the house rule
    "a human reviews every PR before merge" is process, **not** GitHub
    enforcement;
  - required status checks: a **`required_status_checks` rule with an
    empty check list** (fresh read 2026-12-29) — the rule slot exists
    (it was added after the 2026-12-07 record, which noted "none
    configured" and does not say whether the slot itself existed
    then) but `required_status_checks` names **zero** checks, so CI
    runs on the PR and nothing requires it green before merge;
  - `require_extra_approval_for_unattributed_changes`: **true** — an
    extra approval is required when a change comes from an unattributed
    committer;
  - allowed merge methods: merge, squash, rebase (all three).
- **CODEOWNERS:** `.github/CODEOWNERS` exists (`* @mlhamel`). Decision:
  **keep it**. It auto-requests the maintainer as a reviewer on every
  PR, which is exactly the current review flow; with a single
  maintainer it adds no enforcement and none is needed yet
  (`require_code_owner_review` is false). `/bless` installs no
  CODEOWNERS in other repos; that stays fine until a second maintainer
  joins a repo — revisit then.
- **Gap note:** review-before-merge and green-CI-before-merge are
  enforced socially, not mechanically. To enforce them, the human
  (admin, in the GitHub UI) can raise
  `required_approving_review_count` to 1 and add the CI job as a
  required status check or a ruleset `required_checks` rule. The agent
  never changes GitHub settings.
- **Required-checks rule (2026-12-29, issue #1216):** the ruleset now
  carries the `required_status_checks` slot, so names will eventually
  be added there. When they are, the list may only name jobs that are
  guaranteed to start on every `pull_request` from any actor: the
  workflow must trigger on bare `pull_request` — no path filter — and
  no workflow- or job-level `if:` condition may be able to skip the
  job (today: `lint.yml`, whose jobs are unconditional). Never name a
  job from a path-filtered workflow (`versions.yml`, `labels.yml`,
  `base-image.yml` — their `pull_request` triggers carry `paths:`
  filters): the job never starts on a PR that does not touch the
  filtered paths, and with the rule enforcing, every such PR waits
  forever on a check that never reports. The automation PRs are
  exactly narrow-path PRs (`eval/results/`,
  `CHANGELOG.md`/`changelog.d/`), so this rule keeps them mergeable.
- **Change:** GitHub rulesets / branch protection — human-only,
  in the GitHub UI. This document records; it does not configure.
- **Cannot do:** the ruleset governs the default branch only; feature
  branches stay agent-pushable by design (that is how the queue ships).

## Layer 4 — per-task policy (pointer only)

Queue tasks carry their own policy at runtime, injected by the drainer
prompt contract (`internal/queue/prompt.go`): clarification pre-flight,
decomposition, never merge, never force-push, one summary comment. It is
stronger than Layer 1 for exactly one task and lives beside the queue
protocol in `docs/agent-queue.md`. Its rules are **not** duplicated in
this document or in AGENTS.md — that file is the single source of truth
for them. One runtime fact belongs next to the egress-restricted skip
shapes documented above: the drainer has run the `factory egress`
preflight at claim time since #1227 and pins the verdict into the claim
context, so a session hitting one of the fenced artifact hosts should
already have seen its box's shape — the convention itself lives in
`opencode/AGENTS.md` (Egress).

## The workflow lint

Between Layer 1 and Layer 2: keeping the Actions ecosystem zizmor-clean
is a repo-hygiene rule, and since issue #595 it is mechanically checked
— `make lint` runs `opencode/bin/lint-workflows`, which audits
every `.github/workflows/*.yml` on disk (tracked or not — an
untracked workflow left mid-edit is in scope) plus Dependabot and
pre-commit configs with zizmor and fails the target on any finding.
zizmor's version is pinned in `versions.env`; the binary resolves from
`ZIZMOR_BIN`, a PATH `zizmor`, or a sha256-verified release download
cached under `~/.cache/factory/zizmor`. When the release download
cannot be fetched — the egress-restricted shape of issue #689 — the
stage skips locally with a warning on stderr and exit 0 (a fetch
failure degrades, everything else on the resolve chain — the `_BIN`
env override, checksum mismatch, an unpacked-binary check — stays a
hard exit 2); the box is not certifying a clean tree, CI is the gate,
and it runs exactly this lint. A finding is silenced only by a
scoped `basename:line` entry under the offending rule's `ignore:` in the
root `zizmor.yml`, each with a justification comment naming its fix
ticket (#603) — nothing may blanket-suppress and still pass the lint.
The finding fixes themselves touch `.github/` files, which this repo's
automation never pushes (#154/#524), so those fixes ride the #603
follow-up rather than the PR that adds the gate. It acts on commits,
not on agent tool calls, so it is neither Layer 2 nor Layer 3. Where
the other `make lint` checks ride the CI go job, CI runs this one as
its own `workflows` job in `.github/workflows/lint.yml` — a checkout
that persists no credentials plus `opencode/bin/lint-workflows .` —
since the gate needs no Go toolchain.

## Which layer do I change?

- The agent should do X: Layer 1 — `AGENTS.md` (root or global).
- The agent must not run/read X: Layer 2 — `opencode/opencode.json`; add
  the `policies` twin and keep the profiles in sync when the rule must
  survive a hostile project config.
- Nothing may land on the default branch without Y: Layer 3 — a GitHub
  ruleset, changed by the human in the UI and recorded here.
- Per-task queue-flow rules: Layer 4 — the drainer prompt contract
  (`internal/queue/prompt.go`).

## The Dockerfile lint

Between Layer 1 and Layer 2: keeping the Dockerfiles hadolint-clean is a
repo-hygiene rule, and since issue #594 it is mechanically checked —
`make lint` runs `opencode/bin/lint-dockerfiles`, which lints every
git-tracked `*Dockerfile*` with hadolint and fails the target on any
finding. The hadolint version is pinned in `versions.env`; the binary
resolves from `HADOLINT_BIN`, a PATH `hadolint`, or a sha256-verified
release download cached under `~/.cache/factory/hadolint`. When that
download cannot be fetched — the egress-restricted shape of issue #689
— the stage skips locally with a warning on stderr and exit 0 (a fetch
failure degrades; the `_BIN` env override, a checksum mismatch and every
other setup error stay a hard exit 2), because CI's `dockerfiles` job
runs exactly this lint and gates the tree. A finding is silenced only
by a scoped `# hadolint ignore=DLxxxx` directly above the affected line
with a reason comment above that — nothing may blanket-suppress and
still pass the lint. It acts on commits, not on
agent tool calls, so it is neither Layer 2 nor Layer 3. Locally it
rides in `make lint`; in CI it runs as a dedicated `dockerfiles` job
in `.github/workflows/lint.yml` — the same zizmor-clean shape as the
`workflows` job (pinned checkout, empty permissions block,
`persist-credentials: false`) — so a finding that fails `make lint`
on a local branch fails the PR on GitHub too.

## The secrets lint

Between Layer 1 and Layer 2: keeping hardcoded credentials out of the
tree is repo hygiene, and since issue #1166 `make lint` runs
`opencode/bin/lint-secrets`, which scans the tracked tree's git history
with gitleaks and fails the target on any finding. The gitleaks version
is pinned in `versions.env`; the binary resolves from `GITLEAKS_BIN`,
a PATH `gitleaks`, or a sha256-verified release download cached under
`~/.cache/factory/gitleaks`. When that download cannot be fetched — the
egress-restricted shape of issue #689 — the stage skips locally with a
warning on stderr and exit 0 (a fetch failure degrades; the `_BIN` env
override, a checksum mismatch and every other setup error stay a hard
exit 2), because CI's `gitleaks` job in `.github/workflows/lint.yml`
runs exactly this lint and gates the tree. A finding is silenced only
by a scoped entry in `.gitleaks.toml` with a reason — nothing may
blanket-suppress and still pass the lint; at pre-commit time the hook
in `.pre-commit-config.yaml` (explicit `stages: [manual]`) scans
staged changes instead. It acts on commits, not on agent tool calls,
so it is neither Layer 2 nor Layer 3. Locally it rides in `make lint`;
in CI it runs as a dedicated `gitleaks` job in
`.github/workflows/lint.yml` — the same zizmor-clean shape as the
`dockerfiles` job (pinned checkout, empty permissions block,
`persist-credentials: false`) — so a finding that fails `make lint`
on a local branch fails the PR on GitHub too.

## The prek hooks lint

Between Layer 1 and Layer 2: keeping the tree clean under prek's full
hook battery is repo hygiene too, and since issue #780 `make lint`
ends with `opencode/bin/lint-hooks .`, which runs prek over the root
`.pre-commit-config.yaml` with `run --show-diff-on-failure --color
never --all-files` — the same battery CI's `prek` job executes
(pinned `j178/prek-action` in `.github/workflows/lint.yml`), with
colors muted for the make log. The binary resolves from `PREK_BIN`,
then a PATH `prek`; unlike the other lint stages there is no
`versions.env` pin or cached release download — the host carries
prek 0.6.0 with warm hook environments (#222), which containers
cannot rebuild (no uv or pip, egress restricted, #689), so the stage
degrades wherever the battery cannot actually run: prek absent, a
non-git tree, or a prek run that dies before reporting findings
(exit neither 0 nor 1) each skip with a one-line warning and exit 0,
because CI is the gate and runs the battery on every PR. One skip is
deliberate even where prek warms: a tracked tree carrying uncommitted
changes — the battery ships fixers (trailing-whitespace,
end-of-file-fixer, mixed-line-ending, prettier) that rewrite files in
place, and the lint will not let them loose on uncommitted owner
work; drainer scratch worktrees and CI checkouts are clean by
construction, so the battery runs there for real. Hook findings exit
1 with prek's own output on the make log; the skip warning carries
prek's exit code. A bad `PREK_BIN` (present but not executable) or a
target that is not a directory stays a hard exit 2 — a setup error
never degrades. It acts on commits, not on agent tool calls, so it is
neither Layer 2 nor Layer 3, and in CI it is not a stage of the go
job: the dedicated `prek` job runs the battery itself.
