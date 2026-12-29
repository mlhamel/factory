# Machine bootstrap

The factory itself needs only the prerequisites listed in the
[README](../README.md#install). Everything below is the machine-level detail
behind them — the parts of the original dotfiles-era setup that still matter,
kept here instead of in the README. The wrapper targets that used to back
them (`make setup`, `make status`, `make ollama`, `make web-install`, …) are
gone: run the scripts directly.

## WSL2

`setup-wsl2.sh` takes a fresh WSL2 distro to a running factory in one pass:
WSL2 detection, distro prerequisites, systemd enablement in `/etc/wsl.conf`
(a VM restart from the Windows side separates the two halves), the pinned
opencode CLI and Go toolchain, the factory CLI, the GitHub App helper, the
queue knobs, the gVisor sandbox + runsc proof, then the final
`factory setup` pass. It defers to this doc and to the `#803` checks inside
`factory setup`; the Windows-side manual actions are printed verbatim. Stages
and knobs are documented in the script itself — read
[`setup-wsl2.sh`](../setup-wsl2.sh) before the first run. The operating
facts of a distro once factory runs — environment checks, keepalive,
sandbox posture — are consolidated on [wsl2.md](wsl2.md).

The installer one-liner is a second entry point on a distro: under
WSL2, `install.sh` detects the distro from `uname -r`, then chains with
execution into `setup-wsl2.sh` from a factory checkout, cloning the
checkout first when the machine has none — no separate clone-and-run
needed. When the pipe has no terminal to hand over (`curl | sh` never
reads its own stdin), the installer prints the exact commands instead
of chaining, and returns.

## opencode with the version pins

`versions.env` is the single source of truth for every pin (opencode, Go,
Director). Install the pinned opencode CLI:

```sh
opencode/install.sh
```

`./sync.sh --check` reports drift against the pins without touching anything;
`make sync` aligns the machine. The report-only status board:

```sh
./status.sh
```

## Go toolchain

`go.mod` requires go 1.26.0; a distro `go` older than that fails with an
opaque toolchain-download error. `go/install.sh` installs the pinned version
under `GO_PREFIX` (default `/usr/local/go`) and symlinks the binaries into
`GO_BIN_DIR` (default `/usr/local/bin`); the make targets prepend that
directory to `PATH` whenever the resolved `go` does not satisfy `go.mod`.
`FORCE_GO=1 go/install.sh` replaces an install sitting at the old pin.

## GitHub App

`factory setup` pairs the credentials — no factory checkout needed:
interactive, it walks App creation through GitHub's manifest flow and
writes the conf + key (`0600`) where the readers pick them up;
`--check` verifies an existing pair read-only; headless runs print the
manual steps. A machine wired the old way (mode-`0600` key + App ID
conf at `~/.config/openhands/`, a `gh-app-token` helper installed at
`~/.local/bin`) needs no re-pairing: the conf + key are read where they
sit, and the legacy helper is migrated in place — replaced by a shim
that routes through `factory ghapp` — by the next dev-route install.
The clone-and-make manager (`make gh-app-install` /
`opencode/gh-app.sh install`/`status`/`uninstall`) stays for the dev
route. `gh` itself is an external prerequisite (Debian: `sudo apt
install gh`). Details:
[github-app-opencode.md](github-app-opencode.md).

## Sandbox runtime

`make gvisor-install` provisions the gVisor (runsc) runtime for the sandboxed
session modes (sudo, Linux only); `./docker/gvisor.sh status` is the
read-only report. Details: [queue-docker.md](queue-docker.md).

## Optional local-model gateway

The ollama gateway is single-server: the Mac hosts it (the Brewfile
owns `brew "ollama"`), Linux workstations are clients (no `ollama`
entry in the Aptfile, on purpose). `opencode.json` keeps the literal
localhost default and client machines override it with
`OPENCODE_CONFIG_CONTENT` — the decision and recipe:
[opencode/README.md](../opencode/README.md#ollama-gateway-topology).

```sh
opencode/setup-ollama.sh     # server machines; SKIP_OLLAMA=1 = stay client
```

## Third-party apt sources

```sh
sudo apt/sources.sh          # configure the sources
sudo apt/install.sh          # install the apt/Aptfile packages
apt/generate.sh              # regenerate the Aptfile from what is installed
```

## Agent canvas

The openhands canvas is managed by `openhands/openhands.sh`
(`up|down|status|restart|migrate-state|migrate-workspace|help`); see
[openhands/README.md](../openhands/README.md).

## Web UI

`opencode/web.sh` (`install|status|run|uninstall`) manages the opencode web
UI over Tailscale. Details: [web-ui.md](web-ui.md).
