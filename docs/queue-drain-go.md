# queue-drain → Go migration plan

The spike for issue #98 put a working read-only slice of the drainer
(`status` + `list`) in Go next to `opencode/queue-drain.sh`, verified
byte for byte against the shell on the real repo. Phase 2 (#108)
landed the next slice — `show`, `logs` and `clean --dry` — under the
same model. This document is the answer to the rest of #98: the
command inventory, the cutover path, the test strategy, the effort
estimate and the go/no-go call.

## What the spike delivered

- Go module `github.com/mlhamel/factory` at the repo root, code in
  `cmd/queue-drain/` (dispatcher) and `internal/queuedrain/` (env,
  exec, gh, timefmt, status, list, embedded help). 504 lines of Go,
  564 lines of Go tests, zero external dependencies (no `go.sum`).
- `make queue-drain-spike` builds a static binary to
  `build/queue-drain`: 3.4 MB (3,403,078 B), 2.8 s cold build with an
  empty build cache, 0.07 s incremental. The binary runs on the same
  PC the drainer runs on — verified by running it side by side with
  the shell script on live repo state.
- Byte-exact verification against the shell, same machine, same
  state: `--help` (4,112 B), no-args (help + exit 2), `status`
  (140 B, exit 0), `list` (537 B, exit 0), bogus command (exit 2,
  usage line identical modulo the self name — see deltas).
- Hermetic Go tests, ~0.15 s total: stub `gh` / `gh-app-token` /
  `systemctl` / `git` / `opencode` binaries on a restricted PATH with
  injected fixture data, mirroring `test/shell/run.sh`'s model. The
  tests assert the exact `gh` command lines (including the `--jq`
  programs, now Go constants) so the API layer is pinned, not just
  the output.

The spike shells out to the same `gh` invocations as the shell and
consumes their text, which is what made byte parity reachable
immediately. Native JSON parsing is a later cleanup (see cutover).

## What phase 2 delivered

- `show` (125 lines), `logs` (76), `clean --dry` (174) ported with
  their dispatcher wiring and hermetic tests; the drainer package
  grew by ~1,300 Go lines including tests, still zero external
  dependencies (no `go.sum`).
- Byte parity re-verified side by side on live state: `show 108`
  (stdout byte-identical, 1.4 KB), `logs` (the tail's first window
  and the die paths identical; the only diff ever seen was bash's
  own `Terminated` job message when the harness kills the streaming
  test), `clean` (identical `reap:` lines — the live check caught
  the drainer session working on #108, proving the pgrep path with
  real processes).
- `logs` execs the real `tail -f` and mirrors its exit surface:
  SIGINT/SIGTERM are caught and forwarded to `tail`, so an
  interactive Ctrl-C cannot kill the Go parent mid-wait and the
  reported exit is tail's `128+sig`; `tail` missing → 127
  (exit-code parity plus a parent-survival regression test). Output
  before the signal (resolution line plus tail's streamed window)
  is identical byte for byte.
- `clean --apply` refuses with exit 2 (`NotImplementedError`) but
  only after prereqs, the repo and the argument loop resolve — so
  unknown arguments still die exit 1 first, matching the shell's
  parse order.
- The `--jq` programs are pinned Go constants (`jqIssueRow`,
  `jqClaimAge`, `jqWorkingLabel`, …); tests run the real `jq` against
  fixture payloads and assert the exact `gh` command lines, so the
  API layer stays pinned rather than mocked.

## Command inventory as of master

`opencode/queue-drain.sh` (1,322 lines) dispatches nine commands over
these entry points:

| command     | entry           | ported | notes                                                                                                                                                                             |
| ----------- | --------------- | ------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| run         | `cmd_run`       | no     | one drain pass: lock, reap stale claims (`reap_stale_issues`, `reap_issue`), claim oldest `agent-ready`, launch headless `opencode run`, swap to `agent-done` when the PR is open |
| review      | `cmd_review`    | no     | relaunch a review session on an open queue PR (PR=#); watermark via `review-state.json` (`review_watermark`, `review_advance`, #91)                                               |
| install     | `cmd_install`   | no     | render systemd user unit + timer from templates                                                                                                                                   |
| status      | `cmd_status`    | yes    | timer state + queue counts                                                                                                                                                        |
| uninstall   | `cmd_uninstall` | no     | remove the unit and timer                                                                                                                                                         |
| list        | `cmd_list`      | yes    | one row per working/done/broken issue                                                                                                                                             |
| logs        | `cmd_logs`      | yes    | `tail -f` the newest or per-issue log (exec'd tail; SIGINT/SIGTERM forwarded to tail → 128+sig, no tail → 127)                                                                    |
| show        | `cmd_show`      | yes    | everything the drainer knows about one issue (jq row + pr + labels + log tail)                                                                                                    |
| clean       | `cmd_clean`     | dry    | prune stale artifacts (`--apply` gates writes); dry run ported, `--apply` exits 2 not-implemented after prereqs                                                                   |
| (none/help) | `usage`         | yes    | help = embedded text, byte-identical                                                                                                                                              |

`check_prereqs` (opencode → gh → gh ≥ 2.103.0 → token helper) is
ported. Pending work touching the inventory: the `resume` command
proposed in #95 would slot into run's claim path as its input.

## Cutover strategy

Same CLI contract throughout: same flags, same exit codes
(die → 1 with `queue-drain: <msg>`; unknown command → 2 with the
usage line; help → 0), same output bytes for read-only paths. The
shell drainer stays the production one until the last phase.

1. Read-only slice (done): `status`, `list`, help, prereq checks.
   Never wired into the timer.
2. Read-only remainder (done, #108): `show`, `logs`, `clean --dry`.
   Each landed with its byte-parity cases and Go tests; `clean --apply`
   already refuses with exit 2 until phase 3 ports it.
3. Side-effect commands: `clean --apply`, `install`, `uninstall` —
   the systemd templates must be rendered byte-faithfully; verify by
   diffing the rendered files against the shell's, not by running the
   units.
4. The state machine: `run`, `reap`, `review`. Port reap first
   (pure state over log files and labels), then the claim/launch
   loop, then the review watermark. During this phase CI runs both
   implementations against the same fixtures and diffs their
   decisions and outputs; the timer still runs the shell.
5. After a soak period where CI parity is green: the timer flips to
   the Go binary, and `opencode/queue-drain.sh` is kept (retired
   later, not deleted) as the manual fallback.

Native JSON parsing of the `gh` payloads (dropping the `--jq`
shellouts) is a cleanup that can happen in any phase after step 2 —
the Go constants keep the current call lines pinned until then.

## Test strategy

The shell cases in `test/shell/run.sh` (5,287 lines) are the spec.
They do not get ported wholesale; they migrate per command:

- The stub-fixture model moved first (spike): stub binaries on a
  restricted PATH, fixture data files, invocation log. Go tests
  already assert gh command lines and golden outputs this way.
- Each ported command brings its shell cases over as table-driven Go
  tests, checked off against the list in run.sh.
- During phases 3–4 run.sh gains a thin golden-diff stage that feeds
  the same fixtures to the Go binary and the shell script and diffs
  their stdout/stderr/exit codes. That is the "parallel run" in CI.
- Once every case is ported and the diff stage has been green for the
  soak period, the drainer cases in run.sh are deleted with the file
  retirement in the final phase; the Go suite is then the single
  source of behavioral truth.

## Toolchain pinning

`go.mod`'s `go 1.26.0` directive is the pin, and it is the only place
the version lives. It is consumed directly by CI (`setup-go` with
`go-version-file`) and locally by the `go` tool's own
GOTOOLCHAIN resolution, so `make queue-drain-spike`, `go vet` and CI
all derive the version from the module itself. A `GO_VERSION` entry
in `versions.env` was deliberately not added: versions.env exists to
give non-toolaware consumers a single source of truth, whereas go.mod
is already natively that for Go — duplicating the pin in two files
would create a drift hazard, not remove one. Go 1.26.0 is verified
present on the PC (the spike was built and tested with it).

## Lint coverage

`prek` has no Go hooks configured, so `gofmt`/`go vet`/`go test` run
in their own job, `.github/workflows/lint.yml` (pinned action SHAs,
`go-version-file: go.mod`). That is the CI addition the spike needed;
a `prek` Go hook would be redundant with the job and is not planned.

## Known deltas found by the spike

- self name: the shell always canonicalizes to the absolute script
  path (its snapshot-and-re-exec bootstrap at the top of the file
  exports an internal `QUEUE_DRAIN_SCRIPT` the caller cannot
  influence) and prints that in the unknown-command usage line. The
  Go binary prints `argv[0]` verbatim and drops the
  `QUEUE_DRAIN_SCRIPT` override entirely. Identical behavior modulo
  the invocation path.
- `REPO_DIR` default: shell resolves it from the script location
  (`ROOT`), Go defaults to the current working directory. Equal in
  every intended invocation (run from the repo root); the env
  overrides match.
- The shell prepends `~/.local/bin` and `~/.opencode/bin` to PATH for
  the systemd unit's benefit; the Go spike does not replicate the
  prepend. Matters only if the Go binary is ever launched with the
  unit's PATH — revisit in phase 4 when the timer flips.
- `date`/`stat` shellouts became native Go (`time.Parse` RFC3339 with
  the same fallbacks, `os.Stat` for log mtimes), removing two
  subprocess dependencies with identical output contracts.

## Effort estimate for the full migration

Grounded by the spike (one working day delivered the read-only slice
including its test model):

| phase | work                                                     | estimate |
| ----- | -------------------------------------------------------- | -------- |
| 2     | `show`, `logs`, `clean --dry` + tests (done)             | 1.0 d    |
| 3     | `clean --apply`, `install`, `uninstall` + template diffs | 1.0 d    |
| 4a    | `run` + `reap` port + tests                              | 2.5 d    |
| 4b    | `review` (watermark, #91 interactions) + tests           | 1.0 d    |
| 5     | run.sh golden-diff stage, soak, timer flip, retirement   | 1.0 d    |

Total ≈ 6.5 d equivalent for the full migration, on top of the done
slice, with the shell drainer never at risk (each phase ships shell
and Go side by side).

## Recommendation

**Go.** The evidence: byte parity with the shell was achieved on the
read-only contract with no surprises — every mismatch the side-by-side
run produced was understood and either fixed or documented within the
spike; the static binary is 3.4 MB and builds cold in under 3 s, so
build-and-deploy cost is a non-issue on this machine; hermetic Go
tests for the slice run in ~0.15 s, against an environment model the
shell suite needs stub scaffolding to emulate; and native
date/stat/jq-constant handling already removed three subprocess edge
cases without changing observable behavior. The known costs are
concentrated in phase 4 (the run/claim/reap state machine and the
review loop), which is exactly where the cutover plan's parallel-run
gate and the retained shell fallback apply; nothing in the spike
suggests those will need contract changes. The migration should
proceed through the phases above, ordering read-only first and
treating `test/shell/run.sh` as the spec until the Go suite covers it.
