![factory banner](assets/banner.svg)

# factory

The factory is a small brass-and-copper workshop for one machine. It
provisions the machine — opencode, Director, Agent Canvas, the web UI
over Tailscale, Homebrew and apt packages, all pinned in `versions.env`
— and it runs the agent task queue: the press that turns filed issues
into reviewed pull requests, one drain pass every five
minutes by default (the `timer_interval` knob in `factory.toml` —
re-run `factory install` to apply a change).

Half machine setup, half agent toolkit. The `factory` binary seeds any
repo with the task-queue tooling and drains that repo's queue, driving
one opencode session per issue in its own worktree. File the work as
issues, label them `agent-ready`, and the press does the rest — humans
review and merge the PRs like any other.

## What's in the workshop

- [opencode](opencode/) — AI agent toolkit: rules, commands, skills, plugins
- [docs](docs/) — threat model + security docs for the factory
- [homebrew](homebrew/) — Brewfile + lockfile (macOS-only; see [homebrew/README.md](homebrew/README.md))
- [apt](apt/) — Aptfile + generate/install scripts (Debian/Ubuntu; see [apt/README.md](apt/README.md))
- [openhands](openhands/) — Agent Canvas (Docker) launcher: one-command `up`
  with pinned versions, a host-UID image and optional GitHub App auth
- [specs](specs/) — OKF-format spec documents (see [specs/README.md](specs/README.md))
- [cmd/factory](cmd/factory/) — the `factory` binary (Go): seeds any repo with the agent
  task queue tooling and drains that repo's queue
  (manual: [The factory binary](#the-factory-binary) below)

## Quick start

One command, fresh machine to working (installs opencode if missing,
symlinks the config, wires Director, installs apt packages on
Debian/Ubuntu, installs prek via uv when missing and wires the prek
commit hook; per-step SKIP\_\* env vars
documented in the script):

```bash
git clone https://github.com/mlhamel/factory.git ~/factory
~/factory/setup.sh
```

Or step by step:

```bash
cd ~/factory   # all paths below assume the clone lives here
```

Version pins for opencode, Director, the Agent Canvas image and the Go
toolchain live in the root `versions.env` — one file shared by `setup.sh`,
the openhands launcher, `go/install.sh` and `opencode/setup-director.sh`,
compared weekly against upstream by CI (`.github/workflows/versions.yml`).

### opencode

Deploy the opencode config (symlinks it into place):

```bash
~/factory/opencode/install.sh
```

Manual equivalent (only if `~/.config/opencode` does not already exist —
running `ln -s` into an existing real directory nests the link inside it):

```bash
ln -s ~/factory/opencode ~/.config/opencode
```

`install.sh` backs up an existing `~/.config/opencode` _directory_
(pre-existing symlinks are simply removed).

#### What's inside

| Path                | Purpose                                                                                      |
| ------------------- | -------------------------------------------------------------------------------------------- |
| `AGENTS.md`         | Agent rules, loaded in every session (kept lean)                                             |
| `opencode.json`     | Global permissions (relaxed posture)                                                         |
| `agents/`           | Custom agents: `ask.md` (read-only Q&A), `review.md` (cross-model code review via `@review`) |
| `commands/`         | TUI commands (`/bless`, `/new`, director/session workflow)                                   |
| `skills/`           | Deep docs loaded on demand (`workflow`, `scaffolding`)                                       |
| `plugins/`          | JS plugins (director state, Obsidian session logger)                                         |
| `install.sh`        | One-command deploy via symlink                                                               |
| `setup-director.sh` | Optional: install Director binary + wire opencode                                            |

See [opencode/README.md](opencode/README.md) for the full architecture,
custom agents, and prerequisites.

### Homebrew

`setup.sh` runs `brew bundle` on the Brewfile as its packages step on
macOS (Homebrew itself is the only prerequisite; if it is missing,
`setup.sh` warns and continues). The Rake flow below stays as a manual
alternative — it needs Ruby with Bundler (`brew install ruby &&
gem install bundler`).

Install the packages listed in the Brewfile:

```bash
cd ~/factory
bundle install        # rake, pinned in Gemfile
rake                  # = rake homebrew:install → brew bundle install
```

Refresh the Brewfile after installing/removing packages:

```bash
rake homebrew:update  # = brew bundle dump --force
```

### apt (Debian/Ubuntu)

```bash
sudo ~/factory/apt/sources.sh   # third-party vendor repos (idempotent)
~/factory/apt/install.sh         # install everything in the Aptfile
~/factory/apt/generate.sh       # refresh the Aptfile from this machine
```

See [apt/README.md](apt/README.md) for the filters, sources.sh, and caveats.

### go

`go.mod` claims go 1.26.0 while the distro go is older, and Go's own
toolchain auto-download fails when a host GOENV sets `GOSUMDB=off` +
`GOPROXY=direct`. `setup.sh` therefore provisions the pinned toolchain
from `versions.env`:

```bash
~/factory/go/install.sh         # sudo → /usr/local/go + /usr/local/bin on PATH
make go-install                 # the same, via make
GO_PREFIX="$HOME/.local/go" GO_BIN_DIR="$HOME/.local/bin" ~/factory/go/install.sh
```

The tarball is checksummed against the official go.dev release manifest
before it lands; `./go/install.sh --dry-run` prints the plan first.

### openhands (Agent Canvas)

Bring up a fully configured Agent Canvas (Docker) — host-UID image,
pinned versions, persistent state, optional GitHub App auth:

```bash
openhands/openhands.sh up       # or: status / restart / down / help
make openhands-up               # the same, via make (all subcommands in `make help`)
```

Then open <http://localhost:8000/canvas>. Conversations, agent profiles,
the opencode binary and its config persist across restarts. See
[openhands/README.md](openhands/README.md) for the host-identity model,
the GitHub App wiring and the migration helpers.

### Web UI (Tailscale)

Drive opencode from the laptop over Tailscale — the web UI opencode
ships itself, run on the always-on PC as a systemd user unit:

```bash
make web-install   # install the unit, generate the password, start it
make web-status    # unit state + HTTP probe
make web           # same server in the foreground instead
```

Then open the printed `http://<tailscale-ip>:4096` URL and sign in with
the server password. See [docs/web-ui.md](docs/web-ui.md) for the
password file, the security notes (Tailscale-only, plain HTTP) and
troubleshooting.

## The factory binary

Everything above provisions the machine; the `factory` Go binary
([cmd/factory](cmd/factory/)) is the press itself. It runs the agent
task queue on that machine: `setup` seeds any repo with the tooling,
`queue` drains that repo's issue queue by driving opencode sessions.
This is the short manual —
[docs/agent-queue.md](docs/agent-queue.md) covers the design and triage
rules, [docs/queue-drainer.md](docs/queue-drainer.md) the full operation
manual (per-step behavior, recovery, knobs, known limits).

### Install

```bash
make build    # compiles cmd/factory to build/factory
make install  # installs it to ~/.local/bin/factory
```

### Seed any repo: `factory setup`

Run it inside the target repo, with a `gh` authenticated against that
repo. It writes no per-repo scripts; one idempotent pass — every step
reports `created` / `already present` / `skipped`:

1. creates the five queue labels (`agent-ready`, `agent-working`,
   `agent-done`, `needs-human`, `needs-triage`)
2. appends the `## Tooling boundary` section to the repo's `AGENTS.md`.
   Append-only: the file is never rewritten, and the heading is matched
   as an exact full line, so a re-run does not append twice
3. seeds `.github/ISSUE_TEMPLATE/agent-task.md` — the template agent
   tasks are filed with (an existing template is never overwritten)
4. distributes the queue label state machine —
   `.github/workflows/label-state.yml`, the workflow that runs the
   state script `opencode/bin/enforce-label-state`. A missing file
   is created; a stale copy that git can
   restore (the working-tree bytes match the index or the HEAD copy)
   is refreshed — the repo owner reviews, commits and pushes it
   themselves, `factory setup` never pushes (GitHub App tokens cannot
   write workflow files); a locally modified or untracked file is
   reported and left untouched, never clobbered
5. scaffolds the per-repo config `factory.toml` — only when the file
   is absent, with every documented key commented out — the numeric
   knobs at their built-in defaults, the rest illustrative examples
   (precedence: built-in defaults < file < `QUEUE_*` env vars), so the
   scaffold alone changes nothing until a knob is uncommented; a
   `factory.toml` that already exists — hand-written or locally
   modified — is left byte-for-byte untouched, never rewritten
6. wires the drainer systemd user units — a timer dispatches one drain
   pass every 5 minutes by default (`timer_interval` in `factory.toml`
   sets the cadence at install time — re-run `factory install`
   to apply; each pass its own systemd-run transient, so overlapping
   ticks are safe). Pass `--no-install` to stop after the repo edits
   and wire the units later with `factory install`

Flags: `--tooling-repo owner/repo` replaces `mlhamel/factory` in the
boundary text (for vendored factory checkouts); `--no-install` as
above. A failed run recovers by re-running the same command.

#### The closing report and exit codes

The pass closes with a consolidated report (`#746`): one line per step
— the credential preflights, the five artifact steps, the push check,
the config, the drainer units, the sandbox preflight — each with its
state on the report lines (`✓` verified, `created`, `present`,
`skipped`, `absent`, `action required` prefixed by the exact fix), and
an explicit remaining-manual-actions list. When a human has nothing
left to do the report reads `queue: remaining manual actions: none`
and `queue: setup ready`; otherwise every open item is named with its
fix — adding a missing App key, installing the GitHub App, pushing the
label-state files, enabling the drainer units — under
`queue: setup action required (N)`. Setup prints what it needs; it
never commits, pushes, or installs the GitHub App itself.

Exit codes: `0` — everything is ready; `2` — the pass completed, but
at least one manual action remains (the report on stdout is the
product, the stderr hint stays empty); `1` — hard errors only (unknown
arguments, a step failing mid-pass).

#### Readiness probe: `factory setup --check`

`--check` runs every step's verification with zero writes — no file,
label, or unit is touched — and prints the same report, its rows
phrasing what a full setup would create. Its exit code turns the
report into the automation-facing readiness probe: `0` ready, `2`
action required, `1` hard error. `--check` and `--no-install` are
mutually exclusive — a verification pass has no install step to skip.
Even the sandbox image probe stays read-only: an image missing from the
docker store is reported as what a full setup would do — docker-pull it
host-side before claiming (#723) — never pulled during the check.

### File and drain agent tasks

1. File agent tasks as issues on the Agent task template (context,
   task, acceptance criteria, constraints, out of scope), label them
   `agent-ready`. What makes a good agent task lives in
   [docs/agent-queue.md](docs/agent-queue.md) ("Triage").
2. The drainer claims `agent-ready` issues (label flips to
   `agent-working`), runs one opencode session per issue in its own
   worktree and opens a PR — `agent-done` when the session lands, or
   `needs-human` when it blocks. Humans review and merge those PRs like
   any other; `needs-triage` is for issues the drainer filed itself.
3. Watch and operate from the PC:

```bash
factory status         # timer state, last pass, label counts
factory list           # one row per working/done/blocked issue
factory logs [issue]   # follow a session log, rendered; --raw = JSON
factory show <issue>   # what the drainer knows about one issue
factory show <issue> --tree   # its sub-issue tree: state, blockers
factory run [<issue>]  # one drain pass, or one issue, right now
factory clean --apply  # reap stuck claims, prune orphan worktrees
```

The remaining verbs (`review`, `resume`, `uninstall` and the `respond*`
responders) are documented in `factory --help` and
[docs/queue-drainer.md](docs/queue-drainer.md). Install writes each
instance a systemd EnvironmentFile pairing the repo with its checkout
(`QUEUE_REPO`, `QUEUE_REPO_DIR`); the GitHub credential comes from
`QUEUE_GH_APP_TOKEN` or the default `~/.local/bin/gh-app-token`
helper.

## Development

Every piece that leaves the workshop passes the inspection bench.
Linting runs locally via [prek](https://github.com/j178/prek) and in CI on
every push/PR (`.github/workflows/lint.yml`). setup.sh installs prek with
`uv tool install prek` during bootstrap (when neither prek nor uv is
available it degrades gracefully — gates move back to CI), then wires the
git hooks:

```bash
prek install          # wire git hooks (once per clone)
prek run --all-files  # run everything now
```

Hooks: whitespace/EOF/merge-conflict hygiene, JSON validation, markdownlint,
shellcheck on the setup scripts, prettier on markdown/JSON. Lockfiles
(`package-lock.json`, `Brewfile.lock.json`), `node_modules/`, and the
Director-managed `opencode/plugins/` are excluded.

`make` targets give local parity with the CI jobs — `make test` runs the
full suite (node tests + shell suite), `make help` lists every target
(opencode/openhands lifecycle, machine bootstrap, maintenance). `make
status` is the daily report — one line per component (opencode, Director,
Agent Canvas, ollama gateway, opencode web UI) with running state and
version-pin state against `versions.env`; it mutates nothing and always
exits 0, while `./sync.sh --check` is the drift gate. User-facing
targets print the repo's ASCII "factory" sign (`banner.sh`): interactive
TTY only, silent when piped or under `NO_COLOR`.

Tests run in CI too (same workflow, `test` job) — see
[test/README.md](test/README.md):

```bash
make test                            # full suite: node tests + shell suite
node --test test/plugins/*.test.js   # one node suite
bash test/shell/run.sh               # shell suite, alone
```

Notable changes are recorded in [CHANGELOG.md](CHANGELOG.md), newest
first, keyed to the committing hash.

## History note

This repo merged two previously unrelated histories in Oct 2026: the
original Homebrew-based dotfiles and the opencode toolkit. They coexist
in separate directories (`homebrew/`, `opencode/`); no shared files.
