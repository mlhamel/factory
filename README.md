# factory

Machine setup and AI agent toolkit of Mathieu Leduc-Hamel.

## List of configurations

- [opencode](opencode/) — AI agent toolkit: rules, commands, skills, plugins
- [docs](docs/) — threat model + security docs for the factory
- [homebrew](homebrew/) — Brewfile + lockfile (macOS-only; see [homebrew/README.md](homebrew/README.md))
- [apt](apt/) — Aptfile + generate/install scripts (Debian/Ubuntu; see [apt/README.md](apt/README.md))
- [openhands](openhands/) — Agent Canvas (Docker) launcher: one-command `up`
  with pinned versions, a host-UID image and optional GitHub App auth
- [specs](specs/) — OKF-format spec documents (see [specs/README.md](specs/README.md))

## Quick start

One command, fresh machine to working (installs opencode if missing,
symlinks the config, wires Director, installs apt packages on
Debian/Ubuntu, wires the prek commit hook; per-step SKIP\_\* env vars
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

## Development

Linting runs locally via [prek](https://github.com/j178/prek) and in CI on
every push/PR (`.github/workflows/lint.yml`):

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
