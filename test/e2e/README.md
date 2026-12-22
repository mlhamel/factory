# factory setup — local e2e harness (#771)

Shell-only harness that proves `factory setup` end to end against the
disposable GitHub repo **mlhamel/factory-e2e**, using a dedicated test
GitHub App. No Go, no test framework — just bash, `gh` and coreutils.

## THE one command

```sh
test/e2e/run.sh
```

Resets the repo to its baseline and runs every leg in order:

| Leg | Name              | Proves                                                                                                                            |
| --- | ----------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| 1   | `offline-guard`   | `reset.sh`'s name guard and delete passes, via a stubbed `gh` — no network, no credentials                                        |
| 2   | `credentials`     | the test-App gate: one installation token is minted, cached 0600, reused for the whole run                                        |
| 3   | `build`           | factory binary resolve (`make build`, or `FACTORY_E2E_FACTORY_BIN`)                                                               |
| 4   | `reset`           | real `reset.sh` wipes the repo to baseline (default-only labels, seeded files deleted)                                            |
| 5   | `clone`           | harness clones through a throwaway credential helper                                                                              |
| 6   | `fac-check-fresh` | **leg 1**: `setup --check` on the bare clone exits **2**, lists the scaffolds' absent rows + the reconciler line, writes nothing  |
| 7   | `fac-fresh`       | **leg 2**: fresh setup exits **0** (`setup ready`), the 3 scaffolds written locally, labels created remotely (#908: no push step) |
| 8   | `fac-rerun`       | **leg 3**: idempotent re-run exits **0**, `queue: setup ready`                                                                    |
| 9   | `fac-check-clean` | **leg 4**: `setup --check` exits **0**, clean report, checkout untouched (scaffolds stay local dirt)                              |
| 10  | `neg-app-id`      | **negative (a)**: a bogus App id makes setup stop classified (exit **2**, `the recorded pair does not mint`) and change nothing   |

Exit semantics of the harness itself: non-zero on the first failing
leg; the last line is always `e2e: run: <pass>/<total> legs passed`.
Every leg's full output is kept under the run's work dir
(`/tmp/opencode/factory-e2e-XXXXXXXX/legs/`).

Run the offline guard alone (no credentials needed):

```sh
test/e2e/offline.sh
```

## The rendered demo (#869)

![demo](demo.gif)

`demo.gif` is generated from `demo.tape`: one recording, five scenes,
~54 s in total — the manifest-first first-run story (#1025), the same
legs the harness asserts on, replayed against a fully local stand-in
stack (`demo/`) — no real credentials, no network, and no disposable
real repo:

- **scene 1** — fresh state: `source demo/env.sh` rebuilds the sandbox,
  the scrub repoints the App conf/key at sandbox paths that do not
  exist yet, and credential-less `factory setup` prints the manual
  path: register at `github.com/settings/apps/new` with the pinned
  permissions, install for the exact account or organization with
  Only select repositories (never All repositories), and the
  owner-approval caveat.
- **scene 2** — the surrogate pairing walk, the same GitHub App
  manifest flow a human completes in a browser, played against the
  api stub (which answers with pinned demo constants): fetch the
  creation form, submit the manifest (the request GitHub asks the
  owner to consent to), convert the single-use code, and record the
  returned pair — private key + App id conf, both mode 600.
- **scene 3** — real setup with the recorded pair (credentials
  verified, `setup ready`), the idempotent re-run (still ready), and
  `setup --check` piped through `tail -22`: on the demo host the
  stubbed units never run, so the check lands
  `queue: setup action required` with the units fix on screen — the
  report itself is the point.
- **scene 4** — the negative leg: a bogus App id is a recorded pair
  that cannot mint — factory stops classified
  (`the recorded pair does not mint`, exit 2), nothing mutated.
- **scene 5** — the interactive provider selection (an empty
  `FACTORY_SETUP_NO_PROMPTS` turns the prompts back on): provider,
  model (Enter accepts the default) and the masked api key prompt.

`demo/` is the stand-in stack the tape sources (`demo/env.sh`): a bare
`origin.git` plus a clone standing in for `mlhamel/factory-e2e`, a tiny
HTTP API stub, and `bin/` shims (`gh-app-token`, `gh`,
`systemctl`, `docker`) that answer with pinned demo constants under the real
factory binary. Every render rebuilds the sandbox from scratch, so
re-runs are idempotent and the recording is deterministic (pinned git
identities/dates; the only on-screen variance is the API stub's
ephemeral port/pid).

To re-render (vhs does not chdir to the tape's directory):

```sh
cd test/e2e && vhs demo.tape
```

Pins used to render: [vhs](https://github.com/charmbracelet/vhs)
0.11.0, ttyd 1.7.7, ffmpeg 4.1.0, Chromium 158, DejaVu Sans Mono.
The Waits are content-based — each leg releases when its recorded
outcome literal lands on screen, so a broken leg fails the render
instead of producing an out-of-sync GIF.

## Requirements

- bash, GNU coreutils, git, the GitHub CLI (`gh` >= 2.103.0).
- `gh-app-token` on PATH is preferred for token minting; without it
  the harness's wrapper falls back to an `openssl` + `curl` JWT mint.
- A **test GitHub App** installed on `mlhamel/factory-e2e` — never the
  production App (below). It needs no `workflows` repository
  permission (#908): the harness has no push leg any more — `setup`
  writes the per-repo scaffolds locally and pushes nothing, and the
  label/config traffic the legs make is plain REST. (The App-token
  refusal to write workflow files, GH006, is the exact constraint that
  made the old harness a push step; with the seed contract gone the
  constraint is simply out of this harness's way.)

## Where the legs can run

**Systemd + linger VM (supported route).** The `units` report row is
deliberately file-presence-derived (#746), but the install step still
writes systemd _user_ units — run the legs inside a Linux VM whose
user session has a systemd user manager:

```sh
# macOS: a local Lima VM; on Linux, any local VM/container with systemd
limactl start factory-e2e
limactl shell factory-e2e
loginctl enable-linger "$USER"     # keep the user manager alive
# inside the VM: install gh + clone this repo, then
test/e2e/run.sh
```

**Docker: best-effort.** A plain container has no systemd user
manager, so setup's units installation step (which writes systemd
_user_ units) can fail there; that is an honest
finding to file, not something the harness works around. Everything
before the units step behaves the same.

The harness never needs to run on the repository host: it drives the
remote repo via `gh`/API and a disposable local clone, so any VM with
outbound HTTPS works.

## The WSL2 leg (#822)

A standalone, opt-in leg for a real WSL2 distro — the prod-shaped WSL2
pipeline skeleton. It is **never** part of the default pass: `test/e2e/run.sh`
does not call it, and no default leg needs it. Run it by hand, inside
the distro, from a checkout of this repo:

```sh
FACTORY_E2E_WSL2=1 test/e2e/wsl2.sh
```

**Two enable paths (neither is required for the default e2e run).**

1. **windows-latest GitHub Actions runner.** Enable WSL2 on the runner
   with `wsl --install` (plus the default Ubuntu distro, which a WSL2
   kernel brings up), clone this repo inside the distro, and run the
   leg there with the test-App creds exported.
2. **A physical Windows box.** Enable WSL2 manually (`wsl --install`
   or `Enable-WindowsOptionalFeature` with the kernel package — see
   `docs/bootstrap.md` for the #806 rationale, which the leg then
   applies verbatim), clone this repo inside the distro, run the leg.

**What it runs.** The gate order is host guard → opt-in → credentials:
the guard reads the same kernel probes as setup's #803 WSL2 detection
(`/proc/sys/kernel/osrelease` + `/proc/version`; `WSL_META_DIR`
overrides both, the #806 fixture knob the shell suite drives), misses
exit 0 with one explicit skip naming both enable paths above — a skip
is not a failure, and it is also not a green ("nothing ran"), so a
non-WSL2 machine can never turn the leg into a was-proven win. On a
real distro, the leg then: mints one test-App token (`lib.sh`
wrapper — no `gh` needed yet, the bootstrap installs it), cred-helper
clones the disposable repo, runs the #806 bootstrap
(`setup-wsl2.sh`, idempotent), runs its own `factory setup` pass
against the clone and asserts the setup report header, and finally
hands ONE full-drain pass to `drain.sh` (#773), which re-gates
gh/docker itself. The same `FACTORY_E2E_*` credentials interface as
every other leg applies.

**Pipeline checkpoints (#823).** The skeleton's inert slots now assert,
on the leg's own captured logs — `e2e_wsl2_check_setup` fires right after
the setup pass (fail fast, before the drain) and `e2e_wsl2_check_drain`
after it (the setup pass exports `QUEUE_SANDBOX=` (empty), so only the
drain child's log can carry the posture). The setup log must render every
checkpoint row of #803 (`wsl2`/`paths`/`clock`), keep the remaining
manual-actions block consistent (exactly one tail verdict; an actionable
row carries its named item), and — the #804 boundary — the block must
NAME the Windows-side drain keepalive as a manual action. The leg never
performs that keepalive itself: no host reboot, no `wsl --shutdown`, no
Task Scheduler work from here (the bootstrap's stage-10 sketch is the
operator pointer, and the assertion reads the setup log only, never the
bootstrap log). The assertion is unconditional by design: on a distro
where every setup check passes, today's setup prints "remaining manual
actions: none", so the leg read honestly red until #804 landed (it
did, 2026-12-15 via #832; whether the naming now shows on the WSL2
path is unrun — the record below). After
the drain, the #805 posture must be loud (`sandbox posture on WSL2:`,
any of its four variants — silently losing the WSL2 framing reads as the
downgrade #805 forbids). The recorded CI/manual run plus the gVisor
verdict on WSL2 are still #824's: this leg never claims either was
proven.

**Run record (#824).** The leg itself (`test/e2e/wsl2.sh`) has NEVER
RUN: no recorded leg output of any kind exists — not from CI, not from
a manual distro. One dispatched workflow run now exists (below), but it
is red at the secrets-staging step, before any leg code; the only
honest state the leg can still claim is the loud "unrun", and any "ran
once, passed" phrasing would be invented.

**Why the CI route did not run.** A dispatch-only `windows-latest`
workflow (`.github/workflows/e2e-wsl2.yml`) is delivered with #824 —
one job: stage the test-App secrets into the workspace, install
Ubuntu under WSL2, clone the repo inside the distro, serve ollama on
`0.0.0.0:11434`, then `FACTORY_E2E_WSL2=1 test/e2e/wsl2.sh` and tail
the four leg logs. The drainer session did not run it, and 2026-12-15
probes fixed the boundary factually: pushing the workflow to the #824
branch SUCCEEDED — the drainer-era GH006 workflow-push denial no
longer fires, so the workflow file travels inside #824's PR itself
(earlier drafts of this record claimed a GH006 handoff; that premise
was stale and is corrected here) — while a live `workflow_dispatch`
probe on the branch ref was rejected with 403 "Resource not
accessible by integration": the session's App lacks `actions: write`,
so the first dispatch belongs to a human. First-run debugging is
expected — distro init/OOBE on `windows-latest` is the named top risk
and is still untested; the workflow file's header says so too.

**The one dispatched run: red before any leg code (2026-12-15).** After #831
merged, the human dispatched run
[49438762364](https://github.com/mlhamel/factory/actions/runs/49438762364)
(`e2e-wsl2`, `workflow_dispatch`, master, windows-latest/eastus3,
attempt 1, ~20 s): FAILURE at the "stage test-App secrets" step, and
the named `secret $name: MISSING` message never printed — the step's
whole script died at pwsh parse time, on line 10 of the generated
`.ps1`. Cause 1, fixed by the parse bug's fix on this branch
(`secret ${name}: …` — a colon directly after a plain variable in a
double-quoted PowerShell string parses as a scope-qualified reference,
a ParserError that kills the script before any statement runs).
Cause 2, independent and still standing: the same failing step's env
echo shows `FACTORY_E2E_APP_ID` and `FACTORY_E2E_APP_PRIVATE_KEY`
staged as present (`***` in the echo) while
`FACTORY_E2E_OLLAMA_API_KEY` reads empty — that secret does not exist
on the repo, and only a human can add it ("Credentials — the
`FACTORY_E2E_*` interface" section below). Consequences, dated:
`wsl --install` never ran, no distro was ever installed on the runner,
the leg and its four logs never started (the `always()` tail step
found `WSL_E_DISTRO_NOT_FOUND`), so the leg record keeps its loud
"unrun" and the gVisor verdict keeps UNPROVEN. The parse bug does not
block the next run; the missing secret and every re-dispatch stay
with the human.

**Why the manual route did not run.** No physical Windows box was in
the loop for #824 — the drainer session runs in a Linux container.
A manual run stays possible on a real distro (enable path 2 above)
with the `FACTORY_E2E_*` test-App creds; until someone does it, this
record has no run link and no result to report.

**The gVisor-on-WSL2 verdict: UNPROVEN.** The one proof mechanism is
inside the leg: `setup-wsl2.sh` stage 9 provisions the pinned runsc
runtime under docker and proves it with
`docker run --runtime=runsc --rm hello-world` inside the distro; the
verdict — `runsc proof passed` vs the gVisor-unproven WARNING — lands
in `$E2E_WORK/legs/wsl2-bootstrap.out` (the workflow's final step
tails it into the Actions log too). Until that log exists from a
real run, the verdict reads UNPROVEN: trust a bootstrap log, never a
summary.

**Expected first run: red, not green — with one open question.** Even a
clean distro ends red at the setup checkpoint unless the setup log
names the Windows-side drain keepalive as a manual action (the #823
assertion demands it). When this record was written, today's setup
printed "remaining manual actions: none", so the leg read honestly red
until #804 landed — and #804 has since landed (2026-12-15, via #832:
the keepalive preflight step), but no leg run exists to prove the
required naming now appears on the WSL2 path, so the red expectation
now rides on the next run itself, not on this paragraph. When the
consolidated WSL2 route page lands (#807, still open), a later run's
record should live there instead.

## The CI run (GitHub Actions, #772)

`.github/workflows/e2e-setup.yml` runs `test/e2e/run.sh` — the legs
above, unmodified — on `ubuntu-latest` against the disposable repo
(parent #770's AC1). Triggers: `push` to `master` and
`workflow_dispatch`; a `concurrency` group serializes runs, because the
legs mutate shared external state (the disposable repo). Required
secrets: `FACTORY_E2E_APP_ID` and `FACTORY_E2E_APP_PRIVATE_KEY` (PEM
text — rotation is a secret update, see "Key rotation"); everything
else is built in the job.

What the CI job covers beyond raw `run.sh`:

- **Toolchain + build.** `go/install.sh` lays down the pinned Go
  toolchain (versions.env) and `make build` produces the binary; the
  harness's build helper then re-runs `make build`, which is
  incremental after the job's own.
- **runsc install.** `sudo docker/gvisor.sh` — the repo's own
  idempotent installer: pinned `RUNSC_VERSION` tarball, sha512-verified,
  runsc + companions installed, the `runsc` runtime merged into
  `/etc/docker/daemon.json`, docker restarted.
- **A dedicated sandbox-preflight leg.** The setup rows inside the legs
  pin `QUEUE_SANDBOX=` empty (host mode, #699), so the sandbox row is
  always the empty-knob line there. The job therefore runs
  `QUEUE_SANDBOX=gvisor ./build/factory sandbox check` (#646) after
  `make docker-build` has produced the local session/base image tags,
  and asserts the `ok:   runtime runsc registered` line: that is where
  the "sandbox row reports verified" claim lives (#772 AC21). The
  harness file stays untouched.
- **No production credentials.** Only the test-App secrets travel in;
  the wrapper's mint path is the same `openssl` + `curl` fallback any
  VM uses.

## The CI drain run (nightly, #773)

`.github/workflows/e2e-drain.yml` runs `test/e2e/drain.sh` — the full
drain leg — on `ubuntu-latest` against the disposable repo. Triggers:
a nightly cron and `workflow_dispatch` only, never `push` or
`pull_request` (the leg files a real `agent-ready` issue and leaves a
real PR open behind it); the `e2e-drain` concurrency group serializes
runs, same as the setup run above. Secrets: the two test-App secrets
plus `FACTORY_E2E_OLLAMA_API_KEY`, the opencode/ollama key the
session's `:cloud` model needs — still no production credential.

The leg, in order (the exact steps are the script's):

- the credential gate, git hygiene and `reset.sh` — the same baseline
  guarantee the setup legs ride;
- one test-App installation token, one minimal `agent-ready` issue
  filed in `mlhamel/factory-e2e`, and a disposable clone scaffolded
  with the session-run scripts, the egress fence files and the pinned
  `opencode/opencode.json` — which carries no apiKey;
- the model gateway: the job installs ollama, stops the auto-started
  systemd service, then serves it on `0.0.0.0:11434` (the address a
  fenced container reaches as `host.docker.internal`) with the cloud
  key in the daemon env, and registers the `:cloud` model the session
  config names before the drain starts;
- the drain: `factory run` claims the issue and the session runs in a
  gVisor sandbox on the pulled GHCR base image (retagged to the
  local-only tag the sandbox preflight hard-checks) with stall
  detection (#760);
- the assert: the open PR body contains `Closes #<that issue number>`
  and touches `e2e-ok.txt`; the issue is closed if the session left it
  open and an orphaned `agent-working` label is removed. The PR is
  deliberately left open, and each run asserts against the PR
  referencing its own issue number, so previous drains' PRs cannot
  false-positive the match.

## Credentials — the `FACTORY_E2E_*` interface

These names exist **only** for the e2e test App. Never point them at
the production App, and never set them in CI for the production repo.

| variable                          | meaning                                                                                                                                                                             |
| --------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `FACTORY_E2E_APP_ID`              | numeric App id of the **test** App (required)                                                                                                                                       |
| `FACTORY_E2E_APP_PRIVATE_KEY`     | the test App's private key as PEM **text** (used only when `FACTORY_E2E_APP_KEY_FILE` is unset — the file path wins when both are set)                                              |
| `FACTORY_E2E_APP_KEY_FILE`        | path to the key file instead (mode 600 expected)                                                                                                                                    |
| `FACTORY_E2E_APP_INSTALLATION_ID` | optional: pin the installation instead of looking it up                                                                                                                             |
| `FACTORY_E2E_FACTORY_BIN`         | optional: use this factory binary instead of `make build`                                                                                                                           |
| `FACTORY_E2E_API`                 | optional: non-default GitHub API base (forwarded to `gh` too)                                                                                                                       |
| `FACTORY_E2E_RESET_OFFLINE=1`     | opt-in offline mode for the reset guard legs (what `offline.sh` sets)                                                                                                               |
| `FACTORY_E2E_TMP_ROOT`            | tests-only: scratch root for every e2e workdir (default `/tmp/opencode`); the harness `mkdir -p`s it first, so a virgin CI runner works — aim it at a missing dir to reproduce #790 |

### Scratch root #790

The harness mints its workdirs under one scratch root, `/tmp/opencode`
by default. That root is **created on demand**
(`e2e_mktemp_workdir` in `lib.sh`): the dir exists on a dev box only
because opencode or the queue ran there first, and a virgin CI runner
starts without it — the first e2e-setup CI run failed at exactly that
point. Nothing else in the harness names a host path outside the
root. `FACTORY_E2E_TMP_ROOT` moves the root for tests (the shell suite
reproduces #790 with it); no product code reads it — it moves only
where the harness mints its scratch.

Missing credentials are a documented abort before any leg starts, with
the export instructions printed — never a half-run.

```sh
export FACTORY_E2E_APP_ID=123456
export FACTORY_E2E_APP_PRIVATE_KEY="$(cat /secure/path/to/e2e-test-app.pem)"
test/e2e/run.sh
```

The harness stages the key to a 0600 file under its work dir (factory
refuses non-600 key files; the source is never modified) and mints
exactly one installation token per run, cached 0600 and reused. The
token never appears in a URL, argv or git config: clones and pushes go
through a throwaway credential helper, factory sees only
`QUEUE_GH_APP_TOKEN` pointing at the harness's token wrapper.

### Prohibitions

- The **production App private key must never be read, copied, logged
  or referenced here** — not via env, not via any path. The harness
  scrubs ambient `GITHUB_*`/`GH_*` and `QUEUE_*` on every script start
  and speaks only `FACTORY_E2E_*`.
- The disposable repo name is fixed (`mlhamel/factory-e2e`): the reset
  guard compares the repo's `full_name` via the API and refuses
  anything else. There is **no override flag, by design**.

### Key rotation

Rotate by minting a new key on the test App's GitHub settings page,
then re-export one of:

```sh
export FACTORY_E2E_APP_PRIVATE_KEY="$(cat /secure/path/to/new-e2e-test-app.pem)"
# or
export FACTORY_E2E_APP_KEY_FILE=/secure/path/to/new-e2e-test-app.pem
```

Old tokens die with the old key at the next mint (cache age is capped
at 30 minutes); rerun `test/e2e/run.sh` to prove the new key.

## Repo reset semantics (`test/e2e/reset.sh`)

- deletes every label that is not one of GitHub's defaults
  (`bug`, `documentation`, `duplicate`, `enhancement`,
  `good first issue`, `help wanted`, `invalid`, `question`, `wontfix`);
- deletes the three seeded files from the default branch
  (`AGENTS.md`, `factory.toml`,
  `.github/ISSUE_TEMPLATE/agent-task.md`) — the setup scaffolds
  (#908: setup distributes no per-repo label-state files, so the two
  old workflow/tool files are not part of the baseline; their
  removal from the live repo is the sibling cleanup);
- verifies the baseline: default labels only and none of the seeded
  paths present (the default-branch ref is never touched).

It refuses to run unless the API reports the repo's `full_name` as
literally `mlhamel/factory-e2e` (and validates every delete target
before deleting anything). There is no danger-override flag.

## Former divergence (resolved upstream)

The issue expected the negative leg to exit 2; the harness originally
pinned the actual behavior: a hard die with exit **1** and the
literal `cannot reach mlhamel/factory-e2e with the GitHub App token`
(tracked in mlhamel/factory#776). #880 classified the github-app
stage instead: a bogus pair now stops with exit **2** and the row
`github-app: the recorded pair does not mint …`, which leg 11 pins.
The exit-1 reach stop is dead; no divergence remains.

## Out of scope

Parameterizing the repo name — deliberately fixed to keep the guard
paranoid (the nightly drain is out of that fix's scope no longer: it
shipped as `test/e2e/drain.sh` + `.github/workflows/e2e-drain.yml`,
"The CI drain run" above). The CI wiring itself lives in
`.github/workflows/e2e-setup.yml` (#772, "The CI run" above); this file
is its docs, not its implementation.
