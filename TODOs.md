# factory — TODOs

Ideas and deferred work for this repo. Anything landed gets checked off or
deleted, not left to rot.

Priorities: **P1** do soon · **P2** do eventually · **P3** nice to have.

## Revue software factory (2026-11-24)

Review of the whole repo against the "software factory" goal (opencode +
ollama + Director + GitHub), landed as PR `fix/software-factory-review-2026-11-24`.

Corrections made during verification — two first impressions were overstated:
`ollama pull` of a `:cloud` model only downloads a tiny manifest, it does not
fail as such; the real problem was the missing local/cloud distinction and
the missing `ollama signin` check. And the V1 `permission` map in the `/bless`
template is still normalized by opencode V2, so migrating it is alignment,
not a fix for a broken config.

- [x] **P1 · Split ollama local/cloud pulls** — `opencode/setup-ollama.sh`
      now pulls local weights (hard error on failure) and only registers
      `:cloud` manifests (warning + `ollama signin` hint on failure).
- [x] **P1 · Bless template in native V2** — `skills/workflow/SKILL.md`
      per-project template uses the `permissions` array (`edit`/`shell`,
      last-match-wins) instead of the V1 `permission` map.
- [x] **P1 · Pin opencode + Director** — was two inline pins
      (`OPENCODE_VERSION=2.3.0` in `setup.sh` as of 2026-11-24 and
      `DIRECTOR_VERSION=v1.23.0` in `opencode/setup-director.sh` as of
      2026-10-27; both skip branches reported drift); centralized
      2026-11-28 in root `versions.env` — see the migration entry in the
      OpenHands section.
- [x] **P1 · Tests for plugins + shell scripts** — done 2026-11-24 (PR
      `fix/plugin-tests-2026-11-24`): `test/plugins/` runs 38 node:test
      cases on a mock ctx (review-enforcer classify/dirty/gate/read-only,
      session-nudger bands, session-logger vault fixture, director.js
      with a stub binary) and `test/shell/run.sh` runs 14 bash cases
      (stub binaries + scratch HOME; ollama local/cloud split, setup.sh
      pin/skip/drift/force, setup-director.sh pin/skip/drift); both wired
      into CI (`.github/workflows/lint.yml` `test` job). Deliberately
      plain bash, zero new dependencies — no bats/shunit. Still open:
      the uncovered director.js fallback/timeout paths. (The missing `+x`
      on the three scripts, surfaced by the harness, was fixed on this
      branch by the mode-only commit `4a1eec9d`.)
- [x] **P1 · Honor `SKIP_*` in setup.sh itself** — done 2026-11-24 (PR
      `fix/setup-skip-2026-11-24`): `setup.sh` now tests `SKIP_DIRECTOR`
      and `SKIP_OLLAMA` itself before invoking the sub-scripts (it only
      documented them in its header; the sub-scripts honored them, but
      only if they ran). Harness grows 14 → 17 cases (both-SKIP, no-SKIP
      control, `SKIP_DIRECTOR` only), with marker sub-scripts that fail
      if invoked; the guard cases fail on the old `setup.sh`.
- [x] **P1 · Fallback provider** — done 2026-11-24 (PR
      `fix/cloud-fallback-2026-11-24`): opencode core has no native
      fallback chain — only a catalog default ("falls back to the newest
      available supported model", opencode.ai/docs/models) — so the
      fallback is a new plugin `opencode/plugins/cloud-fallback.js` on
      the V2 `retry` hook + `switchModel` (opencode.ai/docs/build/
      plugins/server, same pattern as the community failover plugins).
      A failed call on an ollama `:cloud` model whose error reads as
      cloud-unavailable (gateway down, model not registered / not signed
      in; 401/402/403/404/502/503/504 or network/not-found/auth text)
      switches the session to local `ollama/qwen3:4b` and retries the
      same step, with a one-shot notice prompt; 429 and other errors are
      left to OpenCode's built-in retry. On the next user message the
      plugin probes `GET /api/tags` (2s timeout) and switches back to
      the primary cloud model when it is listed again; a manual model
      change while fallen back clears the state. Opt out with
      `CLOUD_FALLBACK=0`; tune with `CLOUD_FALLBACK_MODEL`,
      `CLOUD_FALLBACK_GATEWAY`, `CLOUD_FALLBACK_TIMEOUT_MS`.
      `cloud-fallback.test.js` adds 19 cases (44 → 63 plugin cases);
      mock gains a `switchModel` recorder. The "second provider (Z.ai
      direct)" half of this item is NOT done — it stays a follow-up.
- [x] **P1 · director.js portability + overwrite detection** — done 2026-11-24 (PR
      `fix/director-portability-2026-11-24`): the fallback tier is no longer
      the hardcoded `/home/mlhamel/.claude/director/bin/director` — it
      resolves from `DIRECTOR_BIN` / PATH / `~/.local/bin` /
      `~/.claude/director/bin`, all derived from `$HOME`, with a
      `DIRECTOR_FALLBACK_BIN` override for the fallback tier. The
      "overwrite detection" is a CI tripwire test asserting the file still
      carries its `V2 STOPGAP PORT` marker and no hardcoded home path (the
      plugin itself writes no files, so there is nothing to guard at
      runtime). `director.test.js` grows 9 → 15 cases. The 10s hook
      timeout is untouched (a constant, not a portability issue).
- [x] **P1 · macOS bootstrap parity** — `setup.sh` now runs `brew bundle`
      on Darwin (WARN + continue when Homebrew is missing or the bundle
      fails) and `setup-ollama.sh` installs ollama via Homebrew and starts
      the gateway with `brew services start ollama`; the Brewfile gains
      the bootstrap dependencies (`python`, `jq`, `ollama`), the `docker`
      cask is renamed `docker-desktop`, and the 2022 `Brewfile.lock.json`
      is deleted (`brew bundle` regenerates it on first run). Director on
      Darwin needs no change: the fork installer maps `darwin/arm64` and
      upstream v1.23.0 ships `darwin_arm64`/`darwin_amd64` tarballs. Shell
      harness 17 → 24 cases (Darwin simulated with a stub `uname`); a run
      on a real Mac is still untested.
- [x] **P1 · Evals (reference tasks)** — done 2026-11-24 (PR
      `fix/evals-v1-2026-11-24`): `eval/run.mjs` (node ESM, no deps) runs
      each reference task in a scratch copy through
      `opencode run --standalone --auto --archived --format json -m <model>`,
      scores with deterministic checks only (no LLM-as-judge), writes
      `eval/results/<date>-<model-slug>.json`. 5 reference tasks
      (planted one-line bugs, missing test cases, docs tree sync, Darwin
      services fail case); discrimination validated without a model
      (checks fail on the fixture as-shipped, pass on a manually-fixed
      copy). Self-tests `test/eval/run.test.js` (24 cases, stub opencode);
      CI runs the mocked mechanics only, real evals are manual.
      `modelDigest` is null in v1 (no reliable digest for ollama `:cloud`
      models — see Run reproducibility). The `opencode run` flags were
      verified against current docs, not the pinned 2.3.0 binary —
      re-check with `opencode run --help` before a real eval.
      2026-11-26 fix (PR `feat/eval-harness-fix-2026-11-26`): tokens and
      cost from `event.part`, pinned `providers.ollama`, `OLDPWD` purge,
      live-repo guard; self-tests 15 → 24 cases.
      2026-11-26 scheduled measurement (PR `feat/measure-gh-actions-2026-11-26`,
      implements `specs/measure-github-actions.md`): `.github/workflows/measure.yml`
      runs `eval/measure.mjs` weekly (Mon 06:00 UTC cron) or on dispatch and
      commits `eval/results/` back (`if: always()`, skips no-change runs);
      model precedence dispatch input > repo variable `EVAL_MODEL` > free
      `opencode/big-pickle` — no gateway, no secret needed; dry run proved it
      (`docs-tree-sync` pass 1.00, 41 s, scratch env, 2.3.0 binary). The
      workflow installs opencode via the `opencode.ai/v2/install` script
      `--version 2.3.0` — the plain `opencode.ai/install` URL is V1-only and
      rejects the harness's V2 flags.
      2026-11-26 cloud key (PR `feat/measure-ollama-cloud-key-2026-11-26`,
      implements `specs/measure-ollama-cloud.md`): the `measure.yml` Measure
      step forwards the `OLLAMA_API_KEY` secret into the job environment and
      `evalConfig` rewrites the pinned ollama provider to
      `https://ollama.com/v1` with an `apiKey: "{env:OLLAMA_API_KEY}"`
      reference — only when the env var is set, so the local-gateway config
      is byte-identical without it and the literal key never lands in the
      config file. Unit tests 24 → 26 cases; verified against the pinned
      2.3.0 binary with a local capture server that `{env:…}` expands to the
      `Authorization` header and that the harness-written config carries the
      reference, not the key. A real-token end-to-end run against
      `ollama.com/v1` is still pending — first data point is the first
      scheduled or dispatched run with the secret in place.
      2026-11-26 first dispatched cloud runs FAILED 0/5 (tokens 0, ~2 s,
      recorded by the bot): the harness sent the `:cloud` model names to
      the direct API, which only knows names without `:cloud` (verified
      against the live `https://ollama.com/v1/models` list — 25 models,
      zero `:cloud` ids). Fix (PR `fix/measure-cloud-model-names-2026-11-26`):
      `resolveModel` translates the id to its cloud name when the key is
      set (`glm-5.3-flash:cloud` → `glm-5.3-flash`, `gemma4:cloud` →
      `gemma4:31b`) and the harness uses the resolved name for the config,
      the `-m` flag, the results file and the history; local-only models
      are not pinned in cloud mode. A bare `glm-5.3-flash` (no provider)
      also fails — it never creates a session — so the model id must keep
      its `ollama/` prefix. Unit tests 26 → 29 cases (incl. the
      hermetic-history fix below); the re-run after the fix is the real
      end-to-end proof.
      2026-11-26 re-run after the name fix STILL failed 0/5 (tokens 0,
      ~2 s, sessions created, model `ollama/glm-5.3-flash` recorded) —
      so the name was not the (only) cause; the API call itself fails and
      the harness recorded no error message. Fix (PR
      `fix/measure-record-stderr-2026-11-26`): each task's `run` entry
      now carries `errorEvents` and, when non-empty, `stderr` (last 2000
      chars), so the next failure shows the actual API error. Suspects
      for the API failure: the key itself (invalid / expired / no credits
      for this model) or the request shape; a direct `curl` against
      `https://ollama.com/v1` with the key isolates auth from the harness.
      2026-11-26 lint (note restored — lost in the PR #35 merge
      resolution): the harness wrote the results JSON without a trailing
      newline, so every bot commit re-broke prettier (Mathieu hand-fixed
      two files in `39b4df4`, the next run broke it again on the new
      file). Fix (PR `fix/measure-results-newline-2026-11-26`): `runAll`
      writes the JSON with a trailing newline, the committed
      `2026-11-26-ollama-glm-5-3-flash.json` is fixed the same way, and
      the results-file test asserts the file ends with `\n`.
      2026-11-27 run STILL failed 0/5 (tokens 0, ~2 s, `errorEvents: 1`,
      no `stderr`) — opencode writes nothing to stderr on an API
      failure; the message lives in the JSONL `error` event
      (`error.data.message`), which the harness only counted. Fix (PR
      `fix/measure-record-error-2026-11-27`): `summarizeEvents` captures
      the first error message and each task's `run` entry records it as
      `error`, so the next failure names the API error (401, model not
      found, …) instead of just "exit 1, tokens 0".
      2026-11-27 run (PR #37 merged) finally surfaced the real error:
      `Unsupported package for ollama/glm-5.3-flash:` (empty package —
      the message ends with a bare colon). Root cause: `evalConfig` set
      the endpoint under the v1 `options` key, which opencode v2
      silently ignores, and set no `package` at all. Fix (PR
      `fix/measure-provider-package-2026-11-27`): the ollama block now
      carries the v2 shape from the repo's own `opencode/opencode.json`
      — `package: "aisdk:@ai-sdk/openai-compatible"` plus `settings`
      (cloud: baseURL `https://ollama.com/v1` with apiKey
      `{env:OLLAMA_API_KEY}`; local: baseURL
      `http://localhost:11434/v1`). The next run will show whether the
      key reaches the provider (a 401 would mean it doesn't) or the
      model finally answers.
      2026-11-27 15:40 UTC — it works: first successful cloud run (bot
      commit `a79debc`, repoHead `1e4107b` = PR #38 merge): 5/5 tasks
      passed, all scores 1.00, tokens 108,228 total (96,630 in /
      11,598 out), cost 0, ~133 s agent time. The measurement loop is
      now proven end-to-end — scheduled weekly runs and manual dispatch
      produce real measurements.
- [x] **P1 · Sandbox / threat model** — done 2026-11-24 (PR
      `fix/sandbox-threat-model-2026-11-24`): `docs/threat-model.md`
      (assets, adversaries, the seven-rule never-list, enforcement
      layers, known holes, v2 OS sandbox) and three per-project profiles
      in `opencode/profiles/` (`explore` read-only, `feature` default,
      `infra` with a narrow sudo allowlist), all carrying the never-list
      and guarded by `test/profiles/profiles.test.js` (10 cases). The
      global `opencode.json` gains the secret `read` /
      `external_directory` denies, the `git push *` deny, and a
      `policies` hard-deny for the shell half of the never-list
      (documented in the official V2 permissions doc and valid against
      the live config schema; verify with `opencode debug config` on
      2.3.0 before relying on it). The eval runner's generated config
      carries the never-list too. Verified against the current official
      docs: a shell pattern ending in a space plus `*` also matches the
      bare command (the PR #2 note that said otherwise was wrong), and
      the default `external_directory` policy is allow, not ask.
      opencode 2.3.0 core has no native OS sandbox — that is v2
      (`opencode-sandbox` / `universal-opencode-sandbox` plugins,
      bubblewrap / sandbox-exec). The pre-commit secret scan stays a
      separate P2 item.
- [x] **P2 · Shared classify() helper** — done 2026-11-24 (PR
      `fix/shared-classify-helper-2026-11-24`): `opencode/lib/session-classify.js`
      is the one shared helper for `director.js`, `review-enforcer.js` and
      `session-nudger.js` (classification child/top/foreign/unknown + the
      server-wide event subscription). Divergences converged: turn end is
      succeeded, interrupted OR failed (director's Stop now fires and the
      nudger now counts on failed turns — both asserted by tests), and the
      event loop is guarded twice everywhere (per-event + outer catch).
      `session-logger.js` keeps its own narrower `isChild` (parentID-only,
      prompt hook only) — a follow-up candidate, not part of this item.
- [ ] **P2 · SSSM compaction validation** — the 64k cap + compaction at
      ~49k rests on the NVIDIA paper, not on measured use (see the P3
      observation item below). Confirm with `oc-tokens` that compaction
      actually fires without thrashing before treating it as settled.
- [ ] **P2 · Secrets management** — the 2026-10-01 audit was clean, but
      nothing prevents the next secret from landing. Add a pre-commit
      secret scan and a documented place for credentials (1Password /
      sops / age), instead of relying on the audit. Evaluated in
      `specs/secrets-management.md` (issue #70): sops with an age
      backend is the adopted design; push protection + scanner choice
      is the implementation item.
- [ ] **P2 · Docs drift** — `opencode/README.md` omits `build-mini.md` and
      `ask-local.md` from its tree, and the `token-optimization` routing
      table does not mention Inkling. Fix, and add a CI check or a
      checklist step that keeps the tree/table in sync with `agents/`.
- [ ] **P2 · $ cost tracking** — `oc-tokens` measures tokens, not dollars
      (and cache-read is 0 on the openai-compatible provider path). Add a
      $ cost column to the token loop, per project.
- [ ] **P2 · Factory observability** — `session-logger` and `oc-tokens`
      exist, and #291 now records per-session usage in `costs.jsonl`
      (`factory rollup` weekly-trends per-repo spend and
      timeout-killed sessions). Tasks, failures by cause, $ per
      project, fallback activations still lack a systematic reader.
      Keep the measure → fix loop on real production data instead of
      impressions.
- [ ] **P2 · Run reproducibility** — the binaries are pinned, but cloud
      models float under the same name and prompts change without
      versioning. Record for each build what actually ran (model + digest,
      skill/prompt version) so it can be replayed and compared.
- [ ] **P2 · Multi-machine story** — Aptfile (Debian) vs Brewfile (Mac)
      diverge, and `baseURL` is `localhost:11434` while the plan was an
      Ollama server on the Mac + Framework client over Tailscale. Decide
      which machine is the source of truth and how the two converge.
- [ ] **P2 · Director fork vs upstream** — the installer script is fetched
      from the `mlhamel/director` fork, but it downloads its binary from
      `colinsurprenant/director` releases (the fork has no releases). The
      fork is also behind upstream (fork HEAD `0568702` = upstream
      v1.16.0, upstream is at v1.23.0). Decide: tag releases in the fork,
      or switch the install URL to upstream.
- [x] **P3 · Repo scope / name** — the repo is an opencode toolkit +
      package lists; it holds no shell, git or editor config despite the
      "dotfiles" name. Done: repo renamed to `factory` (2026-11-28),
      README scope updated, repo-wide identity sweep of docs, scripts and
      tests (historical records left untouched).

## Agent cloud/async — OpenHands

From the AI software factory landscape tour (2026-11-25): the direct gain
for this setup is not replacing opencode or Director, but adding what
they do not do — a cloud/async agent that works a task and opens a PR
while nobody is at the machine. OpenHands Agent Canvas is the chosen
trial: MIT, self-hosted, Docker sandbox, LiteLLM so the Ollama gateway
stays in the loop. The two other recommended additions from the tour —
Langfuse (self-hosted observability) and Spec Kit (spec → plan → tasks)
— are not part of this section. Drop decided (2026-12-27, #1169): the
removal is commissioned as #1205 (sub-issue of the tracker #1168).

- [x] **Essai local** — Agent Canvas 1.43.0 in a Docker sandbox on the
      Framework, model `openai/glm-5.3-flash:cloud` via the Ollama gateway
      (`http://host.docker.internal:11434/v1`, never `127.0.0.1` from
      inside the container), smoke test in a scratch project plus a check
      that the sandbox boundary holds, then the first real task: add the
      `.opencode/` line to the repo `.gitignore`. Start-up checklist in
      Obsidian (OpenHands Agent Canvas — Checklist de démarrage).
      Outcome: Canvas 1.43.0 runs in Docker, GLM-5.3-flash:cloud via the
      Ollama gateway, smoke test and first real task (.gitignore)
      succeeded.
- [x] **Comparaison eval** — run one reference task (`eval/tasks/`, e.g.
      `docs-tree-sync`) through OpenHands and compare with opencode using
      the deterministic checks as judge. This is the measurement that
      decides whether OpenHands joins the factory or stays an experiment.
      Outcome: docs-tree-sync eval, 3/3 for both opencode (18.8 s) and
      OpenHands, tie, task too simple to discriminate.
- [x] **Setup automatique** — `openhands/openhands.sh` (one command: ACL,
      container config, container, opencode binary, health check) so the
      local trial is reproducible without manual steps; the ACP preset
      (Custom, `opencode acp`, `ollama/glm-5.3-flash:cloud`) is still a
      one-time UI setting. First live run failed: the config file
      bind-mount made `.config` non-writable and agent-canvas refused to
      start — fixed by copying the config in (`docker cp` + `chown`) on
      every `up`. Outcome: re-run on the Framework succeeded — `up` brings
      up the container, copies the config in, and the ACP agent runs on
      GLM 5.3 Flash via Ollama (confirmed in a conversation, 2026-11-26).
      PRs #20, #21, #22 merged.
- [x] **Option ACP** — drive opencode itself as the agent inside Canvas
      (already configured, with cloud fallback and permissions). Test in
      a conversation first: automations + ACP + Ollama are known to fall
      back to direct litellm instead of routing through ACP. Outcome:
      confirmed in a conversation 2026-11-26 — the ACP agent runs on
      `ollama/glm-5.3-flash:cloud` via the Ollama gateway, config loaded,
      provider installed. The automations fallback caveat still stands
      for automations (untested).
- [x] **GitHub App — push + PR** — let the Canvas agent push branches and
      open PRs multi-repo: GitHub App installed on selected repos only
      (minimum permissions: `contents: write` + `pull_requests: write`),
      private key as a host file mode 600 (`~/.config/openhands/`, never
      in the repo, image or logs) mounted read-only;
      `openhands/bin/gh-app-token` mints 1-h installation tokens on
      demand (RS256 JWT from the key, minted per use, nothing persisted)
      and is wired by `openhands.sh` as the container's git credential
      helper (`gh-app-token gh <args>` for `gh pr create`); key absent →
      `up` warns and continues, mode != 600 or missing App ID → `up`
      fails with the fix in the message. Outcome: shellcheck clean,
      helper regression 26/26 + harness cases 4/4 (`openhands-gh-app`),
      full harness 46/0/3 (2026-11-28).
- [x] **Migration opencode 2.x + pins centralisés** — root `versions.env`
      is now the single home for all pins (`OPENCODE_VERSION`,
      `DIRECTOR_VERSION`, `AGENT_CANVAS_VERSION`), sourced by `setup.sh`,
      `opencode/setup-director.sh` and `openhands/openhands.sh` (grepped
      by `measure.yml`; explicit env overrides still win). The container
      config is the v2 schema (`providers` / `package` / `settings`) and
      the binary is the pinned 2.x via the V2 installer — a leftover 1.x
      in the container is replaced on `up`, one that survives is a hard
      fail; the image tag follows `AGENT_CANVAS_VERSION`. Dependabot
      deliberately does NOT cover these shell pins (it cannot edit
      version strings in arbitrary files) — it keeps only the SHA-pinned
      GitHub Actions fresh; docker ecosystem not applicable (no
      Dockerfile). The pins are checked weekly against upstream by the
      new `.github/workflows/versions.yml` (npm latest for opencode and
      agent-canvas, newest release tag for Director; a behind pin writes
      a summary and fails the job). Renovate `regexManagers` could update
      `versions.env` itself — noted as the alternative, not built.
      Director checked against the pinned opencode 2.x: `director doctor`,
      `director install --opencode`, and a boot-level config + plugin
      load (`opencode debug config` / `opencode debug agents`) exit 0. Live `openhands.sh down && up` on the Framework
      remains the human end-to-end check. (PR
      `feat/opencode-2x-migration-2026-11-28`, 2026-11-28.)
- [ ] **PC dédié** — if the trial concludes, move the same Docker setup
      to the always-on PC as a systemd service with an API key, reached
      from the Framework over Tailscale.
- [x] **Décision** — dropped (2026-12-27): the async-agent slot went to
      the opencode-based queue drainer (2026-11-30), the control-plane
      comparison chose opencode's self-shipped web UI over Canvas, and
      the helper `gh-app-token`'s modes already live in the factory
      binary (`internal/ghapp`). Removal commissioned as the agent-ready
      issue #1205 — re-home `gh-app-token` to `opencode/bin/` before
      `git rm openhands/` — sub-issue of the tracker #1168.

## Opencode web UI (Tailscale)

From the control-plane comparison (2026-11-30,
`factory-control-plane/COMPARISON.md` — kept outside the repo): the
factory's control plane is the web UI opencode ships itself, not Canvas.
Canvas stays parked for sandboxes / PR automations; the web UI drives
the harness from the laptop over Tailscale.

- [ ] **P1 · Web UI on the dedicated PC** — repo side landed (PR
      `feat/web-ui-2026-11-30`): `opencode/web.sh` (`run` / `install` /
      `status` / `uninstall`), the `opencode-web.service` user unit,
      `make web*` targets, the `opencode web` row in `make status`, and
      `docs/web-ui.md`. Machine side still to do: run `make web-install`
      on the PC, open the UI from the laptop and confirm a session with a
      `todowrite` shows its todos (unconfirmed in the web UI — the TUI
      does); then move the eval harness + its cron onto the PC, and stop
      Canvas if the todos check passes.

## opencode GitHub App (direct)

- [ ] **P1 · GitHub App for opencode, direct** — repo side landed (PR
      `feat/opencode-gh-app-2026-11-30`): `opencode/gh-app.sh` (`install` /
      `status` / `uninstall`), host fallbacks in `openhands/bin/gh-app-token`,
      the proactive PR suggestion in `opencode/AGENTS.md`, the `github app`
      row in `make status`, and `docs/github-app-opencode.md`. Machine side
      still to do: pair the App credentials on the PC (`factory setup` —
      it walks App creation through the manifest flow; no checkout, no
      creating the App in the GitHub UI by hand unless headless), verify
      `factory ghapp token --repo <owner>/<repo>` mints a token, then let
      an agent session push a branch and open a PR itself.

## Agent task queue

- [x] **P1 · Labels as code** — done 2026-11-30 (PR
      `feat/labels-as-code-2026-11-30`): the queue's four labels live
      in `.github/labels.yml`, synced by `.github/workflows/labels.yml`
      (crazy-max/ghaction-github-labeler v6, `skip-delete: true`,
      dry-run on pull requests). The workflow applies the sync when
      the PR merges.
- [ ] **P1 · Run the first queue task end-to-end** — stage 1 landed
      (PR `feat/agent-queue-2026-11-30`): the issue template
      `.github/ISSUE_TEMPLATE/agent-task.md`, the protocol
      `docs/agent-queue.md`, and the pointer in the `factory` skill.
      Next: triage one real task to `agent-ready`, take it in a
      session, ship the PR, merge. That run validates the template and
      the protocol — until then they are unproven.
- [x] **P2 · Stage 2: the drainer** — done 2026-11-30 (PR
      `feat/queue-drainer-2026-11-30`): `opencode/queue-drain.sh` +
      systemd service + timer (a pass every 15 min on the PC), the
      `make queue-drain*` targets, `make sync` + `make status`
      coverage, 24 shell cases. Machine side still to do: run
      `make queue-drain-install` on the PC (after the GitHub App
      credentials are paired — `factory setup`, no checkout needed),
      then watch the first automatic pass drain a real `agent-ready` issue.

## Setup / portability

- [x] **P1 · Unified bootstrap script** — `setup.sh` at the repo root chains
      opencode binary install (official curl script) → symlink deploy
      (`opencode/install.sh`) → Director (`opencode/setup-director.sh`) →
      apt packages (`apt/install.sh`), with per-step SKIP\_\* env overrides.
- [x] **P1 · Secrets audit** — done 2026-10-01: swept all 21 commits in both
      histories for key/token/password patterns (content, deleted files,
      filenames). Clean — no secrets rode along.
- [x] **P2 · Install opencode itself** — covered by `setup.sh` (P1 bootstrap,
      step 1): detects an existing binary, otherwise installs via the
      official curl script; SKIP_OPENCODE=1 opt-out.
- [x] **P2 · Aptfile `--check` in CI** — `.github/workflows/lint.yml` runs
      `prek run --all-files` on push/PR via `j178/prek-action`. The Aptfile
      drift check is deliberately local-only (it diffs against the machine's
      package set — always-fail on a runner); documented in the workflow
      and apt/README.md.
- [x] **P3 · Test `install.sh` idempotency** — done 2026-11-10: 3 consecutive
      runs on a scratch HOME all exit 0 with an identical `readlink` target
      (repeat runs take the remove-symlink branch, no backup spam); backup
      branch probed separately — an existing real dir is renamed to
      `.config/opencode.backup.<timestamp>` with contents intact before
      relinking.

## apt section

- [x] **P2 · Third-party sources bootstrap** — `apt/sources.sh` configures
      the 7 vendor repos in the Aptfile (docker, chrome, brave, code,
      spotify, gh, gcloud); deb822 format, idempotent guards, --dry-run,
      keyrings fetched at runtime.
- [x] **P2 · Aptfile review pass** — generate.sh now also filters dpkg
      essential packages and runtime lib\* deps (keeps lib\*-dev);
      exclude.txt curated with firmware/bootloader/task-\*/GPU entries;
      242 → 114 packages.
- [ ] **P3 · Flatpak/\_snap inventory** — several desktop apps ship via
      flatpak/snap, not apt; decide whether to version those too
      (`flatpak list --app`, `snap list`) or leave them manual.

## opencode toolkit

- [x] **P2 · Session-handoff vault path** — `/session-handoff` and the
      session-logger plugin now resolve the vault from `OBSIDIAN_VAULT`
      (default `~/Dropbox/obsidian/general`) instead of a hardcoded
      absolute path; documented in the command, AGENTS.md, and README.
- [x] **P2 · Skill for dotfiles itself** — `skills/dotfiles/SKILL.md`:
      repo map, change flow (prek → commit → changelog → TODO checkoff),
      Aptfile/Brewfile regeneration, hook-rev bumps, CI notes, conventions.
- [x] **P3 · Reviewer verdict enforcement** — `plugins/review-enforcer.js`:
      tracks sessions with substantive edits, nudges on the next user
      message, and injects a review-gate prompt at end of turn (verdict or
      explicit waiver required before claiming done). Injection, not
      blocking — degrades to a reminder; REVIEW_ENFORCER=0 opt-out.
- [x] **P2 · Token-optimization skill** — `skills/token-optimization/SKILL.md`:
      generalized from the Rust game-engine session findings; corrected the
      ingestion mechanism (ripgrep `.gitignore`/`.ignore` — opencode has no
      `.opencodeignore`), schema-not-dataset payloads, session discipline,
      model routing (`small_model: glm-5.2:cloud`, per-agent models),
      `tool_output` caps (400 lines / 20 KB); oc-tokens stays the measure arm.
- [ ] **P3 · More cross-model agents** — the `review` pattern (different model
      family for independent opinion) could extend to a `security` auditor
      agent or an `architecture` second-opinion agent.
- [ ] **P2 · Token-efficiency cadence** — run `opencode/bin/oc-tokens` weekly
      and after any agent/model change; findings feed back as steps caps,
      prompt budgets, or model swaps. First report: two gemma4 review spirals
      (877/839 msgs, 145M cache-read combined) already fixed via steps cap +
      Kimi swap; next suspect is long-lived build sessions (400+ msgs).
- [x] **P2 · Session-length nudge plugin** — done: `plugins/session-nudger.js`
      injects a one-shot `/session-handoff` + fresh-session nudge at end of
      turn each time a session crosses a new multiple of the spiral bar
      (50 msgs, `SESSION_NUDGER_THRESHOLD`; `SESSION_NUDGER=0` opt-out);
      subagents excluded, band state in-memory, reply capped at two
      sentences. Anchored in the report: top 4 sessions carried ~143M of
      160M input (89%) at 507/1059/252/231 msgs vs the ~8 healthy target.
- [x] **P2 · oc-tokens cache-hit ratio** — done 2026-11-11: top-burners
      table gains a `cr/in` ratio column and a "Zero-cache burn" section
      auto-flags cache-read = 0 sessions with input >= 100k. Identified:
      a 8/31–9/3 window of glm-5.3:cloud/flash sessions (9 sessions,
      94.6M input, ~45% of lifetime input burn) where the openai-compatible
      provider path recorded cache as 0; later sessions on the same models
      record 5–16x. Zeros stay framed "unknown, not no-cache" per the
      provider caveat.
- [ ] **P3 · SSSM compaction observation** — with the 65536 window cap and the
      49152 trigger live, run `opencode/bin/oc-tokens` after a few days of
      real use: confirm auto-compaction actually fires (~49k; none did under
      the old posture) without thrashing on the wider window, and feed the
      numbers into the cadence loop above. Canvas conversations joined the
      population on 2026-11-29: the deployed Canvas config now carries the
      same `compaction` keys, so observations should cover ACP sessions too.

## Housekeeping

- [x] **P3 · Brewfile refresh** — done as part of the macOS parity work:
      the Brewfile gains the bootstrap dependencies (`python`, `jq`,
      `ollama`), the `docker` cask is renamed `docker-desktop`, and the
      2022 `Brewfile.lock.json` is deleted (`brew bundle` regenerates it
      on first run). Still open: re-run `rake homebrew:update` on the Mac
      to sync the remaining entries with reality.
- [ ] **P3 · Gemfile relevance** — now that prek replaced the rake-driven dev
      flow for linting, decide whether the Rakefile/Gemfile still earn
      their keep or should be folded into a plain script.
