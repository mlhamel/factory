# Tests

Committed tests for the things that used to be covered only by lint and
by uncommitted shadow harnesses: the opencode plugins and the shell
scripts under `opencode/` (the bootstrap scripts, `bin/oc-tokens` and `bin/oh-fix`).
Both suites run in CI (`.github/workflows/lint.yml`,
job `test`) and locally with no extra dependencies.

```bash
node --test test/agents/*.test.js     # review-agent prompt golden test
node --test test/plugins/*.test.js   # plugin suites (node 18+)
node --test test/eval/*.test.js      # eval harness suites (stub opencode)
node --test test/profiles/*.test.js  # permission profiles + threat-model never-list
bash test/shell/run.sh               # shell scripts (scratch HOME + stubs)
make test-shell                      # unit.sh + run.sh only (shell stage, no node/go)
bash test/shell/unit.sh              # run.sh helper unit tests (seconds)
bash test/shell/unit.sh cleanup      # only scenarios matching "cleanup"
bash test/shell/run.sh ollama        # only cases matching "ollama"
bash test/shell/run.sh oc-tokens     # only oc-tokens cases (real SQLite fixture)
bash test/shell/run.sh oh-fix        # only oh-fix cases (ownership fixtures)
bash test/shell/run.sh openhands     # only openhands cases (stub docker)
bash test/shell/run.sh exec-bits     # only the exec-bit guard on tracked scripts
bash test/shell/openhands-docker.sh  # opt-in: real Docker, disposable Git/state fixtures
```

Shell-stage-only changes iterate with `make test-shell` (unit.sh + run.sh,
skipping the node and go stages). The `run.sh`/`unit.sh` case filters are
the first _positional_ argument — a substring on the case or scenario name.
They are not env vars: `export FILTER=...` is silently discarded and the
full suite runs; `make test-shell FILTER=ollama` forwards the filter to
`run.sh` positionally.

Use the explicit `test/plugins/*.test.js` glob: `node --test test/plugins`
fails on Node 24 (the directory is treated as a module to load).

## Counting subtests (`ok` lines in `make test` logs)

The col-0 `ok N - <name>` lines are the top-level node tests; nested
subtests are indented and never match that anchor. Count them with
the strict pattern `grep -cE '^ok [0-9]+ - '`, and never with a bare
`grep -c '^ok '` over a `make test` log: go-test prints
`ok  <package>` lines that the loose pattern also counts, and a count
taken mid-run only ever reflects the phases that have finished
printing.

The preferred method is the make target: it counts a captured log
instead of hand-typed greps (#236's diagnosed drift) and never runs
the suites itself — `make count-node-subtests LOG=<log-file>` on a
finished run's log, or pipe the log in to read stdin. Its regex
matches the recipe above exactly (col-0 `ok <number> -` lines;
go-test's `ok  <package>` lines excluded), and alongside the count it
prints every per-suite `# tests`/`# pass` footer the log carries, so
the strict count and the authoritative totals are read together.

That is exactly how #236's "84 ok lines on c4ad0c3 vs 88 on d27e704"
arose even though the two commits differ only in docs: the 84 was a
mid-run count of the completed node phase, and 88 was the same 84
subtests plus the era's 4 Go `ok` packages, reported as "node
subtests". The node count is stable for identical trees — both
commits produced the same 84 `ok N - <name>` lines, identical by name,
with zero skips (reproduced for #236). So when the strict count moves,
code moved; when the bare-grep count moves by exactly the number of Go
packages, the grep was too loose.

Each suite's tail is the authoritative total: `# tests N` and
`# pass N` count nested subtests too (`# suites N` does not).

## Plugin tests (`test/plugins/`, node:test + node:assert)

`package.json` at the repo root exists only to mark the repo's JS as
ESM (`"type": "module"`, zero dependencies) so `node --test` can import
the plugins, which use `import`/`export`.

`mock-context.js` fakes the V2 plugin API surface the plugins use:
`ctx.location`, `ctx.event.subscribe` (a server-wide async stream driven
by `pushEvent()`), `ctx.session.{get, prompt, hook, switchModel}`
(switches recorded in `ctx.switches`), `ctx.tool.hook`, `ctx.agent.get`. The event loop is asynchronous, so tests `waitFor()` the
prompt they expect and only assert absence after a short settle.

| Suite                           | Covers                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| ------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `review-enforcer.test.js` (13)  | hook registration, `REVIEW_ENFORCER=0` opt-out, edit/write/patch dirty-tracking, read-tool no-op, `~/.opencode/plan` exemption, gate fires once at end of turn (incl. failed turns), new edits reopen the gate, child/foreign/unknown never gated, read-only agents defer the gate and the dirty flag survives                                                                                                                                                                                                                                                                   |
| `session-nudger.test.js` (10)   | `SESSION_NUDGER=0` opt-out, no nudge below the bar, one nudge per band crossing, no re-nudge inside a band, interrupted and failed turns count, double turn-end without `started` counts once, child/foreign never nudged, `session.deleted` drops the count                                                                                                                                                                                                                                                                                                                     |
| `session-logger.test.js` (6)    | no-op outside a vault, prompt-hook registration inside a vault, note auto-creation + one-shot injection, empty-note cleanup on delete, note with entries kept, child sessions skipped                                                                                                                                                                                                                                                                                                                                                                                            |
| `director.test.js` (19)         | prompt injection for top sessions (once only), child/foreign get nothing, failing binary degrades silently, post-tool digest append (string + array results), non-completed results untouched, end-of-turn Stop hook (succeeded + failed, dedup, child excluded), fallback resolution from `HOME` (`~/.local/bin`, then `~/.claude/director/bin`), `DIRECTOR_FALLBACK_BIN` override, `DIRECTOR_BIN` precedence, no-binary degrade, managed-file marker present with no hardcoded home path                                                                                       |
| `cloud-fallback.test.js` (19)   | `CLOUD_FALLBACK=0` opt-out, retry hook switches a cloud model to local on network/404/401 errors and retries (decision + one-shot notice), 429 and invalid-request left alone, already-local and non-ollama untouched, no second switch or re-notify, throwing switchModel degrades, `CLOUD_FALLBACK_MODEL` override, switch-back on the next prompt when the gateway answers and the primary is listed (once only, no probe when never fallen back), stays local when the gateway is down or the primary is unlisted, `session.deleted` and manual model change clear the state |
| `session-classify.test.js` (15) | classify child/top/foreign/unknown (pre-cached, resumed via session.get, cached vs re-looked-up, unknown on failure or no id, deleted forgets), subscribe routing (succeeded/interrupted/failed all end a turn, started/deleted, skips events without a sessionID and unknown types), a throwing handler and a throwing event bus never break the loop, teardown stops it                                                                                                                                                                                                        |

Not covered, on purpose:

- `cloud-fallback.js`: the gateway is a stubbed `fetch` — a slow-but-alive
  cloud is not detected (only failures reach the retry hook), and the
  switch-back assumes registered cloud models show up in `/api/tags`.
  Title/compaction failures are not exercised as a separate kind.
- `director.js`: the 10s hook timeout is not exercised. The fallback
  path IS covered (HOME-derived tiers, env override, managed-file
  marker — see the `director.test.js` row above). The compaction/context
  re-grounding bridge is not covered either.
- `session-logger.js`: the real `log_session.py` is replaced by a stub
  that answers `init` with a canned `RESULT:` line.
- The plugins' behaviour under a real opencode server is not tested;
  the mocks assert the contract the plugins rely on, not the server.

## Eval harness tests (`test/eval/`, node:test + node:assert)

`run.test.js` (24) covers `eval/run.mjs` without ever calling a real
model: a stub `opencode` binary is written to a temp dir by the tests
themselves (so no committed executable is needed) and answers `--version`
plus the JSONL events a real `opencode run --format json` emits. Cases:
task loading and validation, model slug + default-model resolution, the
generated config (pinned gateway models with a context limit), JSONL
parsing (tokens, cost, session id — from `event.part`, with a top-level
fallback), the exact `run` argv
(`--standalone --auto --archived --format json -m <model> -- <prompt>`)
and scratch cwd/HOME, the agent environment (`OLDPWD` purged, `PWD` set
to the workdir), failure / timeout / empty-output runs, the four
check kinds (`cmd`, `contains`, `count-gt`, `unchanged`), the live-repo
guard (snapshot/diff helpers, pass, trip on a live-repo edit,
transcripts excluded), end-to-end
pass and fail runs, results-file shape, and the `main()` exit code.
Synthetic tasks live in `test/eval/fixtures/tasks/`; they are test-only
and never run against a real model.

## Agent prompt tests (`test/agents/`, node:test + node:assert)

`review-prompt.test.js` (5) is a golden test over
`opencode/agents/review.md`: it pins the blocking-vs-nit criteria
(blocking needs the repo to document or enforce the criterion), the
undeclared-formatting rule (no repo doc or lint enforcing a criterion —
e.g. prose line width — means it is at most `[nit]`), the two examples
(undocumented 80-column prose vs. a failing prettier/pre-commit/gofmt
gate), the verdict gate (REQUEST CHANGES needs a blocking finding; nits
alone approve), and the no-tools frontmatter (`edit` and every bash
invocation denied; the parent pastes the diff into the prompt — see
`#375`). Editing the review prompt without carrying the pinned criteria
fails the suite.

## Profile tests (`test/profiles/`, node:test + node:assert)

`profiles.test.js` (12) guards the threat model (`docs/threat-model.md`)
against drift: it loads the three profiles in `opencode/profiles/`,
the global `opencode.json`, and the eval runner's generated config,
and asserts the never-list is present in each (secret `read` /
`external_directory` denies, shell denies for `sudo`, `rm`,
pipe-to-shell, `git push`, `eval`), that the denies come after the
broad rules they override (last-match-wins), that `*.env.example`
stays allowed after the `*.env` denies, that no profile allows shell
broadly, that `explore` is read-only, that only `infra` has a sudo
allowlist (and that it is exactly the five listed commands, after the
`sudo *` deny), and that the global config carries the `policies`
hard-deny for the shell half of the never-list. The never-list is
encoded in the test independently of the profiles, so editing a profile
without updating the test fails the suite. The workflow skill must
reference the profiles (checked too).

## Shell tests (`test/shell/run.sh`, plain bash)

`run.sh` is only the runner: the suite header (snapshot-exec guard), the
per-case sandbox, PATH surgery, stubs, the `run_case` machinery, the
aggregate line and a handful of helpers shared across topics. Every case
lives in `test/shell/cases/`, one `<nn>-<subject>.sh` file per subject
banner; the runner sources them in file-number order at the bottom, so
sourcing order is execution order and there is no discovery step. The
snapshot exec copies `cases/` alongside `run.sh` too, so a mid-run edit
of either is covered the same way (issue #848, the split of the former
10 000-line `run.sh` monolith).

The OpenHands host-identity cases cover distinct UID/GID values, root
refusal, legacy-container rejection, key ACL retirement, selected-repo
migration boundaries, and private backup ordering. The separate opt-in
`test/shell/openhands-docker.sh` builds the pinned derived image and
exercises actual Git writes from both host and container plus legacy
ownership/state migration in temporary directories. It needs Docker,
does not mount real projects/state/keys, and is not part of `make test`.

Each case runs the real script with a scratch HOME and stub binaries on
PATH: no sudo, no apt, no network, no model downloads. Stubs log every
invocation to `$STUB_LOG`. When a case fails, its scratch sandbox (the
home and the stub bin) is not discarded: both are moved to git-ignored
`test/shell/.last-failures/` (or `${TMPDIR:-/tmp}/factory-last-failures/`
when the checkout is read-only) and the kept path is printed next to the
FAIL output, so a full run's failures can be diagnosed — the script's
stdout/stderr capture and the stub log are all in the kept home — without
rerunning. Passing and skipped cases are still cleaned up immediately;
the failure directories are safe to clear by hand. Cases (169):

- `setup-ollama.sh`: happy path (local pull + cloud manifest), local
  pull failure aborts, cloud failure is a warning with the `ollama signin`
  hint, `SKIP_OLLAMA=1`, dead gateway aborts. The gateway-down case takes
  ~30s: the script retries the gateway for 30 x 1s by design.
- `setup.sh`: skip when the pinned opencode (from root `versions.env`) is
  already installed (config symlink deployed), drift note for 2.2.0,
  `FORCE_OPENCODE=1` passes the pinned `--version` to the installer,
  fresh install, `SKIP_OPENCODE=1`. Director,
  packages and ollama steps are skipped via `SKIP_*` to isolate step 2;
  the inotify step runs against the real `/proc` value with a stub `sudo`
  that fails, so it takes the WARN path and continues. Three more cases
  prove `setup.sh` honors `SKIP_DIRECTOR`/`SKIP_OLLAMA` itself (the
  header documents them, and the guards used to live only in the
  sub-scripts): with both set, the bootstrap completes and neither
  sub-script is invoked; without either, the director marker is invoked
  and its failure aborts the bootstrap before ollama; with only
  `SKIP_DIRECTOR=1`, the director marker is skipped and the ollama marker
  is invoked. The markers replace the sub-scripts in a scratch repo tree
  and fail if called, so a missing guard fails the case instead of
  silently falling through to the sub-script's own guard.
- `setup-director.sh`: skip when healthy on the pinned director (from
  root `versions.env`), drift note for v1.20.0, fresh install (the fake
  installer creates a stub binary and
  the script wires opencode), `SKIP_DIRECTOR=1`.
- Darwin (simulated with a stub `uname`, since the CI runners are Linux):
  `setup.sh` runs `brew bundle` on the repo Brewfile, warns and continues
  when Homebrew is missing or when the bundle fails, and honors
  `SKIP_PACKAGES=1`; `setup-ollama.sh` installs ollama via Homebrew and
  starts the gateway with `brew services start ollama`, or exits 0 with
  the manual hint when Homebrew is absent; `setup-director.sh` runs the
  installer with `Darwin`/`arm64` visible to it (upstream v1.23.0 ships
  `darwin_arm64` and `darwin_amd64` tarballs, verified against the release
  download URLs). A run on a real Mac is still untested — tracked as the
  multi-machine story (#1199).
- `opencode/bin/oc-tokens`: report cases against real SQLite fixtures
  built with python3's sqlite3 module (v2 and legacy v1 schemas), so the
  reporting SQL runs end to end: happy totals, `--spiral` threshold
  boundary, `--days` cutoff, v1/v2 reconciliation (the v1/v2 max wins),
  half-migrated and pre-v2 schemas, missing and malformed DBs, argument
  validation, and the `OPENCODE_DB` env var. Fixtures embed `NOW_MS`
  tokens that a builder rewrites to the current epoch millis, so the
  `--days` cases never rot; `--days 0` is pinned as a real cutoff because
  the parser accepts `0` but must not treat it as "no filter".
- `opencode/bin/oh-fix`: ownership cases with fixtures owned by the current
  uid (`OH_CANVAS_UID` set to it, so they count as the agent's without root)
  and a pass-through `sudo` stub: happy path (stray `+x` removed from text,
  shebang script gains `+x`, binary untouched, file inside a 700 dir),
  dry-run (nothing changes), refusal outside the allowed root, and no-args
  (current git repo detected).
- `openhands/openhands.sh`: setup cases with a stub `docker` (plus stub
  setfacl/getfacl/curl), so no container ever starts: help (exit 0, names
  the script and the ACP model), stubbed `up` (exit 0, Canvas URL and
  opencode version in the summary, config written in the v2 schema with
  the Ollama gateway base URL, the GLM model and 64k context/output
  floors, valid JSON, `docker run` logged with the pinned image, config
  copied in with `mkdir -p` + `docker cp` + `chown` and no read-only file
  mount), and stubbed `status` (container
  running, UI reachable, version reported). Both pins come from root
  `versions.env` (`OPENCODE_VERSION`, `AGENT_CANVAS_VERSION`): the `up`
  cases verify the image tag, reinstall a container opencode older than
  the pin through the official v2 installer (a leftover 1.x binary would
  be fatal), and surface bounded logs on startup
  failures before any config copy; stopped status skips internal
  checks; incompatible GitHub App mounts require recreation. Two
  additional cases use real `setfacl`/`getfacl` on scratch keys to verify
  repeated setup and reject unsafe ACLs (skipped if ACL tools are
  unavailable). The Docker steps themselves
  are not covered here — the first live run on the Framework is the real
  test.
- `exec-bits`: every tracked script (file whose first line is a shebang)
  keeps its executable bit — the git-tracked mode and the worktree bit
  must agree, and scripts outside `test/` and `eval/` must be tracked
  100755 (make rules and `setup.sh` may run any of them directly, so they
  are all held to that bar; test/ and eval/ fixtures are invoked via
  `bash`/`node`, needing only the agreement check). Guards against
  GitHub API commits, which cannot record file modes: `status.sh`,
  `opencode/gh-app.sh` and `openhands/bin/gh-app-token` were all merged
  at 644 and broke their make targets on a fresh clone.

- `suite-self-snapshot`: the suite header execs a snapshot directory
  (`mktemp -d`, under `${TMPDIR:-/tmp}/opencode/run-sh`) holding a
  byte-identical copy of `run.sh` and of the sourced `cases/` before
  running any case, so bash never parses files that can change mid-run.
  Issue #175 was a silent truncation: an agent edited repo files while
  the suite ran, the byte shifts corrupted incremental parsing of the
  script's tail, and the run ended 89 cases in with exit 0 and no
  aggregate line. The snapshot deletes itself on exit; the copies that
  bash reads are never the repo files, and the `cases/` coverage came
  with the move of the cases into `test/shell/cases/` (issue #848). A
  child that inherits `RUN_SH_SNAPSHOT=1` without `$0` matching
  `RUN_SH_SNAPSHOT_PATH` re-snapshots instead of trusting the inherited
  trap (issue #79 lesson).
- `suite-self-snapshot-guard`: the in-suite assertions for the guard —
  inside a filtered child run, `$0` is the snapshot, the snapshot and the
  original both exist and are byte-identical, and the snapshot lives in
  the `opencode/run-sh` directory under TMPDIR.

Scripts are invoked via `bash` on purpose: it keeps the harness working
regardless of file modes, and `setup.sh` itself invokes the other two
directly. The harness surfaced a missing `+x` on these three scripts (mode
644 in git, direct execution failed with exit 126 on a fresh clone); that
was fixed on this branch by the mode-only commit `4a1eec9d` — a kind of
commit the GitHub API used for this PR cannot produce, which is also the
probable cause of the original loss (PR #2 was pushed through the API).
The `exec-bits` case keeps the whole repo guarded now.

## Shell helper unit tests (`test/shell/unit.sh`, plain bash)

A seconds-fast harness for the helper functions defined inside
`test/shell/run.sh` itself: `check_rc`, `check_rc_nonzero`, `check_empty`,
`check_contains`, `check_not_contains`, `check_line_order`,
`check_symlink_to`, `check_mode`, `path_without`, `require_file`,
`new_case`, `finish_case` and `run_case`. Before this harness those
helpers ran only inside `run.sh`'s own ~4-6 minute full-suite pass; now
helper changes iterate in seconds (`make unit`, or `bash
test/shell/unit.sh [filter]` where the filter substring-matches scenario
names) and `make test` runs the unit scenarios before the full suite.

`unit.sh` awk-extracts those top-level functions from `run.sh` (column-0
`name() {` … `}`, no gawk extensions), sources the extraction and drives
each helper through table-driven scenarios. Failure contracts are pinned:
every scenario also exercises the helper's failure branches and asserts
both the `CASE_FAILED` flip and a fragment of the exact failure message,
so a mutated helper fails loudly — a lost verdict flip, a reworded
message, or a deleted helper makes the harness exit 1 (failed scenario)
or 2 (core helper gone from `run.sh`, i.e. script and harness drifted).

Deliberate failure rows leave a `CASE_FAILED=1` behind that belongs to
the helper under test, so the harness keeps its own verdict flag
(`UC_FAILED`): a harness assertion failing is never erased by the next
row's reset, and only a clean harness verdict reaches `finish_case`.

Scenarios that call `new_case` or `run_case` run in nested subshells so
the helpers' EXIT traps fire without killing the harness's own cleanup
trap. `case_sandbox_cleanup` scenarios skip (rc 125) when the helper is
absent from this checkout's `run.sh` — it ships with the
self-diagnosing-failures branch (#162/#174) — and activate automatically
once that lands; all other helpers are core, and their absence is fatal.
