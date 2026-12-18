# OpenHands — automated setup

`openhands.sh` brings up Agent Canvas (Docker) **fully configured**, with no
manual intervention on every start.

## What `up` does

1. **Host identity** — builds a local image derived from the pinned Canvas,
   where the `openhands` account uses the UID/GID of the user running the
   script. The container stays non-root; files created in the projects,
   including `.git/config` and the indexes, are owned directly by the host
   user. No recursive ACL over the projects.
2. **Config** — writes `~/.local/share/openhands/opencode-container.jsonc`
   if absent: Ollama provider → `http://host.docker.internal:11434/v1`, in
   the opencode **v2** schema (`providers` / `package` / `settings`), the
   9 gateway models pinned (including `glm-5.3-flash:cloud`, context and
   output capped at 65536 tokens — every model carries both `limit.context`
   and `limit.output`).
3. **GitHub App** (optional) — when `~/.config/openhands/github-app.pem`
   and the App ID (`~/.config/openhands/github-app.conf`, not a secret)
   are present: the key (initially mode 600, read-only for the container
   user) is mounted read-only, the `gh-app-token` helper is dropped into
   the persistent opencode folder and wired as the container's git
   credential helper — push and PR go through short-lived tokens, minted
   on demand, nothing is persisted. Key absent: `up` warns and continues.
   Too-broad permissions or a missing App ID: `up` fails with the fix in
   the message.
4. **Container** — starts `ghcr.io/openhands/agent-canvas` at the
   `AGENT_CANVAS_VERSION` pinned in the root `versions.env` (detached,
   named `openhands-canvas`), with: projects mounted, the
   `openhands-state` state volume and the persistent opencode folder
   (`~/.local/share/openhands/opencode` → `/home/openhands/.opencode`, the
   binary survives restarts). The UI must be answering before the config
   is installed; an early stop prints the state, the exit code and the
   last 30 lines of logs.
5. **Config install** — copies the config into the container (`mkdir -p` +
   `docker cp` + `chown`). Deliberately not a mount: mounting the file
   under `.config` makes that directory unwritable for uid 10001 and
   agent-canvas refuses to start ("Browser config directory is not
   writable"). The copy is redone on every `up`, so a recreated container
   always receives the current config. The `mkdir -p` is needed: a fresh
   container has no `.config/opencode/` yet (opencode creates it on first
   launch). If the repo is adjacent to the script (normal checkout), the
   global rules (`AGENTS.md`, including "plan first") and skills are
   copied into the same folder: the ACP agent reads them like a host
   agent. The skills tree is cleared then re-copied, so skill deletions
   on the repo side propagate.
6. **Profiles** — seeds four opencode agent profiles into the container
   (`opencode-build`, `opencode-ask`, `opencode-plan`, `opencode-review`),
   each pinning its ACP session mode: present ones are kept (changes made
   in the UI survive); absent ones are written from canonical
   definitions; the generic `opencode-acp` preset is removed.
7. **Binary** — installs the opencode pinned in `versions.env`
   (`OPENCODE_VERSION`) via the V2 installer (`opencode.ai/v2/install`)
   if absent or if the version differs — a leftover 1.x binary is
   replaced, and the reported version must be the pinned one (the install
   lands in the persistent folder: one-time cost).
8. **Health** — waits for the UI to answer, then prints a summary.

## Usage

From this repo (or after copying it into `~/bin`, which must be on the
PATH, with `Dockerfile`, `migrate-ownership.sh` and `versions.env` beside
it):

```sh
openhands/openhands.sh            # up (default)
openhands/openhands.sh up         # same — safe to re-run, redoes only what is missing
openhands/openhands.sh status     # container + UI + binary + config + rules + GitHub App
openhands/openhands.sh down       # stops + removes the container (state and files kept)
openhands/openhands.sh restart    # down + up
openhands/openhands.sh help
```

Then open <http://localhost:8000/canvas>.

## Host identity and migrating from uid 10001

Run the script with your normal user, **not with sudo**. The UID/GID come
from `id -u` / `id -g`; root identities and collisions with another
account of the image are refused. The local image is named
`factory/agent-canvas:<version>-uid<uid>-gid<gid>`; the Docker cache
avoids rebuilding unchanged layers. The account named `openhands`, its
home and the upstream entrypoint remain available. `up` refuses to reuse
an old container with a different identity.

To migrate the existing state once:

```sh
bash openhands/openhands.sh migrate-state
bash openhands/openhands.sh restart
bash openhands/openhands.sh status
```

`migrate-state` builds the image first, stops Canvas, then archives the
`openhands-state` volume and the persistent OpenCode folder into
`~/.local/share/openhands/backups/identity-*/` (700 folder, 600 archives,
ACLs and extended attributes included). The archives may contain
sensitive data: do not commit them. A failed backup aborts the migration
before any ownership change. The command can interrupt an active
conversation; wait for it to finish before launching it. Backups are not
removed automatically.

A network-less init container, with only the two persistent locations and
the migration helper mounted, replaces the 10001 owners/groups with your
UID/GID. No project or GitHub key is mounted into that helper. Other
owners are reported and kept. The volume and profiles are not removed.
`up` asks for this migration when it still detects uid/gid 10001 entries;
it never fixes them silently.

Migrating the old files of the projects is a **separate** operation:

```sh
bash openhands/openhands.sh migrate-workspace --dry-run "$PWD"
bash openhands/openhands.sh migrate-workspace "$PWD"
```

Only repos explicitly named under `~/src/github.com/mlhamel/` are
accepted, never the whole root. The command asks for sudo, does not
follow symbolic links and does not descend into other filesystems. It
changes only the 10001 UID/GID pairs, without touching content or
executable bits. A linked worktree does not migrate the Git metadata
living outside its folder: select its main checkout too if needed.
`opencode/bin/oh-fix` remains a troubleshooting tool for the old model,
not a normal prerequisite after the migration.

When rolling back, keep Canvas stopped, restore both archives with their
numeric owners/ACLs from a root init container limited to the same
locations, then recreate the container with the old image and its
identity. Do not delete the backups before you have verified the
conversations and profiles.

## GitHub App (optional) — push and PR

Without wiring, the Canvas agent commits locally but can neither push nor
open PRs. Wiring a GitHub App gives it both, multi-repo, with a minimal
secret: the private key stays a host file (mode 600) mounted read-only,
and the container only ever gets short-lived installation tokens (1 h),
minted on demand and never persisted (no logs, no dotfiles, no git).

### The `gh` decision

`openhands.sh` does not install `gh`. The helper serves as the git
credential helper (transparent push/pull) and, for the rest, the agent
calls it in `gh` mode: `gh-app-token gh pr create …` mints a token on
each call and exports it as `GH_TOKEN`. If `gh` is missing from the
image, the agent installs it into the persistent folder (like opencode)
or falls back to the GitHub API with `curl` + `gh-app-token token`.

### Human steps (once, in the GitHub UI)

1. **Create the app** — GitHub → Settings → Developer settings → GitHub
   Apps → New GitHub App; free-form name (`openhands-agent`), webhook
   inactive (no useful events).
2. **Permissions** — repository only, the minimum: `contents: write` (push
   branches), `pull_requests: write` (open PRs), and the CI reads
   `checks: read` + `commit_statuses: read` (observe PR checks from
   agent sessions, issue #344); `metadata: read` is implicit. No other
   repository permission, no organization/user permission.
3. **Private key** — "Generate a private key" (PEM), to download once.
4. **Install the app** — on _selected repositories_ (never "all
   repositories"): factory first, then the repos to open.

### Host layout and wiring

- `~/.config/openhands/github-app.pem` — the key, **mode 600**. The only
  secret: never in the repo or the image, never copied outside the
  read-only mount (`/run/openhands-github-app.pem`). This path stays out
  of `.config` so as not to create that folder root-owned and stop Canvas
  from writing into it.
- `~/.config/openhands/github-app.conf` — not sensitive data:
  `GITHUB_APP_ID=123456` (public id of the app).

On the next `up`: key absent → `up` warns and continues without wiring;
key present → read-only mount, `gh-app-token` helper dropped (755) into
the persistent opencode folder and configured as the container's git
credential helper; too-broad permissions or missing App ID → `up` fails
with the fix in the message. The `up` and `status` summaries show the
state (wired, App ID shown / not wired).

The key must belong to the host user and stay private (600). The
container uses the same UID now: no extra read ACL is needed. `up`
accepts then removes only the legacy `user:10001:r--` ACL, including
when it is masked by a legacy `chmod 600`. Any other named ACL, any
access for the owning group or others, or a legacy write/execute right
for uid 10001 is refused. The mount stays read-only even if the host
owner can write the file.

After upgrading from the old mount inside `.config`, run
`openhands/openhands.sh restart` once. The container is recreated, but
the `openhands-state` volume, the profiles and the persistent binary are
kept. `up` refuses a container whose key mount is incompatible rather
than continuing with a wrong wiring. If the container is stopped,
`status` says the in-container checks are unavailable, without claiming
the files are missing.

### Prerequisites and guardrails

- **Branch protection** — rule on `master` of every repo opened to the
  app: mandatory PR (one approval, dismiss stale, code-owner review via
  `.github/CODEOWNERS`), required `prek`/`test` checks and up-to-date
  branch, linear history, no force push and no deletion, enforced for
  admins. The script does not verify it: this is what bounds the agent
  to pushing branches and opening humanly-reviewed PRs. Commands: "Full
  setup" below.
- **Rotation** — regenerate the key in the app settings (the old one dies
  immediately), replace the host file (mode 600), run
  `openhands.sh restart`.
- **Revocation** — uninstall the app from a repo to cut it off
  (immediate); suspending or deleting the app cuts everything.
- **Residual risk (v1, accepted)** — a prompt-injected agent can read the
  mounted key. What bounds the damage: least-privilege permissions, repos
  picked one by one, short-lived tokens, a key regenerable in one minute.

### Full setup (commands)

Once the human steps above are done (app created, key downloaded):

```bash
mkdir -p ~/.config/openhands
install -m 600 ~/Downloads/mlhamel-openhands-agent.<date>.private-key.pem \
  ~/.config/openhands/github-app.pem
echo 'GITHUB_APP_ID=<id-of-your-app>' > ~/.config/openhands/github-app.conf
openhands/openhands.sh up      # mounts the key read-only, drops the helper
openhands/openhands.sh status  # expected: GitHub App wired, App ID shown
```

Branch protection is applied with a personal ephemeral PAT — not the app
token: the app keeps its minimum (contents + pull requests),
Administration is above its scope.

```bash
read -rs GH_PAT && export GH_PAT
REPO=factory                  # repeat for every repo opened to the app
curl -s -X PUT -H "Authorization: Bearer $GH_PAT" \
  "https://api.github.com/repos/mlhamel/$REPO/branches/master/protection" \
  -d '{"required_status_checks":{"strict":true,"contexts":["prek","test"]},"enforce_admins":true,"required_pull_request_reviews":{"required_approving_review_count":1,"require_code_owner_reviews":true,"dismiss_stale_reviews":true,"require_last_push_approval":false},"restrictions":null,"required_linear_history":true,"allow_force_pushes":false,"allow_deletions":false,"lock_branch":false}'
unset GH_PAT REPO
```

The `contexts` are the repo's CI jobs (`prek`, `test` for factory; `[]`
for a repo without CI). The CODEOWNERS (`.github/CODEOWNERS`, one line:
`* @mlhamel`) is versioned with the repo; for a new repo opened to the
app, add it via a PR — it is what surfaces the code-owner review in the
rule above.

### Same App for opencode (direct)

The same App, key and conf serve opencode running directly on the host
(TUI or web UI) — no second App, no second key. `factory setup` (no
factory checkout needed) records and verifies the pair; host-side
`git push` additionally needs a `gh-app-token` credential helper — the
dev-route manager (`make gh-app-install`, driving `opencode/gh-app.sh`):
the helper lands in `~/.local/bin` and is pinned as the global git
credential helper, so the agent pushes and opens PRs itself. See
`docs/github-app-opencode.md`.

## The ACP setting automatically pinned (persistent)

Canvas exposes no ACP mode selector; the session mode derives from the
selected agent profile (`acp_session_mode`). So `up` seeds one opencode
profile per mode, directly into the `openhands-state` volume
(`/home/openhands/.openhands/agent-profiles/`):

- `opencode-build` — the built-in agent, the only profile that can edit
- `opencode-ask` — read-only, straightforward answers
- `opencode-plan` — prepares a plan without changing anything
- `opencode-review` — code review by Kimi (also a subagent via `@review`)

All point to Command: `/home/openhands/.opencode/bin/opencode acp` and
Model: `ollama/glm-5.3-flash:cloud` — no manual setting anymore. Then, a
new conversation: the opencode agent runs on GLM-5.3-Flash through the
Ollama gateway, with the session mode of the chosen profile. Verify with
the usual probe (`which opencode; opencode --version; …; what model are
you running on…`).

The mode agents copied into the container (`opencode/agents/` on every
`up`) carry the same names: **Ask**, **Plan**, **Build** and **Review** —
choosing the profile chooses the ACP session mode and its matching
instructions.

## What persists where

| Item                                | Location                                                                                                      | Survives a restart?          |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| Canvas state (incl. agent profiles) | Docker volume `openhands-state`                                                                               | yes                          |
| opencode agent profiles             | `/home/openhands/.openhands/agent-profiles/` (vol.) + `~/.local/share/openhands/agent-profiles/` (host, copy) | yes                          |
| opencode binary                     | `~/.local/share/openhands/opencode/bin/`                                                                      | yes (mounted)                |
| Container opencode config           | `~/.local/share/openhands/opencode-container.jsonc`                                                           | yes (recopied on every `up`) |
| Global rules + skills + agents      | repo `opencode/` (`AGENTS.md`, `skills/`, `agents/`)                                                          | yes (recopied on every `up`) |
| Projects                            | `~/src/github.com/mlhamel`                                                                                    | yes (mounted, ACL)           |

To force an opencode reinstall: delete `~/.local/share/openhands/opencode`
then run `openhands.sh up` again.

## Known limits

- Canvas has no ACP mode selector: the four opencode profiles pin the
  modes. `up` seeds each missing profile and removes the generic
  `opencode-acp` preset; a profile already present is never overwritten
  (the volume settings win, including those made in the UI). No manual
  setting in the UI anymore.
- The ACP agent has no access to the host mechanics (plugins, Director,
  permissions) — only to the Ollama + GLM provider. The instructions, on
  the other hand, are copied into the container on every `up`
  (`AGENTS.md` + skills, including `planning`, + `agents/`): the
  "plan first" behavior applies on the canvas side too. That is
  intentional: the plugins are not installed into the container.
- The embedded config uses the opencode **v2** schema (`providers` /
  `package` / `settings`), matching the 2.x binary pinned in
  `versions.env` — the script no longer installs a 1.x binary, and
  refuses to finish `up` when one is left.
- opencode and the image are pinned in the root `versions.env`
  (`OPENCODE_VERSION`, `DIRECTOR_VERSION`, `AGENT_CANVAS_VERSION`) — the
  same file read by `setup.sh` and `opencode/setup-director.sh`, compared
  weekly against upstream by `.github/workflows/versions.yml`. To upgrade:
  edit `versions.env` and run `up` again (the container will be recreated;
  the binary and config persist).
- The script does not start Ollama: the systemd gateway
  (`ollama.service`, `OLLAMA_HOST=0.0.0.0:11434`) must already be running.
- The GitHub App wiring is optional and `master` branch protection is not
  verified by the script (GitHub Settings → Branches, mandatory PR); in
  v1 the private key stays readable in the container (mounted read-only)
  — see "GitHub App (optional)".
- First launch on a machine: that is the real test (the Docker parts are
  not covered by the shell harness, which runs with a stubbed `docker`).
