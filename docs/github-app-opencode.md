# GitHub App for opencode (direct, on the host)

The same GitHub App that lets the OpenHands agent push branches and open
PRs now serves opencode running directly on the host (TUI or web UI). One
App, one key, one install — the agent pushes and opens PRs itself, and
suggests shipping at the end of a task instead of waiting to be asked.
Merging stays the human's action, always.

## Prerequisite: the App (human step, once)

Create the App in the GitHub UI and install it on selected repos — the
exact steps are in `openhands/README.md`, section "GitHub App
(optional)". Give the App the factory's pixel icon as its logo:
`assets/github-app-icon.svg` is the source (the console banner's F, gold
on dark iron with copper rivets). GitHub's logo upload takes a PNG, so
render one from the SVG at 1024×1024 first and upload that in the App's
settings. If OpenHands is already wired on this machine, the App, the
key (`~/.config/openhands/github-app.pem`, mode 600) and the App ID
(`~/.config/openhands/github-app.conf`) already exist: skip straight to
the install below.

## Install (on the PC)

Auth wiring ships in `factory setup` — no factory checkout needed. The
GitHub App credentials stage pairs the App in place: interactive, it
skips straight to verification when the conf + PEM pair already
resolves (no second App), else walks GitHub's manifest flow — a
one-shot localhost page whose form auto-POSTs the manifest to
github.com, catching the `?code=&state=` callback (or a manually
pasted code), converting it once, and writing `github-app.conf` + the
PEM key (mode 600) where the readers below pick them up; a wrong
manual pair is rejected before any file is written. The manifest page
pre-fills the App name derived from the repo's owner
(`<owner>-factory-agent`, capped at the 34 characters GitHub allows,
editable there) — the owner-generic shape, so an App that outlives the
repo it happened to be created from never needs recreating; and the
wait for a missing installation prints the numbered five-step
guidance with the installation URL: open the URL, choose the owner,
then Repository access → **Only select repositories** and select
exactly the repo in play — never **All repositories** (an install
covers what it serves, nothing more). On an org repo the request may
sit until an org owner approves it; the setup stage is resumable:
re-run it after the approval lands and verification proceeds against
the now-active install.
When the conversion response carries the App's slug, `github-app.conf`
gains a `QUEUE_BOT_USER=<slug>[bot]` line next to the App id, and the
running pass is readdressed to that bot user in place. A pair wired by
hand, or a conversion response without a slug, recovers the same line:
setup reads the App's real slug off `GET /app` with the recorded key
and records `QUEUE_BOT_USER=<slug>[bot]`; when the slug is not
recoverable it says so (the run stays green), no line is recorded, and
the documented fallback bot user `mlhamel-factory-agent[bot]` still
matches the drainer — the recorded login is what a generic install
leaves behind for the drainer's bot match. Headless runs
print the manual instructions (same least-privilege bullets) instead
of prompting.
`factory setup --check` is the read-only state report.

`gh` is required (for `gh pr create`). If it is missing, install it
first — Debian: `sudo apt install gh` — then re-run the setup stage.

The clone-and-make manager stays for the dev route: `make
gh-app-install` (drives `opencode/gh-app.sh`) validates the key (mode
600, no extra ACL entries) and the App ID, needs a resolvable factory
binary (`FACTORY_BIN`, `factory` on PATH, or the checked-out
`build/factory` — build with `make build` first), and stages the
`gh-app-token` helper at `~/.local/bin` as a self-contained shim: it
routes every call through the built-in `factory ghapp` helper (probe
order mirrors the drainer's — `FACTORY_BIN`, then `factory` on PATH,
then the path baked in at install time), with the legacy helper body
embedded as a fallback for hosts that miss all three. It pins the
helper as the global git credential helper for github.com (a previous
helper is recorded in `~/.config/factory/gh-app.prev-helper` so
uninstall can restore it). An existing legacy helper — the pre-shim
link or copy — is migrated in place by the next install; a helper that
is neither (a foreign file at the path) is refused with an inspect
hint, and a foreign helper is never touched. `make gh-app-status`
mirrors the classification, as does `./status.sh`'s `github app` row.

`factory setup` in a target repo reports the credentials state
(report-only, never fatal): whether the App is installed on that repo
(a miss prints the exact installation URL) and whether the App private
key exists at the path the `gh-app-token` helper reads with mode 600
— the key's bytes are never read. See the queue drainer's setup
section in docs/queue-drainer.md.

## Use

`git push` works transparently: git asks the helper, the helper mints a
fresh 1-hour installation token. PRs go through the helper too, so `gh`
uses the App token and never the human's stored auth:

```bash
gh-app-token gh pr create --base master --head feat/<slug>-<DATE> \
  --title '<title>' --body-file - <<'EOF'
...
EOF
```

At the end of a task, the agent suggests shipping itself (see
`opencode/AGENTS.md`, "Working style"): it shows the diff, offers to
commit, push the branch and open the PR, and runs the packaging block
when the human says yes. Check the wiring any time with
`make gh-app-status`, or `./status.sh` for the whole board (the
`github app` row).

## Workflow-file handoff (GH006)

One push path the App cannot serve: commits touching `.github/workflows/*`.
The Muse GitHub App's installation token deliberately has no `workflow`
permission, so those pushes die with
`GH006 403 "refused to allow the App without workflow permission"`.
Every other path — branches, PRs, issue edits, comments —
works through the `gh-app-token` helper exactly as above.

The standing decision (2026-12-03, closing issue #158) formalizes the
patch handoff: the App never pushes workflow changes from agent
sessions — the agent keeps the workflow-only commit local, emits a
handoff block, and a human applies it from a real clone. Granting the
App the `workflow` permission — the alternative — was rejected:
it would let agent sessions modify CI with no human review, a worse
threat model.

Why it matters: the silent-failure mode seen in issue #154 / PR #156 —
the PR merged with CI still broken and nobody noticed until the
changelog fold refused to run. The handoff makes the manual step loud:
a ⚠ callout in the PR body plus a human checklist.

The recipe lives in `opencode/skills/packaging/SKILL.md`, section
"Workflow-file handoff"; the helper `opencode/bin/oh-patch` (usage:
`opencode/bin/oh-patch <branch> [--base <ref>]
[--patch-only]`) prints the ready-to-paste PR-body block. Evidence:
issue #154 / PR #156, session 2026-12-03, branch
`fix/changelog-fold-prettier-2026-12-03`.

Since #695 the drainer's handoff sweep turns those declarations into
label state: every open queue PR (bot author, `agent-<issue>-<stamp>`
branch) whose body carries the block's column-0 `Needs-human: <path>`
lines is labelled `needs-human` without anyone remembering to, and the
label comes off only by the sweep once every declared blob has landed
on the default branch (`path@<blob>` pins exact content; a bare path
for a deleted file lands by absence). A PR body with no declaration is
never relabelled, so a human who labels `needs-human` by hand keeps
removal in their own hands.

## CI reads: checks and commit statuses (issue #344)

Queue sessions that tick a "green in CI" acceptance box have to observe
the PR's CI: `gh pr checks <n>` reads the check runs and the combined
statuses of the head commit (REST `/commits/<sha>/check-runs`,
`/check-suites` and `/status`, plus the GraphQL `statusCheckRollup`).
Tokens minted by `gh-app-token` can only carry permissions the App
installation already has — minting never adds scopes — so the CI reads
must be granted on the App itself, by the owner (human step, once):

1. App settings → Permissions & events → Repository permissions: set
   **Checks** to Read-only and **Commit statuses** to Read-only.
   `actions: read` is deliberately not granted: `gh pr checks` only
   calls the Checks and Status APIs, so it is not needed and stays out
   under least privilege.
2. Accept the pending permission change for the installation when
   GitHub's UI asks, then verify on a PR in a **private** repository
   of the installation whose checks are still running or pending
   (public repositories read green without the grant — see below):

```bash
gh-app-token gh pr checks <n> --repo <owner>/<repo>
gh-app-token gh api repos/<owner>/<repo>/commits/<head-sha>/status
```

Both must list CI status where they previously 403'ed with
"Resource not accessible by integration" (pre-grant state reproduced
2026-12-07 on second-velocity PR #76: all three REST reads and the
GraphQL rollup returned 403). Tokens minted after the grant carry the
new scopes automatically — nothing to reinstall or re-wire.

Until the grant lands, the flow is owner-only: a queue session leaves
CI acceptance boxes unticked and says so, and a session that observes
these 403s points the owner here instead of guessing.

Verify on a **private** repository: on a public one these reads
succeed even without the grant — only a private repository's reads
actually fail while the permission is missing — so a public-repo
check is a false pass. That trap produced issue #1000 (observed
2026-12-21): `GET /app` and `GET /app/installations/<id>` (readable
with the App's own JWT, `gh-app-token jwt`) reported no `checks`,
`statuses` or `actions` permission, yet the same installation's token
read 200 from `/check-runs`, `/status` and `/actions/runs` on public
`mlhamel/factory` while identical calls on private
`mlhamel/second-velocity` returned 403. Green reads on a public repo
have verified nothing; the grant is evidenced only when a private
repository in the installation reads green. (The `/actions/runs`
read was part of the diagnostic sweep, not something `gh pr checks`
needs — that stays out under least privilege.)

## Verify

```bash
~/.local/bin/gh-app-token token --repo <owner>/<repo>
```

That prints a fresh 1-hour token — proof the key, the App ID and the
installation all line up. Do not share the token, do not paste it
anywhere; mint again next time.

## Security

The private key is the only long-lived credential. It lives only in
`~/.config/openhands/github-app.pem` (mode 600), never in the repo, never
in a log, and tokens are minted on demand and never persisted. The App
has the minimum permissions — repository `contents: write` and
`pull_requests: write`, plus the read-only CI reads of issue #344
(see "CI reads" below) — and is installed on selected repos, never
"all repositories".

- **Branch protection** is the guardrail that bounds the agent to
  pushing branches and opening human-reviewed PRs: a rule on `master` of
  every repo opened to the App (mandatory PR, required checks, no force
  push, no deletion). The scripts do not verify it — enable it in GitHub
  Settings → Branches before relying on the App.
- **Rotation** — regenerate the key in the App's GitHub settings (the old
  one dies immediately), replace the host file (mode 600), then verify
  with `factory setup --check`. An installed `gh-app-token` helper keeps
  working (the key is read by the same path either way); on the dev
  route `make gh-app-install` re-stages the shim.
- **Revocation** — uninstall the App from a repo to cut it off
  immediately; suspending or deleting the App cuts everything.
- **Residual risk (v1, accepted)** — on the host the agent runs as the
  user, so it can read the key file, exactly as it can in the Canvas
  container. What bounds the damage: least-privilege permissions, repos
  picked one by one, short-lived tokens, a key regenerable in a minute.

## Troubleshooting

- `key missing` — the App is not set up yet; run `factory setup` in a
  target repo (it walks App creation and records the pair, or prints
  the manual steps). The Canvas path's human steps live in
  `openhands/README.md`.
- `key … must be private (mode 600)` — run the `chmod 600` line the error
  prints; extra ACL entries: `setfacl -b <key> && chmod 600 <key>`.
- `integer GITHUB_APP_ID not found` — the conf file is missing or malformed;
  write `GITHUB_APP_ID=<integer>` into `~/.config/openhands/github-app.conf`
  (a fresh pair: `factory setup` does this for you).
- `gh is not installed` — install it first (Debian:
  `sudo apt install gh`), then re-run `factory setup`.
- `token cannot reach <owner>/<repo>` — the App is not installed on that
  repo; install it on selected repos in the App's GitHub settings.
- `installation rate limit exceeded (HTTP 403) … quota resets at <time>` —
  the App's rate-limit quota for the hour is exhausted (all installations
  and every App call share it); nothing is missing, wait for the printed
  reset window and re-run. A refusal shares the 403, the die reports
  "rate limit" only for an exhausted-quota body.
- `gh pr checks` or commit-status reads return 403 "Resource not
  accessible by integration" — the App instance lacks the CI-read
  permissions; the owner grants Checks: Read-only and Commit statuses:
  Read-only (see "CI reads" above).
- `git push` prompts for a username — the credential helper is not wired.
  The queue itself mints tokens in-process and never needs the helper; a
  host session that pushes does. On the dev route build the CLI and
  re-run `make gh-app-install` (install needs a resolvable factory
  binary; check `make status`, `github app` row); on a release-only
  host, point git at the binary's helper mode:
  `git config --global credential.helper '!factory ghapp credential'`.

## Uninstall

`make gh-app-uninstall` (dev route) removes the helper shim — or a
legacy helper still sitting at the path (link or copy) — and restores
the previous git credential helper when one was recorded (or removes it
when none was). A foreign helper (something else at the path) is left
untouched. The key and the conf are kept — re-run install to re-wire,
or pair them again with `factory setup`.
