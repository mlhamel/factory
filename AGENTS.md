# AGENTS.md

Rules for agent sessions working in this repo. The global cross-project
rules live in `opencode/AGENTS.md`; these take precedence here.

This file is guidance only — it enforces nothing. Enforced tool
permissions live in `opencode/opencode.json`; the three policy layers
(guidance / permissions / GitHub) are documented in `docs/policy.md`.

## Goal

The factory sets up a machine with the opencode agent toolkit and runs
the agent task queue — the press that turns filed, `agent-ready` issues
into reviewed pull requests, one drain pass every minute.

## Go toolchain

`go.mod` requires go 1.26.0. The distro `go` (`/usr/bin/go`, 1.24.x)
cannot auto-download a newer toolchain when a host GOENV sets
`GOSUMDB=off` + `GOPROXY=direct`, so the repo provisions its own pinned
toolchain: `go/install.sh` installs the `versions.env` `GO_VERSION`
(`setup.sh` runs it during bootstrap; `GO_PREFIX`/`GO_BIN_DIR` override
the `/usr/local` defaults for sudo-less installs).

- Run Go work through make: `make test`, `make lint` and `make build`
  prepend the pinned toolchain to PATH automatically — `GO_PREFIX`/bin
  and `GO_BIN_DIR`, defaulting to `/usr/local/go` and `/usr/local/bin`
  respectively, the go/install.sh contract — when the resolved `go` is
  older than, broken against, or missing under the go.mod requirement.
- Running `go` outside a make target: use
  `PATH=/usr/local/go/bin:$PATH go test ./...`; with a custom `GO_PREFIX`
  point PATH at `${GO_PREFIX}/bin` instead — the shim resolves the
  override, a bare `go` does not.
- Bump the pin via `GO_VERSION` in `versions.env`; `FORCE_GO=1`
  `go/install.sh` replaces an install already sitting at the old pin.

## Tests and lint

- `make test` — full suite: node tests (plugins, eval, profiles), shell
  suite and Go tests. Its Go phase runs under the CI runner env
  (`ci-go-test`: the `XDG_*` vars unset, home-local bins scrubbed from
  `PATH`) so a suite that only passes on the dev box — a binary leaked
  from `~/.local/bin`, an XDG-redirected state dir — goes red locally,
  not in the PR's CI (#248, #251).
- `make test-shell` — shell stage only: unit.sh + run.sh, skipping the
  node and Go stages; shell-suite iterations use it instead of the full
  `make test`. An optional `FILTER=<substring>` filters the run.sh cases;
  the filter is run.sh's first positional argument — exporting `FILTER`
  for a direct `run.sh`/`unit.sh` invocation is silently discarded
  (#228).
- `make ci-go-test-race` — `go test -race ./...` under the same
  runner-shaped env as `ci-go-test`; what the CI `go-race` job in
  `.github/workflows/lint.yml` runs (#490).
- `make lint` — gofmt check + go vet + the rename-residue lint
  (`opencode/bin/lint-renames`: fails with file:line on invocations of
  removed command/make-target names, patterns in `opencode/renames.list`;
  parity with the CI go job).
- `make lint-shell` — shellcheck every tracked `*.sh`, or
  `make lint-shell FILES="a.sh b.sh"` for an explicit space-separated
  list (a filename containing whitespace isn't supported); runs
  `prek run shellcheck --hook-stage manual` (no commit needed,
  no shellcheck binary on PATH; hook config unchanged; prek is the
  pinned release baked into the session image, #1215).
- `make test-go PKG="./internal/queue ./cmd/factory"` (or
  `make test PKG=...`) runs a Go-test subset under the make-level
  runner env — pinned toolchain first on PATH, home bins scrubbed,
  `XDG_*` and `QUEUE_REPO`/`QUEUE_REPO_DIR` plus every other `QUEUE_*`
  var unset — so a drainer session needs no hand-pinned env (#264),
  and it is the target to reach for instead of the bare incantation
  (#358). Direct `go test ./pkg …` still skips all of that and must
  pin the vars itself, like the tests already pin `HOME` and the XDG
  vars.
- Stubbed scripted boundary: when a Go test stubs an `opencode/bin/`
  script (for example `stubOcTokens` seeding `STUB_OC_TOKENS_OUT`),
  add or extend the matching shell case in `test/shell/cases/`
  (sourced by `test/shell/run.sh` in file order) in the same
  change — "stubbed here, also tested there" belongs on the
  change checklist (#324). The mechanical half is enforced: every
  `[A-Z0-9_]*STUB[A-Z0-9_]*_OUT` marker in a tracked Go file must be
  claimed in `opencode/stubs.list` (`<prefix> <script|->`), and a
  script claim additionally requires `opencode/bin/<script>` in
  the shell suite — `test/shell/run.sh` or one of the
  `test/shell/cases/*.sh` files it sources; the failure is
  `make lint`'s `opencode/bin/lint-stubs` step (#401).
- Counting node subtests in a `make test` log: match the strict
  `grep -cE '^ok [0-9]+ - '`, not a bare `grep -c '^ok '` — the Go
  phase prints `ok  <pkg>` lines that a bare grep folds in (the 84 vs
  88 of #236 was 84 node subtests + 4 Go packages; diagnosis in
  test/README.md).

## Tooling boundary

Defects of this project: file here as an agent task
(.github/ISSUE_TEMPLATE/agent-task.md), label it `agent-ready`. Defects of the
factory tooling itself (queue drainer, gh-app-token, opencode plumbing): file
them in `mlhamel/factory`, label `needs-triage`, and reference the issue here.
Never modify factory files from this repo — it is not checked out here.
