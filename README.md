![factory banner](assets/banner.svg)

# factory

A self-hosted, model-agnostic asynchronous coding-agent orchestrator: a filed
GitHub issue in, a reviewed pull request out, a human merge in between. It
ships as one static Go binary that drives sandboxed, headless opencode
sessions — the model behind them is your choice.

## Demo

![demo](test/e2e/demo.gif)

A ~54 s recording of the manifest-first first-run story (#1025), five
scenes: the fresh-state walk of credential-less `factory setup` (the
manual GitHub App registration path), the manifest pairing walk that
records the GitHub App credentials, the real `factory setup` legs (the
pass that lands on `factory setup ready`, the idempotent re-run, the
`--check` report), the negative leg (a bogus App id stops classified,
nothing mutated) and the interactive provider selection — replayed
against a fully local stand-in stack, no real credentials, no network.
Shot after an install, it covers the `factory setup` legs — the
`curl | sh` install path itself is not part of the recording. It is
rendered from [`test/e2e/demo.tape`](test/e2e/demo.tape); the
scene-by-scene breakdown lives in
[test/e2e/README.md](test/e2e/README.md).

## How it works

1. File a task: an issue from the
   [agent-task template](.github/ISSUE_TEMPLATE/agent-task.md), labeled
   `agent-ready`.
2. The drainer runs as a systemd user unit on a fixed cadence, claims the
   issue (`agent-working`), and opens a sandboxed agent session for it.
3. The session implements the task and opens a pull request whose body says
   `Closes #N`.
4. In between, the respond pass handles what comes back: merge conflicts,
   CI failures, and review comments. Anything blocked lands as `needs-human`.
5. A human reviews and merges. That is the only gate nothing bypasses.

The full loop — labels, reap, slots, the AGENTS.md contract — is
described in [docs/agent-queue.md](docs/agent-queue.md).

## Features

Verified against master; in-progress work is marked.

- gVisor sandbox with an egress fence: sessions run in Docker under runsc,
  and outbound HTTP goes through an allow-list proxy (`docker/`).
- Session images: a shared base published to GHCR
  (`ghcr.io/mlhamel/factory-base`) plus an optional per-repo layer via the
  `image` key in `factory.toml`.
- Label state machine: `agent-ready` → `agent-working` → `agent-done` /
  `needs-human`, enforced by the repo workflow and guard script `factory
setup` installs.
- One-command idempotent `factory setup` with a read-only `--check` probe,
  including the provider knobs: pick `anthropic`, `ollama` or `openai`, a
  model (a per-provider default is suggested) and an API key stored at
  `~/.config/factory/keys/<provider>` (0700/0600) — never in `factory.toml`.
  Unset provider keeps opencode's default behavior. Details in
  [docs/queue-drainer.md](docs/queue-drainer.md) under _Providers, models
  and keys_.
- Session-cost stats and rollup over `costs.jsonl` (`factory stats`,
  `factory rollup`).
- Live job view: `factory show <n> --watch` follows a running session —
  current activity, step phase, progress bar, ETA, token tallies.
- One static Go binary (`CGO_ENABLED=0`), no database, no message broker; the
  only module dependency is `golang.org/x/sync`.
- Model-agnostic: every session is a headless opencode run, and the model
  comes from `factory.toml` — with an optional `provider` knob directing
  which backend serves it.
- In progress: native macOS host mode — no isolation, sessions launch on the
  host itself ([#713](https://github.com/mlhamel/factory/issues/713)). Native
  Windows stays unsupported: the supported Windows route is WSL2
  ([#801](https://github.com/mlhamel/factory/issues/801)).

## Platform support

| Platform | Mode              | Isolation                                      | Supervision           | Status                                                              |
| -------- | ----------------- | ---------------------------------------------- | --------------------- | ------------------------------------------------------------------- |
| Linux    | native            | gVisor sandbox + egress fence                  | systemd user units    | supported                                                           |
| macOS    | native            | none — host mode, sessions run unsandboxed     | launchd               | in progress ([#713](https://github.com/mlhamel/factory/issues/713)) |
| Windows  | native            | —                                              | —                     | no native port — use [WSL2](docs/wsl2.md)                           |
| Windows  | Hyper-V Linux VM  | gVisor sandbox + egress fence                  | systemd in the guest  | documented ([docs/windows-hyperv.md](docs/windows-hyperv.md))       |
| Windows  | WSL2 Linux distro | gVisor sandbox + egress fence (runsc unproven) | systemd in the distro | documented ([docs/wsl2.md](docs/wsl2.md))                           |

Windows has no native port: the supported routes run the Linux binary
under Windows — a [WSL2 distro](docs/wsl2.md)
([#801](https://github.com/mlhamel/factory/issues/801)) or a
[Hyper-V guest](docs/windows-hyperv.md). Native macOS host mode
([#713](https://github.com/mlhamel/factory/issues/713)) is in progress;
until it lands, macOS has no route.

## Install

Install — and upgrade — the binary in one line:

```sh
curl -fsSL https://raw.githubusercontent.com/mlhamel/factory/master/install.sh | sh
```

The script installs the latest release to `~/.local/bin/factory` and
re-renders the seeded queue units for the new binary
([#718](https://github.com/mlhamel/factory/issues/718)) — run it again to
upgrade in place, same steps, newer release. Linux is the supported host.
On Windows, run it inside a [WSL2 distro](docs/wsl2.md) or a
[Hyper-V guest](docs/windows-hyperv.md) — the release also ships a windows
asset, but that is not a supported route
([#801](https://github.com/mlhamel/factory/issues/801)); native macOS host
mode is in progress ([#713](https://github.com/mlhamel/factory/issues/713)).

Inside a WSL2 distro the same one-liner goes further, still one command:
the installer detects the distro from `uname -r` and chains straight
into `setup-wsl2.sh` from a factory checkout — cloning the checkout
first when none exists — so the WSL2 bootstrap ends in the script's own
`factory setup` pass
([docs/bootstrap.md](docs/bootstrap.md#wsl2)). With no terminal
reachable from the pipe, the installer prints the exact commands to run
by hand and returns.

On a native Linux host the binary is the whole install path — no factory
checkout anywhere in it. Prerequisites are guided, never auto-installed:
the installer prints the next steps, the exact commands below
(machine-level detail lives in
[docs/bootstrap.md](docs/bootstrap.md)), and two host tools are yours to
bring:

1. `git` — the queue clones repos with it (`git --version` to check).
2. Docker, with its daemon running (`docker version` to check).

Everything else is the binary's own `factory setup`, run in the repo you
want wired in — no checkout involved
([#937](https://github.com/mlhamel/factory/issues/937)):

- provisions the version-pinned `opencode` and `gh` — checksum-verified
  downloads into `~/.local/bin` (`versions.env` holds the pins; a
  factory-owned `gh` below the pin is upgraded to it, a `gh` outside
  `~/.local/bin` at 2.103.0 or newer is left as is, and a `gh` below
  that floor is never overwritten — the pass stops and prints the
  remediation);
- deploys the opencode config home (`~/.config/opencode`) — idempotent,
  and an existing payload is backed up before a fresh write;
- pairs the GitHub App credentials and verifies them by minting —
  sessions then run every GitHub call as the App token they mint on
  demand through `gh`/`gh-app-token`;
- installs the pinned runsc and registers it with the Docker daemon for
  the sandboxed modes — granted once as an explicit sudo consent; a
  refused or sudo-less pass writes nothing privileged and prints the
  manual recipe (Linux only).

`factory setup --check` verifies the same pass fully read-only — no
prompts, no writes.

Wire a repo into the press:

```sh
cd path/to/your-repo
factory setup          # scaffold + labels + drainer units
factory setup --check  # same verification, fully read-only
```

Building from source is the development route — clone and build; the
incantation is in [Development](#development).

## Use

1. File the task from the agent-task template and label it `agent-ready`.
2. Follow along: `factory show <n> --watch` — the live job view. Leave it
   running in a spare terminal.
3. Review the pull request when it lands; the respond pass answers review
   comments while you look. Merge.

Key commands — everything else is `factory <command> --help` plus
[docs/queue-drainer.md](docs/queue-drainer.md):

| Command                      | What it does                           |
| ---------------------------- | -------------------------------------- |
| `factory status`             | queue and service overview             |
| `factory list`               | recent jobs in the queue               |
| `factory show <n> [--watch]` | job report, live with `--watch`        |
| `factory show <n> --tree`    | sub-issue dependency tree              |
| `factory logs`               | drain log, one rendered event per line |
| `factory run [n]`            | drain one job right now                |
| `factory stats`              | cost history over `costs.jsonl`        |
| `factory clean [--apply]`    | reap stale worktrees and session logs  |
| `factory setup [--check]`    | wire this repo into the press          |

## Configuration

Per-repo knobs live in `factory.toml`; precedence is built-in defaults, then
the file, then `QUEUE_*` env vars — machine paths, repo identity and tokens
stay env-only. The knobs: `max_parallel`, `model`, `signals`,
`conflict_max_attempts`, `timeout_seconds`. The full reference is the
[drainer manual](docs/queue-drainer.md); `factory.toml` itself is commented
in this repo.

## Development

The development route — clone and build from source:

```sh
git clone https://github.com/mlhamel/factory
cd factory
make build    # compiles build/factory (CGO_ENABLED=0)
make install  # copies it to ~/.local/bin/factory and re-renders seeded queue units
```

`make` lists the targets (help output only); the working set:

| Target                          | What it does                                          |
| ------------------------------- | ----------------------------------------------------- |
| `make build` / `make install`   | compile / install the binary                          |
| `make test`                     | node tests + shell suite + Go tests (`PKG=…` → those) |
| `make test-shell [FILTER=…]`    | shell suite only                                      |
| `make lint` / `make lint-shell` | gofmt + vet + repo lints / shellcheck                 |
| `make ci-go-test-race`          | `go test -race ./…` under the CI runner env           |
| `make docker-build`             | build the session images                              |
| `make changelog`                | fold `changelog.d/` into `CHANGELOG.md`               |

Go 1.26 per `go.mod`: when the resolved `go` is older or missing, the make
targets prepend the repo-provisioned toolchain (`go/install.sh`, pinned in
`versions.env`). See [AGENTS.md](AGENTS.md), "Go toolchain".

Docs, in reading order:

- [docs/agent-queue.md](docs/agent-queue.md) — the press end to end
- [docs/queue-drainer.md](docs/queue-drainer.md) — drainer, responder and
  triage-digest manual; the `QUEUE_*` reference
- [docs/queue-docker.md](docs/queue-docker.md) — session images and the
  gVisor runtime
- [docs/queue-coordinator.md](docs/queue-coordinator.md) — the coordinator
- [docs/github-app-opencode.md](docs/github-app-opencode.md) — GitHub App
  credential plumbing
- [docs/policy.md](docs/policy.md) — guidance, permissions and GitHub policy
  layers
- [docs/threat-model.md](docs/threat-model.md) — what the fence defends
- [docs/issue-splitting.md](docs/issue-splitting.md) — when a task splits
- [docs/po-review.md](docs/po-review.md) — product-owner review pass
- [docs/triage-rollout.md](docs/triage-rollout.md) — triage rollout
- [docs/bootstrap.md](docs/bootstrap.md) — machine bootstrap details
- [docs/web-ui.md](docs/web-ui.md) — the opencode web UI over Tailscale
- [docs/windows-hyperv.md](docs/windows-hyperv.md) — Windows via a Hyper-V
  guest
- [docs/wsl2.md](docs/wsl2.md) — Windows via a WSL2 distro
- design history: [docs/queue-drain-go.md](docs/queue-drain-go.md),
  [docs/theme-styleguide.md](docs/theme-styleguide.md)
- upstream startup-race notes:
  [upstream-opencode-startup-race.md](docs/upstream-opencode-startup-race.md)

## History

Factory began as a dotfiles-and-opencode workshop and was consolidated into
this repo in October 2026; the machine bootstrap sections it grew out of now
live in [docs/bootstrap.md](docs/bootstrap.md).
