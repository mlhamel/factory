# queue → Go migration plan

The spike for issue #98 put a working read-only slice of the drainer
(`status` + `list`) in Go next to `opencode/queue.sh`, verified
byte for byte against the shell on the real repo. Phase 2 (#108)
landed the next slice — `show`, `logs` and `clean --dry` — under the
same model, then phase 3 (#108) landed the side-effect commands
`clean --apply`, `install` and `uninstall`, and phase 5 (#108)
completed the migration: one `factory` binary with the timer flipped
and the shell drainer cases retired. This document records the
command inventory, the cutover path, the test strategy, the effort
estimate and the go/no-go call.

## What the spike delivered

- Go module `github.com/mlhamel/factory` at the repo root, code in
  `cmd/factory/` (one binary exposing `factory queue …` — at the
  time; #698 later promoted every verb to `factory <verb>` top
  level and #705 removed the `factory queue <verb>` alias — the
  phase-5 flip folded the original dispatcher `cmd/queue/`
  into it) and `internal/queue/` (env,
  exec, gh, timefmt, status, list, embedded help). 504 lines of Go,
  564 lines of Go tests, zero external dependencies (no `go.sum`).
- `make build` compiles a static binary to `build/factory` (the target
  path was `make queue-spike` → `build/queue` until phase 5,
  then `make factory` until this cleanup renamed it to `make build`):
  3.8 MB (3,788,018 B), 4.4 s cold build with an empty build cache,
  0.13 s incremental. The binary runs on the same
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
- `clean --apply` refused with exit 2 (`NotImplementedError`) but
  only after prereqs, the repo and the argument loop resolve — so
  unknown arguments still die exit 1 first, matching the shell's
  parse order.
- The `--jq` programs are pinned Go constants (`jqIssueRow`,
  `jqClaimAge`, `jqWorkingLabel`, …); tests run the real `jq` against
  fixture payloads and assert the exact `gh` command lines, so the
  API layer stays pinned rather than mocked.

## What phase 3 delivers

- `clean --apply`, `install` and `uninstall` ported with their
  dispatcher wiring and hermetic tests; the not-implemented stubs are
  gone (only `run`/`review` remain), still zero external dependencies
  (no `go.sum`).
- `clean --apply` takes the same flock as the shell before sweeping,
  then reaps mutatively: label flip `agent-working` → `needs-human`
  plus the warning comment, with the failure contract that a
  relabel that fails reaps as a WARNING line and never comments.
- `install`/`uninstall` keep the shell's surface: full
  `check_prereqs`, the systemctl-missing hand-copy message, the
  `repo_slug` fallback message, mkdir of the unit/log/lock dirs,
  propagated systemd failures, the four stdout lines, the linger
  stderr hint with the `USER` → `id -un` fallback, and uninstall's
  swallowed errors. The unit + timer rendering is byte-verified by a
  golden-diff test against the real `sed` (same replacement the
  shell does, including literal `&` roots), not against a copy of
  the expectations.

## What phase 4a delivers

- `run` ported with its full drain pass, byte-parity against the
  shell: config die (`QUEUE_REPO` unset and no remote), the
  flock (busy → skip line), the checkout sync over the real git
  surface (remote, fetch, branch, dirty tree, HEAD vs origin/master,
  fast-forward pull — since the origin-based rework only a missing
  remote or a failed fetch skips the pass: a parked checkout, an
  unreadable HEAD or a failed pull only warn, and the pass proceeds
  from the fresh `origin` tip), the phase-3
  mutative reap inside the lock, the empty-body block, the headless
  `opencode run` launch, the session-log upload before the rc check
  (a failed upload is a WARNING line, never blocks the pass), the
  return to master, the timed-out 124 path, and the PR-open →
  `agent-done` swap.
- `QUEUE_TIMEOUT_SECONDS` is honored per pass; an invalid or
  non-positive value falls back to 3600 (`effectiveTimeout`,
  run.go), matching the shell's one-hour default.
- `review` stays a stub in this phase: the not-implemented notice
  and exit 2 until phase 4b ports the watermark.

## What phase 4b delivers

- `review` ported with byte-parity against the shell, both paths: the
  in-pass sweep (`reviewPassOnce` — after the mutative reap, before the
  new-issue pickup; a launched review session skips that pass's pickup,
  a failed launch lets the pass continue) and the manual
  `factory review <PR>` relaunch (prereqs → repo → lock → checkout
  sync → not-an-open-queue-PR warning — warn, then proceed anyway →
  every human input reprocessed; a manual run never moves the
  watermark).
- The watermark is the shell's file, byte-parity: `review-state.json`
  under the log dir (`QUEUE_REVIEW_STATE_FILE` overrides), same
  sentinel layout. It advances only after the PR head branch checks out
  and before the review session launches; any failure before the
  session returns without advancing it, writes are temp file + rename,
  and a corrupted file heals to fresh.
- `QUEUE_BOT_USER` (default `mlhamel-factory-agent[bot]`; a generic
  `factory setup` App install records the conf line
  `QUEUE_BOT_USER=<slug>[bot]` that `newEnv` falls back to between
  the env var and the default) keeps
  the drainer's own comments out of the human input — the match folds
  the `app/` prefix and the `[bot]` suffix (and case), so any
  rendering of the login counts; entries need a
  non-empty timestamp, like the shell, and raw TSV outputs that come
  back empty are skipped.
- The review prompt is byte-identical to shell `build_review_prompt`,
  golden-locked against the shell with and without a closing issue. The
  entries layer reproduces the shell's tab-collapse reading of the TSV
  (consecutive tabs are one separator), so the shell's mangled
  rendering of an escaped review body is locked in by the goldens.
- A PR whose head branch cannot take a session and has a closing issue
  is relabeled `needs-human` at once (review blocked), like the shell.

## Command inventory as of master

`opencode/queue.sh` (1,322 lines) dispatches nine commands over
these entry points:

| command     | entry           | ported | notes                                                                                                                                                                                                                                        |
| ----------- | --------------- | ------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| run         | `cmd_run`       | yes    | one drain pass: flock, checkout sync (`syncCheckout`), phase-3 reap inside the lock, empty-body block, headless `opencode run`, upload log before the rc check, return to the base branch, PR-open → `agent-done`; timeout invalid/≤0 → 3600 |
| review      | `cmd_review`    | yes    | relaunch a review session on an open queue PR (PR=#); watermark via `review-state.json` (`review_watermark`, `review_advance`, #91); pass wiring after the reap, before the pickup; manual runs never move the watermark                     |
| install     | `cmd_install`   | yes    | render per-instance systemd units + env file from the embedded templates (prereqs, repo slug, linger hint; golden-diff vs sed)                                                                                                               |
| status      | `cmd_status`    | yes    | timer state + queue counts per drainer instance                                                                                                                                                                                              |
| uninstall   | `cmd_uninstall` | yes    | remove the unit and timer (disable + daemon-reload, errors swallowed like the shell)                                                                                                                                                         |
| list        | `cmd_list`      | yes    | one row per working/done/broken issue                                                                                                                                                                                                        |
| logs        | `cmd_logs`      | yes    | `tail -f` the newest or per-issue log (exec'd tail; SIGINT/SIGTERM forwarded to tail → 128+sig, no tail → 127)                                                                                                                               |
| show        | `cmd_show`      | yes    | everything the drainer knows about one issue (jq row + pr + labels + log tail)                                                                                                                                                               |
| clean       | `cmd_clean`     | yes    | prune stale artifacts (`--apply` gates writes); dry + apply ported (same flock, mutative reap, WARNING on relabel failure)                                                                                                                   |
| (none/help) | `usage`         | yes    | help = embedded text, byte-identical                                                                                                                                                                                                         |

`check_prereqs` (opencode → gh → gh ≥ 2.103.0 → token helper) is
ported. Pending work touching the inventory: the `resume` command
proposed in #95 would slot into run's claim path as its input.

`run` streams its report lines to stdout as they happen, restoring the
live behavior the shell drainer had: every phase line is written to
`Env.Progress` the moment it is produced and still lands in the
returned report. The `run` CLI entry wires `os.Stdout` into
`Env.Progress` and then returns an empty result to avoid printing the
blob twice; library callers (nil `Progress`) keep returning the full
report unchanged.

The label machine lives in Go, too: `internal/labelstate` owns the
reconcile ladder — the six state labels plus the #1039 `tracker`
parent state, resolved per object from sub-issue evidence — and the
three renderers (`show --tree`, `status`, `list`) print what the
ladder rules on. Since #1042, an open parent wearing `tracker`
renders a `tracker` marker — `[tracker]`, `queue: #N — tracker`,
`🧩 tracker` — wherever a queue-state label would have printed; the
completion lane of #1040 (the #922 mint's default-path successor)
runs on every pass, gated by its own completion evidence, never by
`QUEUE_SIGNALS` (see `docs/agent-queue.md` for the label contract and
`docs/issue-splitting.md` for the parent end state).

## Cutover strategy

Same CLI contract throughout: same flags, same exit codes
(die → 1 with `queue: <msg>`; unknown command → 2 with the
usage line; help → 0), same output bytes for read-only paths. The
shell drainer stayed the production one until the last phase.

1. Read-only slice (done): `status`, `list`, help, prereq checks.
   Never wired into the timer.
2. Read-only remainder (done, #108): `show`, `logs`, `clean --dry`.
   Each landed with its byte-parity cases and Go tests.
3. Side-effect commands (done, #108): `clean --apply`, `install`,
   `uninstall` — the systemd templates are rendered byte-faithfully,
   verified by diffing the rendered files against the shell's sed
   output (golden test, including `&` in the root path), not by
   running the units.
4. The state machine: `run`, `reap`, `review`. Port reap first
   (pure state over log files and labels), then the claim/launch
   loop, then the review watermark. During this phase CI runs both
   implementations against the same fixtures and diffs their
   decisions and outputs; the timer still runs the shell.
5. Done, phase 5 (#108): the timer unit now runs
   `build/factory queue run` (at the time — #698 later promoted the
   verbs, so the timer dispatches `build/factory run`), the
   dispatcher is folded into the single `factory` binary, and the 62
   drainer cases were retired from `test/shell/run.sh` (the
   sync/status drift cases
   against sync.sh/status.sh remain). `opencode/queue.sh` was
   kept as the manual fallback (deleted outright in 2026-12 once
   the Go verbs had settled), and the `make queue-*` commands
   wrap the Go binary.
   (2026-12-04 update: the unit's ExecStart now runs the installing
   binary instead of a repo-local build — third-party repos like
   second-velocity are Cargo, they cannot carry a binary build —
   issue #255.)
6. Repo-scoped drain (#120): state (locks, worktrees, logs,
   review-state.json) moved under a per-repo root,
   `~/.local/share/factory/queue/<owner--repo>/`, with a
   migration for legacy single-repo state (locks and worktrees are
   never moved); `install` renders the template units embedded in the
   Go binary into per-instance `opencode-queue@<repo>.{service,timer}`
   units plus one EnvironmentFile per repo; per-repo knobs
   (`QUEUE_DEFAULT_BRANCH`, the `QUEUE_LABEL_*` set)
   landed; the sh `install`/`uninstall` now die with a pointer to the
   Go installer and the legacy repo-root template units are gone.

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
GOTOOLCHAIN resolution, so `make queue-spike`, `go vet` and CI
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

Conversely, prek's own hook battery (everything under
`.pre-commit-config.yaml`) is now probed host-side: since #780
`make lint` ends with `opencode/bin/lint-hooks`, which runs the
battery and skips gracefully where prek cannot run (`docs/policy.md`
carries the skip contract) — CI's `prek` job remains the gate for
those hooks.

## Known deltas found by the spike

- self name: the shell always canonicalized to the absolute script
  path (its snapshot-and-re-exec bootstrap at the top of the file
  exported an internal `QUEUE_SCRIPT` the caller could not
  influence) and printed that in the unknown-command usage line. The
  Go binary prints `argv[0]` verbatim and drops the
  `QUEUE_SCRIPT` override entirely. Identical behavior modulo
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
| 5     | timer flip, dispatcher fold, case retirement (done)      | 1.0 d    |

Total ≈ 6.5 d equivalent for the full migration, on top of the done
slice, with the shell drainer never at risk (each phase shipped shell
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
treating `test/shell/run.sh` as the spec until the Go suite covers
it.

The migration completed on that path (#108): the `factory` binary is
the production drainer, the timer unit runs it, and the shell suite
keeps the sync/status drift cases that check the drainer's
integration surface.
