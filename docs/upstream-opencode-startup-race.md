# Upstream issue draft: opencode startup race on its config/cache/data/state dirs

**Status:** draft, ready to file upstream — **not yet filed**. Filing on
[anomalyco/opencode](https://github.com/anomalyco/opencode) is blocked here:
this repo's GitHub App is installed only for `mlhamel`, and no
`gh-app-token`/App token can create issues on `anomalyco`. A human with
upstream access should file it as-is. Factory-side tracking: mlhamel/factory
issue #252; factory mitigation already shipped in PR #251 + #256 + this
change (`internal/queue/env.go`, `ensureOpenCodeDirs`, called from
`sessionRun` in `internal/queue/run.go` before every `opencode run
--standalone` session).

Freshness: re-verified upstream on 2026-12-08 — tag `v2.4.6` (factory's
pinned version) and the `dev` branch (`6fc82b57`) are byte-identical to
`v2.4.3` in the three files this report cites
(`packages/util/src/global.ts`, `global-roots.ts`, `fs-util.ts`); every
source excerpt below applies verbatim. Ticket statuses re-checked the
same day.

Suggested upstream title:

> startup: concurrent cold starts race creating `~/.config/opencode` /
> `~/.cache/opencode` / `~/.local/share/opencode` / `~/.local/state/opencode`
> (`EEXIST: file already exists, mkdir …`)

---

## Context

opencode creates its global directories at startup. The implementation is
`packages/util/src/global.ts` (`Global` service) with
`packages/util/src/global-roots.ts` — identical in v2.4.3, v2.4.6 and the
`dev` branch at `6fc82b57` (re-verified 2026-12-08). On a fresh `$HOME`, a
single `opencode …` invocation already creates:

- `~/.config/opencode` (config base; relocated by `OPENCODE_CONFIG_DIR`)
- `~/.cache/opencode` + `~/.cache/opencode/bin`
- `~/.local/share/opencode` + `~/.local/share/opencode/log` +
  `~/.local/share/opencode/repos`
- `~/.local/state/opencode`
- `${TMPDIR:-/tmp}/opencode` (`os.tmpdir()` + `opencode`)

XDG bases honor `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME`,
`XDG_STATE_HOME` (falling back to `~/.config`, `~/.cache`,
`~/.local/share`, `~/.local/state`); XDG fallback home is
`os.homedir()`; `Path.home` honors `OPENCODE_TEST_HOME`; `tmp` uses
`os.tmpdir()`.

## What released opencode actually does (published source + binary)

From upstream `packages/util/src/global.ts` (byte-identical across tags
`v2.4.3` and `v2.4.6` and branch `dev`):

    Promise.all(
      [service.data, service.config, service.state, service.log, service.bin, service.repos, service.tmp].map(
        (directory) => fs.promises.mkdir(directory, { recursive: true }),
      ),
    )

i.e. on startup opencode creates **7 paths concurrently inside one process**
with `fs.promises.mkdir(…, { recursive: true })`, then `realpath(tmp)`.
`cache` is created as a parent of `cache/bin`. `bin`, `log`, `repos` are
`cache/bin`, `data/log`, `data/repos`. `config` is replaced by
`process.env.OPENCODE_CONFIG_DIR ?? Path.config`. Inspecting the released
v2.4.3 Bun-compiled binary matches this source; `v2.4.6` (factory's pinned
version) re-verified byte-identical on 2026-12-08.

Crucially, upstream itself does **not** rely on `mkdir recursive` being
atomic. `packages/util/src/fs-util.ts` `FSUtil.ensureDir` does
`fs.makeDirectory(path, { recursive: true })` and then **catches
`AlreadyExists` and re-checks `isDir`**, with the source comment
**"Bun on Windows can throw EEXIST here despite recursive mode."**
(oven-sh/bun#21901). And `Global` uses **raw** `fs.promises.mkdir`, **not**
`FSUtil.ensureDir`. `Flock` (`packages/util/src/flock.ts`) separately uses
atomic **non-recursive** `mkdir(lockDir, { mode: 0o700 })` as a lock
primitive and swallows `EEXIST`. So a `recursive` flag alone does not make
concurrent cold starts atomic on Bun.

## Symptom (reported; intermittent)

A session killed at startup with a Node/Bun errno-style error on a startup
dir — e.g.:

    Error: EEXIST: file already exists, mkdir '/home/<user>/.config/opencode'

and, per mlhamel/factory #252, variants on `~/.config/opencode`-style dirs
(config/cache/data/state). Notably mlhamel/factory reproduced it in prod on
**2026-12-04 with opencode v2.4.3 and a single session** (not only
multi-process), which points at a startup-_internal_ race: two steps inside
one opencode process creating the same base at the same instant, and/or two
processes/steps racing each other (see mlhamel/factory #247, "the race is
inside opencode's startup", and #252). `opencode run --standalone …` is the
launch that hit it in factory. On the CLI surface opencode may print only
`Standalone server exited before reporting readiness`; the underlying
`EEXIST … mkdir` / `SQLiteError` appears in
`~/.local/share/opencode/log/opencode.log`.

## What I verified locally on released v2.4.3 (offline repros)

Fresh isolated `$HOME`, Linux x86-64 Bun binary, no `XDG_*` set:

- 40 × single cold `opencode session list --standalone`, plus concurrent
  sets, plus concurrent `opencode --version`, plus concurrent
  `opencode run --standalone --auto …` → **no `EEXIST`, no
  `… already exists, mkdir …`.** Honest caveat: the race is intermittent
  and was **not** reproduced reliably on this machine; the published
  v2.4.3 source uses `recursive: true`, not plain non-recursive mkdir, in
  `Global`. Combined with prod evidence, likely mechanisms, in order:
  (a) concurrent recursive-`mkdir` race on Bun/Node `fs.mkdir` under a
  contended fresh `$HOME` (7-way `Promise.all` + multiple processes),
  explicitly anticipated upstream by `FSUtil.ensureDir`'s `AlreadyExists`
  re-check; (b) a **different** non-recursive mkdir elsewhere targeting
  the same base; (c) version skew vs. the build that reproduced in prod;
  (d) a pre-existing non-directory/symlink at the path. Please verify the
  mechanism upstream; mlhamel/factory #247/#251 are ground-truth prod
  reproductions.
- Dirs created match the list above.

## A separate, reliably reproducible concurrent-bootstrap race (same version, data dir)

Independently of `EEXIST`, on v2.4.3 **concurrent cold starts on a shared
fresh `$HOME` reliably break startup** on `~/.local/share/opencode`
(`opencode.db`, `packages/core/src/database`, `migrations=65`). N=8
concurrent `opencode session list --standalone …` on a fresh home →
multiple processes exit 1 with:

    SQLiteError: table `account_state` already exists

during `database schema bootstrap` (the failing `CREATE TABLE` is
`account_state` in `packages/core/src/database/schema.gen.ts`, run inside
`DatabaseMigration.apply`, `packages/core/src/database/migration.ts`, in a
transaction; log line `database schema bootstrap started migrations=65`).
Single cold starts (40 trials) never hit it. Concurrent
`opencode run --standalone` N=8 on fresh home did not show it in my trial,
but `session list --standalone` did consistently. CLI stderr shows only
`Standalone server exited before reporting readiness`; the `SQLiteError`
is in `$HOME/.local/share/opencode/log/opencode.log`. Same class of bug:
concurrent first-run bootstrap isn't atomic. Upstream already mitigates
**in-process** duplication — `PRAGMA busy_timeout = 5000`,
`PRAGMA journal_mode = WAL`, a per-path `lockFor(filename)` `Semaphore`
("Two instances over one file bootstrap the same schema, so file databases
share a lock per path", `packages/core/src/database/database.ts`), and a
fresh-DB recheck — but **not across separate processes**, and
`applyOnly`'s `CREATE TABLE IF NOT EXISTS` only covers the `migration`
table, not the schema tables; a loser can also hit
`Database is not empty and has no session table`. (mlhamel/factory
mitigates the startup-dir half by pre-creating dirs but does nothing for
DB bootstrap.)

## Related upstream issues

- anomalyco/opencode **#50259** — `/tmp/opencode` mkdir `EEXIST` on
  multi-user machines; `tmp` is part of the `Global` `Promise.all` set
  above and is still `os.tmpdir()/opencode` on `dev`. **Not fixed**: it
  was closed `not_planned` on 2026-10-11. The remediation PR that would
  split it, **#52973** ("use a per-user tmp directory"), was **never
  merged** — still open against `dev` as of 2026-12-08 (verified by API).
  Any release keeps the shared-`/tmp/opencode` variant live.
- anomalyco/opencode **#4656** — worktree `.git/opencode` `EEXIST`.
- anomalyco/opencode **#36792** — `FileSystem.makeDirectory` dies `EEXIST`
  when the target dir already exists. Closed `not_planned` 2026-07-14 —
  upstream's position is that create-time collisions are the caller's
  problem, which is exactly what `Global`'s raw mkdir does not handle.
- anomalyco/opencode **#59817** — server startup `mkdir` hit `EEXIST` on
  `shell/<projectID>` and silently fell back to the home dir. Closed
  `completed` 2026-11-23: one variant of this class got a real fix.
- anomalyco/opencode **#58212** — CLI startup dies on a **dangling
  symlink** data dir (the reaped-worktree residue this repo's drainer
  repairs itself — see factory #254/#262/#265). **Open** as of
  2026-12-08.
- oven-sh/bun **#21901** — Bun throws `EEXIST` despite `recursive: true`
  (already worked around by upstream `FSUtil.ensureDir`; `Global` not).
- mlhamel/factory **#247** / PR **#251** — drainer pre-creates startup
  dirs; **#254** / PR **#256**, PR **#262** — stale-symlink + classify
  handling; **#252** — this report's factory tracking.

## Suggested fix (factory's "pre-create/MkdirAll" pattern, applied upstream)

Inside opencode's **global bootstrap**:

1. Use recursive creation (`fs.mkdir(p, { recursive: true })` /
   `MkdirAll`) **and** treat `EEXIST` as success when the existing entry
   is a directory; never let a losing racer throw — i.e. route `Global`
   through `FSUtil.ensureDir`, which already implements exactly this.
   Add a concurrency regression test: N concurrent cold starts on a
   fresh shared `$HOME`. Convert any remaining plain non-recursive
   `mkdir`.
2. The bootstrap currently issues `Promise.all` concurrently over 7
   paths; make creation **single-flight**: create parents first (or one
   shared promise per path).
3. Separately, make DB schema bootstrap **cross-process** safe: serialize
   `~/.local/share/opencode` before opening `opencode.db`, use a
   cross-process lock / retry-on-conflict, re-check after `CREATE TABLE`
   failure, and don't `die` on `Database is not empty` for the
   concurrent-bootstrap case. The in-process `lockFor` +
   `busy_timeout=5000` + `CREATE TABLE IF NOT EXISTS migration` already
   present are necessary but not sufficient across processes.
4. Apply the guarantee to **every** startup dir, including
   `${TMPDIR}/opencode` (see #50259; the per-user-tmp PR #52973 is still
   unmerged), `log`, `bin`, `repos`, the
   `cache` parent, and `OPENCODE_CONFIG_DIR` / `XDG_*` variants.
5. Keep the "stale symlink / non-directory at the path" classification: a
   dangling symlink isn't `EEXIST`-tolerable silently; a real file should
   produce a clear error (see mlhamel/factory #254 + PR #262 for the
   existing opencode-unaware workaround).

## Acceptance criteria (for the upstream issue)

- [ ] Concurrent cold starts on a fresh shared `$HOME`
      (`opencode run --standalone`, `opencode session list --standalone`,
      `opencode --version`, N ≥ 8, fresh `$XDG_*`) never fail with
      `EEXIST … mkdir`, **including a startup-internal double-create**,
      verified by a concurrency regression test.
- [ ] Concurrent cold starts never fail `database schema bootstrap`
      (`SQLiteError: table … already exists` /
      `Database is not empty and has no session table`).
- [ ] All startup dirs (4 XDG bases + `log` + `bin` + `repos` +
      `${TMPDIR}/opencode` + `OPENCODE_CONFIG_DIR`) are created recursively
      and `EEXIST`-tolerantly; XDG + `OPENCODE_*` overrides honored.
- [ ] Existing `#50259` / `#4656` / oven-sh/bun#21901 cases stay covered.

## Repro (for the upstream issue)

    #!/bin/sh
    OC=opencode                       # v2.4.6 (set unchanged since v2.4.3)
    HOME_DIR=/tmp/oc-repro-home
    N=8
    rm -rf "$HOME_DIR"; mkdir -p "$HOME_DIR"
    i=1
    while [ "$i" -le "$N" ]; do
      ( HOME="$HOME_DIR" "$OC" session list --standalone \
          >/dev/null 2>/tmp/oc-err-$i.txt; echo "$i:$?" ) &
      i=$((i+1))
    done
    wait
    # CLI stderr may only show "Standalone server exited before reporting
    # readiness"; the real error lands in the opencode log:
    grep -hE 'EEXIST|already exists' /tmp/oc-err-*.txt \
      "$HOME_DIR/.local/share/opencode/log/opencode.log" \
      || echo 'no hit this run'

Flaky by nature; run in a loop on a slow/loaded machine; vary N.
