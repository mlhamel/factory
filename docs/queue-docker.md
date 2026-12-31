# Queue sessions in Docker (prototype)

This is the issue #240 prototype: run the drainer's headless `opencode
run` sessions inside per-session Docker containers instead of plain
worktrees on the host. It ships the images, a runner script, and the
measurements this document records. Status after the smoke pass:
**go — adopt as an opt-in mode**, with the caveats in
[Go/no-go](#gono-go).

## Why

Today each drainer session gets a git worktree under
`<root>/worktrees/slot-<n>` and runs on the host directly: full host
networks, full home directory, the user's whole toolchain and credential
zoo, and whatever the model decides to run (`opencode run --auto` has no
permission gates in headless). Docker buys a hard boundary per session:
CPU/memory/pids caps, a read-only root filesystem, dropped capabilities,
its own network namespace, and only two bind mounts — the session clone
and the log file. That matters more as more repos join the queue
(`docs/queue-drainer.md#seed-a-workspace-repo-setup`).

## Options: fat image vs base + thin layers

- **Option A — one fat image** with every queue repo's toolchains
  (Go 1.26, Rust 1.99, …). One build, one tag. Costs 1.9GB+ per
  session-resident image even when a repo only needs one of the
  toolchains, and every repo's pin bump rebuilds the monolith.
- **Option B — shared base + thin per-project layers** (chosen).
  `docker/base.Dockerfile` carries everything all sessions need
  (git, gh, jq, node, curl, openssl, pinned opencode, the GitHub App
  token helper, a system git credential helper wired to it, a non-root
  `agent` user). Each queue repo adds a ~10-line layer with just its
  toolchain: `docker/projects/factory.Dockerfile` reuses the repo's own
  `go/install.sh` + `versions.env` so the image's Go pin can never drift
  from the host pin, and `docker/projects/second-velocity.Dockerfile`
  rustup-installs its `RUST_VERSION` ARG. A new queue repo is a new
  10-line Dockerfile on top of a cached base.

Layering keeps shared-cache wins too: the base layer downloads once and
every project layer reuses it.

## What was built

| File                                              | Role                                                                                                                                                                                                                                                                                                                                                                             |
| ------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `.dockerignore` (repo root, context is repo root) | keeps `.git`, `.opencode`, logs, `node_modules` out of the build context                                                                                                                                                                                                                                                                                                         |
| `docker/base.Dockerfile`                          | `debian:13-slim` + git/gh/jq/node/curl/openssl + pinned opencode (`OPENCODE_VERSION` from `versions.env`) + `opencode/bin/gh-app-token` + system credential helper + non-root `agent` (uid 1000 = host uid)                                                                                                                                                                      |
| `docker/projects/factory.Dockerfile`              | Go `1.26.0` layer via the repo's `go/install.sh` + `versions.env`                                                                                                                                                                                                                                                                                                                |
| `docker/projects/second-velocity.Dockerfile`      | Rust layer (`ARG RUST_VERSION`, rustup minimal + rustfmt/clippy; apt: binutils gcc libc6-dev pkg-config libasound2-dev libwayland-dev libxkbcommon-dev libudev-dev libx11-dev libxcursor-dev libxrandr-dev libxinerama-dev libxi-dev (#1019, #1024; x11 stack #1118, mirroring second-velocity#219); CARGO_HOME /usr/local/cargo builds, /home/agent/.cargo runs (#1001, #1007)) |
| `docker/session-run.sh`                           | the runner — one session per container                                                                                                                                                                                                                                                                                                                                           |

The runner (`docker/session-run.sh <ISSUE> --prompt …`) mirrors
`internal/queue/env.go` and `sessionRun` exactly, so a Docker session is
indistinguishable from a native one downstream:

- reads the same `QUEUE_*` env (repo, dirs, model, timeout), same
  defaults;
- per-session **full clone** (not a worktree) into
  `<root>/worktrees/docker-<issue>-<stamp>` — a worktree's `.git` file
  points at the main checkout's `.git/worktrees/slot-NN` and is useless
  inside a container; the pack is 615KiB so a clone costs nothing;
- origin rewritten ssh→https, bot identity copied from the checkout's
  local git config, `.oc-xdg/` added to the clone's local exclude;
- log file at `<root>/logs/issue-<issue>-<stamp>.log` — the same name
  the drainer's stamp regex expects — bind-mounted read-only-into-root at
  `/logs/session.log`, and the container's `opencode run` stdout+stderr
  redirects there, so the collected log matches the drainer's format;
  the container mints its own GitHub App token: the App id rides in as
  `GITHUB_APP_ID`, the key is ro-mounted at the fixed `/secrets/github-app.pem`
  path (`GITHUB_APP_KEY_FILE` points there), and the in-image
  `gh-app-token` helper mints a fresh 1-hour token inside the session —
  **no minted token file exists on the host, so no secret ever travels in
  `docker -e` and nothing has to be unlinked after the run**;
- generates a per-session `XDG_CONFIG_HOME` (`.oc-xdg/opencode/`) from
  the repo's `opencode/opencode.json`, rewriting the Ollama gateway host
  (`localhost`/`127.0.0.1` → `host.docker.internal`, port 11434, under
  bridge networking) and the instructions path, so the container session
  talks to the host gateway and loads the same SSSM instructions file
  (proven: the probe session picked it up and wrote its own STATE.md);
- runs with `--rm`, `--user $(id -u):$(id -g)`, `--cap-drop ALL`,
  `--security-opt no-new-privileges`, `--read-only` + tmpfs
  `/tmp` (2g) `/home/agent` (1g, `mode=1777`) `/run`, caps
  `--cpus 4 --memory 8g --pids-limit 512` — every cap overridable via
  `QUEUE_DOCKER_CPUS/MEMORY/PIDS/IMAGE/NETWORK`;
- the in-container command is the drainer's exact invocation shape,
  output into the log mount; container exit code = session exit code
  (124 on timeout, same convention as the drainer's ctx kill):

  ```sh
  timeout <QUEUE_TIMEOUT_SECONDS>s opencode run --standalone --auto --archived --title … -m <model> -- <prompt>
  ```

- `--dry-run` prints the shell-quoted full `docker run` line with the
  App ID and the prompt redacted (length only) — nothing
  secret-sensitive lands on stdout (verified by a canary grep) — without
  touching docker.

## Measured

Host: 16 cores / 30GB RAM, docker 29.10.1 (rootful), Ollama v0.32.14 on
`localhost:11434`, GitHub App conf + key at
`~/.config/openhands/github-app.{conf,pem}`.

### Images

| Image                                  | Size       | Build | Notes                                                                 |
| -------------------------------------- | ---------- | ----- | --------------------------------------------------------------------- |
| `factory-queue-base:2.4.5`             | **747MB**  | 13s   | 275MB of it is the standalone opencode binary                         |
| `factory-queue-factory:2.4.5`          | **979MB**  | 15s   | +232MB: Go 1.26.0 toolchain, 8s download via the repo's own installer |
| `factory-queue-second-velocity:1.99.0` | **1.38GB** | 17s   | +638MB: rustup minimal toolchain — Rust layers are ~3× Go             |

For scale: the Canvas agent image on this host is 4.67GB; option A would
have been ≥ that with the two toolchains combined. The 2.4.5 rows were
measured on the rebuild at the 2026-12-07 version bump (warm cache); the
first cold builds took 70s (base) and 10s (factory layer).

### Startup overhead

| Probe                             | Wall      |
| --------------------------------- | --------- |
| host `opencode --version`         | 87ms      |
| bare `docker run --rm <img> true` | 310–374ms |
| container `opencode --version`    | 421–461ms |

Docker container spin-up is ~350ms and opencode itself adds ~100ms on
top of it — so the whole per-session container premium is about half a
second against sessions that run for minutes. Noise.

### Session behavior (live probe)

A real multi-step session ran through the runner (`go version`, timed
`go build ./...`, syntax check, read-only report-back):

- **32s wall, exit 0** through the runner; drainer-format log collected
  65 lines / 3.3KB for the whole session in the single file the drainer
  expects;
- cold `go build ./...` inside the container: **4.8s wall** (11.8s user
  time — the `--cpus 4` cap visibly limits parallelism; factory is
  stdlib-only, so no module downloads were involved; module-fetching
  repos will add network time);
- the containerized agent loaded the rewritten config, reached the
  Ollama gateway through `host.docker.internal`, worked off the clone,
  and followed its prompt's read-only discipline (no edits, no push);
- the container session cloned the queue repo **from the host
  checkout's HEAD** (master at probe time) — by design it does not see
  uncommitted local files, exactly like the drainer's own sessions.
  Prototype changes must be pushed (or the runner pointed at a different
  checkout via `QUEUE_REPO_DIR`) before a container session can exercise
  them.

### Network and auth (all from inside the hardened container)

These probes ran on the unfenced bridge mode that was the runner's only
mode before #612; since that issue the default is the egress fence
(section below) and `bridge` is an explicit, warned-about override. The
Ollama gateway line below is exactly the path the fence keeps working
through its `host.docker.internal` gateway pin and `NO_PROXY` exemption.

- Ollama gateway: `host.docker.internal:11434` → `{"version":"0.32.14"}`
  (via bridge + `--add-host host.docker.internal:host-gateway`; the
  fallback `--network host` needs no config rewrite — the runner
  handles both);
- `api.github.com` → 200;
- `git ls-remote` through the in-image credential helper → works
  (caveat: that repo is public, so this does not alone prove
  authentication; the App token mint and `gh api` below do);
- GitHub App token mint inside the container (`gh-app-token token --repo`)
  → 383-char token; `gh api repos/…` with it → 200;
- real `git push` of a throwaway branch from a live container session
  (issue #244, 2026-12-07) → **GO**: the session pushed
  `HEAD:refs/heads/throwaway/docker-push-verify-2026-12-07` through
  the system credential helper — `* [new branch]` in **2s wall** (bash
  `SECONDS`; the issue named no timing method), session total 56s
  rc=0 on `factory-queue-factory:2.4.5`. Container- and host-side
  `git ls-remote` both saw the branch at the clone's HEAD — the repo
  is public, so only valid App auth completes a push;
- throwaway-branch cleanup is host-side by policy: remote branch
  deletion through git is denied to agent sessions — every form,
  including `git push * --delete *`, `-d`, `:<branch>` and force
  (`opencode/opencode.json`) — so the host runs
  `git push origin --delete <throwaway-branch>`.

## Security posture

- Container: non-root uid 1000 (`--user`), all capabilities dropped,
  `no-new-privileges`, read-only root filesystem with exec-able tmpfs
  only for `/tmp` and `/home/agent`, named caps of 4 CPUs / 8GB / 512
  pids. Network: the default-deny egress fence of the next section —
  the unfenced bridge is now an explicit, loudly-warned override, and
  `--network host` stays a debugging-only manual choice. Bind mounts
  into the container: the session clone (rw), the log file (stdout+
  stderr redirected into it, truncating the pre-created copy), the App
  key (ro, fixed `/secrets/github-app.pem` path).
- Secrets: the App private key never enters an env var visible to
  `docker inspect` (it is the ro key mount at the fixed `/secrets`
  path); the 1-hour installation token never exists on the host at all
  — the container mints its own through the in-image helper, so there
  is no token file to protect or unlink.
- The session clone directory is kept on failure (the runner prints its
  path for salvage) — but everything the session could mutate is inside
  that directory or its tmpfs; the host home directory is not mounted.

## Egress fence (default-deny)

Since #612 the runner's default is the egress fence: a per-session
docker bridge network created with `--internal`, plus a host-side
CONNECT allow-list proxy. External egress is denied by the container's
network namespace itself (an `--internal` network has no external
route); the proxy is not a filter the container may politely ignore
but the only path that keeps allow-listed hosts reachable. A session
tool that ignores its proxy env simply fails to connect — it does not
fall through to an open network.

- The proxy (`docker/egress-proxy.py`, python3 stdlib only) binds on
  the host to the fence network's gateway IP and speaks plain HTTP
  CONNECT. `docker/session-run.sh` provisions network + proxy per
  session, pins `host.docker.internal` to the fence gateway IP, and
  exports `HTTPS_PROXY`/`https_proxy` plus
  `NO_PROXY=/no_proxy=host.docker.internal,localhost,127.0.0.1` so
  the Ollama gateway keeps working without a proxy hop. Allow and
  deny decisions are logged to the session log file (`ALLOW`/`DENY`
  lines per host:port).
- Allow-list: the defaults live in the data file
  `docker/egress-allow-hosts.txt`, next to the runner — one exact
  host per line, `#` comments (whole-line or trailing) and blank
  lines ignored: `api.github.com`, `github.com` (GitHub API and
  git-over-HTTPS), `proxy.golang.org`, `sum.golang.org` (Go
  modules), `crates.io`, `index.crates.io`, `static.crates.io` (Rust
  crates), `static.rust-lang.org` (rustup's dist CDN — toolchain and
  component archives; session-side dist fetches 403'd under the fence,
  #990; rustup installs need a user-owned RUSTUP_HOME — the baked one
  is root-owned, #999), `registry.npmjs.org` (npm packages: the documented
  `npx -y prettier@3.10.2 --check` prose gate, #785),
  `models.opencode.ai` (the opencode client's model-catalog
  sync: the client periodically fetches its
  `experimental/v2.0/api.json` and, off the list, that sync logs DENY
  bursts into the session log — non-fatal, the client falls back
  locally). The Ollama gateway rides the `NO_PROXY` exemption, not the
  list. Per-repo extras are additive (#649): a host csv in
  `QUEUE_EGRESS_ALLOW_HOSTS` — the drainer derives it from the
  `egress_allow_hosts` key in `factory.toml` (see
  `docs/queue-drainer.md`) — is trimmed and appended to the defaults;
  the shipped list is never reduced. Extending the defaults: edit the
  data file, not the script. Fail-closed: the runner exits 3 rather
  than launch with a missing or host-less allow-list file. The fence's
  known deny side: the GitHub artifact hosts —
  raw/objects/release-assets.githubusercontent.com stay off the list
  (#1227) — so toolchain and release downloads 403 inside the fence;
  `factory egress` probes the shape and `opencode/AGENTS.md` (Egress)
  documents the documented-skip convention sessions follow when they
  hit it.
- Provider scoping (#860): when the job carries a `QUEUE_PROVIDER`
  (see _Providers, models and keys_ in `docs/queue-drainer.md`), the
  container is provisioned for exactly that provider and nothing
  wider. A fence-mode allow-list gains one additive host —
  `api.anthropic.com` for anthropic, `api.openai.com` for openai —
  appended after the defaults and the per-repo extras; ollama adds
  no host, its API being the `NO_PROXY`-exempt local gateway. The
  key rides into the container under the provider's standard
  variable (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`,
  `OLLAMA_API_KEY`) via a name-only `-e` carve — docker resolves
  the value from the launcher's environment, so it never lands in
  argv, the dry-run echo or a log, and no other provider's variable
  is ever carved. A provider whose key is absent aborts before any
  container exists (exit 3, fail-closed), mirroring the launcher's
  own pre-launch resolution; the one keyless carrier is ollama on a
  non-`:cloud` model — the local server needs no key. An unset
  provider keeps the pre-#860 behavior: no host row, no key carve.
  The opt-in advisor (#1239, `QUEUE_ADVISOR`, _The advisor provider_
  in `docs/queue-drainer.md`) appends its API host the same way,
  after the worker's carve — deduplicated when it names the worker's
  own provider — and rides the session env name-only
  (`QUEUE_ADVISOR` / `QUEUE_ADVISOR_MODEL`); the advisor key is
  never carved by this script (#1240 wires it). An unset advisor
  changes nothing.
  `factory sandbox check` renders exactly these rows before any
  claim.
- Fail-closed: if the fence network create or the proxy fails to
  start, the runner aborts with exit 3 before any container runs — no
  session is ever launched without the fence. The proxy needs
  `python3` on the host (stdlib only); without it the runner aborts
  the same way. Dry-run provisions the fence for real (network +
  proxy) so the printed run line reflects a fence that existed, and
  the EXIT trap tears both down.
- Overrides are loud: `--network host` or
  `QUEUE_DOCKER_NETWORK=<host|bridge>` still run, but print a stderr
  `WARN ... UNFENCED` line naming the mode; the override is a
  debugging choice, never a silently open container.

From inside a session container:

```sh
curl -i https://example.com      # 403 Forbidden from the proxy
curl -i https://api.github.com   # allowed through the CONNECT proxy
curl -s http://host.docker.internal:11434  # NO_PROXY-exempt gateway
```

### Orphaned fence reaping (#648)

A session killed without its EXIT trap leaves its fence behind: the
per-session `factory-fence-<issue>-<stamp>` docker network and the
host-side `docker/egress-proxy.py` CONNECT proxy bound to its
gateway. `factory sandbox prune` reaps orphaned fences on
demand, and the drain pass runs the same sweep as housekeeping on
every pass — every minute at the default cadence; a
`--verbose` pass traces it as
`housekeeping — prune orphan sandbox fences`. The sweep is idempotent
and safe to rerun; without a docker binary the CLI form fails loudly,
while the housekeeping pass stays silent.

Detection is fail-closed: a fence is reaped only when every probe
agrees it is orphaned — a failed `docker network inspect`, a missing
`pgrep`, or a pgrep probe that errors instead of answering keeps it
too — and every keep is logged with its reason:

- the network is younger than 5 minutes, inside the launch floor (a
  session may sit between network create and launcher start);
- any container is still attached to it;
- a live `factory-queue-<issue>-<stamp>` launcher process answers the
  pgrep probe;
- the session holds a queue slot lock whose label starts `#<issue>`.

Reap order matters: the proxy dies before the network is removed (the
pgrep pattern pins the gateway, which disappears with the network).
Its pid comes from the pidfile the runner writes next to the session
log (`<log>.fence.pid`), confirmed against `/proc/<pid>/cmdline` — an
`egress-proxy.py --bind <gateway>` argv shape — before SIGTERM, so a
recycled pid is left alone; a gateway-pinned pgrep sweep covers
sessions from before the pidfile existed and stale pidfiles. The kill
waits for the exit within a short grace, escalating to SIGKILL, and
the network rm only runs once `/proc` shows the proxy gone; a proxy
that outlives even SIGKILL keeps its fence (fail-closed). Every kill,
removal, and skip is logged, so a fence that refuses to die explains
why.

## gVisor (runsc) sandbox mode

`QUEUE_SANDBOX=gvisor` runs the same `docker/session-run.sh` runner and
the same session contracts as the docker mode above — transcript naming,
exit 124 on timeout, `0600` token file, read-only App key mount, and the
default-deny egress fence are all unchanged. The only difference: the
Go drainer injects `QUEUE_DOCKER_RUNTIME=runsc` (unless the env knob is
already set — an explicit value wins), and the runner appends
`--runtime runsc` to the `docker run` line. The knob itself is generic:
in docker mode the runner passes no `--runtime` flag at all, so the
daemon default (`runc`) applies. Since #699 (2026-12-11) gVisor is also
the install default: a fresh `factory install` renders
`QUEUE_SANDBOX=gvisor` when the knob is unset — docker and the
set-but-empty host opt-out stay first-class — and the install
preflights the daemon before writing anything ("Prereq: the daemon
must know the runtime" below). On a WSL2 host this mode stays
**unproven** until its proof lands — see [WSL2](#wsl2).

### When to choose gVisor over Docker

Docker mode isolates sessions with the kernel's runc pair: namespaces
and cgroups, all capabilities dropped, `no-new-privileges`, a read-only
rootfs, and docker's default seccomp profile. That is a solid boundary
for the workload this queue runs (the session already never sees the
host home, holds no host credentials except its read-only mounts, and
egresses only through the fence). Choose gVisor instead when the threat
model includes kernel-level exploits as a live concern:

- a session under test executes untrusted or semi-trusted code whose
  syscalls you do not want landing on the host kernel at all;
- you want a second, independent isolation layer behind the runc
  boundary (gVisor's sentry implements a user-space kernel and
  intercepts the container's syscalls itself);
- you accept the trade-offs: syscall interception costs CPU on
  syscall-dense work (`go build` is exactly that), and gVisor implements
  a Linux-compatible surface — it does not cover every
  syscall/feature a real kernel does, so images or tools may fail in
  ways they do not under runc.

For normal queue sessions gVisor is now the install default (#699) —
belt-and-suspenders isolation for every session a fresh install
drives. A repo whose workload loses too much to syscall interception
opts its installs down with `QUEUE_SANDBOX=docker`, or back to the
host directly with the set-but-empty `QUEUE_SANDBOX=`.

### Prereq: the daemon must know the runtime

This needs a human with root: agent sessions hold no sudo on this host,
and the runtime must be registered on the docker daemon side — there is
no usable runtime-path form (`docker --runtime <path>` answers
`unknown or invalid runtime name` on docker 29.10.1), and probing
`--security-opt sandbox=gvisor` answers
`invalid --security-opt 2: "sandbox=gvisor"`.

The provisioning is scripted and idempotent. `make gvisor-install`
(sudo; `docker/gvisor.sh`) fetches the release pinned in `versions.env`
(`RUNSC_VERSION`, checksum-verified against `RUNSC_SHA512`), installs
`runsc` and `containerd-shim-runsc-v1` under `/usr/local/bin`,
registers the runtime in `/etc/docker/daemon.json` (created when
absent; otherwise a conservative jq merge that keeps every other key
and runtime), and restarts the daemon — only when the registration
changed and only while `docker ps -q` is empty
(`FORCE_GVISOR_RESTART=1` overrides the emptiness guard). Re-running is
safe: an aligned install (pinned binary on disk, runtime visible to
the daemon) short-circuits.

```sh
make gvisor-install               # sudo docker/gvisor.sh under the hood
docker info | grep -A2 Runtimes   # expect a runsc line
```

Since #699 the install catches an unprovisioned daemon before it can
hurt: `factory install` with the gvisor mode (the default, or an
explicit `QUEUE_SANDBOX=gvisor`) preflights the prerequisite set that
`factory sandbox check` (#646) runs — the docker CLI on PATH, a
live daemon (a connect failure quotes the daemon's own stderr and the
`check DOCKER_HOST` hint), and the effective runtime
(`QUEUE_DOCKER_RUNTIME` trimmed, else `runsc`) present in the daemon's
runtime table. Any miss aborts the install before a single unit is
enabled and prints the exact manual steps — the provisioning above for
the runsc case, the daemon fix, or the docker install steps — plus the
opt-outs (`QUEUE_SANDBOX=` host, `QUEUE_SANDBOX=docker`); no env file
is written on a failed install. A run that still lands on a daemon
without runsc (a hand-set knob that bypassed the install, a runtime
dropped from `daemon.json` after the fact) produces a run line docker
rejects with `unknown or invalid runtime name: runsc` — the session
exits nonzero and the drainer salvages the transcript as for any
other failed run.

### sync and gVisor

`make sync` probes the same four layers gvisor.sh does — the pinned
runsc binary, the complete-install marker, the `daemon.json`
registration, and the live daemon's runtime table — but only where
gVisor is a machine concern: after a provisioning (the artifacts
gvisor.sh installs under `/usr/local/bin`) or on a machine whose queue
instances opt in (`QUEUE_SANDBOX=gvisor` in the instance's env file —
a line every fresh install writes by default since #699).
Everywhere else the gVisor layer stays out of sync's report entirely,
preserving the classic three-pin output on machines without the
sandbox.

When the probe reports drift, a converging `make sync` tries to repair
it automatically: if passwordless sudo is available, it re-runs the
installer the same way `make gvisor-install` would (delegated as
`sudo -n`, with `FORCE_GVISOR_RESTART=1` so the daemon restart is not
fenced behind an empty `docker ps`, and one sync converges instead of
two). When the escalation is unavailable — a host the queue cannot
sudo on is the normal case, agent sessions hold no sudo anywhere — or
the installer itself fails, sync prints a `[gvisor] warning` naming
`make gvisor-install`, keeps every other component converging, and
still exits 0: the sandbox is never a hard dependency of a session, so
a gVisor running one `make gvisor-install` behind never turns the
human's sync red. Set `SKIP_GVISOR=1` to skip the probe and the fix
entirely (the one-line `[gvisor] SKIP_GVISOR=1 — skipping` ack
replaces both; same convention as `SKIP_OLLAMA`). `./sync.sh --check`
stays report-only: gVisor drift is reported and exits 1, and nothing
is installed.

### Overhead measurement (method)

Once the runtime is registered, measure with the same probes as the
"Measured" section above, `bash SECONDS` for wall time (never a
`/usr/bin/time` parse), one variable per probe — the `--runtime` flag
alone:

| Probe                                            | docker (runc)     | gvisor (runsc)              |
| ------------------------------------------------ | ----------------- | --------------------------- |
| bare `docker run --rm --runtime <rt> <img> true` | 310–374ms (above) | works (overhead unmeasured) |
| container `opencode --version` under the runner  | 421–461ms (above) | works (overhead unmeasured) |
| cold `go build ./...` inside the runner          | 4.8s wall (above) | works (overhead unmeasured) |

Run both runtime variants of each probe back to back on the same
daemon, same image, same fence network, and record the deltas in this
table. The gvisor column carries functional status, not a placeholder:
gVisor is tested and working (2026-12-11, #699). The overhead deltas
themselves stay unmeasured on this host until that back-to-back run —
nothing here invents numbers.

## WSL2

A Windows machine reaches factory's Linux bits through WSL2 (or the
Hyper-V walkthrough). The session-runner contract is unchanged there —
same runner script, same tokens, same fence — but #805 records three
things this doc owed the route: which docker route a WSL2 host must
use, what gVisor can claim there, and how the status surfaces say it.
Nothing here is measured on a WSL2 machine yet; it is the written
verdict, not a benchmark.

### Route: docker-ce inside the distro, not Docker Desktop

The supported route is the distro's own dockerd — docker-ce installed
inside the WSL2 distro. The reasoning is `docs/windows-hyperv.md`'s,
restated: Docker Desktop's engine lives in a VM Docker Desktop manages,
and adding a custom OCI runtime such as `runsc` to it is not a
supported path. That constraint binds a WSL2 host exactly like a
Hyper-V VM: the sandbox ladder in this doc needs a daemon that accepts
a `runtimes` block in `/etc/docker/daemon.json`, and only a dockerd you
control does that. Docker Desktop's managed engine does not.

Everything else on the runner contract is inherited unchanged: docker-ce
inside the distro answers `docker info`, runs the pinned images, and
hosts the default-deny egress fence like any bare-Linux daemon. The
Hyper-V walkthrough applies as-is with the WSL2 distro in the VM's
place — install docker-ce in the distro, register `runsc` at the
version pinned in the gVisor section above per its manual steps (the
root-level ones, `docs/windows-hyperv.md` section 6), restart the
daemon. The dedicated WSL2 walkthrough (docs/wsl2.md, issue #807) owns
the full host setup; this section is the route/verdict record, not a
setup guide.

### gVisor verdict on WSL2: unproven

Every measured claim above — the overhead table, the fence probes, the
runsc functionality that made gVisor the #699 install default — comes
from bare-Linux hosts. The verdict for the Microsoft kernel is
therefore **unproven**, and it is stated, not hidden: no factory host
so far is a WSL2 machine. What the route above buys is expectation —
the distro's dockerd takes a custom OCI runtime, so gVisor there is
expected to work — and expectation is not the verdict. #699's install
default still renders `QUEUE_SANDBOX=gvisor`, so a fresh WSL2 install
lands exactly where an operator can see it: the loud unproven posture
below, until the proof lands. State `gvisor` on a WSL2 host only after
the proof passes.

Manual proof, run on the WSL2 host — the same command the live check
runs for the operator:

```bash
docker run --runtime=runsc --rm hello-world
sandbox check --live
```

`hello-world` boots under `runsc` and exits cleanly; `sandbox check
--live` reports the posture "proven — the … container hello-world ran
and exited on this WSL2 kernel". Before that, nothing claims gVisor.

### Posture: loud, never a silent downgrade

`sandbox check` and `./status.sh` both state the posture on a WSL2 host
(detected the same way the #803 setup preflight detects it: microsoft
or wsl in the kernel identity). On a native host both are byte-silent —
no row, no new wording. Knob resolution mirrors `resolveSandboxKnobs`
in both surfaces: the environment wins when it trims non-empty, else
the first `opencode-queue@*.env` value backfills it, else the knob is
empty.

| knob                                 | posture                                                                                                                                                                                               | where it is loud                                                                          |
| ------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| `docker`, daemon answers             | ok — docker sandbox, the supported route ("docker-ce inside the distro — Docker Desktop's engine cannot host a custom OCI runtime")                                                                   | `sandbox check` ok row; `./status.sh` ✅                                                  |
| `docker`, daemon unreachable         | not a sandbox — the daemon FAIL row (`sandbox check`) / ❌ down row ("QUEUE_SANDBOX=docker but the docker daemon is unreachable"; the read-only board has no other daemon probe, so it probes itself) | never a silent ok                                                                         |
| `gvisor`, proof not landed           | warn — "QUEUE_SANDBOX=gvisor (is) unproven on this WSL2 kernel … docker run --runtime=runsc --rm hello-world; prove it with sandbox check --live"                                                     | ⚠️ degraded row on `./status.sh`                                                          |
| `gvisor`, proof passed               | ok — "gvisor (proven — the \<runtime\> container hello-world ran and exited on this WSL2 kernel)"                                                                                                     | only `sandbox check --live` can run the proof; the read-only board keeps stating unproven |
| unset or empty (nothing to backfill) | warn — host mode ("sessions run straight on the WSL2 VM; set QUEUE_SANDBOX=docker")                                                                                                                   | ⚠️ degraded row on `./status.sh`                                                          |
| any other value                      | the invalid-knob row already names the supported values                                                                                                                                               | ⚠️ degraded row on `./status.sh`                                                          |

The posture never gates the drain pass — warns count as checks ran —
with one deliberate exception: under `sandbox check --live` a
registered `runsc` that cannot boot the proof container is a FAIL, not
a quieter posture. A broken sandbox must be loud; silence is the one
forbidden answer.

## microVM (Firecracker) evaluation — verdict: not yet (issue #598)

The third rung of the sandbox ladder asked for a `docker sbx` /
Firecracker evaluation: a session prototype holding the same runner
contracts, measured overhead against docker mode, and a decision with
explicit adoption triggers. Evaluated 2026-12-10 on this host, fully
unprivileged, entirely inside `/tmp/opencode/microvm` scratch.

### `docker sbx` is not a probe on this host

`docker sbx` is a Docker Desktop command; this host runs the rootful
Docker Engine (29.10.1) whose CLI answers `docker: unknown command:
docker sbx`. The knob named in the issue cannot be exercised here, so
it is recorded out of scope rather than pending.

### What works unprivileged

Verified without sudo, no system packages installed:

- `/dev/kvm` carries an ACL entry for the session uid (the user sits in
  the `kvm` group) and `kvm_amd` is loaded — the session itself can run
  hardware-virtualized guests. `/dev/vhost-vsock` has the same group
  permissions (present but unexercised by the prototype).
- Firecracker v1.18.0 is a static-pie binary: the github-release tarball
  (sha256-verified) runs as a plain user on this glibc host with no
  interpreter to install.
- A guest kernel came from the Firecracker CI artifact bucket —
  `vmlinux-6.1.155` (44MB static ELF).
- The guest rootfs was a per-session initramfs: busybox plus its three
  glibc libraries (2.3MB gzip), built in 149ms per session.

The prototype session booted, ran, and terminated through the guest's
own reboot — when the guest requests reboot the VMM exits cleanly
(`exit_code=0`). Guest init executed at 90ms guest uptime, the session
command set completed at ~100ms, and the full VMM lifetime was
716–720ms wall at queue-session caps (4 vCPU, 8192 MiB — the same
4-cpu/8g the docker runner applies).

### The contracts do not move over

The runner contracts are host-filesystem and egress shaped; Firecracker
exposes neither. Every row was checked against the running prototype:

| Contract                                    | docker mode                                                                                                         | microVM (Firecracker)                                                                                                                                                      |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| transcript at `issue-<n>-<stamp>.log`       | runner writes the container transcript there                                                                        | maps: the VMM's stdout file carries the guest console under the same host-side name                                                                                        |
| exit 124 on timeout                         | runner enforces it                                                                                                  | maps: `timeout(1)` wraps the VMM with the same signal semantics                                                                                                            |
| session exit status                         | container exit code passthrough                                                                                     | does not map: the VMM exits with its own code (0 on guest reboot); session status must be recovered from console markers or a custom guest agent                           |
| `0600` token file                           | none: token minted inside the container by the in-image helper — no token bind mount, nothing to unlink on the host | no bind mounts — token baked into the per-session initramfs; mode survives the cpio build (verified `-rw-------` in-guest)                                                 |
| read-only App key mount                     | bind mount                                                                                                          | no bind mounts — same baking required, and the baked copy is no longer host-read-only by construction                                                                      |
| worktree in and out                         | bind mounts; guest writes land on the host fs                                                                       | does not map: no fs passthrough — the repo must be baked into the image or fetched by the guest, and guest-side writes never land back on the host filesystem              |
| egress fence (`--internal` + CONNECT proxy) | userspace proxy on a fenced network                                                                                 | no NIC configured = zero egress (a total fence, useless for a queue session); GitHub access needs tap/bridge/iptables (root) or a vsock proxy with a custom in-guest agent |

### Measured (method: one variable per probe, host wall time)

| Probe                                                                                   | docker (runc)      | firecracker (microVM)          |
| --------------------------------------------------------------------------------------- | ------------------ | ------------------------------ |
| full guest lifecycle: boot → trivial echo session → clean exit, same caps (4 vcpu / 8g) | 175–253ms (3 runs) | 716–720ms (3 runs)             |
| per-session prepare step                                                                | cached image, none | initramfs build: 149ms / 2.3MB |
| guest kernel boot → session commands                                                    | not separable      | ~100ms (guest uptime markers)  |

Same host, same caps, three runs per column, `date +%s%N` deltas. The
firecracker column is a minimal busybox guest — no opencode or Go
toolchain lived inside it — so 720ms is a floor for the lifecycle shape,
not a session-comparable figure; the docker row is likewise a
bare `docker run --rm` echo, not the full `session-run.sh` path
(that one measured 310–374ms in the section above).

### Decision

**Not yet (2026-12-10).** The compute cell itself is solved:
hardware-virtualized isolation runs unprivileged on exactly this class
of host, boots in milliseconds, and its overhead (0.72s vs 0.2s
lifecycle, both floors) is noise at queue-session scale — sessions run
for minutes. The blocker is contract parity: two of the seven runner
contracts (worktree in/out, session exit status) cannot map without a
custom guest agent, the egress fence cannot map without root network
plumbing or a vsock proxy reimplementation, and the secret mounts
degrade from read-only-bind to baked-into-image. Shipping a `microvm`
knob today would mean a runner that cannot check out a repo.

### Adoption triggers — revisit when all of these hold

1. A guest agent exists that carries the broken contracts: worktree
   checkout in and diff/branch out, the session exit status, and the
   transcript — over vsock (`/dev/vhost-vsock` already has session-uid
   permissions) or guest networking — without root help on the host.
2. Kernel and rootfs artifacts join the factory build pipeline: images
   containing the pinned toolchains (`versions.env`), versioned beside
   `docker/base.Dockerfile`, with the per-repo layer story reproduced.
3. Unprivileged KVM is guaranteed on every queue host (kvm group or an
   ACL entry on `/dev/kvm`), since the whole mode holds only while
   sessions can run the VMM themselves.
4. The threat model asks for hardware-isolated kernel boundaries
   beyond gVisor — and note the ordering: gVisor delivers a user-space
   kernel boundary inside the existing docker contract once one root
   daemon-registration lands (section above), while the microVM path
   needs new guest code, new images, and a new egress design before its
   first session. MicroVM wins only when even gVisor's boundary is
   not enough.
5. If boot overhead ever matters at scale, Firecracker snapshot
   restore is the known mitigation — unmeasured here, recorded as a
   mechanism only.

## Running it

```sh
# build (base once, then per-repo layers; tag = versions.env opencode pin)
make docker-build                        # base + factory-queue-factory
make docker-build REPO=second-velocity   # base + factory-queue-second-velocity

# dry-run (prints the docker run line, redacted)
docker/session-run.sh 240 --prompt 'what is 2+2' --dry-run

# real session
QUEUE_TIMEOUT_SECONDS=900 docker/session-run.sh 240 \
  --prompt-file prompts/issue-240.txt

# preflight: verify daemon, script, pinned images, knobs, python3
factory sandbox check
factory sandbox check --live   # + the egress fence probe
factory egress                 # host-side shape: control vs artifact hosts (#1227)
```

`make sync` keeps the images at the pin, so a `OPENCODE_VERSION` bump in
`versions.env` no longer leaves the next docker session failing at
`docker run` with a missing image (#647): every successful
`docker/build.sh` run stamps the tag it built into
`${HOME}/.local/share/factory/docker/{base,<repo>}.stamp` — HOME-derived
and machine-global, because the images themselves are docker-daemon
state, not per-checkout. Each stamp line reads `<pin> <content-hash>`:
the versions.env pin plus a sha256 over that layer's build inputs — its
own Dockerfile (`docker/base.Dockerfile` for the base layer,
`docker/projects/<repo>.Dockerfile` for a repo layer) plus
`docker/build.sh` and the root `.dockerignore`, computed by
`docker/image-hash.sh`, the one helper both the stamp writer
(`docker/build.sh`) and reader (`sync.sh`'s images component) source
(#1023). Stamps written before #1023 carry no hash: on a host with a
hash tool they read as content-drifted, so their first post-upgrade
sync rebuilds each layer once; on the no-hash fallback below, the old
stamp instead reads aligned-unverifiable and stays until a
hash-capable sync runs. sync reads those stamps: pin moved or stamp
missing (never built
on this machine) → re-run `docker/build.sh`; pin unchanged but the
content hash differs (a merged Dockerfile change) → rebuild that layer
too; stamp at the pin with a matching hash and both images present →
fast no-op (zero `docker build` calls); stamp at the pin but an image
gone (`docker rmi` or daemon GC) → drift, rebuild attempted. A host
with neither `sha256sum` nor `shasum` cannot hash and falls back to the
pin-only check — so does a sync.sh run from a copy staged without the
`docker/` helper tree (the shell suite's director fixtures ship
`sync.sh` alone); either tier is noted on the aligned line, never
silent. `SKIP_IMAGES=1` opts a host out — a broken
build never breaks a sync — and `REPO=<layer>` selects the per-repo
image the same way `docker/build.sh` takes it. A rebuild that does not
restore a vanished image still reports the components as drifting; the
hard-fail route for a missing-image session lands with #646.

The session image a run uses is also a per-repo choice (#722): a
quoted string under the `image` key in `factory.toml` — or a
`QUEUE_DOCKER_IMAGE` env override, which wins over the file — replaces
the `factory-queue-factory:<pin>` default; unset or empty keeps the
runner's versions.env-derived tag. See `docs/queue-drainer.md`,
_Per-repo config_, for the precedence and the `factory config` row.
A missing image no longer blocks a claim straight away: the #646
preflight pulls it on the host (`docker pull <tag>` — registry traffic
never enters the session), reports the tag
`present (pulled — was missing)` when the
pull rescues it, and only an unpullable one FAILs — a configured ref
with `publish the image or fix the image key` (#722), the local layer
tags with `make docker-build` (#639), which no registry carries. The
pull runs on its own 10-minute budget, independent of the preflight's
per-check contexts.

The drainer drives the same runner through the `QUEUE_SANDBOX=docker` /
`gvisor` knob (docs/queue-drainer.md, "Docker sandbox mode"): same
args, same logs/stamps/exit-code contracts documented above.
`gvisor` is the install default since #699 — a fresh install seeds
the knob and preflights the daemon (docker on PATH, live daemon,
effective runtime registered) before writing anything, so an
unprovisioned install dies loudly with the manual steps instead of
writing a sandbox the daemon cannot run. After a
build — or any daemon, script or env change — `factory sandbox
check [--live]` runs the prerequisite set for a real drain and prints
the exact fix for every failed check; a pass that fails its preflight
claims nothing.

## Go/no-go

**Go** — adopt as an opt-in per-repo mode, based on the numbers: ~350ms
per-session premium (noise), real isolation for real workloads (the
probe session built, reported, and stayed inside its fences), identical
log format for the review loop, image cost that amortizes into one
cached base plus 10-line repo layers, and no change to the credential
model the drainer already trusts.

Conditions captured from the prototype, for the integration PR:

1. Verified 2026-12-07 (issue #244): a live container session pushed
   the throwaway branch `throwaway/docker-push-verify-2026-12-07`
   through the credential helper — 2s wall (`SECONDS` fallback), seen
   on the remote by container- and host-side `ls-remote`. Cleanup is
   host-side: remote deletion is policy-denied in agent sessions.
2. The Go drainer integration (`QUEUE_SANDBOX=docker`) must keep the
   stamp/log/exit-code contracts — they are already identical.
3. Sizing knobs per repo: tmpfs `/tmp` 2g and `/home/agent` 1g are fine
   for these repos; bigger repos should raise `QUEUE_DOCKER_MEMORY` and
   tmpfs sizes.
4. Images pin toolchains from `versions.env` (Go/opencode) and `ARG`
   (Rust); bump = rebuild the thin layer (~10–20s), not the base.
5. Docker access still means the daemon socket (docker group, rootful
   daemon here) — rootless mode or `podman` was not evaluated in this
   prototype.

## Known limits

- The egress fence allows by hostname with any port (a CONNECT
  tunnel): no scheme, path or content filtering of an allow-listed
  host, and DNS lookups still resolve through the daemon's embedded
  resolver — only outbound connections are fenced.
- No `opencode serve`/web-UI probe (the drainer never serves; bridge
  networking reachability of a host service was proven via the Ollama
  gateway).
- The `gh` CLI inside the container uses a token the container mints
  itself at startup, `gh-app-token token --repo "$REPO_SLUG"` (the
  image bakes the helper under `/usr/local/bin`); if that mint fails
  the session still runs (git push mints per-call via the credential
  helper) but `gh` calls go unauthenticated — the runner warns on
  stderr.
- Session containers are removed on exit (`--rm`); only the clone
  directory and the log file persist, matching the drainer's salvage
  model but adding one more directory convention
  (`worktrees/docker-*`).
- The prototype was exercised only on this Linux host with the rootful
  daemon; uid-mapping on a rootless daemon would need re-verification.
- The gateway rewrite covers `localhost`/`127.0.0.1` literals only; a
  repo config pointing at a named host would need an added rewrite rule.
- The opencode/rustup installers are fetched at build time without
  checksum pinning (the opencode one is the same `curl | bash` line
  `setup.sh` runs on the host); pin or verify them before extending the
  base image to other runners.
