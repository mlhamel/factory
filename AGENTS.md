# AGENTS.md

Rules for agent sessions working in this repo. The global cross-project
rules live in `opencode/AGENTS.md`; these take precedence here.

## Go toolchain

`go.mod` requires go 1.26.0. The system `go` (`/usr/bin/go`, 1.24.x) fails
with an opaque toolchain-download error (`GOSUMDB=off` blocks the download)
when sandboxed; the working 1.26.0 toolchain lives at `/usr/local/go/bin`.

- Run Go work through make: `make test`, `make lint` and `make build`
  prepend `/usr/local/go/bin` to PATH automatically when the resolved `go`
  is older than, broken against, or missing under the go.mod requirement.
- Running `go` outside a make target: use
  `PATH=/usr/local/go/bin:$PATH go test ./...`.

## Tests and lint

- `make test` — full suite: node tests (plugins, eval, profiles), shell
  suite and Go tests.
- `make lint` — gofmt check + go vet (parity with the CI go job).
