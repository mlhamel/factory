# Changelog

All notable changes to this repo. Entries are folded in from fragments, not
edited by hand: each change adds `changelog.d/YYYY-MM-DD-<hash>.md` holding the
entry block exactly as it appears below, and `make changelog`
(`factory changelog aggregate`) folds those fragments in and deletes them.
Sections are `## YYYY-MM-DD` (local commit date), newest first; entries
reference the committing hash, newest commit first within a section.

## 2026-12-31

- `516b8feb` — the pending-review phrasing on a shipped-but-unreviewed pull
  request is one shared source: the delivered evidence and the run's done-line
  tail both quote the "review and CI checks are still pending" constant so the
  two can never drift apart; two new end-to-end edges pin the delivered rung's
  outranking — a deliberately parked trail under a shipped PR still records done
  citing review and CI (the park evidence never surfaces, the issue never
  blocks), and the exact breaker trip signature with the PR open records done
  leaving the breaker record untouched; every no-PR path stays byte-identical
  (#1280).

- `5b3b8d25` — the drainer records a pass that ends rc != 0 (timeout included)
  with the issue's "Closes #N" PR already open as delivered: the done line cites
  the PR and what remains (review and CI pending), the exit comment carries the
  salvage notes without a failure verdict, and the issue keeps consistent labels
  instead of the contradictory agent-done+needs-human pair; an autopsy
  `delivered` class outranks park/stall/work-trail rungs, while every no-PR pass
  (done, failed, unproductive, breaker trip) keeps the byte-identical prior
  behavior (#1276).

- `9cd0e4b6` — queue drainer head-mapped sub-issue refs: the label flip grammar
  accepts compliant `(#N)` / `(#N, #M)` references at a checkbox line start (the
  trailing #633 shape keeps priority; a comma-no-space group stays degraded),
  the reconcile and zombie flip gates fold a wrapped criterion into one line
  before mapping, the parked parent comment quotes every blocked criterion whole
  inside a code fence longer than any backtick run its text carries, and the
  hidden park sentinel shrinks to a 16-hex sha256 key — short, reproducible,
  idempotent across passes (#1275).

- `b4d3d863` — headless deaths on the provider's "Cancelled a request for input
  this run cannot answer" event stop mis-classifying as provider-stall: the
  autopsy gather folds the transcript's error event in through
  `sessionLogError`, a case-insensitive `tool-unavailable` rung above the
  work-trail ladders takes it (evidence names the tool when the error carries
  one), the class rides the infrastructure ladder (`infra fix`, then human
  override — the remedy is deployment/config, not task shaping), and
  contract-backtest's branch-only salvage is refused for it beside
  `provider-stall` and `missing-checkpoint` (#1273).

- `e70d88f0` — deny the `websearch.use` tool call in the shared
  `opencode/opencode.json` (resource kept at `*`): headless drain sessions died
  when the model called web search — the permission-gated call cancelled the
  input request — and a denied call now fails fast with a readable permission
  error the model can read and adapt to instead of dropping the session
  (second-velocity#166, #1201, #1215) (#1272).

- `ede51c70` — `factory egress` preflight: concurrent 4s probes split control
  hosts (api.github.com, github.com) from artifact hosts
  (raw/objects/release-assets.githubusercontent.com), rendering a
  full/restricted/offline verdict the session branches on up front — the claim
  context posts it as a `- egress:` line, `--json` keeps stdout pure with the
  verdict riding the exit code (0/1/2), and opencode/AGENTS.md gains the
  documented-skip convention for restricted verdicts (#1227).

- `9684c780` — render wait-only rate-limit setup items as waiting: a
  rate-limited App quota parks under its own dim `queue: waiting on the clock:`
  bucket, each row keeping the absolute reset stamp and gaining a relative
  delta, outside remaining manual actions (a wait-only hold exits 0, a mixed one
  still exits 2, and a dim hint line explains the drainer self-recovery)
  (#1259).

## 2026-12-30

- `2f39b840` — remove the retired agent-canvas tree and sweep its live
  references: the canvas shim script, its session Dockerfile, README,
  acp-compact helper and ownership-migrate script drop, and the shim comments,
  sync/banner wording, GitHub-App docs, Go setup messages and shell fixtures
  re-point to the surviving wiring; the eval `--agent` enum keeps its frozen
  historical label (#1234).

## 2026-12-29

- `a4a4fff5` — the first weekly tokens report
  (`opencode/reports/2026-12-29-tokens.md`) now passes the prek markdown hooks:
  prettier 3.10.2 pads the findings table's column separators, and
  markdownlint-cli2's MD018 no longer fires on the line-start `#` (`#1201's`
  rewrapped to `issue #1201's`) — found by a CI-fix pass that reproduced both
  hooks locally with the npm-pinned versions (#1201).

- `f23fae10` — deps: retire the @openhands/agent-canvas pin — the canvas
  custom-manager block leaves renovate.json with AGENT_CANVAS_VERSION, its
  versions.yml check and the status board row, sync's drift probe and fix_canvas
  arms, the SKIP_CANVAS var and its shell assertions; the affected cases
  recalibrate their row tallies and canvas-only bodies drop (#1233).

- `793abe38` — the factory skill's PR checklist step 4 now documents the
  changelog fragment flow (#1203): never hand-edit `CHANGELOG.md` — the
  changelog GHA folds the `changelog.d/` fragments into it on every push to
  `master`, so parallel PRs cannot conflict on the changelog — plus the fragment
  naming (`changelog.d/YYYY-MM-DD-<short-hash>.md` from the change commit's
  local date and short hash), the entry-block format (a leading dash, the
  backticked hash, an em dash, wrapped at 80 columns, no `##` heading); commit
  the change first, then add the fragment as the second commit on the same
  branch, minted in the rebase-then-hash-then-fragment order; prettier and
  markdownlint lint the fragments through the pre-commit hooks; stale-fragment
  repair lives in `opencode/AGENTS.md` ("Changelog fragments").

- `34d0385c` — re-home `gh-app-token` under `opencode/bin` (#1231): a
  byte-identical `git mv` keeps the blob and the executable bit, and all live
  referrers follow in the same change — the base-image COPY, `session-run.sh`'s
  salvage mint, the `status.sh`/`opencode/gh-app.sh` helper classifiers, the e2e
  scaffolding, case fixtures, Go constants/comments and the queue docs. Legacy
  symlink-era installs stay recognized through the `ROOT`-anchored
  `<layout>/bin/gh-app-token` glob instead of the retired literal, which the
  issue's zero-live-references acceptance grep keeps out of the tree.

- `d9de864f` — drive the brew bundle flow from make targets and retire the rake
  plumbing (#1170): `make brew-bundle-install` runs
  `brew bundle --file=homebrew/Brewfile` and `make brew-bundle-update` runs
  `brew bundle dump --file=homebrew/Brewfile --force` (both under
  `##@ Machine bootstrap`; the update recipe is byte-equivalent to the old Rake
  task, the install recipe drops the obsolete `bundle install &&` prefix, which
  only ever installed rake/bundler), and Rakefile/Gemfile/Gemfile.lock are
  deleted. `homebrew/README.md` and the factory SKILL.md now spell the make
  flow, and `opencode/renames.list` gains the retirement stanza so any
  rake/bundler comeback fails as rename-residue at lint time.

- `f4c7d218` — The drain paces itself around the GitHub App installation 403
  window (#1218): the repos share one installation, and while the quota was red
  the one-minute pass kept dispatching, minting and failing to the wall — the
  shared bucket paying for guaranteed refusals. The mint now records the reset
  the helper's die names ("quota resets at <time>") into a limiter state file
  beside the breaker file and holds itself until it (fail-open reads, tmp+rename
  writes, a die without a parseable reset records no hold); a red window holds
  the pass before the sweeps run (no checkout sync, no rebase, no claim, no
  renders) and holds the targeted pickup like the infra breaker, so a red window
  costs local file reads; the pass log names the window. Two drain repos sharing
  one installation each spend one 403 mint per window until their own record
  forms.

- `867d4016` — automation PRs trigger the required `lint` check now (#1216):
  workflow events started with `GITHUB_TOKEN` never trigger other workflows
  (recursive-PR protection), so the `measure.yml` results fold and the
  `changelog.yml` changelog fold opened PRs against which `lint` never ran. Both
  PR-opening steps now mint a per-run GitHub App installation token (SHA-pinned
  `actions/create-github-app-token` v3.5.0, fed by the existing
  `FACTORY_GITHUB_APP_ID`/`FACTORY_GITHUB_APP_KEY` secrets) and authenticate the
  fold push and the `gh pr` calls with it — the App's PRs start `lint` like any
  human's. `docs/policy.md` records the paired required-checks rule — the
  ruleset's `required_status_checks` list may only ever name jobs from
  path-unfiltered `pull_request` workflows — and refreshes the stale 2026-12-07
  ruleset record. The workflow-file half ships through the
  `opencode/bin/oh-patch` human handoff: the App holds no `workflow` permission.

- `8ba96dc0` — `factory list` dies loudly when the issue-list gh call fails
  (#1217): a failed gh-app-token mint (installation rate limit HTTP 403) or a
  failed call used to render a valid-looking empty board — every section "(0)
  none" — because `GhQuery` swallowed the spawn error and `issuesWithLabels`
  turned the empty payload into nil rows; the read path now carries the error
  (`GhQueryErr`) and dies with `list: issue list failed: <upstream reason>`
  through the usual die rendering (exit 1). `factory list --watch` follows the
  pre-existing watch contract and exits 1 on the first failed tick where before
  it kept re-rendering empty sections; every other gh reader keeps its
  deliberate degrade policy.

- `b55426f1` — oc-tokens SSSM compaction audit report (#1179):
  `opencode/reports/2026-12-29.md` measures five auto-compaction events on one
  live queue-drainer session under the SSSM 65536/49152 posture: every observed
  refire came only after 3–15 turns and ≈22k–34k of real regrowth (no per-turn
  refire, spacing 2.0–3.7 min), while the fifth event completed at cap scale —
  call ctx 65,586, 50 over the 65,536 cap. The report embeds its verbatim audit
  script and the read-only commands to re-derive every number from the session
  DB.

## 2026-12-28

- `b9f0a13d` — record the single-server ollama gateway decision (#1199): the Mac
  serves (`brew "ollama"` in the Brewfile, `brew services start ollama` in
  `setup-ollama.sh`), Linux workstations are clients by design (no `ollama`
  entry in the Aptfile), and `opencode.json` keeps the literal
  `http://localhost:11434/v1` — an `{env:VAR}` interpolation with the var unset
  collapses to an empty `baseURL` and hard-fails provider init, so the
  per-machine override rides `OPENCODE_CONFIG_CONTENT` (deep-merged over the
  file config, content wins, verified on v2.6.7) instead of editing a
  git-tracked file that `~/.config/opencode` symlinks to. Docker queue sessions
  keep their own-derived `host.docker.internal` derivation. The stale "brew
  ollama rides along on the next Brewfile refresh" note is corrected; the
  decision lives in `opencode/README.md#ollama-gateway-topology` with a summary
  in `docs/bootstrap.md`.

- `fe536508` — fix(setup-director): one install source for Director — the
  installer and binary both fetch from upstream colinsurprenant/director
  (`DIRECTOR_REPO`), the split-source caveat in the script header becomes the
  single-source statement, `versions.env` records the declared source and pin
  state beside `DIRECTOR_VERSION`, the shell stub pins the upstream installer
  URL (21 director shell cases pass), and README prose matches (#1200).

- `d3b83580` — queue: raise the drain-pass cadence from 1 to 5 minutes in both
  installed factory.toml configs (`timer_interval = 5`, verified live by
  re-running `factory install` on both units, `OnCalendar=*:0/5`) — the two
  drainers share the GitHub App installation's 5000 req/h bucket, which measured
  218 passes and 66 rate-limit-exceeded mints in a ~2h window at the 1-minute
  cadence (#1218).

- `72a3daa7` — `factory stats` gains a configurable pricing table (#1176):
  `pricing.json` in the queue state dir (`QUEUE_PRICING_FILE` override, `~/`
  expansion) carries USD per-Mtok rates per model with an optional `fallback`;
  the cost lens renders
  `cost · $ total · $/session · $/issue · success (prs / sessions, clean-PR proxy)`
  plus per-model spend rows, the JSON docs gain a `cost` object omitted when
  nothing priced, and the `--issue` view gains a scoped `cost` line — output
  stays byte-identical when no rates are configured; rates documented in
  docs/queue-drainer.md.

- `2236cc10` — add lint-docs-sync, the agent-docs consistency lint: the lint
  keeps the README architecture tree and the SKILL.md routing table in sync with
  `opencode/agents/*.md` in both directions (exit 0 clean, 1 drift, 2 structural
  break) and is wired into `make lint`; its first run fixed the live drift, the
  README `plan.md` tree row and two unrouted SKILL.md model pins

- `2ac3a3f7` — `factory stats` renders two read-only cause breakdowns: counts by
  `reason` over the window's kept costs.jsonl records (normalized heads —
  separator cut, digits squashed to `N`, 96-rune cap) and the drain-autopsy
  class breakdown from each source's sibling `unproductive-state.json` passes
  (#1033). Text sections sit between the group table and the charts; the groups
  `--json` document gains count-descending `reasons` / `classes` arrays (`[]`,
  never null). No writes, no pricing, `--issue` view unchanged.

## 2026-12-27

- `6e98ad33` — docs: retire TODOs.md — the backlog ledger is swept into issues
  and the file drops: roadmapped items pointed at their issues, live P2s filed
  fresh (#1198–#1201 needs-triage, #1202 needs-human for the machine-side PC
  cluster), stale and dropped items carried by the PR's mapping table; live
  pointers updated (SKILL.md, test/README.md, renames.list) (#1171).

- `a604e40b` — allowlist the `internal/queue/setup_githubapp_test.go` fixture in
  `.gitleaks.toml`: the CI lint's shallow checkout makes gitleaks treat the head
  tree as one root commit and the `private-key` rule fires on the synthetic
  abc-body PEM there (a full-history run never sees it); the spec documents both
  scan modes.

- `ef655a86` — shellcheck-clean the lint-secrets case: the CI red on the branch
  tip is the prek shellcheck hook failing
  test/shell/cases/52-opencode-bin-lint-secrets-gitleaks-issue-1166.sh with
  three pre-existing findings (SC2148 no shell directive, SC2153 the framework
  ROOT read beside a local root, SC2034 CASE_FAILED set for the runner), so the
  case takes the case-49 head directives (bash plus SC2329/SC2034/SC1091) and
  one inline SC2153 on the pinned-asset read, and make lint exits 0 with the
  seven secrets-lint cases passing.

- `bc8cb3dd` — scope the new gitleaks lint to real credentials via a root
  `.gitleaks.toml`: the four history findings it reported were test fixtures
  (the demo installation token in the manifest-flow shell case and the demo API
  server, and a STUB PEM in install_test.go), so `[allowlist] paths` entries
  allowlist just those three files with a reason each — under `--redact` value
  regexes would be inert, and a secret-shaped string anywhere outside the
  allowlist still fails the lint. The allowlist protocol is documented in
  specs/secrets-management.md, the place the lint failure message points at.

- `fd02fc63` — bump `DIRECTOR_VERSION` in versions.env from v1.26.0 to v1.27.0:
  the drift-check job gates every PR against the upstream releases and was red
  since director published v1.27.0; Dependabot does not cover versions.env, so
  the pin moves by hand, and the `${DIRECTOR_VERSION:-...}` export line keeps
  the exact shape the drift-check sed parses.

- `f53a907d` — add a gitleaks gate to the lint suite: the pre-commit config
  gains a gitleaks hook pinned to v8.30.1 with `stages: [manual]` (the default
  prek run never builds the Go hook binary; the lint workflow's dedicated
  gitleaks job is the real gate) and the workflow job drives the new
  `opencode/bin/lint-secrets` wrapper — GITLEAKS_BIN, a PATH gitleaks, or a
  sha256-verified pinned release download cached under
  `${GITLEAKS_CACHE_DIR}/factory/gitleaks`; clean or egress-skipped exits 0,
  findings exit 1, usage/setup faults exit 2, and a failed download degrades to
  warn-and-skip (the #689 shape).

- `200a2f8b` — CI: bump the changelog fold reflow pin from prettier 3.1.0 to
  3.10.2 to match the prek prettier hook, so master folds stop reflowing
  CHANGELOG.md into shapes the prettier check then fails on.

- `f8ceb701` — e2e: the fac-rerun leg's label pin follows the setup catalog to 8
  (`team-integrate` landed in #1135 and left it at `all 7`, red on every master
  push since), and a new guard test pins run.sh to `len(setupLabels)` so the
  next catalog entry breaks unit tests, not CI.

## 2026-12-26

- `f05073aa` — make the gh-app fake-curl stubs in the gh-app shell cases
  flag-aware: the repo reach-check the mint performs since 248e46a9 curls with
  `-D` (headers to file), `-o` (body to file) and `-w` (status on stdout), and
  the old stubs answered every call by printing the JSON body on stdout, so the
  reach check saw no status and no written body and rejected the repo before the
  token ever printed. The stubs now write the header and body files (with a stub
  `HTTP/2 200` row for `-D`) and answer `-w` with a bare `200` on stdout; plain
  mint calls keep printing the JSON body.

- `248e46a9` — the App mint distinguishes a rate-limit 403 from a not-installed
  repo: the reach check (Go twin, shell helper and demo copy) classifies the
  exhausted-quota body first and dies "installation rate limit exceeded
  (HTTP 403) … quota resets at <local time>", never "token cannot reach", and
  all three `factory setup` folds report the rate-limited row with its wait-out
  action instead of the installation URL.

- `5ce8da12` — append the tooling boundary section to AGENTS.md, so
  `factory setup --check` on fresh checkouts reports `agents` present instead of
  `action required`; the text is byte-identical to the seeder's
  `toolingBoundaryBody`.

- `142b98d` — swap the cross-family review/diagrams pin from the retiring
  `ollama/kimi-k2.7-code:cloud` (retirement 2027-01-07) in favor of
  `ollama/deepseek-v4.1-flash:1214-cloud` (direct-API name
  `deepseek-v4.1-flash:1214`); build agent unchanged at
  `ollama/glm-5.3-flash:cloud`.

- `6e816a8` — align the changelog fold's reflow with the prek hook: the workflow
  reflow step and the documented prose-gate commands move from `prettier@3.1.0`
  to `prettier@3.10.2`, the hook pin since #603. The 3.1.0 reflow wrapped the
  folded `CHANGELOG.md` differently from the hook's own reflow, so the hook
  re-modified the file and prek failed every fold run since 2026-12-23, leaving
  53 fragments unfolded.

## 2026-12-25

- `99f696f` — the team integrator (#1135): a parked tracker whose open slice
  sub-issues all carry `agent-done` arms for integration in one relabel
  (`tracker` off, `agent-ready` + the new `team-integrate` on, seeded in
  `labels.yml`/`setupLabels`), and the integrate lane routes the next claim into
  the integrator session instead of a work pass — landed worker branches
  assembled in the parked plan's `integration_order`, trivial conflicts only,
  the documented test subset green before the PR, exactly one PR closing the
  parent, provenance for every contributor with `(unrecorded)` flags, one
  summary comment on the parent; the session never merges (human review stays
  the close). Open slices keep the plain skip; a refused relabel arms nothing
  and the next pass retries.

- `2f787f9` — team-mode opt-in switches from a body marker to a `team-mode`
  GitHub label (#1144, #1132): the drain claim read joins the issue labels and
  routing becomes a pure label query — labeled issues take the read-only
  team-plan scout pass, unlabeled issues drain the ordinary single-agent path
  unchanged, and every teamScoutEpisode verdict strips the label in its
  transactional relabel, so the label means "opted in, not yet judged" and a
  re-scout is a human re-adding it. Also pins `stampZone = time.UTC` in
  `TestCleanApplyReapLeavesRecordedLog`, TZ-fragile since #992 on any box west
  of UTC.

- `be99ad8` — team-mode display in `factory status` / `factory list` (#1134): a
  tracker parent with an eligible team-verdict fence plus a parseable teamplan
  fence renders its roles, who acts next and the per-slice states instead of a
  plain tracker work row, with the team data riding inline in the snapshot query
  and the children scan and every detection miss degrading to the plain render;
  docs/team-mode.md carries the display contract and the when-not-to-use
  boundary.

## 2026-12-24

- `e067bf5` — the toolchain probe's pkg-config unit set widens from the single
  alsa precedent to the bevy C-dep units (#1118, follow-up to
  second-velocity#217): the probe call is
  `pkg-config --exists alsa wayland-client xkbcommon libudev x11 xcursor xrandr`
  `xinerama xi && echo pkg-ok`, one zero-cost call over the units a bevy
  default-feature build links through its -sys crates, and the set is derived
  per repo from the targeted subset's bevy features — the units those features'
  -sys crates pass — never hardcoded to one repo's set. A miss still stops the
  session at preflight with ONE comment (exact probe, missing unit or binary,
  the predicted failure shape), but its remediation hint is now repo-aware
  (#1098): it names the Debian -dev package that provides the missing unit
  (alsa→libasound2-dev, wayland-client→libwayland-dev,
  xkbcommon→libxkbcommon-dev, libudev→libudev-dev, x11→libx11-dev,
  xcursor→libxcursor-dev, xrandr→libxrandr-dev, xinerama→libxinerama-dev,
  xi→libxi-dev) and the executable fix — the package joins the per-repo image
  bake's install list and the rebuilt image re-pulls at the next slot refresh.
  The "One pass, step by step" flow in docs/queue-drainer.md gains the probe
  step it was missing, and factory's docker/projects/second-velocity.Dockerfile
  bakes + probes the x11 stack (#219 landed the same list in second-velocity) so
  the doc row and the image agree with the drain prompt's probe unit set. Pinned
  by TestBuildPromptToolchainProbe and the regenerated prompt.golden.

- `1a38c8c` — render the breaker hold on every drainer surface and coalesce the
  outage alert (issue #1088) — with a record open, `factory status` and
  `factory list` each carry exactly one `queue: infra breaker OPEN — <reason>`
  line completed with the open age, the last probe and the next-probe gap (the
  `factory logs` tailing header folds the compact form ahead of the session's
  live-progress segment, so an unestimated session still carries the hold
  alone), and the claim comment rides a hold flip through its `Live progress:`
  section — one edit per flip, `last_hold` remembered, a close heals the section
  back out; every field fails open per segment (no age guess on a lost `since`,
  `recorded infra failure` on a lost reason). The first tripper of an episode
  posts one coalesced alert on its own thread under a constant first line, so
  the thread-read dedup keeps a multi-pass outage at one comment; co-victims
  caught inside the tripping pass requeue under the existing hold with no tally
  and no comment of their own.

## 2026-12-23

- `ef8ab01` — queue: diagnose pre-docker rc-3 launch deaths (issue #1074) —
  three fixes around the exit-3 launch deaths that survived the #1090
  fence-prune: the launcher's stdout/stderr tee onto a `logFile+".diag.sh"`
  sidecar (via `io.MultiWriter` with the caller's stream, alone when the
  parallel pass hands in a nil one) so a pre-`docker run` death no longer leaves
  a zero-byte pass log, and the diag bundle folds the sidecar's tail in as a
  "launcher output" section; `autopsyClassify` gains a `LogEmpty` input and
  routes "exit 3" with an empty log to `infrastructure` (after the `RunErr`
  rung, before the provider-stall rung) so a runner/pool failure retries with an
  alert instead of parking needs-human on a false provider-stall reason; and
  artifact names drop the spaces and parentheses GitHub rejects on attach —
  `session-log-<stamp>-<outcome>`, `session-diag-<stamp>-<outcome>`,
  `wip-snapshot-<stamp>` — while prose keeps its readable nouns.

- `27d4d20` — give manual human verification its own issue: an acceptance
  criterion needing manual human verification beyond reviewing/merging the PR
  (listening, hardware testing, visual validation, machine or account access the
  agent lacks) is filed as a separate verification issue — a `needs-human`
  sub-issue of the parent when one exists, blocked by the work issue or its PR,
  carrying a short checklist and the evidence expected — instead of hiding
  inside the agent work issue (#1080). Search the open issues first and reuse an
  existing verification issue, a mixed split rewrites the work issue to the
  agent-verifiable remainder, the rewrite is never retroactive, and PR
  review/merge alone is not verification. Pinned in the drainer prompt template,
  its golden, the embedded and `.github` agent-task template comment, the
  factory skill and the queue docs.

- `3df7e6b` — new `image-probe` CI workflow, manual dispatch and report-only:
  probes each published per-repo queue image ref for the stamped
  `/etc/queue-image-build-<pin>` build marker, the same check the drainer's
  preflight gate runs on the host (internal/queue/sandbox.go), with the ref read
  live from each repo's default-branch factory.toml `image` key and one verdict
  row per repo surfaced in the run summary — marker-ok for factory-session,
  marker-absent for second-velocity-queue (the known regression, issue #1100).

- `5d2f285` — queue: fence sweep accepts the dashed stamp (issue #1082) —
  `fenceNetRe` now takes both stamp shapes the wild carries (`YYYYMMDDHHMMSS`,
  the `date +%Y%m%d%H%M%S` session-run default, and `YYYYMMDD-HHMMSS`, the
  dashed `20060102-150405` stamp the runner passes through
  `QUEUE_DOCKER_STAMP`), so drain-pass fences and `factory sandbox prune` no
  longer skip the dashed `factory-fence-<issue>-<stamp>` networks silently while
  the docker network pool leaks toward exhaustion; group indices are unchanged,
  aging stays on docker's RFC3339 `Created`, and the pidfile path + pgrep
  launcher pattern work verbatim for both layouts — six new fixtures around the
  real-world dashed `factory-fence-165-20261221-143617` pin the reap and the
  keeps (age floor, live launcher, held slot lock) plus the silence contract.

- `a0f7667` — docs: document the session-image build-marker requirement and
  canonical per-repo publisher (issue #1099) — `queue-drainer.md` declares
  `docker/projects/<name>.Dockerfile` the canonical publisher for a per-repo
  session image, records the `/etc/queue-image-build-<pin>` marker requirement
  (one parsable `pin= sha= built=` line, checked by the #1053 preflight with
  `docker cp`; an unstamped publish fails every drain pass — #1075's 82 aborted
  passes) and names the three required build-args
  (`GIT_SHA=$(git rev-parse HEAD)`, `BUILD_DATE=$(date -u +%F)`,
  `BASE_IMAGE_TAG=<pin>`) with where each value comes from and the empty-arg
  guards that leave the args never-defaulted.

## 2026-12-22

- `bd162d2` — queue: render open tracker parents through the three renderers
  (issue #1042) — `show --tree` prints a `[tracker]` marker on an open node
  wearing the parent's label (no agent-state label in its place, closed nodes
  byte-identical), `status` gains a `trackers` block between the working tasks
  and the pull requests (rows read `queue: #N — tracker`, a graphql alias window
  of 10 with a REST fallback), and `list` gains the `tracker` section after
  `needs-human` with a `🧩 tracker` detail line — a tracker-labeled issue
  buckets only to tracker even with a residual state label; the four queue docs
  now carry the tracker lifecycle (the label contract's renderer marker, the
  claim exclusion of #1041, the parent end state with the `(#N)` box mapping and
  the human-verification exception of #1040, and the Go label-machine note).

- `2167341` — make Renovate sync the factory.toml session-image key with the
  versions.env pin: the `@opencode/cli` custom manager's factory.toml
  matchString rides the same bump PR as the pin, and
  `factory_image_sync_test.go` fails a one-sided hand edit with the remedy named
  — ending the post-bump #1053 marker-preflight fatalities (#1072).

- `b793aa9` — bump the queue session image key to the current pin
  (factory-session:2.6.6): the #1053 preflight build-marker check demands
  `/etc/queue-image-build-<pin>` in the image factory.toml names, and a stale
  2.6.0 key can never pass — base-image.yml publishes only the current
  versions.env pin — so every drain pass has failed preflight since 84f3426
  merged.

- `62775d5` — a claimed drain pass leaves its session transcript on the GitHub
  issue for every outcome (issue #1064): the drain endings (`pr`, `error`,
  `timeout`, `stalled`, `needs-human`), a startup failure before the session ran
  (`startup-error`), and a wedge between the session and the outcome record
  (`scan-error`), each attaching the session log as
  `Agent session log <stamp> (<outcome>)` — outcome-suffixed, so the artifact
  name alone tells a failed pass's ending. A session whose log is empty or
  missing attaches a bounded diagnostic bundle instead
  (`Agent session diagnostic <stamp> (<outcome>)`, a `.diag.md` beside the log
  naming the issue, outcome, stamp, runner trio, log state, launcher error and
  stall class) rather than an empty attachment. Failure comments — drain passes
  and review passes alike — cite the artifact first (name, artifact number and a
  `gh issue artifact download` command when one came back) with the local log
  path the secondary note, so a failing pass is diagnosable from the issue
  alone, no SSH or local log archaeology. Review passes attach under the same
  contract (`startup-error` bundles included); a review task whose PR closes no
  issue attaches nothing. A failed upload only warns on the journal — labels,
  retry accounting and the already-decided outcome never move.

- `6eeb91a` — the split check is now enforced at the unproductive park: #1034
  gates the parked relabel-back on the #1033 autopsy's `oversize` class. When
  any pass on a parked record autopsied as `oversize` — the host stamp the
  autopsy issues from its saturated dirty-file list — a relabel back to
  `agent-ready` no longer lifts the park on its own: the drainer probes the
  sub-issue listing (the reconcile read; body prose never counts), drops the
  parked tally and claims the issue fresh only when children carry the split,
  and holds the park fail-closed otherwise — relabeling to `needs-human` with
  one hold comment (its own first-line prefix, so the comment dedup never folds
  it into a park episode) naming the probe note, the oversize evidence, and the
  recorded override, which the park diagnosis's re-arm line also names instead
  of promising the bare relabel the gate refuses. Small single-surface issues
  keep the exact old approval semantics — no probe, no extra ceremony — and the
  claim prompt's split check gains the name-release rule alongside its
  one-line-verdict rule: release is named through children on the parent tracker
  or a recorded override, never a re-ask.

- `bd197b9` — the queue images stop taking `gh` from apt, where it floats with
  debian and has drifted until every in-image `gh issue view` dies on the
  GraphQL "Projects (classic) is being deprecated" error. The image now pins the
  binary to the versions.env `GH_VERSION` with per-arch sha256 verification of
  the cli/cli release tarball, mirroring the pinned-opencode block: a tampered
  or re-uploaded tarball fails the build instead of installing, and an
  unexpected `dpkg --print-architecture` fails loudly instead of silently
  skipping the gate.

- `efa0ef0` — every queue image now carries a `/etc/queue-image-build-<pin>`
  build marker, one line pin/sha/built:
  `pin=<pin> sha=<git-sha> built=<UTC-date>`, where the pin is the versions.env
  opencode pin. `docker/build.sh` and the base-image workflow pass the sha and
  the date as build-args, the Dockerfiles stamp the file in a final root layer
  (failing the build when an arg comes up empty instead of stamping "unknown"),
  and the CI smokes cat the marker off the published base and session images
  (issue #1051).

- `7152ab7` — a no-PR pass now carries its own post-pass autopsy: #1033
  classifies every unproductive pass from evidence that already exists on the
  host — the saved checkpoint, the salvage sweep, the slot's logbook — never
  from a guess about the model, and the classification rides visibly through the
  drainer. Every no-PR requeue, block and stall reason gains "— failed as
  `<class>`: <evidence>" (infrastructure, provider-stall, missing-checkpoint,
  oversize, slow-verification, implementation, ambiguity, unknown), the next
  attempt's claim prompt grows an autopsy bullet naming each prior pass's
  verdict, class, evidence and the change it declared, and pins the pass to the
  ONE material change no previous pass tried — walking per-class fix ladders
  whose walked-out state pins the human override instead of resurrecting a tried
  change, so an identical retry is structurally impossible. The park diagnosis
  spells each pass's class and the next pinned change, so a parked issue reads
  as a decision, not a tally. Observation-only paths (session error, no-PR
  without requeue) record the classification without advancing the tally, as
  #1021 already required.

- `1d08e0f` — sync the rendered-demo docs with the shipped manifest-first
  recording: `test/e2e/README.md` now describes the five scenes the #1025
  re-render actually contains (fresh-state credential-less walk, surrogate
  manifest pairing, real setup legs with the `--check` tail report, negative
  leg, interactive provider selection) at the measured ~54 s total and mirrors
  the tape's pins line verbatim, the `README.md` lead retells the story and
  drops the stale three-scene ~29 s summary, and the three bare `FACTORY_E2E_*`
  occurrences are backticked so `prettier --check` is green again (#1013).

- `ac132ea` — the queue drain prompt opens each session with a toolchain probe,
  right after the split check verdict and before the branch, the plan, or any
  build: the session checks the binaries its issue's build/test commands need
  (`command -v cc gcc ld cargo go pkg-config`) and the windowing/udev pkg-config
  units through one `pkg-config --exists` call. A missing piece is a session
  blocker found in minutes instead of at the first failed `cargo test` (#1050:
  the stale-image slot had no `cc`/libc6-dev, so Rust crates with C dependencies
  could not link): ONE comment on the issue carrying the exact probe, the exact
  missing piece and the predicted failure shape, relabel agent-working to
  needs-human, and stop per the cannot-finish rule — analysis-only work stays
  possible, builds do not. The stop never files a new issue; the comment links
  an existing toolchain or image issue when the open-issue search finds one.
  Pinned by `TestBuildPromptToolchainProbe` (phrases, rule ordering hybrid <
  probe < claim re-check, unresolved-placeholder guard) and the regenerated
  `prompt.golden`.

- `c654d65` — docker session-image stamps carry a layer content hash next to the
  opencode pin: a merged Dockerfile change now marks its layer drifted on the
  next `make sync`, so no manual `docker build` is needed to pick it up. The
  hash is sha256 over the layer's build inputs (its own Dockerfile,
  `docker/build.sh`, the root `.dockerignore`), written by `docker/build.sh` and
  read by `sync.sh` through one shared helper, `docker/image-hash.sh` — reader
  and writer can no longer disagree. Pre-#1023 pin-only stamps converge with one
  migration rebuild; hosts without a hash tool (and `sync.sh` copies without the
  `docker/` tree, like the director fixtures) fall back to the pin-only check
  with a visible note instead.

- `1bd12a2` — the drainer claim preflight now verifies the in-image build marker
  `/etc/queue-image-build-<pin>` before a slot session starts: `docker create` +
  `docker cp` tar + immediate `rm`, strictly after a successful local inspect,
  so the check pulls nothing and leaves no container behind. A missing,
  unparsable or pin-mismatched marker aborts the slot with one actionable block
  naming the tag and the marker path; a matching marker prints one provenance
  line `pin=… sha=… built=…` and the built date is never compared. The offline
  local tag-pair fallback runs the same check and `setup --check` still pulls
  nothing (issue #1053).

- `f608eb3` — a completion-lane parent closes on its acceptance criteria, not
  just its sub-issues (#1040): the reconcile pass reads the parent's body, flips
  every checkbox that maps `(#N)` to closed sub-issues and does not demand human
  verification, and holds the close behind any criterion it cannot confirm — an
  unmapped one is quoted verbatim (a mapping is never guessed at), a mapped one
  whose sub-issues are open names them, a human-verification one stays with the
  human. A held parent parks open with `agent-done` + `needs-human` minted in
  the same single relabel edit and one idempotent blocked-criteria comment; a
  confirmed parent speaks its one idempotent completion comment and closes as
  `completed` behind it, and a close that fails mid-lane fakes nothing — the
  labels and the story stand, and the next pass's quiet episode walks the close
  back in (the AC1–AC4/AC8 tests price every gh call).

## 2026-12-21

- `3f12f92` — the second-velocity image bakes bevy's windowing build deps
  (#1024): the apt layer gains `libwayland-dev` + `libxkbcommon-dev`
  (wayland-sys / xkbcommon-sys probe them under the #649 fence) + `libudev-dev`
  for bevy 0.19's default-feature gilrs leg (mirrors the host Aptfile), with
  `pkg-config --modversion` probes for `wayland-client`, `xkbcommon` and
  `libudev` tripwiring the apt RUN so a regression bricks the image build, not
  the session. PR #1022 (issue #1019) had already landed the pkg-config + alsa
  legs mid-flight.

- `dfead85` — the second-velocity image builds sv-client's ALSA link without an
  in-session apt round-trip the #649 fence forbids: the #1003 apt layer in
  `docker/projects/second-velocity.Dockerfile` gains `pkg-config` +
  `libasound2-dev` so the alsa-sys build script (cpal/kira pull it in on every
  sv-client build, voice feature off included) finds its `pkg-config` binary and
  `alsa.pc` instead of panicking on `pkg_config::probe("alsa")`, with the same
  RUN tripwiring both executables and `pkg-config --modversion alsa` so a
  regression bricks the image build, not the session. The slot rebuild itself
  stays host/CI (`make docker-build REPO=second-velocity`): sync's stamp-drift
  check keys on the opencode pin, not Dockerfile content.

- `3a1ec73` — the session egress fence (#649) default allow-list gained
  `static.rust-lang.org`, rustup's dist CDN: since #649 every session-side rust
  dist fetch — toolchain and component archives — 403'd on the fence, the gap
  #990 filed from the second-velocity fmt/clippy drain. The per-host mirrors all
  move with the data file: the CSV pins and on-disk fence fixtures in
  `internal/queue/config_test.go` and `cmd/factory/main_config_test.go`, the
  `allow=` argv pins in shell cases 32, 33 and 45, and the rationale entries in
  `docs/queue-docker.md` and `docs/queue-drainer.md` (traffic framing: rustup
  installs need a user-owned `RUSTUP_HOME` — the baked one stays root-owned,
  #999 — fmt/clippy ship with the toolchain, #1004), plus the second-velocity
  Dockerfile comment above the rustup install that no longer claims the fence
  denies the host (#990).

- `db36434` — the calibrated estimate a working claim renders on every surface —
  the percent range, ETA window and confidence word
  `internal/queue/estimate_model.go` folds from the session log's tracker
  milestones — gained user-facing documentation: a new "Progress estimates"
  section in `docs/agent-queue.md` covering where each number comes from (phase
  weights, the age-credit ramp, churn and staleness widening, the
  25/45/65/75/85/95% rungs, the no-history fallbacks) and what the words promise
  (the may-retreat semantics, the honest renderings, the advisory-only guarantee
  — nothing in the queue consults the estimate), and the three stale estimate
  passages in `docs/queue-drainer.md` — the fold, the row and tailing-header
  renders, the `show --watch` live view — now carry the calibrated forms: the
  row triplet `~55–75% · ETA 8–18 min · confidence medium`, the honest
  `ETA — (no comparable history)`, the bare `est — (no estimate)` instead of the
  half-credit `~40%` figures they described (#988).

- `7948dca` — a tool a second-velocity session installs with `cargo install` now
  resolves by bare name: the binaries land in `$CARGO_HOME/bin` on the
  per-session tmpfs, which the build-time
  `ln -sf "${CARGO_HOME}/bin/"* /usr/local/bin` chain (covering only the rustup
  shims) cannot see, so the runtime layer adds
  `ENV PATH=/home/agent/.cargo/bin:${PATH}` immediately after the #1001 runtime
  `ENV CARGO_HOME=/home/agent/.cargo` it derives from. The #1001 shell case now
  also pins the ENV literally (`${PATH}` must reach the Dockerfile unexpanded)
  and its placement behind the runtime CARGO_HOME; `docs/queue-docker.md`'s
  layer row records the wider contract.

- `cbc76f7` — the second-velocity project image provisions a working Rust
  toolchain (#998): the layer installs the C toolchain debian:13-slim lacks
  (binutils, gcc, libc6-dev) so ring and zstd-sys link, adds rustfmt and clippy
  at build time — the only egress window that reaches static.rust-lang.org — and
  hands CARGO_HOME to the agent user, whose uid is the queue host's by
  construction, so a fresh session passes the issue's acceptance commands (cargo
  build -p sv-core; cargo clippy -p sv-core -- -D warnings); RUSTUP_HOME stays
  root-owned, sessions only reading the toolchain.

- `2cb6919` — `agent-ready` outranks the `needs-triage` reset in the label state
  ladder: the pair reconciles to `agent-ready` alone so a human's release from
  the triage flag sticks, `needs-human` stands beside triage, and the
  evidence-backed `agent-blocked` hold and the reopen-residue lane keep their
  outcomes (#989).

- `8bf6ccb` — the drainer acknowledges a human's numbered answer with one 👍
  reaction on the answer comment: single-question and compact multi-question
  picks react ahead of the 📝 receipt; a pre-check GET lets later passes skip
  the POST with an 'already on comment' line, bot-authored and unparseable
  replies never react, and a failed /reactions call only logs a WARNING while
  the receipt, the fold and the relabel still land (#984).

- `070627ab` — the e2e demo api-server stands in for the GitHub App manifest
  flow (#1011): the manifest form at `/settings/apps/new` echoes the passed
  `state` and its POST is the local consent stand-in, answering 302 with the
  state beside a single-use `democode-N` on the `redirect_url`;
  `POST /app-manifests/<code>/conversions` mints the recorded id/slug/pem pair
  exactly once — a burned code is a loud 410 body ("single-use"), an unknown
  code 404, a missing PEM 500 — and `/app` plus
  `/app/installations/771/repositories` stay App-JWT-gated with
  `repository_selection: selected`; the server's pid and port files become
  overrideable (`DEMO_API_PID`, `DEMO_API_PORT`) while the `env.sh` defaults
  stay untouched, and all previously stubbed legs (label CRUD,
  `jwt_ok`/`token_ok` mints, the `/ping` guard) keep their shapes. Shell case 49
  replays factory's exact curl walk against the server — the 302 shape, the
  conversion pair, the 410 replay and the iss-999 jwt wall — pairs a second time
  and diffs the recorded conf/key pair byte-for-byte, so a second pairing run
  reuses the same credentials and never mints a second App.

- `244706e` — a second-velocity session can run cargo again without a hand
  export: the layer keeps its build-time `CARGO_HOME=/usr/local/cargo` (that is
  where the rustup install lands the shims it then symlinks into
  `/usr/local/bin`) and sets `ENV CARGO_HOME=/home/agent/.cargo` right after the
  rustup RUN, so the runtime cargo home is the tmpfs-covered `$HOME` default —
  `/home/agent` mounts `mode=1777` rw+exec while the rootfs stays `--read-only`,
  and `$HOME/.cargo` is what a default-`CARGO_HOME` assumption resolves to, so
  registry/config/cache writes and default-assuming tools both work.
  `RUSTUP_HOME` stays on read-only `/usr/local/rustup` by design (the pinned
  toolchain is never updated in-session); `docs/queue-docker.md` documents the
  build/runtime split and a new shell case pins that the runtime ENV follows
  every `/usr/local/cargo` occurrence in the Dockerfile.

- `323ec65` — the progress estimator gets a backtest harness:
  `internal/queue/estimate_backtest.go` replays historical session logs at
  sampled timestamps (every tracker plan event plus the fixed 25/50/75%
  fractions of each paired session window), rebuilds the exact estimator state a
  live session would hold, and scores the predicted progress/ETA against the
  actuals implied by `costs.jsonl` — point/range error and interval coverage for
  the calibrated core, point error for the legacy fixed blend, aggregated into a
  byte-identical render that pins the weights it ran with. It is advisory only:
  nothing in the drain path gates on it, and the report exists so
  estimator-weight changes can cite recorded evidence on a real corpus instead
  of eyeballing live sessions (#987).

- `55a796a` — the reconcile walk mirrors the issue's queue labels onto its
  closing pull requests (#975): every open pull request whose body carries
  `closes|fixes|resolves #N` now ends the pass wearing the verdict recorded for
  the open issue behind the reference, stamped in one RelabelIssue call with the
  `(mirror)` suffix. One-way and issue-authoritative — no PR label ever flows
  back, non-queue labels survive on both objects, an already matching PR costs
  nothing at all, and unlinked rows, closed objects and unreadable labels keep
  their old skip paths (WARNING or silence, priced into the new
  `TestReconcileMirror*` ladder in `internal/queue/reconcile_mirror_test.go`).
  The handoff lane's PR-side flips grow a mirror-compatibility gate — a
  needs-human add lands only while every readable open cited issue wears
  `agent-working` or `needs-human`; the strip holds while one still wears
  needs-human without agent-working, naming the issue that caused the hold — so
  the handoff and the mirror cannot ping-pong a label in the same or later
  passes (AC 24). The blocked, unblocked and reopened lanes land in the same
  ladder; the invariant itself is stated in `docs/agent-queue.md` and
  `docs/queue-drainer.md`.

- `734b691` — the drain stops trusting dead sessions (#992): `factory stats`
  drops a running-scan log that has been quiet for longer than its staleness
  window, so a session that died before writing any costs record no longer shows
  under "running now"; `factory clean` then reaps the leftover `issue-*.log`
  once it has been quiet for the reap threshold (`QUEUE_REAP_STALE_MINUTES`,
  default 120) and the issue carries no record stamped at or after the log's
  start — list mode only announces the would-be loss, and `--apply` records the
  same facts honestly by appending an `interrupted` pass to the ledger before
  deleting (a failed or moved-file append keeps the log) and warns rather than
  unlinks when the removal itself fails.

- `7f7d87d` — the Rust queue image ships its fmt/clippy gates baked in instead
  of hoping a session can fetch them:
  `docker/projects/second-velocity.Dockerfile` passes
  `--component rustfmt --component clippy` to the same rustup install that
  already fetched the toolchain (docker builds run outside the #649 session
  egress fence, where static.rust-lang.org is denied, so the old
  `rustup component add` path was unworkable in-session), bakes binutils + gcc
  into the layer so `rustc` gets its `cc`/`ld`/`as` link chain without an apt
  round-trip the fence forbids, and refuses a silent regression at build time by
  grepping `rustup component list --installed` for both components before the
  rustc/cargo version checks. Sessions on the layer run
  `cargo fmt`/`cargo clippy` against image-baked binaries — the egress allowlist
  stays untouched.

- `9a28a8c` — queue step estimates now carry an interval and a confidence next
  to the point estimate: `stepEstimate` grows `Low`, `High`, `Confidence`, an
  ETA range and raw per-signal values, with the legacy `Percent` kept as the
  interval midpoint so every renderer stays untouched. The new
  `estimate_model.go` derives estimates from tracker state: todos weighted by
  their phase, an in-progress todo earning aged credit, finished milestones and
  comparable sessions from `costs.jsonl` (same repo, pass-kind, pr-outcome, one
  input per issue) shifting the midpoint, while churn, a stale plan, thin
  history or a milestone conflict widen the interval and trim confidence. An
  unknown tracker degrades honestly to unknown/low-confidence, and a
  restructured plan may move the estimate down — no high-water clamp.

- `d06f8c9` — a parked issue now opens the comment with its own autopsy: #964
  makes the unproductive gate's park comment quote the cap pass's session-log
  error — the pass whose "(the next claim attempt parks it)" requeue led there —
  so a deferred park needs no manual log-open. When `sessionLogError` recognizes
  an opencode error event in the cap pass's transcript, the pass's evidence line
  gains "— the session log reports `<type>: <message>`", exactly the way the
  #952 first-pass diagnosis speaks; only the cap pass — the newest recorded pass
  — quotes, and a missing, unreadable, or error-free log stays silent, the park
  never failing on the quote's behalf. Cap-pass routing unchanged: the cap pass
  still requeues with the deferred-park warning.

- `d655f4c` — the issue queue accepts emoji numbered answers to its
  clarifications: #980 lets a human reply to a "Question for the human" round
  with keycap picks (1️⃣ / 2️⃣ / …), a tagged compact list (`Q1: 2️⃣, Q2: 1️⃣`), or
  a bare digit in a single-question round; a digit plus prose stays free text.
  The drainer parses the picks, folds the Q&A into the issue body append-only
  with each pick restated as a `**Chosen (parsed):**` line, and posts one 📝
  receipt exactly once — while an unreadable numbered answer earns one ask-again
  comment and the issue stays needs-human.

## 2026-12-20

- `b2f5ed6` — setup: render the surface through `internal/theme` — report tags
  and prompt heads dress through the shared palette on an interactive TTY only
  (one `theme.For` gate, zero palette runs as a plain no-op so piped and
  `NO_COLOR` bytes stay identical), rows keep their fix text, paths and key
  material plain outside the color frame, and the embedded install-core report
  passes through undressed (#976).

- `a5a53f7` — the gVisor pin proof asks `runsc --version` — the flag form the
  real binary answers — instead of the positional `runsc version` every real
  runsc declines with empty stdout, usage on stderr and exit 128: the setup pin
  proof (`runscReportsPinned` in `internal/queue/setup_sandbox.go`), both
  `docker/gvisor.sh` probes and `check_gvisor` in `sync.sh` had been reading
  "unknown" off a host with the pinned release installed and registered (#973).
  Every runsc test stub is now argv-aware the same way — the shared `setupEnv`
  fixture in `internal/queue/setup_test.go`, the `gvisor_fixture` payload in
  `test/shell/run.sh`, and the checked-in
  `internal/queue/testdata/gvisor.tar.bz2` — answering `--version` with the
  release line (plus a spec line no consumer matches against) and anything else
  with exit 128 and empty stdout, so a positional regression fails the "aligned
  — runsc release-… installed and registered" rows of
  `TestGvisorSetupGrantedInstallsPinnedRunsc` (and the reinstall / env-pins
  probes) plus every shell case walking the fixture.

- `357a927` — the release matrix builds on every GOOS again: 949525f left the
  old `!linux` refusal stub of `ReadMasked` beside the shared, untagged body in
  readmask.go, so the darwin and windows compiles lost the package
  (`ReadMasked redeclared`) and the v0.2.0 release CI went red. The duplicate
  goes away: the shared body already refuses on non-linux — it surfaces the
  disableEcho error before any read — so the contract is unchanged:
  TestReadMaskedUnsupportedPlatform still pins err != nil with runtime.GOOS in
  the message.

- `7e37a4e` — setup's interactive prompts pick up the steampunk voice, medium
  dose: the not-installed wait loop opens with "the boiler is cold — the App is
  not installed ... Fit it, then press Enter to re-pressurize" and its step 5
  becomes "return to the forge and press Enter", the no-browser fallback carries
  the redirect back to the forge, the paste leg asks to "let the browser fly
  home", and the provider key prompts keep it stoked / bank the fire and decide
  later; the GitHub-UI-mirroring steps (open <url>, only select repositories,
  Install/Configure), the machine-prompts (`model [...]`,
  `api key (input hidden)`) and every error line stay literal, and the help
  prose gains two truthful garnishes (the preflight gauges are read, never
  fought; only a pair that signs a token gets past the forge).

- `f459a7d` — setup: reword the manifest comment to "observed in live e2e
  reruns" phrasing, keep the "Default permission records resource is not
  included in the list" citation on one line, and pin the manifest test to
  exactly four `default_permissions` entries so a dead key like
  `commit_statuses` can never sneak back in (#969).

- `e8db063` — setup: keep the gh-app-token id and key on the same pair — the
  installation probe read the host conf's App id but signed with the leg's
  overridden key file, two different pairs, and the JWT came back 401 from
  `GET /app/installations`; the id now resolves as `--app-id` >
  `GITHUB_APP_ID` > `GITHUB_APP_CONF` ring > host conf, mirrored in the helper
  script (#969).

- `a1148a4` — setup: the App registration manifest requests the `statuses`
  permission — GitHub rejects the dead `commit_statuses` key pre-creation with
  `Default permission records resource is not included in the list` (Leg B
  reruns hit it after the url fix, #969).

- `dff7321` — a generic `factory setup` derives the GitHub App name and the bot
  user from the repo it registers against (#969): the manifest form pre-fills
  `<owner>-<repo>-factory-agent` capped to the 34 characters GitHub allows, with
  the manifest `url` naming that repo; a conversion response that carries the
  App slug records a `QUEUE_BOT_USER=<slug>[bot]` conf line that `newEnv` falls
  back to between the env var and the default, the running pass readdresses
  itself to the recorded slug in place, and the install wait prints the numbered
  four-step guidance; the manifest also carries the webhook inert —
  `hook_attributes` url set to the same repo URL as the manifest `url`,
  `active: false` — because GitHub's live manifest validation requires a webhook
  url even for a polling-only App.

- `faff04a` — the e2e setup harness expects the #909 label-state migration: legs
  1 and 2 pin the would-remove/removed report lines, legs 2 and 4 count the two
  migrated deletions on top of the three scaffold entries (5, was 3), and legs 3
  and 4 assert the stage stays silent once the stale pair is gone, un-breaking
  the fac-fresh leg.

- `13b0589` — versions.env is now the single source of the provisioner's pins: a
  new root package `pins` compiles the file into the Go binaries with
  `//go:embed`, so `factory setup`'s provision stage keeps working on
  binary-only hosts without reading versions.env from disk; the mirror consts of
  internal/queue/provision.go and the TestProvisionPinsMatchVersionsEnv sync
  test leave, and renovate bumps one file per version bump instead of writing
  the same pins a second time into provision.go.

- `e7d61f1` — align the provisioner's Go mirror with the renovate bump of
  opencode 2.6.6 (TestProvisionPinsMatchVersionsEnv): version and both
  OPENCODE_SHA256 per-arch digests move together in provision.go and
  versions.env, refetched from the v2.6.6 release's GitHub-computed asset digest
  fields — the sync test only checks env↔Go agreement, so stale digests mirrored
  on both sides would have greenlit installs that fail checksum verification.

- `1340012` — mop the residual state labels in the same edit as the claim flip:
  `claimIssue` extends its one `gh issue edit` past the `agent-ready` removal to
  also strip `needs-triage`, `agent-done` and `agent-blocked` a hand relabel
  could leave riding beside `agent-ready` (#952: an issue claimed with
  `needs-triage` still on it kept the residue until the next reconcile pass),
  while `needs-human` legitimately persists beside `agent-working`; a removal
  only fires for a label the issue actually carries, so a clean claim costs
  nothing.

- `9240357` — reinstalling stops silently wiping hand-patched `QUEUE_*` values
  from `opencode-queue@<slug>.env` (#956): each `envFileKnobs` knob is merged
  instead of overwritten — an install-env value that is set non-empty wins
  (trimmed), a set-but-empty one stays the explicit host opt-out from #699, and
  a silent env adopts the previous file's value or the defaults (`QUEUE_SANDBOX`
  still renders gvisor plus the #699 preflight). `QUEUE_REPO`, `QUEUE_REPO_DIR`
  and `FACTORY_BIN_STAMP` are never carried over, and the install prints every
  value it kept.

- `d097008` — every drain pass now tees its rendered say-lines into a drain log:
  one O_APPEND write per line into `<root>/drain.log` (path overridable with
  `QUEUE_RUN_LOG`), rotating the file to `drain.log.1` once it passes 1 MiB.
  `factory logs` with no argument follows the drain log that every pass writes
  (`-F`, rotation-safe), `logs --session` keeps the newest session log and
  `logs <n>` stays as-is; documented in README and docs/queue-drainer.md,
  covered by queue and help tests.

- `e05daf4` — the two remaining `make gh-app-install` remediation strings (the
  gh-token prereq check in `internal/queue/gh.go` and the session-clean die in
  `internal/queue/clean.go`) teach the shipped route:
  `run: factory setup to install the gh-app-token helper`, matching the sibling
  prereq-error shape (`run: factory setup to install the pinned gh`); a
  binary-only machine without the factory checkout can actually follow the
  remedy it prints. The exact-string tests in `clean_test.go` and
  `gh_token_test.go` are synced.

- `ba06d13` — `factory setup` gains its earliest stage (#936): before any
  credential- or machine-touching step it verifies `git` and docker presence
  plus daemon reachability — the same read-only `docker info` the sandbox
  preflight runs, 30s cap. A missing binary stops the pass with the #936 minimal
  report: one row and one remediation per missing prereq, the distro-exact
  install command (apt / dnf / yum / apk / pacman, by probe order) or the plain
  docs pointer when no family resolves (docs.docker.com/engine/install/,
  git-scm.com). Docker present but daemon-down stays distinct — start and enable
  wording, OpenRC recipe on the apk family — as an action row in both modes
  without stopping the pass: the sandbox preflight remains the non-fatal
  authority for a down daemon (#646, #746). `factory setup --check` reports both
  prereqs read-only, verified rows when healthy; a present-and-healthy host
  proceeds exactly as before.

- `7557712` — hermeticize the queue's tests against a hostile ambient
  XDG*CONFIG_HOME (#939): pinKeyEnv and the ensureOpenCodeDirs
  idempotency/concurrency fixture now take the shared pinXdgEmpty pin their
  passing siblings already use, so the six SessionRun/startup-dir tests that
  died on ensureOpenCodeDirs' mkdirs inside a read-only override pass on a bare
  `go test`, and the Makefile runner environment unsets XDG*\* instead of
  defaulting them when unset — the default preserved the override whenever the
  variable was already set, while unset's fallback chain resolves to the same
  HOME-relative paths.

- `414412e` — stamp failed drain passes into costs.jsonl: a pass unit that dies
  before its session runs (or before its normal outcome record) leaves a durable
  sentinel (kind `drain`, outcome `error`, the failure text as reason, no token
  payload; repo/issue when known), `factory status` renders
  `last pass failed <clock>: <reason>` while it is the newest session-family
  record and self-hides once a later record proves recovery, and stats counts
  the wedges on the foot and `--json` (`drain_failures`, `last_drain`) without
  ever accruing them as sessions.

- `707e95a` — drain: cut the failed-pass reason on runes so a multibyte error
  string never tears into an invalid UTF-8 sequence on the HUD line (#959)

## 2026-12-19

- `872323f` — surface agent-ready label conflicts as a not drainable segment:
  when open issues carry `agent-ready` together with an evictor label
  (needs-triage, needs-human, agent-blocked), the `factory status` counts line
  renders `N not drainable`, measured by conflict aliases in the graphql
  overview query with a REST pair-count fallback, omitted when a pair count
  fails to parse.

- `ead5908` — bump the opencode pin 2.6.4 → 2.6.5 after the versions.yml
  drift-check caught npm @opencode/cli ahead of it; refresh the OPENCODE_SHA256
  per-arch digests from the v2.6.5 release's GitHub-computed asset digest fields
  and mirror all three pins into the provisioner's Go consts
  (TestProvisionPinsMatchVersionsEnv).

- `44e22a7` — queue: the setup stage provisions runsc (gvisor): a new gvisor
  stage ports docker/gvisor.sh into `factory setup` — consent gate (explicit
  sudo, loud refusal/no-TTY stop, nothing written without it), sha512-verified
  fetch of the versions.env-pinned release, install into the staging bin dir,
  runsc runtime merged into daemon.json with existing keys preserved, marker +
  docker restart; `--check` reports alignment read-only. Pins single-sourced
  from versions.env; drift-scan test keeps it that way.

- `210deb9` — paginate the two reconcile listing reads: `reconSubIssues` walks
  `sub_issues?per_page=100&page=N` until a short page before computing
  HasChildren/OpenChildren/closed, and `reconCompletedComment` walks
  `comments?per_page=100&page=N --jq .` scanning every page for the
  `<!-- queue-drainer:subissues-done <key> -->` sentinel, so parents with more
  than 100 closed children reconcile over their full set and a sentinel past
  page 1 no longer mints a duplicate completion comment every pass; the gh stub
  is page-aware with sed-only page extraction (dash lexes an unquoted `&` in a
  case-pattern bracket expression as a control operator) (#930).

- `fb4e753` — the reconciler keeps an open issue's `agent-done` parked while an
  open pull request closes it (#929): the parked-review backing is derived from
  the PR listing the pass already fetches, so the done mark struck by every past
  drain now stands for review and returns to `needs-triage` only without it;
  documented in `docs/agent-queue.md` and covered by machine + reconcile tests.

- `e83f5d6` — teach `factory setup` to write the opencode config home
  (`$XDG_CONFIG_HOME/opencode`): embed the 19 drain-relevant paths
  (`opencode.json`, 8 agents, 9 commands, `agent_sssm_instructions.md`) and
  route them from the setup report — fresh write, symlink-into- checkout
  migration, real-dir backup to `<dir>.backup.<stamp>`, in-place upgrade,
  `--check` state reporting (#933).

- `6755f34` — default the drainer cadence to 1 minute: flip the shipped
  `timer_interval` default (config + go/shell goldens literal at the default,
  explicit `*:0/5` fixtures untouched) and sweep the hardcoded 5-minute phrasing
  through sync.sh, the status HUD, SKILL, AGENTS.md, and the queue docs.

- `282db0b` — add `factory setup`: provisions opencode (2.6.4) and gh (2.108.0,
  floor 2.103.0) from the versions.env pins, sha256-verified per arch into
  ~/.local/bin (no sudo), with a write-free `--check` mode, the pins mirrored as
  Go consts under a sync test, and the queue prereq hints rewritten to point at
  the new stage.

## 2026-12-18

- `1ccc22f` — the queue drainer mints `agent-done` on a parent whose direct
  sub-issues are all closed (`labelstate.Resolve` gains the completion lane,
  reconciled bottom-up: a grandparent only completes once the child parent issue
  is closed in state), removing the other five state labels while leaving the
  parent itself open; a reopened or newly added open child demotes the parent
  back to `needs-human`, and each distinct closed set posts at most one
  explanatory comment, idempotent by sentinel.

- `0254a48` — queue: per-issue unproductive-pass counter that parks an issue for
  a human after two exit-or-timeout passes with no open PR (one diagnosis
  comment, relabel to `needs-human`)

- `eef031f` — migrate the legacy `gh-app-token` host helper onto the built-in
  `factory ghapp` helper: `opencode/gh-app.sh` install now requires a resolvable
  `factory` binary, stages a self-contained shim recording the previous helper
  for restore (removes the helper when none was recorded), `status.sh` mirrors
  the shim/legacy/ foreign/missing classification in its github-app row, and
  docs walk the migration path (#916).

- `f747f7e` — drop the factory-tracked label-state seeds
  (`opencode/bin/enforce-label-state`, `.github/workflows/label-state.yml`) and
  the shell case that drove them; the Go `internal/labelstate` machine plus the
  per-pass reconciler carry the rules alone (#902).

- `f2b1217` — `factory setup` (and `--check`) migrates the stale per-repo
  label-state pair (#909): a checkout path whose bytes match the go:embed'ed
  last-shipped goldens (captured from e51b939^) is factory-managed and, in write
  mode, removed by setup itself with a per-path "safe to commit: removal" line;
  `--check` reports a would-remove line and deletes nothing; a modified or
  unreadable copy is named by exact path and left for a human to review and
  remove by hand; a checkout without the pair reports nothing, so the pass is
  idempotent. The goldens live under
  `internal/queue/testdata/label-state-migration/` — the stage and the tests pin
  the one source of truth — and a `removed` row joins the consolidated report
  between label-state and config.

- `c739616` — `factory setup` stops seeding the per-repo label-state pair: the
  go:embed'ed `templates/label-state.yml` and `templates/enforce-label-state`
  are deleted, the setup report's label-state row becomes a constant ✓ pointing
  at the #907 Go reconciler ("reconciled by the drainer pass on <repo>") in both
  `--check` and write modes, and the report-only push check (#742's
  already-pushed/not-pushed/unverified rows plus their GH app default-branch
  query) is gone, dropping the manual-actions count from 6 to 5. The factory
  repo's own `.github/workflows/label-state.yml` and
  `opencode/bin/enforce-label-state` stay. The number-mapping shell case, the
  e2e legs (push-seeds shim deleted), the demo kit, README and
  `docs/queue-drainer.md` follow (#908).

- `1eb737b` — `factory status/list/stats --watch` repaints in place: the fixed
  screen used to flash through a full clear between ticks; watch now erases the
  previous frame row by row above the next paint (full-screen clear only as
  fallback for unknown size or frames that outgrow the screen) and, on a color
  TTY, sweeps a one-line brass manometer under the frame at 150 ms — the
  pressure gauge needle ping-pongs between ticks while the numbers refresh.

- `c34838b` — the queue's label-state ladder moves out of the seeded
  enforce-label-state script into a stdlib-only `internal/labelstate` package:
  `Resolve` computes the single authoritative Target (keep/add/remove) from
  object state, present labels and caller-computed blocked-by evidence,
  table-driven tests pin every seeded transition and the
  `agent-ready`/`agent-blocked` split; no queue or factory wiring yet (#906).

- `cd7499b` — the e2e harness no longer truncates its own staged test-App key:
  `e2e_stage_key` exported the staged path as `FACTORY_E2E_APP_KEY_FILE`, so
  each leg's re-stage ran `cat key.pem >key.pem` and opening the destination
  truncated the file to 0 bytes before any copy — the reset leg survived on the
  inherited token cache while the fac-fresh probe minted fresh from an empty PEM
  ("Could not find private key", curl 401, "the recorded pair does not mint");
  re-staging now skips the self-copy and an empty staged key dies at staging
  time.

- `cf8e109` — the e2e harness prints a failing leg's log into the main CI log:
  `e2e_assert_file_contains` used to drop straight to `e2e_fail`, so a leg's
  `factory` subprocess stderr lived in a leg file CI never uploads and the job
  showed only the assert line; the dump made the red fac-fresh run
  self-documenting and diagnosable.

- `c9fc9dd` — `agent-blocked` joins `enforce-label-state` as the sixth mutually
  exclusive queue state label (#899): the machine now strips the other five
  state labels when it is set, strips it when any other state is set, on close,
  and on reopen returns the issue to `needs-triage` (needs-human keeps sitting
  beside agent-working); the repo script and the `internal/queue/templates/`
  copy stay byte-identical so `factory setup` refreshes stale target repos, the
  shell machine tests add a ready→blocked case with the counts lifted 4→5, and
  `docs/agent-queue.md` states the invariant. The drainer's transactional
  park/unblock moves were already correct (#862).

## 2026-12-17

- `87a90ac` — the e2e harness mints github-app tokens from the bare test-App
  pair, healing the `e2e-setup` CI job red since #883: #880 runs the github-app
  stage first, whose scrubbed mint probes pass only `PATH`/`HOME` plus
  `GITHUB_APP_ID`/`GITHUB_APP_KEY_FILE`, so the token wrapper's required
  `FACTORY_E2E_TOKEN_CACHE` died and every fac leg stopped with 2 action rows,
  breaking fac-fresh's `(1)` assert. The wrapper now resolves `GITHUB_*` first
  (`FACTORY_E2E_*` fallback, the same env-beats-conf precedence `gh-app-token`
  itself applies) with the token cache optional in alias mode, `run_factory`
  exports `GITHUB_APP_ID` so the stage verifies the real pair, and leg 11
  (`neg-app-id`) re-pins to the classified exit-2 stop
  (`the recorded pair does not mint`) with the demo tape and README following
  off the stale exit-1 literals.

- `1361fd5` — `make sync` re-renders the queue drain timer with the
  `@INTERVAL_MIN@` cadence actually substituted: `render_queue_unit` gains a 5th
  interval parameter and `refresh_drain_unit` a 6th, fed by a new
  `queue_interval_minutes` that resolves the cadence the way the Go installer
  does (env `QUEUE_TIMER_INTERVAL`, then the repo's factory.toml
  `timer_interval`, then 5; garbage folds to the default), un-sticking the host
  drain timers systemd refused with "Timer unit lacks value setting". The shell
  test helper and 4 new cases cover default, env-cadence, aligned and
  invalid-knob heals. Both project Dockerfiles also
  `chown -R agent:agent /home/agent` before `USER agent`, so the root RUN steps
  can no longer leave root-owned dirs under the agent HOME that EACCES-killed
  the published image smoke.

- `64cdc8e` — `docker/projects/factory.Dockerfile` gives BASE_IMAGE_TAG a
  syntactically valid lint placeholder default ("latest"), silencing the buildx
  InvalidDefaultArgInFrom warning the bare ARG raised on every session-image job
  run; the actual builds always pass the pin as a build-arg.

- `595b61c` — the drainer pulls the published ghcr session image
  (`ghcr.io/mlhamel/factory-session:<pin>`) named by `factory.toml`'s image key;
  sandboxCheckImages gates on the local base tag pair only when no ref is
  configured, and CI publishes the layer multi-arch on every versions.env pin
  bump.

- `d9c6704` — cache the queue's GitHub App installation token (#881): the
  drainer mints one token per process instead of one per gh call — a
  mutex-guarded lazy cache on `internal/queue` `Env` with a ~55-min TTL refresh
  (covering `--watch` renders), feeding every gh spawn a child env stripped of
  ambient token vars and set only to the minted GH_TOKEN. The mint (and its
  trace entry) is visible once in `factory list --verbose`, the token never
  reaches stdout, stderr, trace, or logs, and a failed or empty mint aborts the
  gh call it serves. A gh-level 401-class rejection forces one re-mint and a
  single retry; other gh failures do not. A helper-refused mint is a
  `ghMintError`: setup's reach probe falls through to the #779 preflight
  classification and the label step degrades to a report-only could-not-verify
  row (#746) instead of aborting the pass.

- `c6d1108` — `factory setup` gains the GitHub App credentials stage: a recorded
  pair is verified by minting a repo-scoped token, a scripted or `--check` pass
  with nothing on record prints the create-App instructions and stops with exit
  2, an interactive pass registers the App through the browser, and a pair that
  fails to mint surfaces the conf/key fix row (#880).

- `c6d1108` (follow-up) — the App stage verifies mint-first: an App id on record
  hands the pair to the token helper even when the local key-file readability
  check fails, so a minting helper completes the pass (#746: key findings are
  report rows) and only a helper that cannot sign stops it with the conf/key fix
  row (#880).

## 2026-12-16

- `d6b7f41` — the GitHub App stage's no-prompt shapes (--check, agents, CI)
  arbitrate a resolvable pair by minting instead of stopping with the
  missing-pair instructions: a present but unreadable key path joins the same
  helper arbitration and the pass reaches its final preflight, an absent path
  keeps the missing shape, and failure rows stop only for a pair on record;
  appManifestFlow's goroutine reads a captured local instead of the setupStdin
  global (#883).

- `afc0eab` — the README's `## Demo` blurb now scopes the demo gif: the
  recording is shot after an install and covers the `factory setup` legs, not
  the `curl | sh` install path (#878).

- `af9319c` — the main README embeds the rendered e2e demo gif in a new
  `## Demo` section under the intro (`![demo](test/e2e/demo.gif)`), with a
  three-scene summary and pointers to `test/e2e/demo.tape` and the
  scene-by-scene breakdown in `test/e2e/README.md` (#877).

- `126f305` — under WSL2, install.sh chains into setup-wsl2.sh instead of
  printing guided next steps: after the binary install it provisions git,
  ensures a factory checkout under `FACTORY_DIR` and re-enters the repo's
  `setup-wsl2.sh` with the terminal as stdin (the `curl | sh` pipe is never
  read, seam: `FACTORY_WSL_TTY`); an unreachable step — no terminal, no
  sudo/apt-get, a failed clone — hands its exact command back, and outside WSL2
  the guided route is unchanged.

- `6af1849` — provider-scoped sandbox fence for docker sessions (#860):
  `QUEUE_PROVIDER` picks exactly one API host for the fence (`api.anthropic.com`
  / `api.openai.com`; ollama adds none — its local gateway is reached via
  `NO_PROXY`, not the allow-list) and exactly one key env var carved name-only
  into the container, with unknown providers and missing keys failing closed;
  `factory config` and `SandboxCheck` render the provider host row with a
  `+ provider` source suffix, and an unset provider keeps the pre-#860 behavior
  untouched.

- `25dd61c` — add ollama to `factory setup`'s provider vocabulary (#859):
  prompts and `--provider` accept it, the suggested model is
  `ollama/glm-5.3-flash:cloud`, unknown-provider errors render from the slice,
  and ollama is the one key-optional provider — no stored key and no env var
  resolves clean for non-`:cloud` models (the local-server setup, an absent-key
  row with no fix owed) while a `:cloud` model keeps the missing-key error.

- `949525f` — extend `factory setup` with the provider stage (#858): prompts for
  provider (anthropic|openai) and model (per-provider defaults, free-form),
  persisted to `factory.toml` as `provider` / `model` knobs; the API key is
  typed masked and reaches only the home key store — never the toml, reports,
  logs, or command line (no key flag on purpose). Non-TTY runs prompt nothing
  and seed the key from the provider's standard env var (shape-gated, never
  clobbering a stored key); provider set without a key stays an action-required
  row, `--check` stays read-only, re-runs show `configured`/`absent` rather than
  the key, and `FACTORY_SETUP_NO_PROMPTS` is the scripted-escape knob.

- `3b937cc` — drainer-managed `agent-blocked` holds: `factory list` appends a
  computed hold to ready/blocked rows whose body cites `Blocked by #N`
  (`· blocked by open #44`, fail-closed `(state unknown)` per unresolvable
  blocker), and the pickup walk now owns the wait state — it scans `agent-ready`
  and `agent-blocked` in one graphql round-trip merged oldest-first, parks held
  ready candidates on `agent-blocked`, skips held parked candidates
  relabel-free, arms unblocked parked candidates back and claims them same-pass,
  and a failed relabel logs one WARNING without failing the scan; `setup`
  creates the new label (`QUEUE_LABEL_BLOCKED`, all-or-nothing with the first
  five queue labels) and `factory ready` treats an already-blocked issue as an
  exit-0 no-op (#862).

## 2026-12-15

- `643129e` — fix the label-state workflow env mapping so `issues` events
  resolve `LS_NUMBER` (`github.event.issue.number` with a `pull_request.number`
  fallback): the bare `github.event.number` only exists on pull_request
  payloads, so every issues-trigger run died on the script's required-number
  guard before any write (41/41 failed workflow runs, zero enforcement on issues
  since the machine landed). The setup template ships the same fix and the shell
  case now pins both copies' byte parity.

- `8db80b6` — split the 10 105-line `test/shell/run.sh` monolith into a 1
  165-line runner plus 44 `test/shell/cases/*.sh` files generated by
  `test/shell/split.py` from the monolith at `bd5450c`: sourcing order is
  execution order (no discovery step), the suite self-snapshot now covers
  `cases/` alongside `run.sh`, and lint-stubs, lint-renames and `AGENTS.md`
  follow the new layout (issue #848).

- `7b879b3` — add `factory changelog fold` as the user-facing name for the
  fragment fold, with `factory changelog aggregate` still working for scripts
  and the changelog workflow; output, warnings, exit codes and the no-op message
  are unchanged, the usage line reads `fold|aggregate`, and the tests cover both
  names (#853).

- `c595f80` — land the tag-push release workflow handed off by #846: the
  `96d5a01` blob from the lost branch is committed verbatim (byte-exact via
  `git hash-object`), so the first `vX.Y.Z` tag push now triggers
  `scripts/release-build.sh`, publishes the six archives plus `SHA256SUMS` with
  `gh release create`, and puts the curl | sh installer (#843) into service.

- `a264eaa` — release pipeline (#842): `scripts/release-build.sh` builds the six
  semver-tag archives `factory-<tag>-<os>-<arch>.tar.gz` (CGO off, trimpath, the
  tag stamped as the `--version` value) plus one `SHA256SUMS`, and a tag-push
  workflow publishes them with `gh release create` and SHA-pinned first-party
  actions; shell cases drive the script through a stub `go` against the contract
  and its dangerous-dist guards, and `internal/queue`'s stamp/inode/flock/signal
  core moves to per-OS files so the factory binary cross-compiles for all six
  pairs.

- `7f55bb5` — `--version` on the factory CLI (#841): a package-local `version`
  var (default `dev`, the unstamped-build marker) reported as one parseable
  line, `factory version <value>`; the release workflow (#842) stamps the semver
  tag into the var at release build time via the go linker flag
  `-X main.version=<tag>`.

- `804c497` — the drainer prompt gains an issue-draft review rule (#837): a
  six-point comprehensibility rubric — plain-language lede, two-line why-now,
  bounded scope, testable acceptance criteria, resolving links, one screen then
  split or summarize — defined once in the prompt and pointed at from every
  issue-creation instruction; drafts pass a self-review and a second-agent
  APPROVE/REQUEST CHANGES verdict before anything is filed, and agent-filed
  issues land needs-triage-only, never directly drainable.

- `6e2c261` — consolidated the WSL2 route on `docs/wsl2.md`: what
  `factory setup` checks on a distro (#803), the keepalive recipe (#804), and
  the sandbox posture with the runsc-unproven verdict (#805, reasoned out in
  queue-docker.md#wsl2) now live on one page that links the bootstrap
  walkthrough instead of forking its facts; the README platform grid gains the
  WSL2 row, and bootstrap.md + windows-hyperv.md cross-link their WSL2 dead ends
  (#807).

- `542b432` — CI-fix for the #836 branch: the WSL2 run-record paragraph in
  `test/e2e/README.md` wrapped `#831` onto its own line, so markdownlint read it
  as an ATX heading with no space after the hash (MD018/no-missing-space-atx)
  and CI's `prek` job went red; the prose is re-wrapped so the continuation line
  leads with a word and no line starts with `#`.

- `3183956` — run record for the WSL2 e2e leg (#824) in `test/e2e/README.md`:
  the leg has NEVER RUN (the dispatch-only workflow was authored in the
  session's PR, so nothing existed to dispatch; a live `workflow_dispatch` probe
  was rejected 403 "Resource not accessible by integration"; and no physical
  Windows box was in the loop), the gVisor-on-WSL2 verdict stays UNPROVEN with
  the leg's own proof named (`setup-wsl2.sh` stage 9 runs
  `docker run --runtime=runsc --rm hello-world`, its verdict lands in
  `$E2E_WORK/legs/wsl2-bootstrap.out`), and the dispatch-only `windows-latest`
  workflow travels in #824's PR — pushing it proved permitted, so the first
  dispatch after merge belongs to a human.

## 2026-12-14

- `2a74fe3` — unblock the drainer crash on blocker-state scans: a cited number
  resolves at most one of the `i<N>`/`p<N>` aliases, so the scan's `gh` call
  exits 1 with per-alias NOT_FOUND `errors[]` over the document; decode that
  partial document instead of discarding it and fail the scan only when the
  document is missing or unreadable (`#830`), and make the test gh emit the
  production shape the `#815` fake had simulated away.

- `3d2fa93` — factory setup on WSL2 gains a keepalive step: the drain timer dies
  with the utility VM, so the preflight runs a read-only `schtasks.exe /query`
  interop probe for the `FactoryWSL2Keepalive` logon task; missing or
  unverifiable prints the exact `schtasks /create` snippet, verified suppresses
  it, and the manual recipe lives in docs/wsl2.md.

- `cdf3c1d` — opencode.json now allows `websearch.use` for every provider:
  opencode v2.5.1 gates web search behind a consent ask on the `websearch.use`
  action, and an uncovered action is « ask » by policy semantics — the ask
  always cancels in headless queue sessions, ending every issue #804 drain
  attempt at that point.

- `d606575` — e2e-setup CI retires the one-shot `credentials fingerprint` debug
  step added by b7a24c1: it was written for the 401 diagnosis, and credentials
  have gone green on every master run since the pinned-opencode fix (#799), so
  the revert the step documented is done.

- `7c298f1` — drainer claim pickup ignored "Blocked by #N" body edges: the ready
  scan now parses each candidate body with the shared `ParseBlockedBy`, resolves
  every blocker (issue closed or PR merged counts as landed, unknown state fails
  closed), claims the first unblocked candidate, and the freed-slot refill
  inherits the walk.

- `b61aff0` — `factory triage <n>`, the per-issue triage from #793: one headless
  session scoped to a single filed issue writes one evaluation — the importance
  tier with a one-line impact/effort/ goal-fit justification, a refined
  decision-ready scope that names unresolved forks instead of picking them,
  duplicate/stale/ oversized flags, blockers, and exactly one recommendation
  (ready to drain / needs-human / split first / close) — posted as one comment
  on the issue, the recommendation echoed as a short terminal verdict line.
  Proposes only: nothing is labeled, closed, or edited; runs on any open issue
  regardless of its queue label and refuses a closed one.

- `af26071` — `factory setup` grows WSL2-specific environment checks (#803):
  systemd detection with the exact `/etc/wsl.conf` `[boot] systemd=true`
  enablement steps, `/mnt/` placement warnings with the 9P I/O / permission-bit
  / inotify reasons, and a clock-skew doc plus optional live check against the
  GitHub API `Date` header. All checks are WSL2-gated; native Linux and macOS
  output is byte-unchanged.

- `5812c2e` — Retired the agent-written estimate sidecar for #791: the drainer
  now derives the live estimate host-side from todowrite milestones in the
  session log (newest snapshot, 15-minute mtime quiet window, emptied plan
  clears the carried signal), posts live-progress updates on the claim comment
  while the session runs, and degrades tracker-less sessions to the
  checkbox/elapsed blend without noise. The estimate stays advisory — nothing
  gates on it.

- `5e07dd1` — `factory ready <n>` arms a filed issue from the CLI (#794): the
  verb relabels any open issue that has not started yet — needs-triage (skips
  the triage digest), plain needs-human, agent-done (re-file a finished run) or
  a bare open issue — to `agent-ready`, removing the other queue-state labels
  explicitly (#325 semantics: only the ones present) instead of relying on the
  label-state workflow; refusals with reasons: closed issues, and issues a live
  child is working (`agent-working`); an already-armed issue is an exit-0 no-op;
  the resulting label set is re-read and echoed so non-state labels ride along
  verifiably; log artifact `issue-<n>-<stamp>-ready.log` pairs with resume's;
  --repo/--dir overrides and QUEUE*LABEL*\* labels apply as everywhere else.

- `277263c` — Re-minted the two 2026-12-14 fragments the fold rejected as
  malformed: the #779/#790 entries were named after GitHub issues instead of
  commit hashes and carried no hash lead, which sent the master fold to exit 1
  (`malformed fragment name: 2026-12-14-issue779.md`) as soon as the
  squash-merges landed. The files now carry the reachable squash hashes
  (`6f7cd3e`, `151c60a`) and the canonical lead; the entries land in
  CHANGELOG.md, bodies unchanged.

- `5c476f5` — e2e-setup CI installs the versions.env-pinned opencode binary
  before the harness leg: `Setup`'s `checkPrereqs` lookPath()es opencode
  unconditionally, so a fresh runner exited 1 before any setup report (fac-fresh
  "exit code 1, want 2"). The step sources the pin centrally and runs setup.sh's
  canonical installer; the binary lands in `~/.opencode/bin`, already on PATH
  via `pathPrefix`.

- `8f9d1f4` — e2e: the token-wrapper mint fallback now parses GitHub's
  pretty-printed JSON, counting `"app_id"` for installation discovery and
  guarding the id extraction, which unblocks the e2e-setup runs that died with
  "the test App has no visible installation" although the installation exists;
  `e2e_wrap_json_string` accepts the same optional space so the access_tokens
  POST parses too.

- `f20f1a7` — e2e reset's seeded-file DELETE never carried the required
  `message` field (latent since #771): when a seed existed on
  `mlhamel/factory-e2e`, the real reset leg died with HTTP 422 ("message" wasn't
  supplied); the DELETE now names its own commit.

- `305e7f8` — Added a `make e2e` target running the e2e harness with the CI env
  contract (`FACTORY_E2E_APP_ID` plus
  `FACTORY_E2E_APP_PRIVATE_KEY`/`FACTORY_E2E_APP_KEY_FILE`), and a one-shot
  `credentials fingerprint (debug)` step in the `e2e-setup` workflow printing
  only non-secret material (lengths, sha256 digests, PEM header type, public-key
  fingerprint) so the 401 at the credentials leg can be diffed against
  expectations computed locally.

- `151c60a` — The e2e harness no longer assumes its scratch root exists (#790):
  every workdir is minted through a new lib.sh helper, `e2e_mktemp_workdir`,
  which `mkdir -p`s `FACTORY_E2E_TMP_ROOT` (default `/tmp/opencode`) before the
  `mktemp -d` — a virgin CI runner, where `/tmp/opencode` does not yet exist, is
  exactly where the first e2e-setup run of `test/e2e/run.sh` died (`mktemp -d`
  refuses a missing parent). The override is tests-only (it survives
  `e2e_scrub_env`, which strips only the `GITHUB_*`/`GH_*`/`QUEUE_*` namespaces)
  and the shell suite aims it at a missing dir to reproduce the bug end to end:
  one case runs `offline.sh` against an absent root and asserts the 4/4 green
  summary plus the root's creation, a second drives lib.sh directly and pins the
  workdir's reuse, its `0700` mode and the surviving `factory-e2e-` template;
  the README documents the variable and the scratch-root contract, and
  offline.sh's stale "moved to the trash dir at the end" comment now describes
  reality (the run leaves its scratch in place for diagnosis).

- `62b4268` — document in `docs/agent-queue.md` that
  `gh issue view <n> --comments` dies on this box's gh 2.46.0 with the retired
  projects-classic GraphQL field — the same failure class as `gh pr edit` (#750)
  — and give the REST one-liner fallback for reading a comment thread; the
  packaging skill cross-references it (#778).

- `6f7cd3e` — the `factory setup` App installation preflight proves the
  installation by minting a repo-scoped installation token through the
  `gh-app-token` helper (`token --repo <owner>/<repo>`) instead of asking
  `GET /repos/{owner}/{repo}/installation` with `gh` (#779). That endpoint
  requires App JWT auth, which the helper's `gh` mode cannot provide, so the old
  check authenticated with an installation token and a perfectly working
  installation reported a false-alarm 401 `app: installation unknown`. One mint
  walks the whole credential chain — App key, identity JWT, installation lookup,
  repository grant, plus the helper's final check that the minted token really
  reaches the repo — and is the proof: success prints
  `app: installed on <owner>/<repo> (installation token minted)`, the helper's
  `App is not installed for` and `token cannot reach` deaths map to the
  not-installed action (still pointing at the installation URL derived from the
  configured bot login, `QUEUE_BOT_USER`), and any other failure (unreadable
  key, unset App ID, network) stays in the could-not-verify class. All findings
  remain report-only per #746; the minted token is dropped immediately and is
  never printed, logged, or stored. The stubbed test suite pins the
  success/not-installed/unknown classification and that the installation
  endpoint is never queried with helper auth.

## 2026-12-13

- `673b545` — setup: real-gh 404 stderr (`HTTP 404`) is now recognized in
  label-state push verification, so an empty GitHub repo surfaces
  `written locally, not yet pushed` with exit 2 instead of a false push ✓;
  `test/e2e/lib.sh` keeps `make build` off stdout so `FACTORY_BIN` stays one
  line.

- `ab56023` — add `registry.npmjs.org` to the session egress allow-list: the
  documented `npx -y prettier@3.1.0 --check` prose gate got E403 DENY receipts
  from fenced session containers because the npm registry host was off the
  fail-closed CONNECT defaults (#649); the data file and every mirror of it —
  the two Go config-test fixtures, the two shell fence assertions and both docs'
  per-host rationale — move in one pass, per-repo extras stay additive,
  production code untouched (#785).

- `7ec3c23` — make lint: append the prek hooks stage (lint-hooks, issue #780).
  `opencode/bin/lint-hooks` runs the repo's configured prek battery — the same
  hooks CI's `prek` job gates with, colors muted — skipping gracefully wherever
  the battery cannot run (no prek, non-git or tracked-dirty tree, a prek run
  dying before findings; CI's gate unchanged); hook findings exit 1, setup
  errors 2. The drainer's lint sensor parses the new `lint-hooks` stage and nine
  hooks-lint shell cases cover the exit contract.

- `4e32c74` — add `models.opencode.ai` to the session egress allowlist: the
  opencode client syncs `experimental/v2.0/api.json` from the host and the
  fail-closed proxy denied it 27 times in one drain pass (761); config-side
  extension (#649) with docs and fence assertions updated.

- `fe72f38` — stats-chart bar coloring strides the wave ramp: the ramp is
  gradient-ordered, so a plain `i%len` wrap painted near-identical golds on
  adjacent periods and stacked rows shared roles; every glyph now takes the ramp
  in steps of `statsBarStride` (3) shifted further per chart row, so adjacent
  periods and the three rows of one period — sessions, tokens, success — keep
  distinct roles while both axes still cycle all seven (`gcd(3,7)=1`);
  piped/NO_COLOR output stays byte-identical.

- `9a4089c` — README rewritten to the issue's 9-section concise shape and the
  Makefile pruned to factory-only targets (#767): the dotfiles bootstrap targets
  (show-banner, openhands, web, setup, status, opencode-install, director,
  go-install, oh-fix, oc-tokens, ollama, apt) are gone, and every script or doc
  that advised a removed make target now invokes the underlying script directly
  (`opencode/web.sh`, `./status.sh`, `./sync.sh`); the relocated bootstrap lore
  lives in the new docs/bootstrap.md, linked from the README, and the binary
  changes one error string
  (`opencode not installed — re-run: opencode/install.sh`).

- `ba2dae0` — the full-drain e2e leg (#773): `test/e2e/drain.sh` runs the
  disposable-repo harness end to end through the REAL drainer — baseline tidy,
  clone, the versions.env-pinned GHCR base image retagged to the
  `factory-queue-base:<pin>` layer tag the sandbox preflight hard-checks, the
  minimal `agent-ready` issue (an `e2e-ok.txt` + `Closes #N` prompt) filed and
  drained under gVisor with the #760 stall detection, the returned PR asserted
  on its `Closes #<issue>` body and file list, and an EXIT trap that leaves the
  repo without a half-claimed issue or an orphaned `agent-working` label; the
  README's CI-drain section pins the nightly workflow shape and its
  runner-hosted ollama model route.

- `d24ad70` — the label state machine honors the object state on `labeled`
  events (#764): a label landing on an already-closed issue or merged PR no
  longer runs the open-object rules — when `LS_STATE` is `closed` the `labeled`
  branch overrides the just-computed keep list with `agent-done` alone, removals
  only, nothing minted (#721 shows the shape — either the label was set after
  the close or the `closed` event did not do its work, either way a closed
  object was left wrongly active); empty `LS_STATE` keeps the pre-#764
  state-blind behavior so the distributed copies keep working through the GH006
  workflow handoff, any other value is a usage error (exit 2).

## 2026-12-12

- `89c982e` — `factory show <N>` renders its log tail through the shared
  JSON-log renderer instead of dumping raw session lines (#761): the newest
  session log's last 15 events (40 under `--verbose`, one entry per event) read
  exactly like `factory logs` — tool calls summarize to name and target, long
  event blocks trim to their first three lines with a `… (+n more lines)`
  marker, a truncated or unparseable JSON line shortens to an
  `(unrendered JSON, n bytes)` placeholder and a plain-text drainer line keeps a
  trimmed one-line head, so raw JSON never reappears in the report; the header
  keeps its byte-for-byte `log:` shape, the `--tree` view ignores the change,
  and `show <N> --raw` is the escape hatch that reprints the original log lines
  — the pre-#761 tail, blank line and all.

- `e36a91a` — Harden the shell suite's egress-proxy readiness wait: the two
  cases now hold a 10 s deadline with a process-liveness check (mirroring the
  session-run fence wait) and dump the proxy stderr on failure, fixing the
  intermittent `test` CI flake of `egress-proxy-allow-tunnel`.

- `ac0ca4d` — docs consistency for the `QUEUE_TIMER_INTERVAL` drainer knob
  (#753): the `@cmd:config` help section now names it in the env list alongside
  the other seven `QUEUE_*` knobs, the drainer doc's knob intro counts and names
  all eight instead of seven, and the README's `factory setup` claim says
  "per-repo scripts" instead of the misleading "per-repo glue".

- `57d5cbc` — `factory setup` runs the #646 sandbox preflight in its same pass
  (#745): with a sandbox mode configured — the process env `QUEUE_SANDBOX` or
  the mode the install just rendered into the drainer env file (#699) — the
  exact report `factory sandbox check` prints lands in the setup output after
  install, per item (docker daemon, runsc runtime, session-run script, image
  pin, session + base images present-or-pullable via #723, knob value, python3),
  every failing item carrying its fix line under the failure. With no sandbox
  configured anywhere the step reports skipped. Report-only: failed items never
  fail setup and nothing they check is changed — the drain pass stays the gate
  that aborts claiming on this same check, and the container-launching fence
  probe stays out of setup (`live=false`).

- `ae11d7a` — `factory setup` scaffolding of the per-repo `factory.toml` is now
  documented where the behavior lives (#743): the `@cmd:setup` help block, the
  README seed list (new step 5, with the defaults < file < `QUEUE_*` precedence)
  and the queue-drainer manual's numbered seed list (new step 6, drainer install
  renumbered to 7) all state the contract — scaffolded only when the file is
  absent, every documented key commented out — the numeric knobs at their
  built-in defaults, the rest illustrative examples — an already-present file
  left byte-for-byte untouched — and the units step's previously dangling
  `factory.toml` reference now resolves. Tests pin the contract at setup level:
  the fresh install's bytes equal the embedded `repoConfigScaffold`, the
  idempotent re-run leaves it byte-for-byte unchanged, and
  `TestRepoConfigScaffoldParsesAllDefaults` loads the scaffold through the real
  loader and requires every `configKnobs` key to stay a commented `default`. No
  behavior change — #521's scaffold is untouched.

- `8a62407` — `factory setup` gains a report-only push check for the label state
  machine (#742): after the seeding steps it queries the GitHub API for the
  repo's default branch and reports whether `.github/workflows/label-state.yml`
  and `opencode/bin/enforce-label-state` are already pushed. A miss prints
  `label-state: written locally, not yet pushed to <repo>@<branch>` and names
  the absent files as the repo owner's action item; a present answer confirms
  `already pushed to <repo>@<branch>`; an API failure (a mid-check network or
  rate-limit failure) degrades to one `unable to verify` line, multi-line gh
  stderr is flattened to one line, and `unexpected gh output` reports a
  default-branch reply that does not parse. Absence on the branch is the exact
  gh `404 Not Found` stderr suffix. The check never aborts the run and setup
  still never commits or pushes (GH006). Setup help and the queue-drainer docs
  describe the step; the stubbed test suite covers both missing / one missing /
  both present / contents-API failure / default-branch failure / unparsable
  branch body, plus a git-status proof that setup stages and commits nothing.

- `ae18e79` — `factory setup` gains two report-only credential preflight
  findings (#744): whether the GitHub App is installed on the target repo — a
  miss reports the App's exact installation URL, derived from the configured bot
  login (`QUEUE_BOT_USER`), never a guessed address — and whether the App
  private key sits at the path the `gh-app-token` helper reads with mode 600.
  Both lines print under the `queue: setup for` header and never abort the run;
  the key file is only stat'd, its bytes are never read, created, copied, or
  printed. Setup help and the queue-drainer + GitHub App docs mention both
  checks; the stubbed test suite covers installed / not-installed / unknown
  installation and key present / absent / mode 644 / non-regular file.

- `2a24b0e` — `make install` re-renders the seeded queue units after the binary
  replace (#728): the state root's top-level directories are the seeds, each
  instance's recorded `QUEUE_*` env (including the #699 host opt-out encoded as
  a missing `QUEUE_SANDBOX` line) round-trips through a per-seed
  `factory install`, so the drain, rollup and respond units refresh with the new
  binary instead of the #718-style CLI-drift crash loop; seeds that cannot be
  re-rendered are one-line `queue:` warnings, never a failed make, with a
  re-rendered-list upgrade note and a `factory status` pointer.

- `6125dcc` — the #646 preflight pulls a missing session/base image on the host
  before the drain pass claims (#723): a failed inspect triggers `docker pull`
  on its own 10-minute budget, a rescued tag reports
  `present (pulled — was missing)`, and only a still-absent one FAILs with the
  tag-appropriate fix — publish-or-fix-the-key for a configured ref (#722),
  `make docker-build` for the local layer tags (#639) — so an unpullable image
  now fails fast at the preflight instead of mid-session. The pull is host-side
  docker only; the session egress fence is untouched.

- `8831dc6` — document the session-image ownership model (#725): factory
  publishes the base and keeps `make docker-build` as the dev fallback, while a
  repo naming a session image in `factory.toml`'s `image` key owns that image;
  the documented pin default is the tag, with digest for
  reproducibility-sensitive runs, plus the Renovate propagation recipe for
  consumer repos and #647's disposition.

- `cd3341c` — CI publishes the shared queue-session base image
  `ghcr.io/mlhamel/factory-base` (#721): a new base-image workflow builds the
  existing `docker/base.Dockerfile` for linux/amd64 + linux/arm64 (QEMU on the
  arm64 leg) on every master-side change to `versions.env`, the base Dockerfile,
  or the workflow itself, and pushes to GHCR tagged with the `versions.env`
  `OPENCODE_VERSION` pin — the same value `docker/build.sh` derives for the
  per-repo layer builds; PR legs build both platforms without touching the
  registry, pushed images are smoke-tested via `opencode --version` against that
  pin before the run claims success, and the one-time package-visibility flip to
  public stays a manual step the token cannot do.

- `e78292e` — `factory stats` gains a last-8-weeks trend under the charts: 8+8
  Monday-anchored week buckets where the earlier eight form the Δ baseline for
  the newer eight (n/a before a full baseline, +new on a zero prior total, else
  a rounded ±N%), sessions and tokens drawn as ▁..█ curve glyphs, zero weeks at
  ▁ and unmeasured weeks as bare dots so the log's pre-history is never read as
  zero, success as the pass sparkline, and a `trend` object (`weeks`,
  `baseline`) added to `--json` with null counts on unmeasured weeks.

- `f53f97b` — Parking an issue no longer spams it with an identical block
  comment every pass: `blockIssue` strips `agent-ready` too, so a parked issue
  leaves the pickup list, and the block comment posts only once per identical
  reason (#721).

- `d7aed30` — `factory sandbox check` stops FAILing the #699 empty-knob host
  mode when the checkout lacks `docker/session-run.sh` (#720): an empty knob
  means sessions run on the host, so the check mirrors the drain pass's
  preflight skip — an ok "session-run script not needed" line instead of
  demanding the script, with the image and runtime checks and the `--live` fence
  probe also standing down in host mode; the daemon, knob-value and python3
  checks are unchanged.

- `138b71d` — the top-level help is one screen: bare `factory` (and
  `factory --help`/`-h`) prints the usage line, a one-line description and the
  verbs grouped `daily`/`manual`/`admin` with a pointer to each command's own
  `--help`, instead of the per-verb synopsis wall; on a terminal the group
  labels and command names wear the theme heading color and the pointer lines
  dim, while piped or `NO_COLOR` output renders the same byte-for-byte; the
  per-command `--help` sections dress their heading labels the same way on a TTY
  (#697).

- `3ed8562` — the drainer learns `factory stats` (#714): a read-only cost
  history over `costs.jsonl` and the state-queue logs — filters
  `--since/--until` (dates or relative spans) and
  `--repo/--dir/--kind/--model/--outcome/--issue`, groupings
  `--by day|week|month|repo|model|kind|outcome` (default last 30 days by week,
  all repos), a per-issue view with its costliest sessions, `--json` carrying
  the same aggregates, and Unicode block-glyph bar + success-sparkline charts
  for day/week/month — token coverage, malformed-line and log-start honesty
  footers throughout, and it never writes, not even the legacy-state migration;
  `factory rollup` stays untouched for its forecast shape.

- `737b7f9` — the drainer's `factory.toml` learns `image` (#722): the session
  image the docker/gvisor sandbox run uses (default: the pin
  `docker/session-run.sh` derives from `versions.env`, surfaced as
  `factory-queue-factory:<opencode-pin>`), under the usual built-in default <
  file < `QUEUE_DOCKER_IMAGE` env precedence — a set-but-empty env still falls
  through to the pin, bare/empty `image` values fail fast like every other knob
  while padded ones are trimmed (env and file layers alike, so
  `factory queue config` displays and sandbox preflight checks the same tag the
  run gets), and the preflight (`factory sandbox check`) ranks env > drainer
  env-file > `factory.toml` > pin for its image check, the session ride exports
  the effective image and `factory queue config` gains the `image` row with its
  default/file/env source; docs (queue-drainer, queue-docker) and the help
  golden follow, and host-side image pull/verify stays with #723.

- `e13b2c8` — `factory show <n> --watch` becomes a live job view while the
  issue's session runs (#717): current activity tailing the newest session log,
  a step phase (planning → implementing → testing → PR, `can't tell` when the
  log is silent), a monotonic blended progress bar — estimate sidecar 3,
  acceptance boxes 2, elapsed vs median 1 — beside its raw signals with visible
  degradation (`— (no estimate)`, `— (not read)`, `— (no history)`) and the
  unblended parsed-event count, ETA/tokens/model/slot row, and a final end frame
  (outcome with its reason, PR link, duration, tokens, model) when the session
  ends, then a clean exit. The gh budget is one upfront call; the PR url is
  fetched only for the end frame. Without a running session the report redraw is
  unchanged, and `--watch-interval` is honored (live defaults to 1s);
  `WatchSpec` gains `MinInterval`/`StopCode`.

- `ec2d3d4` — the drainer prompt teaches post-creation PR-body edits as the REST
  PATCH, never `gh pr edit` (#750): fetch the body
  (`gh pr view <n> --repo <owner>/<repo> --json body -q .body`), strip jq's one
  terminator byte, wrap the corrected file byte-exactly (`jq -Rs '{body: .}'`)
  and PATCH `repos/<owner>/<repo>/pulls/<n> --input payload.json`; this box's gh
  (2.46) dies on the retired projects-classic GraphQL field every edit touches,
  before mutating. The issue-blessed `-f "body=$(cat body.md)"` one-liner is
  taught with its drops-all-trailing-newlines caveat (`--input` preferred), and
  every rewrite re-injects the `Closes #N` line verbatim. Skill and agent docs
  mirror the rule.

- `f822b15` — a plain `factory install` heals this repo's respond unit too
  (#727): the pass re-renders the unit from the current template — a stale
  ExecStart, the #718-style CLI-drift crash loop, is rewritten without the
  `factory respond install` detour — and, when the respond loop is already
  running, restarts it in the same stroke through the #511 idle-guarded
  alignment; a busy queue (a response session in flight) is never killed,
  skipped with a note, and swaps itself to the new binary between ticks. Drain
  and rollup behavior are untouched, and the step stays inert when the respond
  unit was never installed.

## 2026-12-11

- `721b52b` — the deprecated `factory queue <verb>` alias is removed (#705): the
  top-level `factory <verb>` form is the only surface. Bare `factory queue`,
  `factory queue -h` and bogus verbs now answer with the top-level usage on
  stderr at exit 2, with no hint; the alias dispatch, the hint machinery, the
  embedded full help they served (`internal/queue/help.txt`, `queue.Help()`) and
  the alias tests go with them, and docs, the shell-test palette pins and the
  help notes show the top-level form only.

- `fc2bd63` — setup distributes the queue label state machine: missing copies
  are created, byte-identical ones reported as already present, stale
  git-restorable copies refreshed, locally modified or untracked copies left
  untouched — never clobbered; the step runs regardless of --no-install (issue
  #707)

- `5918dbf` — the queue verbs are promoted to the top level (#698):
  `factory run`, `spawn`, `respond` and the rest reach the same drainer surface
  as the old invocations, while `factory queue <verb>` stays as a deprecated
  alias that emits a one-line hint to stderr
  (`queue: 'factory queue <verb>' is a deprecated alias — use 'factory <verb>'`)
  before running the identical code — the bare alias, `-h`/`--help` and bogus
  verbs stay hint-free. The systemd unit templates, the `make install` recipe,
  the help palette and every doc/script referencing the invocations now show the
  top-level form; command-echo headers (`factory list (…)`, `factory show #N`)
  follow the new form, while colon-style service labels (`queue respond:`) keep
  their names. Alias removal is a later issue.

- `9f02f92` — the drainer keeps `needs-human` on queue PRs whose body declares a
  human handoff (#695): a column-0
  `Needs-human: <path>`/`Needs-human: <path>@<blob>` marker the sweeping session
  emits per handed-off workflow file (`oh-patch` prints the block for free, the
  prompt relays it verbatim), enforced by a new handoff sweep right after the
  closing-refs pass — the label is added while the declared blob is missing from
  `origin/<default>` (or, the deletion case, the bare path still resolves there)
  and removed once every declared handoff has landed; marker-free PRs are never
  touched, so hand-applied `needs-human` keeps human ownership.

- `219980b` — new `docs/windows-hyperv.md`: the supported way to run factory on
  a Windows machine is a Linux VM under Hyper-V (gVisor is Linux-only and Docker
  Desktop cannot take a custom runtime), walked through end to end — VM sizing
  and autostart, Docker Engine, runsc registration,
  `make install SANDBOX=gvisor`, the mandatory `loginctl enable-linger` for
  headless user units, and the reboot resilience test.

- `44789c5` — the `internal/triage` install tests are hermetic to the agent
  box's own GitHub-App conf (#690): a shared `scrubAmbientGitHubCreds` helper
  now folds #682's per-test scrub and adds `GITHUB_APP_CONF`, so both
  `TestInstallMissingSourcesGoesManual` and `TestInstallFallsBackToAppFiles`
  blank every ambient credential input — a drainer box exporting
  `GITHUB_APP_CONF` no longer feeds the `appCredentials()` conf fallback and the
  manual-steps rendering plus the openhands-file fallback come out exactly as on
  a credential-free box.

- `6c36457` — gVisor is the install-time default sandbox mode (#699):
  `factory install` renders `QUEUE_SANDBOX=gvisor` from an unset knob while a
  set-but-empty value stays the explicit host opt-out (both docker and host
  remain first-class), and the install preflights the gvisor mode at the
  `writeEnvFile` choke point — `Install` and `RespondInstall` regeneration both
  funnel through it — with `factory sandbox check` (#646) semantics: docker on
  PATH, a live daemon (its stderr plus the `DOCKER_HOST` hint), and the
  effective runtime (`QUEUE_DOCKER_RUNTIME` trimmed, else `runsc`) in the
  daemon's runtime table. A miss dies loudly, before the env file is written or
  a single unit is enabled, with the exact manual steps plus the
  `QUEUE_SANDBOX=` and `QUEUE_SANDBOX=docker` opt-outs; an explicit
  `QUEUE_SANDBOX=gvisor` is preflighted the same way.

- `7afa59a` — the handoff sweep's unreadable-labels skip is pinned test-side
  (#702): `TestEnsurePrHandoffLabelsSkipsWhenLabelsUnreadable` seeds its
  origin-blob manifest with the divergent pin (`handoffOtherSha`) instead of the
  satisfied pin (`handoffWorkSha`), so a regression that probes origin before
  the label read now rings — the probe answers "on origin with different
  content" and the test's existing "on origin" assertion catches it — where the
  satisfied seed let the probe's satisfied answer hide behind the
  unreadable-labels WARNING alone. No production change: the sweep's existing
  ordering (nothing probes before the labels are known readable) is what both
  the retuned comment and the assertions now genuinely pin.

- `1c5e0ca` — make lint degrades gracefully on an egress-restricted box: when
  lint-workflows/lint-dockerfiles cannot fetch their pinned release binary (the
  curl 56 / 403 CONNECT shape) the stage warns on stderr naming the URL and CI's
  gate and exits 0 — a skip, not a pass — instead of dying as a hard setup error
  before later stages (#689). Every other resolve-chain error stays hard exit 2,
  including a checksum mismatch: tampered bytes are not an egress outage.

- `c6c83ac` — `queue install` takes the drain cadence from `timer_interval` in
  the per-repo factory.toml (env override `QUEUE_TIMER_INTERVAL`), a whole
  number of minutes from 1 to 30 that divides 60 evenly so `OnCalendar=*:0/<n>`
  never drifts at the hour wrap (#679). Default 5 renders today's units
  byte-identically; invalid values fail fast at config parse naming the legal
  options; `queue config` gains the row and `queue status` reads the installed
  unit's `OnCalendar` back as the running cadence; the knob is install-time only
  — re-run `factory queue install` to apply.

- `8d7df62` — oc-tokens no longer treats an inherited `TITLE` env var as an
  implicit `--title` filter: the flag is initialized empty next to `DAYS` and
  `SPIRAL_THRESHOLD`, so only an explicit `--title` sets a filter. The drainer
  env injects TITLE (the issue's title), which made every oc-tokens invocation
  inside a queue session print an empty report (#670).

- `2a72011` — markdown lint guard for the prose-wrapped blockquote trap (#663):
  a `>`-led continuation line after plain prose parses as a blockquote
  `prettier --check` passes and `--write` legalizes.
  `opencode/bin/lint-blockquotes` flags the shape on tracked `*.md` (quote
  continuations, fenced/indented code and other deliberate quote positions stay
  exempt), `make lint` and the CI go job run it, the writing rule lands in
  opencode/AGENTS.md and 4 shell cases cover the exits and the tracked-file
  scope

- `d01683b` — drainer prompt gates the pre-ship commit on a compiling tip: after
  the merge-base recheck and before committing, the session builds the fetched
  origin/{{BRANCH}} tip with the pinned toolchain (PATH=/usr/local/go/bin:$PATH
  go build ./... or go vet via the make runner) on a throwaway detached checkout
  (git worktree add <dir>, removed when done); a red tip means drop the drafted
  reconcile commit and rebase onto the next merge-batch tip — never patch the
  red tip, never commit on it (the #656 friction: parallel merges left the
  fetched tip red and a reconcile commit became redundant minutes later).

- `4d2f95f` — `factory queue logs <n>` tails the live session log instead of the
  tiny resume receipt: the log selectors (`newestLogAny`, `newestSessionLog`,
  the per-issue glob and `logIndex.build`) now prefer session logs
  (`issue-N-<stamp>.log`) over companion receipts (`-resume.log`,
  `-review.log`), which fall back only when no session log exists, and `resume`
  stamps the receipt file name in local time like every other live log writer —
  its UTC stamp had made a 158-byte receipt outrank the 490 KB session log of
  the same pass in EST

- `3ae066a` — the gVisor installer lands the tarball's `gvisor-bin/` companion
  sidecar and certifies completed installs: `gvisor.sh` copies the pinned
  release's `gvisor-bin/` binaries (0755) when the tarball carries them — a
  missing sidecar left every `--runtime runsc` container exec'ing 127 while
  `runsc version` stayed healthy — and writes a completion marker only after
  binaries, companions and the `daemon.json` registration all settle; the fast
  path requires the marker and `sync.sh` verifies it as a fourth gvisor layer,
  so the half-install of 2026-12-10 is flagged as drift and healed without
  touching the registered, live daemon

- `7e04728` — make sync now covers gVisor (runsc) end to end: it reports the
  three gvisor.sh layers (pinned binary, daemon.json registration, live daemon
  offering it) and treats a stale registration or a pending docker restart as
  drift, routing the repair through docker/gvisor.sh with FORCE_GVISOR_RESTART=1
  so one sync converges (docker restart included, prod containers bounce via
  restart policies); gVisor is a sync concern only when a runsc binary or shim
  sits in ${GVISOR_BIN_DIR:-/usr/local/bin} or when a queue env file carries the
  exact line `QUEUE_SANDBOX=gvisor`, silent otherwise (SKIP_GVISOR=1 skips the
  component).

- `2b86774` — `docker/gvisor.sh status` / `make gvisor-status`: a read-only
  gVisor sandbox status board reporting pins, host (installed runsc, completion
  marker, PATH), daemon (runtime list + daemon.json registration), per-instance
  sandbox knobs and daemon load, with `[gvisor] aligned` / `[gvisor] drift` row
  prefixes; plain status always exits 0, `status --check` exits non-zero iff a
  row drifted, and every action is a read-only probe — the install path is
  untouched.

- `2f02df9` — the queue label state machine is enforced by
  `opencode/bin/enforce-label-state`: on `labeled`/`closed`/`reopened` events it
  converges the queue labels to at most one state label at a time, last set wins
  — `needs-human` keeps `agent-working` (decision 1), closing removes the
  actives but keeps `agent-done`, reopening evicts all four other state labels
  and re-queues as `needs-triage` (decision 2); removals are blind 404-tolerant
  DELETEs, the reopen POST tolerates 422, and one run applies every removal at
  once so no rule depends on a second event (#678). The workflow wiring arrives
  separately as a handoff patch (GH006 — the factory App token cannot write
  workflow files).

- `33f33c9` — the `internal/triage` install tests are hermetic to the agent
  box's own credentials (#682): `TestInstallMissingSourcesGoesManual` and
  `TestInstallFallsBackToAppFiles` now blank the ambient `GH_TOKEN`,
  `GITHUB_TOKEN` and `GITHUB_APP_KEY_FILE` next to the existing
  `GITHUB_APP_ID`/`GITHUB_APP_KEY` unsets, so a drainer box that exports the
  GitHub-App env resolves no key source of its own and the manual-steps
  rendering plus the openhands-file fallback come out exactly as on a
  credential-free box.

- `4cd853c` — the shell suite pins the `oc-tokens` `TITLE` fix in two ways:
  `new_case` scrubs the drainer-injected `TITLE` alongside the `QUEUE_*` vars,
  and a new `oc-tokens-env-title-guard` case replays the drainer's literal TITLE
  shape against a two-session fixture — the report must stay complete, stay
  byte-identical to a clean run, and write nothing to stderr. The case fails on
  the pre-`8d7df62` script (#676).

- `4e1cb59` — queue drain passes now carry a master lint sensor: once per pass
  the origin master head is resolved and, when the recorded verdict is missing,
  stale (over 24 h old) or for another sha, `make lint` runs in a detached
  scratch worktree (always removed afterwards) and the verdict lands in
  `lint-state.json` in the state dir. A fresh red verdict pauses new drain
  claims (review passes keep running) and `queue status` renders the verdict
  with its age; every probe or staleness failure fails open with a warning, and
  `FACTORY_LINT_SENSOR=off` disables both the probe and the freeze (#666).

- `967a6fe` — `queue status` qualifies the `next pass at <ts>` segment when the
  oneshot dispatcher unit is stuck `activating` past a 30 s grace budget (#665):
  one `systemctl --user show opencode-queue@<slug>.service` probe (ActiveState,
  SubState, ExecMainPID, ExecMainStartTimestampUSec) turns the bare segment into
  `dispatcher busy since HH:MM (<age>[, queue run|queue spawn]) — timer ticks skipped until it exits (next pass at HH:MM may be skipped)`,
  naming the busy process from `/proc/<pid>/cmdline` (legacy `queue run` vs
  stuck `queue spawn`); any probe failure, young (under-grace) spawn or
  unrelated unit keeps today's rendering, fail-open and extra-noise-free — the
  check is report-only, the timer, unit and passes are untouched.

- `ad45388` — the drain pass now repairs the queue's closing references
  mechanically: in the housekeeping block, right after the rebase sweep, every
  open bot PR on an `agent-<n>-*` branch whose body lacks one gets the canonical
  `Closes #<n>` appended — the number is derivable from the branch name, so no
  judgement call is involved. The edit is idempotent: an existing
  `close/fix/resolve`-family reference for the PR's own issue is a no-op across
  passes (a reference to a different issue still gains its own line), the append
  travels as a temp `gh api` REST PATCH payload so multi-line bodies stay
  intact, human PRs and off-convention bot branches are skipped quietly, and
  every failure (list, unparseable body, staging, patch) warns with a
  `queue: pr closing refs:` line instead of failing the pass

- `b01f760` — sync's gVisor auto-fix is gated on passwordless sudo and degrades
  to a warning: when `sudo -n true` fails (agent/cron sessions with no tty),
  fix_gvisor leaves the drift in place, points the operator at
  `make gvisor-install` on stderr and keeps exit 0 instead of hanging on a
  hidden password prompt or dying at the first sudo refusal; with sudo available
  it delegates exactly as before
  (`sudo -n env FORCE_GVISOR_RESTART=1 bash docker/gvisor.sh` — the installer
  keeps owning every escalation and daemon-restart decision) and an installer
  failure degrades to the same warning — a gVisor sync cannot repair never fails
  a sync again (the success line drops the gvisor pin), while every other
  component keeps its exit-1 drift semantics and `make sync --check` stays
  report-only

## 2026-12-10

- `6a3cf14` — `make gvisor-install` run under sudo no longer dies with bash exit
  127: `docker/gvisor.sh` expanded a quoted empty `SUDO` scalar in command
  position when invoked as root (uid 0); `SUDO` is now an array expanded as
  `"${SUDO[@]}"` (zero words when empty) at all seven call sites, and a new
  `gvisor-install-as-root` shell case covers the previously untested uid=0
  branch.

- `abd16d1` — the drainer's claim comment now carries live progress (#656): the
  comment ID captured at claim time is stored in a new
  `issue-<N>-<stamp>.claim.json` sidecar next to the session log, respond passes
  edit that one comment in place with the running estimate and rate-guarding (a
  step change, or at least 5 points of movement, at most one edit per 3
  minutes), done/block freeze the comment with a final line (the done flag is
  persisted before the final patch so a concurrent respond pass cannot overrun
  the freeze line), and a session whose comment ID was never captured or no
  longer resolves is silently skipped — a comment is never guessed

- `ba0c80e` — fix(queue): egressDefaultHosts calls sandboxDockerScript with the
  resolved sandbox/script knobs (#657's three-arg signature left the one-arg
  call site from #659 stale, breaking go vet and go test on master and branches
  above it; fix rides PR #661)

- `7135a8b` — gVisor (runsc) provisioning becomes a make target (#650):
  `docker/gvisor.sh` installs the runsc and shim release pinned by versions.env
  (`RUNSC_VERSION`/`RUNSC_SHA512`), sha512- verifies the tarball, creates or
  conservatively jq-merges `/etc/docker/daemon.json`, restarts the daemon only
  when the registration changes and no session containers are running, and
  `make gvisor-install` runs it; the docs prereq points at the target and 7
  shell cases exercise the script

- `77471ec` — ci(queue): add the missed `sandbox prune` argPin row so
  `TestArgProseMatchesDispatch` holds for the new help section (#658)

- `01412b6` — the egress fence allow-list becomes per-repo config (#649): the
  seven shipped defaults move out of `session-run.sh` into the data file
  `docker/egress-allow-hosts.txt` (`#` comments and blank lines ignored; a
  missing or host-less file aborts the fence run, fail-closed), the
  `egress_allow_hosts` factory.toml key (env `QUEUE_EGRESS_ALLOW_HOSTS`) appends
  per-repo extras additively and never revokes a default, and
  `factory queue config` reports the effective list in an `egress_allow_list`
  row with its source — `default`, `default + file` or `default + env`

- `b99d604` — new `factory queue sandbox prune` reaps orphaned egress fences: a
  `factory-fence-<issue>-<stamp>` network counts orphaned only when it is older
  than 5 minutes with no containers attached, no live docker-run launcher and no
  held slot lock (fail-closed — any probe doubt keeps it), the run pass sweeps
  it as housekeeping, and a reaped fence's CONNECT proxy is stopped first — via
  the session's pidfile verified against /proc, else a gateway-pinned pgrep —
  before the network is removed

- `70af235` — queue grows a sandbox preflight (#646):
  `factory queue sandbox check [--live]` verifies the docker sandbox
  prerequisites — daemon, session-run script, versions.env image pin,
  QUEUE_SANDBOX validity, runsc for gvisor, python3 — prints the exact fix for
  every failure and exits non-zero; `--live` probes the egress fence through a
  real container, and a drain pass that fails its preflight aborts without
  claiming anything

- `dbd3a99` — sync now converges the docker session images to the versions.env
  pin (#647): every `docker/build.sh` run stamps its tag under the
  machine-global state root, so `make sync` rebuilds base and the repo layer on
  a pin bump or a missing image, no-ops while the images match, skips hosts
  without docker, and opts out via `SKIP_IMAGES=1`

- `f1b866e` — `docker/session-run.sh` derives its default image tag
  `factory-queue-factory:<opencode-pin>` from the versions.env OPENCODE_VERSION
  pin (the same derivation `make docker-build` uses) instead of a hard-coded
  2.4.5, hard-failing when the pin file is unreadable or the pin is blank;
  `--image` and `QUEUE_DOCKER_IMAGE` keep beating the derived default, and the
  Go suite pins both behaviors against a mirrored versions.env fixture staged
  with a 9.9.9 sentinel pin.

- `3bfbc21` — `make docker-build` builds the session images (base, then the
  per-repo layer) with the tag derived from the versions.env opencode pin,
  `REPO=` layer selection with filesystem-discovered validation, and docs that
  point at the target; the project Dockerfiles take `ARG BASE_IMAGE_TAG` instead
  of hard-coded base tags.

- `505a88a` — `factory queue install` seeds the sandbox knobs (`QUEUE_SANDBOX`
  plus the seven documented `QUEUE_DOCKER_*` set) into the regenerated systemd
  env file, exactly like the other `envFileKnobs`, so a second install no longer
  wipes a configured sandbox (#638). Seeding is from the install environment
  only: a knob absent at install time is not written and a hand edit does not
  survive regeneration — `docs/queue-drainer.md` documents the semantics and
  stops claiming the knob takes only `docker` (`sandboxValidate` accepts empty,
  `docker` or `gvisor`). `TestInstallSeedsSandboxKnobs` covers the docker and
  gvisor seeds and the drop when the host env is unset.

- `0f4d63d` — timer ticks now dispatch each drain pass into a transient systemd
  unit (`factory queue spawn`), so overlapping ticks run concurrent passes while
  claiming stays serialized by the drain lock and slots stay exclusive;
  `queue status` shows running pass units and `queue uninstall` stops
  stragglers.

- `fee1268` — the drain tick's responder gains an opt-in `flip` signal: each
  pass scans the open-issue list for mapped parent AC boxes — an unchecked
  `- [ ]` line whose last parenthesized group at EOL is a trailing ref group
  `^#[0-9]+(, #[0-9]+)*$`, the mapping the split prompt records (#632) — and
  flips every box whose group is entirely closed in one staged `--body-file`
  edit; unmapped, degraded and unresolvable refs are logged and skipped, re-runs
  are no-ops, the parent gets no comments, and the default `QUEUE_SIGNALS` set
  is unchanged (#633).

- `6200f41` — the split prompt records the parent→child acceptance-box mapping:
  split step 6 (Link from the parent) appends one trailing parenthesized ref
  group — `(#612)` / `(#612, #613)`, the LAST parenthesized group on the line —
  to each mapped AC box line in the parent body, while unmapped box lines go
  untouched and refs are never duplicated or removed; unmatched parent tasks
  land only in the split comment, and the parent-body edit follows the same
  body-edit discipline as the checkbox flips. Golden template, split-prompt
  tests and `docs/issue-splitting.md` updated; the respond-watcher flip is #633
  (#632).

- `87babe4` — microVM sandbox evaluation (#598): `docker sbx` is
  Docker-Desktop-only, while Firecracker runs a contract-mirroring guest session
  unprivileged (716–720 ms lifecycle vs 175–253 ms docker at the same 4 vcpu/8 g
  caps), but with no bind mounts, no session exit status through the VMM exit,
  and no unprivileged egress fence the mode cannot host queue sessions — verdict
  "not yet", five adoption triggers recorded in `docs/queue-docker.md`.

- `b834dd4` — triage: `factory triage install` preflight passed `--repo` to
  `gh repo view`, a flag gh does not define (the repository is the positional
  `[<repository>]` argument), so every run died before the reachability check
  with a misleading app-install error; pass the slug positionally, matching the
  queue `Setup` probe.

- `2cd4988` — `QUEUE_SANDBOX=gvisor` runs the same docker session runner on the
  gVisor runtime: the drainer injects `QUEUE_DOCKER_RUNTIME=runsc` as the
  default (an explicit value wins; docker mode stays flag-free) and the hardened
  profile plus the egress fence are untouched. Registering `runsc` with the
  daemon is a root-only prerequisite, documented with the when-to-choose
  trade-offs and the overhead measurement method in `docs/queue-docker.md`
  (#597).

- `103598f` — queue: group the four responder actions as `queue respond`
  subcommands — `queue respond install|restart|status|uninstall`; bare
  `queue respond` is unchanged, and the flat `respond-<sub>` names are hidden
  outright (top-level usage, exit 2) (#608)

- `583b899` — `queue status` now draws the loading spinner while the snapshot is
  fetched: it clears before the report prints, spins on one-shot runs and the
  initial `--watch` load only (refreshes stay quiet), and
  piped/`NO_COLOR`/`--json` output stays byte-identical with new pins in
  `internal/queue/spinner_wiring_test.go` (#607).

- `0b0b15e` — a dirty queue worktree no longer poisons every claim (#615): the
  claim path probes the slot before `claimIssue` (`prepSlotForClaim`) and
  auto-rescues uncommitted work — a wip snapshot log plus an issue-labeled
  `git stash --include-untracked` — both before the claim and during the reseed
  (`addWorktreeForClaim` retries the rescue once after the stash); a pre-claim
  rescue failure frees the slot while the issue stays agent-ready instead of
  parking it as needs-human, the post-stash refusal distinguishes unreadable
  from still-dirty, and `queue` status marks the slot dirty in the workers line.

- `3b8645d` — Docker queue-session containers default to a new egress fence
  (#612): each session gets a per-session `--internal` docker network plus a
  host-side CONNECT allow-list proxy (`docker/egress-proxy.py`) reached only
  through the injected `HTTPS_PROXY`/`https_proxy` env; unlisted hosts are
  answered 403 before any upstream connection and clients that ignore the proxy
  env are dropped by the network namespace itself. The fence is fail-closed
  (network-create or proxy failure aborts the session with exit 3 before any
  container runs) and the EXIT trap tears down the proxy, port file and network
  on every exit path; `bridge` and `host` stay explicit, loudly-warned
  overrides, the exact allow-list lives in `EGRESS_ALLOW_HOSTS` and in
  `docs/queue-docker.md` with the rationale per host and in-container curl
  examples, and 6 new shell cases cover the fence wiring, both fail-closed
  aborts, the override and the proxy gate.

- `cf7b51e` — Opt-in docker sandbox for the queue drainer: with
  `QUEUE_SANDBOX=docker`, `SessionRun` in `internal/queue` routes the opencode
  launch through `docker/session-run.sh`, keeping the host contract
  byte-identical (dashed stamp naming, `--format json` transcript, `124` timeout
  relay, prompt via `--prompt-file`). Secrets stay out of env and
  `docker inspect` — the App token is minted to a `0600` file and the App key
  mounts read-only. Any other sandbox value dies at claim and launch time; with
  the knob unset the host path is unchanged. Covered by 12 new Go tests and 2
  shell cases; no Docker needed in the test suite.

- `61ab40d` — hybrid issues restructured, never asked about: a session finding
  the #587 shape (work spec in the issue's own body AND a parent of step
  sub-issues) — in its claimed issue or a hard dependency — now applies the
  restructure itself: one new work sub-issue carries the spec (counting toward
  the filing cap of 2), the parent body becomes a pure tracker, sibling blockers
  re-point, the move is recorded in comments, labels untouched. Prompt
  contract + docs + test; closes #611.

- `a8bec35` — `make lint` lints every git-tracked Dockerfile with
  `opencode/bin/lint-dockerfiles`, a strict hadolint pass backed by a
  sha256-pinned hadolint 2.16.1 download cached under the user cache dir. The
  repo's Dockerfiles are fixed or scoped-ignore-cleaned to pass it, and the lint
  is documented in `docs/policy.md`; run by `make lint` locally and by a
  dedicated `dockerfiles` job in CI, and covered by seven new shell-suite cases.

- `6e411f6` — Fix the six zizmor finding groups across the Actions ecosystem
  configs: `persist-credentials: false` on the nine unscoped `actions/checkout`
  uses (the two pushing sites pair it with an explicit tokenized push URL),
  workflow-level `contents: read` with per-job scope in lint.yml, env
  indirection for the measure.yml results push, a SHA pin for the triage
  reusable workflow, a dependabot review window, and the maintained rbubley
  prettier mirror. The `zizmor.yml` suppression list drops to `rules: {}`; the
  workflow files plus that drop ship as a human-applied handoff patch in the PR
  description (GH006 protocol).

- `715d957` — `queue show <n> --tree` renders the issue parent/child (sub-issue)
  graph as plain text: per node the number, the title truncated at 48 runes, the
  state, the queue labels, the body `blocked by` references, the closed-children
  progress and a `done` marker once the whole subtree is closed, with siblings
  sorted dependency-first (Kahn over the sibling blockedBy edges, tie-break by
  sub-issue order). The graph walks batched graphql waves (`subIssues`),
  `ParseBlockedBy` lands in `internal/queue` for #615 to adopt, the show help
  section documents `--tree`, and both the README command table and the drainer
  docs carry it.

- `740dc74` — Apply prettier 3.10.2's trailing commas (JSONC) to
  `.markdownlint-cli2.jsonc`; the rbubley mirror bump in #617 turned those
  commas into a required reflow in CI's all-files prettier run.

- `c5e713a` — Sync `internal/triage/templates/triage-caller.yml` to the full-SHA
  `triage-reusable.yml` pin that 53ff429 applied to
  `.github/workflows/triage.yml`: the byte-identity guard
  `TestCallerTemplateMatchesWorkflow` (the red `go` and `go-race` checks of
  #617) failed while the template still said `@master`, and a triage install
  would otherwise have reverted the pin.

- `8aac51a` — Run the lint-workflows gate in CI as its own `workflows` job: a
  SHA-pinned checkout that persists no credentials plus an empty permissions
  block keeps the job itself zizmor-clean, and the script needs no Go toolchain.
  The policy doc describes the CI wiring.

## 2026-12-09

- `9fc6d9d` — Split sessions file real GitHub sub-issues (connector
  `sub_issue_write` or the REST sub-issues endpoint) and verify them on the
  parent via `has_children`, keep the parent open — no PR and no `Closes #N`
  until its children close — and run a completeness check mapping every task and
  follow-up to a child or an explicit deferral. The rules are operative in the
  drainer prompt and mirrored in `docs/issue-splitting.md` and
  `docs/agent-queue.md`.

- `abd2e9d` — Retire stale conflicts-ledger claims on every drain pass: drop
  claim keys whose PR merged or whose head moved on, preserving in-flight,
  relaunch and UNKNOWN-sighting values on live heads plus the sentinel.
  Fail-open on unreadable, unparseable or truncated open-PR reads; skip `gh`
  while no claim key remains; rewrite the file atomically from the reviewAdvance
  shape. Cover survival, fail-open, gh-skip, canonical rewrite and the full-page
  guard with package tests.

- `b686ee0` — Enrich the drainer claim comment at pickup with the slot,
  worktree, base branch or sha, and logbook path while keeping the reaper
  prefix, and leave a claim-state note on every drain exit — done, blocked, or
  crashed. Cover the claim comment contents and the exit notes with isolated
  queue tests and queue-doc updates.

- `29c3e7f` — Security-lint the Actions ecosystem from `make lint`: new
  `opencode/bin/lint-workflows` audits every `.github/workflows/*.yml` plus the
  Dependabot and pre-commit configs with sha256-pinned zizmor 1.33.1 and fails
  on any finding; existing findings are recorded as scoped, reasoned
  `basename:line` ignores in the root `zizmor.yml` (fixes ride #603).

- `68420ef` — Fix the workflows-lint pin case in the shell suite: the zizmor pin
  override moves from an assignment prefix on the `.` builtin (which rolls back
  in the CI-shaped shell) to a case-scoped `export` in `test/shell/run.sh`, with
  the default check second so `make lint`'s shellcheck stays free of SC2031
  findings.

- `062ffb4` — Add opt-in deletion of an outdated `/usr/local/bin/director` after
  verifying the pinned replacement, avoid redundant reinstalls during cleanup,
  and expose Director health-check failures during sync. Cover cleanup,
  permissions, PATH shadowing, and repeat runs with isolated shell tests.

- `9b78e5e` — Determinize the parallel refill test (a CI `go-race` flake on an
  otherwise green PR): the drain pass refills a completed slot from its own
  goroutine, so with the opencode stub sleeping only on issue #43, #42 and #44
  raced over the single leftover refill and the pinned `slot 0` assertion failed
  ~40% of the time under `-race`; the stub now sleeps on #44 too, making #42's
  slot the deterministic first completion. Test-only; assertions unchanged.

- `40a6c22` — fix the flaky `TestRunParallelRefillAfterCompletion`: the stub
  pinned only #43 as the last completer, so the #42-vs-#44 order stayed a
  scheduler race — when #44 finished first the queue refilled slot 2 and the
  strict "slot 0 refilled" assertion failed (over half of 100 local runs and CI
  master); per-issue sleeps now pin the order 42 < 44 < 43 and the strict
  assertion holds.

- `1cafff3` — pin TestRunParallelRefillAfterCompletion to the one free slot: the
  stub sleeps for #44 too, so only #42's instant completion frees a slot while
  #45 is claimable; removes the completion-order race on the refill line.

- `1b7d791` — the parallel refill drain test is deterministic — the #43 and #44
  stub sessions sleep, so #42's slot reliably wins the post-completion refill
  for #45; drain behavior unchanged.

- `5e7a54a` — give the queue responder a dedicated slot (issue #557): the
  responder now runs behind its own `queue-respond.lock` on a `slot-respond`
  worktree, disjoint from the numeric drain pool (`0..maxParallel-1`) — a pass
  that fills its whole pool never takes the respond slot and vice versa, at most
  one responder session runs beside the drain workers, and
  `factory queue status` reports both pools; the reservation trio
  (`drainSlotMax`, `respondSlotOrder`, `respondReservedSlots`) is deleted and
  the default pool stays at 2.

## 2026-12-08

- `bb3da98` — the queue drainer renders the agent's live plan-step estimate: the
  drain prompt gains an `{{ESTIMATE}}` placeholder and a bullet instructing the
  agent to overwrite an `.estimate.json` sidecar beside the newest session log
  (percent, step text, RFC3339 timestamp) at every plan-step start and finish,
  and the renderers in `factory queue status`, `list` and `queue logs` show the
  `~<p>% (estimate)` segment beside the verified checkbox percentage — advisory
  only, with all existing no-estimate fallbacks byte-identical (#574)

- `888ef36` — add the standalone respond.go backtick guard (issue #559):
  `TestRespondGoParses` parses `../respond.go` outside the queue package, so one
  pasted backtick into the `buildConflictsPrompt` or `buildCIPrompt` raw
  templates fails fast naming the suspect backtick lines near the parser's first
  error; `doc.go` now covers both guarded files.

- `72cd094` — show worker availability in `factory queue status` (issue #548):
  the default output gains a `workers` line with total/busy slots and per-slot
  detail — `#<issue>` or `#<issue> (<session>)` labels stamped under flock while
  a slot is busy, `reserved (respond)` on the respond reserve — plus the
  effective `max_parallel` and its source (`QUEUE_MAX_PARALLEL`, factory.toml,
  default); stale lock files without a holder stay free and a just-claimed slot
  reports plain `busy` until stamped.

- `fd5e648` — refill a freed drain slot within the pass after a completion too
  (issue #568): a `Closes #N` PR opened now frees the slot for the same-pass
  refill that #554 gave to needs-human blocks, still capped at one refill round
  per slot per pass, a refilled task earning no further refill, a completed
  issue never re-picked; the pickup section of docs/queue-drainer.md documents
  the refill for both end kinds.

- `4ce7805` — race-detect the Go suite in CI (issue #490): the lint.yml workflow
  gains a dedicated parallel `go-race` job that runs `go test -race ./...` with
  the runner-shaped setup-go (version pinned from `go.mod`), so a red race fails
  the `go-race` check by name while the plain `go` job keeps its fast signal,
  and the Makefile mirrors it as `ci-go-test-race` (the same runner-env scrub as
  `ci-go-test` with `-race` passed through, documented in AGENTS.md); the whole
  suite stays in scope — a full `-race` run measures 25s — so no per-package
  scoping applies.

- `96417ee` — After a drain task ends blocked for a human (session failed or
  timed out, or no `Closes #N` PR), the freed slot immediately re-claims the
  next `agent-ready` issue within the same pass instead of idling until the next
  timer tick: one refill round per slot per pass, the slot flock never re-taken,
  the refill claim re-taking the pass drain lock; nothing ready, or a lock lost
  to another claim, ends the pickup quietly, a failed refill claim is journaled
  without failing the pass, while the refilled task's own failure still does.

- `bbefa11` — render `factory queue logs` session JSON for humans: each known
  event (step start, text, tool use, step finish, background wait) prints as
  `HH:MM:SS LEVEL message (key=value …)` — timestamps from the event's ms
  `timestamp`, the level derived (ERROR on a failed tool call, INFO otherwise),
  values truncated to 100 runes — while non-JSON lines, tool-echo JSON without a
  known `type`, and truncated trailing JSON pass through unchanged, so `tail -f`
  streaming keeps working (Ctrl-C ends it, partial lines surface on Flush);
  piped output stays plain yet still renders, and `--raw` restores the previous
  raw-JSON view; the producer's event schema is now documented in
  `docs/queue-drainer.md`.

- `a496411` — make `factory queue run <issue>` force by default: the targeted
  run no longer takes the global drain lock and no longer runs the scheduled
  pass's mutative housekeeping (checkout sync, queue-PR rebase, stale-claim
  reap, worktree prune) — an explicit run proceeds while a timer pass holds the
  lock, and the self-healing repair stays with the next scheduled pass; the slot
  pool is the only binding gate (exit 1 when every slot is busy), the per-issue
  guards (open issue, `agent-working` label, empty body, slot, claim) stay
  intact, and docs/help now state the new contract.

- `2a089a4` — `factory queue run <issue>` runs a single issue in the foreground:
  an optional bare issue number takes exactly that issue immediately, streaming
  its output live, without the `agent-ready` gate, while the open-issue,
  working-label and slot-pool checks still apply before the claim, which stays
  behind `-v`; `RunTargeted` sits beside `Run` (`Run(e)` untouched) and the
  dispatcher pre-validates with the shared `RunIssueArgError` so a malformed
  argument keeps the context line as the first thing on stdout.

- `0e4dd35` — Add the `review-fallback-verdict` eval task: a fixture session
  hides the `review` agent and must recover the review round through the
  documented fallback — spawn a `general` subagent fed
  `opencode/agents/review.md` and record one final verdict in `review-round.md`.

- `edc9902` — fold the `cmd/factory` and `internal/triage` user-facing output
  into the `internal/theme` roles (issue #541): `dieStderr` gains per-line
  `Alarm` spans that keep `usage:` lines plain, the changelog and triage `say()`
  surfaces map to `Alarm`/`Blocked`/`Done`/`Dim`, `runTriage` carries `e.HUD`
  across `queue.WithTarget` so retargeted runs keep their palette, and
  `triageWriteStepSummary` takes the env its spans need; usage/help text stays
  plain-greppable and piped, redirected and `NO_COLOR` output stays
  byte-identical across all 17 dispatch surfaces.

- `c920bf6` — fold the queue's ad-hoc ANSI into the `internal/theme` roles
  (issue #540): the log palette, its gate and its tests give way to
  `theme.Palette`, `theme.For` and the pre-existing `Env.HUD`; piped, redirected
  and `NO_COLOR` output stays byte-identical while forced-TTY codes remap to the
  steampunk ramp (dim Fer 240, ok Laiton 178, warn Cuivre 173, err Brique 124);
  `watchClear` remains the one named escape.

- `af2c6f8` — Approve option A of #413: split the queue fixture `pathDir` into
  `<TempDir>/stubs` (PATH only) and an env data root at `filepath.Dir(stubs)`,
  with product-visible paths byte-identical to the old layout. Helper dirs now
  hold only executables, so the documented bite — `mkdir pathDir/opencode/bin`
  dying "not a directory" against the opencode stub file exactly where the
  product builds `<RepoDir>/opencode/bin` — is structurally impossible. The
  triage sibling keeps its single-dir layout (comment-only, executables today,
  data elsewhere), and future directory layouts under PATH must adopt the queue
  split.

- `06dba14` — accept a `{{BT}}` placeholder in `promptTemplate`, expanded by
  `buildPrompt` into the rendered backtick byte, so prompt authors can mark
  inline-code spans without breaking the raw string (#371)

- `269b649` — port the changelog fold to `factory changelog aggregate`
  (internal/changelog): byte-identical fold output, same warnings and prettier
  semantics, zero new dependencies; delete `opencode/changelog.sh` and its 12
  shell fold cases; `make changelog` runs the Go subcommand; the workflow step
  swap ships as a human-applied patch.

- `365fc9b` — Add the #226 rule to the agent-task template (both copies,
  mirror-sync tested) and the queue docs' triage paragraph: acceptance criteria
  that pin expected CLI output must express positions as relative order or
  ranges ("tagline before usage"), never absolute line numbers, which drift on
  render changes.

- `54231dd` — extend the promptguard backtick guard to `review.go`'s
  `buildReviewPrompt` raw template (issue #392): the new `TestReviewGoParses`
  standalone-parse hint names the suspect backtick lines next to the parser's
  first error, a shared `parsesStandalone` helper now serves both guard tests,
  and the guard keeps reporting with a plain failure while `internal/queue`
  cannot compile.

- `757ded9` — the respond conflicts pass now observes GitHub's UNKNOWN merge
  state instead of trusting one transient read: an unseen head records an
  `unknown:<n>` sighting marker and only a third pass on the same head sha
  claims the PR as a conflict candidate, with real watermarks (in-flight,
  relaunchable, exhausted) still skipped untouched and a confirmed DIRTY/BEHIND
  read launching immediately (#478); conflict and review launches now also drop
  a stale `needs-human` next to `agent-done` in the same relabel, so a parked
  closing issue rejoins on the next head without a manual relabel (#478)

- `91719f0` — schedule the weekly queue spend rollup: `factory queue install`
  now also lays down the read-only `opencode-queue-rollup@.service` and
  `opencode-queue-rollup@.timer` systemd user units (default-on and idempotent;
  weekly `OnCalendar=Mon *-*-* 06:00:00` plus `Persistent=true`), running the
  landed `factory queue rollup` against the queue state root and appending the
  report to the state root's `rollup.log`, beside `costs.jsonl`; `queue fix`
  refreshes the rollup units and restarts their timers, `queue uninstall`
  removes both files, an absent or empty costs log stays a quiet no-op exit, and
  docs/help spell out the schedule — nothing is ever posted upstream.

- `9882619` — The §1 logbook gitignore recipe is now worktree-safe and
  idempotent: it resolves the shared exclude with
  `git rev-parse --path-format=absolute --git-common-dir` (a worktree slot's
  private `info/exclude` is never consulted for ignores), guards the append with
  `grep -qxF` so reruns never duplicate lines, and documents accumulated
  duplicates as harmless with a one-line `sort -u` cleanup
  (`opencode/agent_sssm_instructions.md`, #206).

- `a543762` — enforce the stubbed-scripted boundary mechanically: the new
  `opencode/bin/lint-stubs` guard, wired into `make lint` and the CI go job,
  fails when a tracked Go file seeds a `*_STUB_*_OUT` marker that
  `opencode/stubs.list` does not claim, or when a claim names an `opencode/bin/`
  script no `test/shell/run.sh` case exercises (#401).

- `a751d3f` — queue pre-creates opencode's startup subdirs bin/log/repos and
  ships the ready-to-file upstream startup-race report (#252).

- `ab37278` — sync `opencode/AGENTS.md` with the tool-free `@review` contract
  from #375 (issue #486): the fallback sentence now says to pre-stage the review
  artifacts in the invocation — paste the diff, touched tests, fixtures, and
  measurement output, and verify against the pasted artifacts only; the
  mechanical-verification sentence drops the read-only shell-probes claim since
  the reviewer's tool contract denies bash and measurements are parent-run.

- `bd2b021` — wire the spinner into the queue commands (#542):
  `factory queue list`, `run`, `respond --once/--watch` ticks, `setup` and
  `install` now animate `internal/spinner` on stderr while they work — gated on
  TTY and `NO_COLOR` so piped or redirected runs stay byte-identical, paused
  around every tick print so lines never interleave with frames, erased cleanly
  on completion and failure, and never reaching session logs or progress streams
  (pinned by `internal/queue/spinner_wiring_test.go`).

- `cd02550` — Add the `make count-node-subtests` target: from a captured run's
  log (`LOG=<file>`, else stdin) it reports the strict col-0 `ok N -` subtest
  count plus every per-suite `# tests`/`# pass` footer, reproducing
  test/README.md's documented recipe without hand-typed greps — mid-run loose
  counts absorbing go-test's `ok  <pkg>` lines were #236's diagnosed drift. The
  target never runs the suites; the README now names it the preferred method.

- `d79c44c` — Queue sessions now plan in the task tracker: the drainer prompt
  carries a tracker contract (exactly one item in_progress at a time, an item
  completed only when its work is implemented and verified, immediately back to
  in_progress on rework), with the planning skill's prose plan as the fallback;
  prompt phrase pins and a pin on `experimental.todo` in the shipped opencode
  config guard the contract against silent regression.

- `d93782e` — Wire the `-update` flag through `checkGolden` so the two
  review-prompt golden tests can rewrite their goldens from rendered
  `buildReviewPrompt` output; the compare-only path is unchanged and the flag
  description in `prompt_test.go` covers both targets.

- `efb6a21` — `factory queue logs` renders multi-line text messages verbatim —
  line breaks and interior indentation preserved, timestamp head on the first
  line only — and flattens multi-line `key=value` extras (including step-finish
  `reason`) to one line; raw values stay available via `--raw`.

- `fdd4315` — `make test-go PKG="./pkg ..."` runs a Go-test subset under the
  make-level runner env — pinned toolchain first on PATH, home bins scrubbed,
  XDG defaults, every `QUEUE_*` var unset — so a drainer session needs no
  hand-pinned env; `make test PKG=...` routes to the same target, bare
  `make test` still runs the full suite (`test-full`), and `ci-go-test` shares
  the define verbatim.

- `7018d5c` — the repo's own `factory.toml`: the canonical `factory setup`
  scaffold with `max_parallel = 3` active, raising this repo's drainer from the
  default 2 to 3 concurrent agent per-pass sessions.

- `07d3ef7` — Add `internal/spinner` (#538), the terminal-feedback component the
  cabling slice will wire into long-running `factory` commands: a braille frame
  line to stderr only, under the theme gate (interactive TTY, `NO_COLOR` unset —
  via `term.IsTerminal` through a stubbable `Probe` var, no second gate). A
  clean erase on `Pause`/`Update`/`Stop` leaves no residue, and `Pause`/`Resume`
  let callers print their own output without frames interleaving. Gated off it
  is inert — zero bytes, every method a safe no-op.

- `0a91b6e` — Recover stale slot worktrees instead of wedging the slot forever
  (#537): a leftover worktree made every later `git worktree add` die with
  "already exists", parking the claimed issue needs-human before any code was
  written. The sweep and the claim-time fallback now classify the stale dir
  (registered vs orphan, readable status) and clear it safely — a chmod walk
  first tightens read-only build caches so `os.RemoveAll` cannot fail silently.
  Uncommitted work is never wiped: a dirty slot is kept during the sweep with a
  WARNING, and at claim time the drainer snapshots the dirty status and diff
  into the log dir, labels the issue needs-human and comments the snapshot path.

- `e6fe9ef` — Make the `factory queue status --json` tests hermetic against live
  factory sessions: `TestRunStatusJSON` pgrepped the process table for
  conflict-session fingerprints, so the drainer's own box listed its running
  session (PR #409, head sha) and the bare-JSON assertion raced with the
  workload under test. The test now runs the probe with an unlaunchable
  `Env.Pgrep`, the seam `conflictSessionsRunning` itself provides.

- `b85faa1` — per-repo `factory.toml` queue config: five knobs (`max_parallel`,
  `model`, `signals`, `conflict_max_attempts`, `timeout_seconds`) with env var >
  file > default precedence, fail-fast strict parsing, `factory setup`
  scaffolding and a `factory queue config` display verb.

- `eadaacb` — Document the canonical theme role→meaning mapping (#539): the
  `internal/theme` package doc comment and a `docs/theme-styleguide.md` mirror
  pin one role per meaning as `status` and `list` render it (Or heading, Accent
  working, Laiton done, Cuivre blocked, Brique alarm, Bronze stamps, Fer dim,
  Wave rule), with the inspected call sites named. New zero-palette-safe
  per-role helpers (`Heading`, `Working`, `Done`, `Blocked`, `Alarm`, `Stamp`,
  `Dim`, `Rule`) wrap one string in a role's code with the Reset after; call
  sites are untouched, so all output stays byte-identical.

- `23d545d` — fix: the conflict launch announce says "resolving with master and
  pushing the merge to the branch" — the merge and plain push the conflict
  session actually performs (its prompt forbids rebase and force-push);
  "force-pushing the branch" described a mutation no conflict session ever ran
  (#407).

- `99d3a88` — queue: pin the `RelabelIssue` read-failure degradation as a PO
  decision (#405): the doc comment now carries the no-retry / no-abort /
  no-fallback rationale and a map of all seven direct call sites, and the
  read-failure test pins the shape — one view, one edit, no removals, no
  fallback comment.

- `fa149b3` — fix: `TestBuildPromptPassedOnPersisted` now passes the stamp
  argument to `buildPrompt`; the 5-arg signature from the passed-on persistence
  change had left the `internal/queue` test package uncompilable on master.

- `d8e5657` — fix: the missed buildPrompt test call site takes the new `stamp`
  argument — `prompt_test.go:314` (TestBuildPromptPassedOnPersisted) was the
  only call site not updated by the per-session logbook change, so
  `go vet ./...` and the test build failed on master; the test now passes a
  synthetic stamp like its siblings and vet is green again.

- `d74e4d0` — repair the master-red `TestBuildPromptPassedOnPersisted`:
  `buildPrompt` gained the session stamp argument with #369 and the test still
  called it with four arguments, breaking the build.

- `b16f68f` — refuse to clobber dirty slot worktrees: slot provisioning probes
  `git status --porcelain` before wiping or re-adding a slot, and a dirty
  worktree returns a `dirtyWorktreeError` instead of destroying staged, unstaged
  or untracked session work. The drainer unclaims the issue back to agent-ready,
  the review path skips its PR, and no foreign ref is checked into a dirty slot.

- `1a539be` — a freshly installed factory binary lands on the running respond
  service without a manual restart (#511): `make install` runs the new
  `factory queue respond-restart` (restarts it lock-guarded, only while the
  queue is idle, and never fails without systemd), `respond-install` restarts an
  already-active unit right after enabling the new one, and the watch loop
  itself quits between ticks when its own binary was replaced so
  `Restart=always` brings the new one up

- `58bbb21` — The drainer reserves one slot pool slot for respond signals
  (conflicts → CI → reviews): a drain pass claims at most
  `QUEUE_MAX_PARALLEL - 1` slots, and a respond tick takes the reserved highest
  slot first before falling back to a free drain slot, so drain sessions can no
  longer occupy every slot and starve the responder (#516). At
  `QUEUE_MAX_PARALLEL=1` nothing is reserved and the old serial behaviour is
  kept. The respond tick also stops swallowing a signal's fall-through output:
  when a PR is claimable but no slot is free, the tick names the PR
  (`queue: respond: no free slot for PR #N — the next pass retries`) instead of
  a bare "no actionable signal".

- `416d80b` — Batch the queue reap's claim-evidence lookup into one graphql
  round-trip: `reapStaleIssues` used to shell out per working issue — up to two
  REST calls each (`gh api …/events` for the label age,
  `gh issue view --json comments` for the claim age); it now sends one aliased
  document in the #447 style asking for both, so the `gh` call count drops from
  up to 2N to one. The node traversal stays bounded at 100 x (50 + 1) = 5,100 of
  GitHub's 500,000 cap (guard tests pin the balance and the budget), and when
  the lookup fails the reap prints a visible WARNING and leaves every issue it
  could not resolve alone. Session-log and live-session evidence is still
  resolved locally before the call and never sent to graphql.

- `402a2f0` — perf: `factory queue list` folds each done row's linked pull
  request fetch into the one batched graphql call (#500): done issues join the
  aliased `issue(number: N)` document with a `CONNECTED_EVENT` timeline reduced
  to url, state, createdAt and mergedAt — the per-row
  `gh pr list --search "Closes #N"` rest calls are gone and the `done` date
  rendering stays byte-identical; the batch and its timeline windows are capped
  at 1000 · (1 + 50 + 50) = 101000 nodes, pinned by a budget test.

- `efebb10` — warn on changelog fragments whose filename hash is no longer
  reachable from origin/master or HEAD (typically a rebase after the fragment
  was minted): the fold prints one stderr warning per stale fragment and still
  completes. Document the rebase re-mint convention in `opencode/AGENTS.md`
  (#410, #418).

- `42e041e` — The `internal/testgh` gh stub now validates graphql documents
  before serving canned fixtures: string-aware brace/paren/bracket balance, the
  `{`/`query`/`mutation`/`subscription` parse minimum, and selection node counts
  checked against the 500000 budget (#504), so #496-class batched-graphql
  regressions fail their tests instead of reaching the real API. A rejected
  document exits 4 with one exact stderr line, and only a `query=…` value
  following `-f` is treated as the document.

- `10a8f31` — `queue show` renders from one batched graphql snapshot: the
  linked-PR line and the needs-human/broken-since timestamps come from the
  issue's timeline and cross-references in a single call, with the old REST
  lookups kept as a loud fallback on graphql failures (#503).

- `57656a8` — `prReviewInputs` fetches a pull request's reviews, review-thread
  comments and conversation comments in one graphql round-trip instead of three
  paginated REST calls; the hydrated TSV stream keeps its shape (byte-equality
  test against the former jq filters), the error contract is unchanged, with
  fresh caps documented and a node-budget test under GitHub's 500k traversal
  ceiling (#502).

- `5ed575f` — the list screen's batched timeline graphql query now spreads
  `... on LabeledEvent` (GitHub rejects selections made directly on the
  `IssueTimelineItems` union), and `labeledTimelines` checks gh's error and the
  `errors[]` body, degrading to the nil-index fallbacks instead of silently
  blanking the broken/armed columns (#499).

- `5623a86` — drainer: persist session WIP on green review (#428) — the drainer
  prompt's session contract now commits and pushes the dated topic branch as
  soon as the review verdict is green, before any long-running background step;
  a wiped or interrupted slot recovers by a plain branch checkout, no
  `git fsck --lost-found` hunt, and `/tmp/opencode` stays the canonical draft
  location. The provisioning guard against wiping or re-provisioning a dirty
  slot worktree is split to #505.

- `b171a5d` — Fix the batched `factory queue status` query from #496: the format
  string was missing a closing brace and the traversal asked for up to 1,000,000
  nodes, so production silently fell back to the ~75 s REST fan-out. The query
  is balanced and the review window (last:50) fits GitHub's 500k node cap; guard
  tests pin the brace balance and the node budget (live: 1 `gh` call, ~1.9 s).

- `c805b57` — Speed up `factory queue status`: one batched GraphQL round-trip
  replaces the per-PR REST fan-out, rehydrating the jq @tsv rows in Go with
  byte-identical output (9-PR queue: ~70 s of sequential `gh` calls before).
  Parse or response errors fall back to the REST path; review, comment and
  closing-issue windows are capped (last:100, last:50, first:5) where REST
  paginates.

- `a26a19c` — steampunk terminal HUD phase 3: the brass wave rule glides one
  color per watch tick, each render advancing `Env.WavePhase` to shift the
  21-rune sweep through the palette ramp; the shared rule now lands under the
  `queue list` header. Zero palette, non-TTY and `NO_COLOR` keep today's exact
  bytes.

- `2630688` — steampunk terminal HUD phase 2: the `queue list` header, section
  labels and issue rows plus the `queue:` context line colorize through the
  shared `e.HUD` palette (working accent, ready gold, done laiton, human brique
  alarm, issue numbers and timestamps bronze); zero palette, non-TTY and
  `NO_COLOR` keep today's exact bytes.

- `577952d` — steampunk terminal HUD phase 1: a new `internal/theme` package
  carries the shared 256-color palette; the Go banner and the queue status
  colorize through it while non-TTY, `NO_COLOR`, pipe and JSON output keep
  today's exact bytes.

- `98bcd29` — review session launches now announce themselves like conflicts
  launches: a terse `queue: review: drainer is on it` PR comment plus the
  closing-issue `agent-done` → `agent-working` swap (undone before the failure
  routing, restored at settle), which also makes `rebaseOpenPrs` skip the branch
  while the session runs; CI fixes stay silent (#406).

- `172e234` — fix the `go test -race` red on master from issue #472:
  `TestFollowOutStreamsColored` read its `bytes.Buffer` on the test goroutine
  while `FollowOut`'s exec copy goroutine wrote it; the test now owns a
  mutex-guarded `lockedBuffer`, so the race detector is quiet — no production
  change to `FollowOut`'s streamed-output ordering.

- `ce1dc37` — fold the review-parallel-to-verification ordering into the drainer
  session protocol: the change review (@review, or the #314 general-subagent
  fallback) launches concurrent with the test-subset and linter runs — never
  serialized after the green run — and the first commit waits for the verdict,
  with the #284/#375 reviewer–builder pairing stated (the reviewer reasons over
  the diff's files read-only, the build agent owns the verification and attaches
  the mechanical measurements to the review prompt) (#412).

- `eb50e5d` — triage: clear case-variant priorities on grant (#404) — priority
  recognition is case-insensitive when a canonical grant swaps other labels on a
  pile issue, so externally-written lowercase (`p2`-style) strays no longer
  survive every future grant forever; grants stay canonical and the validation
  allow-list is unchanged.

## 2026-12-07

- `2faa605` — settled ci/review sessions now post the per-session usage report
  (the fenced `oc-tokens --title` output) on the closing issue, like conflicts
  already did; the label restore and the launch announce stay conflicts-only
  (#327)

- `1c8af71` — the queue prompt makes the passed-on features list durable: the
  session keeps a `## Passed-on features (PO queue)` section at the end of the
  issue body and reloads it on resume, so a retried session finishes the PO
  review instead of starting empty (#279).

- `67b1ee1` — scope the agent-queue SSSM logbook per session: drain prompts
  point queue sessions at their own `.opencode/STATE-<issue>-<stamp>.md`
  (pairing with the session log's stamp) and ban them from the shared
  `.opencode/STATE.md` interactive sessions own; SSSM rule 1 documents both
  namespaces and the `.git/info/exclude` family (#363).

- `e44dd84` — make `@review` tool-free: the parent pre-stages the diff, touched
  tests, and fixtures in the subagent prompt (`git diff
  <base>...HEAD`, plain `git diff` for uncommitted work), the review
  agent definition denies every bash invocation and verifies against
  the pasted content only, unverifiable items become `Unverifiable:`
  notes for the parent instead of REQUEST CHANGES, and test runs are
  requested from the parent (#375).

- `461c6ec` — document the GitHub App's CI-read permissions: grants of Checks +
  Commit statuses (read-only) are owner-only, with the exact steps, the
  `gh pr checks`/commit-status verify flow and queue-session behavior until
  granted (issue #344).

- `ed90421` — the drainer prompt makes issue dedup a hard pre-create step: no
  search run, no issue filed. Before every `gh issue create` the session
  performs — discovery, friction, PO review, a split's sub-issues — it searches
  the repo's open issues for near-misses (`gh issue list -S "<keywords>" -L 20`)
  and pastes the query plus the considered/rejected near-misses into the issue
  it files. Filing is also capped per session: at most one discovery issue and
  at most one friction issue; anything past the cap is recorded on the passed-on
  list, marked with its kind, and rides the summary comment where the weekly
  triage digest ranks it (#387)

- `a209856` — accept the closure-audit verification rule in
  `docs/queue-drainer.md`: an audit comment may close an issue only when the
  artifact it claims is verifiable in the tree at the audit's time, and
  corrections append as new comments instead of rewriting the audit (#366)

- `5741e20` — rename the eval/profiles per-task marker for below-threshold runs
  from `FAIL` to `SCORE` (passing tasks keep `PASS`), so `grep FAIL` over a
  green `make test` log stops false-positiving red while the id, score, tokens
  and cost stay on the line (#260).

- `c5c7a2b` — fix queue-PR blindness and rebase-conflict parking: match any
  rendering of the bot login (`app/…`, bare, `[bot]`) when filtering the
  drainer's own PRs and comments, default `BotUser` to
  `mlhamel-factory-agent[bot]`, and keep rebase-conflict issues `agent-done` so
  the conflict session resolves them — only exhausted attempts park
  `needs-human`.

- `094bc46` — `go test ./internal/queue` no longer leaves
  `internal/queue/.local/state/gh/device-id` behind: the stateless
  `gh --version` prereq probe spawns gh with HOME plus the XDG homes pinned at a
  throwaway dir under `os.TempDir()`, so a hostile test window (`HOME` unset,
  `XDG_STATE_HOME` set-but-empty) can no longer make gh resolve its state
  CWD-relative; GhApp keeps the inherited env (#374).

- `959f873` — validate `labels-<n>` stub fixture shape at write time:
  `testgh.WriteStubData` now requires every `labels-` fixture to carry gh's
  `issue view` response shape (an object whose `labels` is an array) and fails
  the test naming the offending file, closing the #325 failure class where
  array-shaped seeds made `jq` error silently and `RelabelIssue` see empty
  labels

- `0c09fa2` — docs-only fix for #236's "84 vs 88 node subtests" variance: the
  count never varied — 84 was a mid-run snapshot of the node phase and 88 folded
  four go-test `ok  <pkg>` lines into a bare `grep -c '^ok '`. test/README.md
  gains a "Counting subtests" section and the root AGENTS.md a Tests-and-lint
  bullet, both teaching the strict `grep -cE '^ok [0-9]+ - '` pattern: node
  subtests are the col-0 `ok N - <name>` lines, a count taken mid-run only
  reflects finished phases, and the per-suite `# tests`/`# pass` footers are the
  authoritative totals — so a moving strict count means code moved, and a bare
  count moving by exactly the number of Go packages means the grep was loose

- `1e5d622` — the eval repo-cleanliness guard stops tripping on mid-run
  `changelog.d` fragments and now reports where it tripped: `changelog.d` is
  exempt by default (a session writing an uncommitted fragment while `make test`
  runs failed the task despite score 1.00), `EVAL_GUARD_IGNORE` extends the
  exemption with comma-separated glob patterns (`notes` covers the subtree, `*`
  stays in one path segment, `**` crosses them), and the FAIL line itself
  carries `guard-trip: <changed paths>` in `eval/run.mjs` and `measure.mjs`
  instead of a far-away TAP comment (#242)

- `28b1ad0` — fold the #244 push verification into docs/queue-docker.md:
  credential go/no-go is verified — a hardened container session pushed the
  throwaway branch through the in-image gh-app-token credential helper (2s wall,
  2026-12-07) — and image tag literals (session-run default, per-project FROMs,
  doc examples) sync to the versions.env 2.4.5 pin.

- `49af176` — give the run-pass output helpers explicit contracts:
  `containsLine` becomes `containsWholeLine` with the whole-line-only rule in a
  doc comment, a new `containsFragment` covers stable prefixes whose line tail
  varies between runs, the output-trace `strings.Contains` fallbacks route
  through it, and their failures show the expected fragment next to the actual
  output (#259)

- `573f77f` — every `# arguments:` line in `internal/queue/help-cmds.txt` leads
  with the controlled vocabulary — `ignored`, `rejected` or `required: <arg>` —
  with the human prose kept after the keyword, and TestArgProseMatchesDispatch
  now classifies on the leading token only, failing with the offending
  `help-cmds.txt` file:line when a line's keyword is unknown or contradicts the
  dispatch table (via #239)

- `684642b` — harden the issue-body round-trip verify so a failed or empty `gh`
  capture can never byte-compare as a match: run `gh-app-token gh` from the repo
  checkout (or pass `-R`), assert the staged file is non-empty with `[ -s ]`
  before the compare, keep `gh` exit-status errors from reaching `cmp` (`set -e`
  / `&&`), and treat empty captures as failed runs to redo. The recipe lives in
  `docs/agent-queue.md` and the drainer prompt template; a new prompt test pins
  the guards.

- `7e1d9dd` — docker/session-run: a `--dry-run` session writes a mode-0600
  placeholder token file instead of minting a real one through gh-app-token,
  keeping the printed /secrets/gh-token:ro mount line identical without burning
  a one-hour token mint per preview (via #246)

- `93a6948` — add `opencode/bin/lint-renames` and `opencode/renames.list`: a
  fast grep lint wired into `make lint` and the CI go job that fails with
  `path:line` hits on stale invocations of the #135-removed `queue-drain` names,
  with an `allow` list exempting historical prose (issue #178).

- `a302921` — new `docs/policy.md` lays out the repo's policy layers — guidance
  (`AGENTS.md`), tool permissions (`opencode/opencode.json` + `policies`),
  GitHub enforcement (the `base` ruleset) — each with its home, enforcement
  strength, and limits; `AGENTS.md` states it is guidance only and links instead
  of carrying deny lists; `policies` verification on opencode 2.4.5 folded into
  `docs/threat-model.md` (52 permission + 28 policy rules load, deny sets mirror
  1:1); the ruleset's actual settings and the CODEOWNERS keep-decision recorded.

- `c58ca0f` — queue: batch the list render's "since" lookups into one
  `gh api graphql` call per `List()` run, replacing the per-row
  `…/timeline --paginate` REST calls for the human/ready rows (issue #447);
  `queue show` keeps the REST per-row timelines.

- `b5d88cc` — `queue list` stops spawning gh sequentially: the 4 per-section
  issue-list queries merge into one fetch with local label bucketing, the
  per-row body/pr/timeline calls run in a bounded errgroup pool (limit 8)
  writing index-addressed slots, and LogDir is read once per run — 57 s to 5 s
  on this repo, render byte-identical (#446)

- `f2f8b08` — session runtimes no longer inflate on non-UTC hosts: the log-name
  stamp is written in local wall-clock time and is now parsed with
  ParseInLocation into `time.Local` instead of `time.Parse`'s implicit UTC, so
  `queue status` renders `session for N min` as the true wall-clock gap (#415)

- `217ae43` — sessions get a claim re-check guardrail: the drainer prompt and
  the queue docs now say to re-fetch the issue state, labels and open PRs
  referencing it at claim and again before the first commit, skipping when the
  issue is closed, agent-working under another claim, or referenced by an open
  PR; on mid-flight detection rebase and strip or drop (#263)

- `902c0cf` — `factory queue status` (human + new `--json`) now surfaces active
  conflict-session watermark claims (`<pr>#:<sha>`), running conflict sessions
  (with their `sessionTitle`), the previous settle outcome, and stray sessions
  no claim accounts for.

- `5a5227f` — triage: the Monday digest gains a burn-down section (#388):
  created/closed/net counts from `gh search` at run time, the open-issue trend
  against the previous week's snapshot (carried in a hidden token on the digest
  issue), and a verdict flagging two consecutive growth weeks. Searches that
  fail or hit the 1000-result API cap skip the section with a warning instead of
  posting understated counts.

- `04cc3e7` — the queue drainer's filing bar is raised: a session files at most
  2 new issues — discovery + reflection + PO review combined — and only findings
  that clear the bar (the work is blocked, it is a bug with a reproduction, or
  the human explicitly asked); everything else lands as one-line Observations
  entries in the pull request body, and split sub-issues (#270) do not count
  toward the cap (#455)

- `e629d86` — shell-suite iteration got its own make target and loses the FILTER
  env trap: `make test-shell` runs only unit.sh + run.sh (skipping the node/go
  stages) and forwards an optional FILTER to run.sh positionally
  (`make test-shell FILTER=x`, env FILTER works too, while `export FILTER=` in a
  bare run.sh invocation is silently discarded — the usage block and
  test/README.md now state it) (#228)

- `3e4e908` — when the shell suite's self-snapshot guard fails because a mid-run
  edit diverged live `run.sh` from the in-flight suite snapshot, it now prints a
  one-line hint beside the FAIL (next to the kept-sandbox path), and the
  suite-self-snapshot contract case replays that observed state
  deterministically, asserting the failure and the hint (#227)

- `8c2c748` — the changelog-fragment section pins the hash-minting order —
  rebase-then-hash-then-fragment: rebase onto latest `master` before the change
  commit is created, then commit the change, then take the hash, then write the
  fragment; when `master` moves after the fragment commit, re-create the
  fragment (filename and entry lead) under the new hash and amend the branch-tip
  commit (#180)

- `1954b5d` — the merge-commit, CI-fix and review prompts ask for the repo's
  documented test subset with CI as the full-suite gate, matching the drain
  prompt reword from #276 and the #62 second-velocity finding that agents were
  paying an implicit full suite CI already runs

- `945dd58` — queue: a drain or review pass whose `QUEUE_MODEL` is unset prints
  one say-line noting that sessions run on the default model and are billed as
  such; passes that cannot proceed (lock contention, unsynced checkout) stay
  quiet, and nothing changes about model selection

- `d5a6516` — `drainSetup` now populates `STUB_OPENCODE_LOG` (default
  `pathDir/opencode.log`) alongside `GH_STUB_LOG`, so run-pass hook tests can
  assert on the opencode stub without an explicit `t.Setenv` of their own (the
  failure mode that cost PR #301's first run of
  `TestRunPassTriageHookPreemptsDrain` a debug cycle); the one hook test that
  overrode it with the same default drops the explicit set

- `07063f9` — the promptTemplate raw string is guarded against backticks: a
  one-line comment above the const warns that a single backtick terminates the
  string and breaks the file, and internal/queue/promptguard parses prompt.go
  standalone so a pasted backtick fails with a self-explanatory message while
  the queue package itself cannot compile (the #297 compile-error round-trip)

- `2c7e985` — measurement tasks name their methodology: the drainer prompt and
  the agent-task template instruct the agent to time with bash `SECONDS`, the
  tool's own `Finished`/summary line, `grep -c` suite counts and the runner's
  list mode, and never to rely on `/usr/bin/time`, which is absent on the
  drainer host (the #62 second-velocity failure)

- `8993f83` — the planning skill documents its fallback for harnesses without a
  task-tracker tool: headless queue sessions present the plan in prose (one
  concrete verifiable step per item in dependency order, exactly one step in
  progress, `completed` only when verified, revised immediately on new
  information, statuses never batched) and still never block on plan approval;
  attended sessions using the fallback still wait. The attended-session protocol
  is otherwise unchanged (#275, #336).

- `072cbec` — pickup checklist gains a repro checkpoint: before implementing a
  bug report the session re-runs the issue's repro on current `master` and
  records whether it reproduces, and when the issue's stated mechanism diverges
  from the observed one the PR body and the issue's summary comment correct the
  record (adopted from the #264 pickup reflection, #315)

- `4019f00` — the review-fixture harness trap is documented: stubPath states
  loudly that the PATH dir doubles as RepoDir/LogDir and hosts stub files at its
  root (pathDir/opencode), so a fixture needing a real directory layout keeps
  building a standalone TempDir and repointing e.RepoDir, as stubOcTokens does
  (#329)

- `54d6d4d` — the triage digest's contract now records the deliberate exclusion:
  refinement never runs the pickup clarification pass and never silently
  resolves ambiguity — remaining forks stay named in the refinement, and every
  pickup re-judges the refined body against the ambiguity criteria (#298).

- `5e6e9d6` — a stuck conflict head no longer blocks the queue forever (#328):
  an exit-0 session that leaves the PR still conflicted counts as one settled
  attempt (`<sha>@<k>` in `conflicts-state.json`), the next tick relaunches
  until `QUEUE_CONFLICT_MAX_ATTEMPTS` (default 3) is spent, then the issue flips
  to `needs-human` exactly once; a new head sha re-arms the launch fresh, and
  the crash-after-claim residual (raw `<sha>` never relaunches) is documented in
  `docs/queue-drainer.md`

- `73490ac` — `factory queue resume` folds answered clarification rounds from
  the comment thread into a `## Clarifications (folded from the comment thread)`
  section at the end of the issue body before the relabel, so the retry session
  starts from a folded body at resume time; unanswered questions stay on the
  thread, and the prompt-level pickup fold in `internal/queue/prompt.go` remains
  the fallback for issues relabeled by hand (#299).

- `80c5cce` — review agent gains a read-only shell allowlist (git diff/log/show,
  cut, diff, grep, head, ls, stat, tail, wc) so mechanical claims in review
  prompts get recomputed instead of trusted on faith, the agent rules require
  those probes for such claims and a `Not verified` verdict when they are
  denied, and the prompt-author guidance asks for measurement evidence to be
  attached up front

- `878ed05` — triage: add a `--dry-run` preview of the weekly digest pass
  (factory#303). `factory triage issues --dry-run` prints the caller workflow's
  cron and its next fire date, the size of the open `needs-triage` pile and the
  state of the standing digest issue (absent, standing, marker-corrupt, or
  several title matches), then ends with `triage-dry: ok writes=0 sessions=0` —
  no session, no GitHub writes, script-stable output

- `92b08d2` — every queue relabel probes the issue's current labels before its
  combined `--remove-label`/`--add-label` edit: real `gh` aborts the whole edit
  when a removal target is absent, which silently dropped the add; the new
  `queue.RelabelIssue` emits only removals that are actually carried (dropping
  them, never the add, when the labels cannot be read), no-ops when nothing
  remains to emit, all eight call sites run through it, and the testgh stub
  replays real `gh`'s transactional edit against `labels-<n>` fixtures (#325)

- `a90e9a7` — the review prompt pins what can block a `@review` verdict in
  `opencode/agents/review.md`: blocking is bugs, security, broken invariants,
  data-loss risk, or a criterion the repo itself documents or enforces (docs,
  lint, formatter, tests); undeclared formatting — e.g. prose line width under
  no documented rule or lint — is at most `[nit]` and never blocks, and REQUEST
  CHANGES needs at least one blocking finding, with positive/negative examples
  added. Adds the golden `test/agents/review-prompt.test.js` suite (globs wired
  into the Makefile and CI) and documents the criteria in `opencode/README.md`.

- `ac258da` — the queue drainer doc records the confirmed launch-announce
  policy: conflicts launches announce on the PR and swap the closing issue to
  `agent-working` (restored at settle), review and CI launches stay silent, and
  the reuse decision for review sessions is filed as follow-up #406 (via #326)

- `ddf2d04` — the PO review reads a queue repo's explicit goal statement before
  inferring the goal from its README + AGENTS.md: a short `## Goal` section in
  AGENTS.md or a one-line `Goal:` near the top of the README, owned by the repo,
  keeps goal-fit verdicts consistent across sessions; the inference stays as the
  fallback and factory seeds its own `## Goal` in AGENTS.md as the first
  example.

- `d2f761b` — sync heals borked queue units instead of creating them: the sync
  compares and rewrites drainer/responder units with the same two substitutions
  the installer uses (`@FACTORY_ROOT@` and `@SELF_BIN@` → the binary the
  installed unit itself runs, canonical fallback otherwise), ending the
  false-positive drift that made every pass rewrite a healthy unit with a raw
  `@SELF_BIN@` in `ExecStart=` (systemd status=203/EXEC) (#350)

- `29e8b4c` — setup-director.sh installs the Director binary only: it no longer
  runs `director install --opencode`, whose managed artifacts would clobber the
  repo-maintained opencode integration (plugins/director.js stopgap port + the
  director commands). The plugin header now claims repo ownership, and the shell
  suite asserts the wiring call never happens.

- `03ea679` — `factory queue resume` no longer refuses a healthy OPEN issue: the
  guard compared the raw `gh --json` state value with lowercase `open`, but gh
  emits uppercase state values (`"OPEN"`), so every run failed before the
  needs-human → agent-ready relabel could happen. The compare is now
  case-insensitive (`strings.EqualFold`), with OPEN/CLOSED regression coverage
  in resume_test.go.

- `f037190` — the triage setup is now installable: a new
  `factory triage install --repo owner/name` command preflights the GitHub App
  and the `gh` version, writes the caller workflow via the contents API
  (idempotent when already current), seeds the three App secrets and the
  `QUEUE_MODEL` repo variable, and prints an exact MANUAL block for the gestures
  the App token cannot make (workflow files, secrets). The `workflow_run` caller
  now delegates to the new repo-scoped reusable workflow
  `.github/workflows/triage-reusable.yml`, and the rollout gestures are
  documented in `docs/triage-rollout.md`.

- `5265e4e` — `factory queue status` and `queue list` accept `-v` as an alias
  for `--verbose` and, behind it, trace the run live to stderr: each step with
  its elapsed time, every `gh` invocation with its args, outcome and duration,
  the disk reads and writes, and an end summary with counts; default output is
  unchanged (#349)

- `bda3f6c` — `factory queue list` gains an agent-ready section between
  agent-working and agent-done: the section reuses the shared `gh issue list`
  query shape and each row reports when the issue was armed into the queue, with
  its checkbox progress.

## 2026-12-06

- `498d13c` — triage priority labels are now exclusive: when the runner applies
  a `P1`/`P2`/`P3` label it reads the labels already on the issue and strips
  every other priority present in the same `gh issue edit` call
  (`--add-label P2 --remove-label needs-triage --remove-label P1`), never
  touching a lowercase look-alike or a priority that is not there; the digest
  line reports the added label and every cleared one, and the per-run refusal of
  two priorities at once is unchanged.

- `386a945` — triage sessions accept the repo variable `QUEUE_MODEL`: with
  `OLLAMA_API_KEY` set and an `ollama/…:cloud` pin, the drainer resolves the
  `:cloud` suffix off the id (same mapping as the eval harness, e.g.
  `gemma4:cloud` → `gemma4:31b`), ships a generated provider config to the
  session through `OPENCODE_CONFIG_CONTENT` (the api key referenced as
  `{env:OLLAMA_API_KEY}`, never written to a file) and passes the resolved id to
  `-m`; without the key the unpinned id reaches `opencode` unchanged

- `33b5775` — triage: a priority label (P1/P2/P3) now ends the issue's triage —
  the same `gh issue edit` call also removes `needs-triage`, so an issue the
  digest ranked stops re-entering next week's pile (the pile is queried on that
  label). Non-priority labels, comment/edit/split and close are untouched; the
  applied line reports the clear, ``#N — labeled `P1`, `needs-triage` cleared``.

- `0bf308b` — triage: live feedback during the weekly run — `SessionRun` tees
  the opencode session transcript to the progress stream (GHA log follows the
  model step by step), and each applied action prints its `triage: applied` line
  the moment the `gh` call lands.

- `40bcc7d` — triage: the weekly digest now audits the oldest queue — the prompt
  orders a close-or-keep action on each of the 8 oldest untouched needs-triage
  issues, the close body carries the inventory (sub-issues, merged PR or doc,
  surviving issue), and a stale premise closes per the audit rule instead of
  only being proposed in the digest.

- `0772537` — triage: allow the generic `wontfix` label on close actions and
  codify consolidation in the digest prompt — a split parent, a shipped
  exploration or an expired premise is closed `wontfix` by the weekly run
  itself, with the rationale in the close body, and children fold as duplicates
  of the survivor instead of waiting on a human decision.

- `622b832` — triage: the close action passes `--reason "not planned"` (space)
  instead of `not_planned`, which `gh issue close` rejects — every triage close
  had been exiting 1 deterministically, stopping the run right after its first
  close attempt.

- `07aceab` — queue: GhApp errors now carry the gh helper's stderr (wrapped with
  %w, so errors.As still reaches the \*exec.ExitError) — the triage digest's
  "stopped after" line shows the real reason (e.g. an HTTP 403 from the App)
  instead of the bare "exit status 1", which is how run 47573126521 lost its
  close failure.

## 2026-12-05

- `aa99317` — queue: stop recording null tokens — `sessionRun` now runs opencode
  with `--format json`, best-effort parses the JSONL transcript (`step_finish`
  usage, part tokens preferred over top level, total-only counts as input,
  per-field honesty, zeros stay null) and carries real `tokens_in`/`tokens_out`
  into the `costs.jsonl` line from both the drain and review passes; any
  extraction failure degrades to null and never fails the session; the
  costs.jsonl shape is unchanged (nulls still serialize), the session transcript
  becomes JSON events (nothing parsed it structurally — audited).

- `bf22477` — queue: append one JSONL cost line per finished queue session —
  drain pass runs and review closes, success and timeout — to `costs.jsonl`
  under the queue state root, next to the session logs: model, duration, issue +
  repo and outcome (pr / needs-human / timeout / error; done / timeout / error
  for the review family); tokens unknown in V1; best-effort, with a
  `QUEUE_COST_FILE` path override.

- `4ee4ce6` — conflict sessions announce themselves on GitHub: the drainer
  comments on the queue PR at launch, swaps the closing issue from `agent-done`
  to `agent-working`, posts a scoped `oc-tokens` usage report when the session
  finishes clean and restores `agent-done`; failures keep the needs-human path,
  and `oc-tokens --title` scopes a report to one session title

- `78d6c1f` — the seven repo/dir targeting tests pin the drainer-exported
  `QUEUE_REPO`/`QUEUE_REPO_DIR`, so a direct `go test` subset passes inside a
  slot worktree; AGENTS.md documents the env-leak class (#264).

- `78d041d` — drain contract: the queue-drain prompt and the global AGENTS.md
  rule now say "run the repo's documented test subset and linter before
  finishing; the full suite is CI's gate" instead of "run the project's tests
  and linter", so agent sessions stop paying the implicit full suite that CI
  already runs on every PR (#276, tracked in mlhamel/second-velocity#62). "Never
  claim done without verifying" stays intact; the contract stays free of
  repo-specific test commands.

- `eb13de9` — triage: the weekly session can now label issues P1 (decide this
  week), P2 or P3 — exactly one priority label per issue and a priority label
  never closes an issue; the actions report no longer dies under the 4000-rune
  digest cap (#300 ate it on Dec 5), refusals are capped in the comment with the
  full list in the run summary, and every run appends a complete report to the
  GitHub Actions step summary.

- `8131a52` — triage: the digest session's actions.jsonl now acts — the Go
  parses, validates (whitelist, 20-action cap, targets on the needs-triage pile)
  and applies through the GitHub App: label duplicate/invalid, comment, edit,
  split into sub-issues, close not_planned; untrusted bodies go in via
  --body-file and QUEUE_TRIAGE_ACT=0 gives workflow_dispatch a dry run.

- `940bb0f` — `factory triage issues` pre-creates its session `logs/` dir before
  the digest session starts: a cold runner (the first GHA dispatch) died on
  `os.Create` of a path under the never-created
  `~/.local/share/factory/queue/<repo>/logs`.

- `0fbb833` — the triage digest leaves the queue run pass: it is now the
  top-level `factory triage issues`, triggered by a GitHub Action cron (Monday
  13:00 UTC); the queue gate, `--force`, and `QUEUE_TRIAGE_STATE_FILE` are gone.

- `321e59c` — new `factory triage issues` command gathers every open
  `needs-triage` issue, launches one headless session, and posts a weekly digest
  (ranked shortlist, theme grouping, tiers, refine, flags) as a comment on a
  standing digest issue; a GitHub Action cron (Monday 13:00 UTC) runs it weekly,
  and the digest proposes only — it never labels, closes, or edits anything.

- `c830ecb` — the queue session contract now starts with a clarification
  pre-flight: a claiming session reads the body and all comment threads and
  judges ambiguity by documented criteria (unclear requirements, missing or
  vague acceptance criteria, contradictory requirements, undefined scope,
  missing blocking context); ambiguous issues ask in #104 format via ONE
  `**Question for the human:**` comment plus a `agent-working` → `needs-human`
  relabel and stop; answers are folded back into the issue body at the next
  pickup with one resolution comment; clear issues pass in silence; answers
  revealing distinct parts trigger the existing split rules. Prompt-level, no
  drainer change (#290).

- `d5d67eb` — document queue-session fallbacks in `opencode/AGENTS.md`: the
  review-enforcer nudge is advisory, `@review` unavailability falls back to a
  `general` subagent fed the instructions from `opencode/agents/review.md` over
  the base diff, Toolkit commands are reproduced by hand when the config dir
  differs, and missing skills are read straight from
  `opencode/skills/<name>/SKILL.md` (#267)

## 2026-12-04

- `273a586` — `make lint-shell` runs shellcheck on `FILES="a.sh b.sh"` or,
  unset, every tracked `*.sh` via
  `pre-commit run shellcheck --hook-stage manual`, no commit or
  shellcheck-on-PATH needed; documented next to `make lint`.

- `3a74805` — ships the issue #240 Docker prototype for queue sessions: a shared
  `debian:13-slim` base image (git/gh/node/jq + opencode pinned from
  `versions.env` + `gh-app-token` + the credential helper) with thin per-project
  Go/Rust layers under `docker/projects/`, and `docker/session-run.sh` — a
  hardened per-session runner (`--rm`, non-root, caps dropped, read-only
  rootfs + tmpfs, App token minted outside `docker -e`) that mirrors the
  drainer's env and invocation shape so a container session is indistinguishable
  from a native one downstream; measurements and the go/no-go verdict in
  `docs/queue-docker.md`.

- `b1824f4` — markdown prose wrapping: `.prettierrc` sets `proseWrap: preserve`
  for `**/*.md` so hand-wrapped docs survive the prettier hook deterministically
  (`CHANGELOG.md` `proseWrap: always` + `printWidth: 80` and the
  changelog-fragment reflow stay intact); repair the checkbox-flip paragraph in
  `docs/agent-queue.md` (no column-0 continuation lines, inline code spans kept
  intact, list-item indent); document the policy in `opencode/AGENTS.md`.

- `ed2a1ab` — queue: restore the install symlink for `~/.config/opencode` after
  a drainer state-root strip empties it (issue #281): a reaped slot worktree
  left the config-dir symlink dangling into drainer state (#240 aliasing), and
  the dangle repair rebuilt it as a bare empty dir, silently dropping the global
  opencode config. Dangling leaf links whose raw readlink target resolves under
  the state root are now stripped like live ones, and when the checkout ships an
  `opencode/` config of its own the strip re-creates the install symlink to that
  copy — plain-dir repair remains the fallback when there is no repo config.
  Cache/data/state dirs keep the plain-dir repair, and a deliberately relocated
  config outside drainer state is still untouched.

- `69e16bc` — queue: PO review at the end of a task (V1, prompt-level, no
  drainer change, issue #261): the session keeps a passed-on list (issue
  out-of-scope items + adjacent ideas, one-line why each) and, after the PR is
  open and next to the self-reflection, triages it against the worked repo's own
  goal (README + AGENTS.md, never a hardcoded factory goal). Worthy items become
  at most 3 `needs-triage` agent-task issues marked as PO-review origin with the
  goal-fit line, deduped search-first; dropped ideas and a short goal-fit note
  on the PR land in the ONE summary comment's PO section. Advisory only: it
  never blocks the PR or the `agent-working` → `agent-done` swap, and it does
  not double-file with discovery or reflection. See `docs/po-review.md`.

- `cfc152c` — queue: V1 split-first contract for large issues (prompt-level, no
  drainer change, issue #270): a session claiming an issue first judges
  small-enough-to-do-directly vs split-first (multi-part; several
  crates/modules; several independently verifiable acceptance criteria; long
  build/test). Splitting files small independently testable sub-issues from the
  agent-task template — own acceptance criteria including the subset-test rule
  (targeted subset green locally; full suite green in CI), sibling dependencies
  recorded as `blocked by #N` and respected via triage ordering, filed with
  `needs-triage` only — links them from the parent, and closes the parent with a
  comment listing the sub-issues (no PR, no `agent-done`; known V1 drainer no-PR
  caveat). See `docs/issue-splitting.md`.

- `7d9cf7a` — one startup-dir symlink classifier: `classifyPath` replaces the
  split between the EvalSymlinks-only live check and the readlink-only dangling
  check in `internal/queue/env.go`, and the drainer's ensure/repair decisions
  route through its full `pathClass` vocabulary (#287).

- `5e1f479` — `status`, `list` and the PR lines of `status` show each task's
  completion estimate: the fraction of `- [x]` acceptance checkboxes the agent
  session has flipped in the issue body, a session-runtime fallback ("session
  for 34 min") for live claims without a checklist, `n/a` when no signal exists.

- `66ecdba` — follow-up to `a490f08` + `fdc15e4` (#254, #256): `ensureOcDir` no
  longer accepts an opencode startup-dir symlink whose target is ALIVE but
  resolves inside the drainer's own per-repo state root
  (`~/.local/share/factory/queue/<slug>`, the worktrees included — reaped after
  the session and recreated on the next claim); the link is removed and the real
  dir rebuilt, ending the EEXIST oscillation (#265). A symlink resolving outside
  the state root (a deliberately relocated config) keeps working.

- `fdc15e4` — follow-up to `a490f08` (#254): queue drains no longer claim a task
  when the opencode startup-dir pre-create fails — the process dies before
  taking a slot — and a dangling symlink is now stripped at any depth of the
  path (stacked links from #240 still died bare one level up); a real file
  ancestor is named for what to move aside instead of a raw syscall error.

- `0fda352` — add `--verbose` to every `factory queue` subcommand and
  `factory setup`, with per-command detail lines and live streaming of a single
  agent session on `run --verbose`; the ci-go-test make target now scrubs
  ambient `QUEUE_*` env vars like its existing PATH/XDG\_\* scrub

- `501e2e4` — the installed queue units run the binary that performed the
  install (`ExecStart=@SELF_BIN@`) instead of a repo-local `build/factory`:
  third-party repos (second-velocity is Cargo) can never carry a Go tooling
  build, and a missing one had installed a silently dead drainer (#255).

- `a490f08` — classify what an opencode startup-dir path holds instead of dying
  on `mkdir: file exists`: a dangling symlink (the #240 docker-session
  signature) is removed and the real dir rebuilt; a real file dies with an
  actionable message; a valid symlink stays (#254).

- `6bd6b96` — `make test` runs its Go phase under the CI runner env
  (`ci-go-test`: the `XDG_*` vars set, home-local bins scrubbed from `PATH`): a
  suite that only passes on the dev box goes red locally, not in the PR's CI
  (#248, #251 both hit this class).

- `067bce7` — stub `opencode` in the run-stream test: `checkPrereqs` requires it
  on PATH, so the test went green on a dev box with the real binary and red in
  CI without one.

- `f200ee3` — every `factory queue` verb opens its output with the resolved repo
  and checkout (`queue: repo <owner/repo> · dir <path>`), and `--repo`/`--dir`
  flags override `QUEUE_REPO`/`QUEUE_REPO_DIR` for one call — cwd discovery via
  the `origin` remote stays the default.

- `6a429d8` — pin `HOME`/XDG vars in the session-launching tests: the CI runner
  exports `XDG_CONFIG_HOME`… and a dev box can carry a stale
  `~/.config/opencode`, so the startup-dir pre-create exercised the wrong home
  and went green on a machine, red on another.

- `f4358fe` — keep concurrent drainer sessions from dying at startup: opencode
  makes `~/.config/opencode` and friends with a plain non-recursive mkdir, so
  sessions racing the same path get `EEXIST: file already exists, mkdir` (#247).
  The drainer now pre-creates the set of startup dirs opencode v2.4.3 makes
  (config/cache/data/state bases, honoring the XDG vars) with a race-safe
  `os.MkdirAll` at the `sessionRun` chokepoint before every session launch.

## 2026-12-03

- `9054580` — planning skill + global AGENTS.md document the headless exception:
  queue-drainer sessions (`prompt.go`, `respond.go`, `review.go`) plan and
  proceed without the approval gate; the drainer prompt
  (`internal/queue/prompt.go`) is the documented authority.

- `7690b64` — bootstrap installs prek itself: `uv tool install prek` runs when
  the hooks step finds no prek, `~/.local/bin` joins PATH, and `prek install`
  wires the gates; failures degrade to CI-only. Adds setup-hooks shell cases
  (provision, short-circuit, failure, absence) and README/factory-skill
  runner-fallback docs.

- `9609e93` — remove the bash queue drainer fallback: delete
  `opencode/queue.sh`, its shell-only respond/colorize/help cases and helpers,
  and the dead `QUEUE_SNAPSHOT`/`QUEUE_SCRIPT` sandbox plumbing; rework the
  historical drainer docs past tense.

- `02abe6b` — GitHub App pixel icon (`assets/github-app-icon.svg`, console
  banner F) + logo note in `docs/github-app-opencode.md`.

- `bd677d6` — README steampunk pass: color banner (`assets/banner.svg`) +
  rewritten introduction in the steampunk voice.

- `7f62d69` — record the per-issue coordinator spike (issue #169) as
  `docs/queue-coordinator.md`: the V1 trial ran on issue #158 — four partitioned
  coder chunks written in parallel, zero partition conflicts, the suite green on
  the first try, coder-role tokens isolated after the fact — and the doc carries
  the two gate catches (a deterministic lint hook, a smoke contract that refuted
  a plausible-but-wrong review fix), the known limitations, and a conditional-go
  recommendation: opt-in for partitionable issues only, queue contract
  untouched, ~2.5 d V2 deferred until more trials run.

- `d712f2f` — formalize the workflow-file handoff (closes issue #158): the
  GitHub App cannot push commits touching `.github/workflows/*` (GH006 403), so
  agent sessions keep those commits local and emit a pasteable PR-body block via
  the new `opencode/bin/oh-patch` helper — recipe in the packaging skill,
  constraint documented in the GitHub App docs, and the no-workflow-scope
  refusal recorded as a security property in the threat model.

- `108a141` — pin per-verb reject-vs-ignore extra-args behavior with a
  table-driven `cmd/factory` test probed through the real dispatch, and
  cross-check it against the `arguments:` prose in
  `internal/queue/help-cmds.txt` so drift fails `make test` with file:line
  citations.

- `82f29fc` — close the argPin coverage gap the review round found: every
  `# @cmd:` help section must now have an argPin row (so a dispatched verb can
  no longer escape the pin by omitting its `# arguments:` prose), and the
  section parser validates begin/end marker pairing, failing with file:line
  citations.

- `8624449` — cite the section's `help-cmds.txt` file:line (instead of
  verb:line) in the no-prose argPin failure, keeping the editor-jump citation
  convention of the file's other parser errors.

- `ca7f60a` — make the argPin help-section parser fail loudly on malformed
  markers: a `-begin` arriving while a section is open, a never-closed section
  at EOF, and unrecognized markers all cite `help-cmds.txt` file:line; no-prose
  failures now cite the section's begin line.

- `cb4eb7b` — adds shell-suite e2e cases for the Go sign (#215): the suite now
  builds `./cmd/factory` with the Makefile's build rule and drives it through
  `script(1)` ptys — bare invocation renders the sign above the usage (exit 2, 7
  ESC-bearing lines, 18 warm-palette hits), captured and `NO_COLOR` invocations
  stay byte-identical to the plain topUsage, `-h` exits 0 with zero escapes, and
  an unknown verb keeps its usage on stderr with an empty pty stdout; no go
  toolchain skips the cases, a broken toolchain fails loudly.

- `a22c4fd` — hoists the TCGETS `isTerminal` probe into a shared `internal/term`
  package (#216) with the build-tagged linux/other pair kept and `go.mod` still
  zero-dep; `internal/queue` and `internal/banner` now both call
  `term.IsTerminal` and their two byte-similar `isatty` file pairs are gone.

- `8ffd6be` — make: renames the `banner` target to `show-banner` so it no longer
  reads as the `internal/banner` Go package, and drops the prerequisite from
  `unit`, `test`, `lint` and `changelog` — interactive `make test`/`make lint`
  start instantly (TTY sign cost was 0.54s, not the ~4s the issue estimated).
  `help` keeps the sign: its recipe now calls `show_banner` itself, so the TTY
  `make help` contract stays sign-exactly-once.

- `e212325` — Completes the evergreen fold PR guard: the create path names the
  repository with `--repo` explicitly, symmetric with the edit path, instead of
  relying on gh's remote discovery.

- `31ce57e` — Ends the changelog-fold PR loop: the fold workflow force-pushes
  one stable `chore/changelog-fold` branch and updates its single evergreen PR
  instead of opening a new PR per run, and `cancel-in-progress` kills stale
  queued runs that built their fold from outdated master snapshots.

- `2361797` — hardens the new sign's tests after the PR #218 review: the gate
  tests restore the prior `NO_COLOR` value instead of unsetting it process-wide,
  the no-sign stub in `cmd/factory` is an explicit empty render, and two
  comments now state the deliberate gate deltas (no per-process shown-guard; the
  one-shot `Fd()` probe trade-off in the TCGETS path).

- `2e919a5` — a bare `factory` (no args) now opens with the same sign as
  banner.sh's show_banner, above the top-level usage: the lit steampunk glyphs
  and the `· agent canvas ·` tagline render on an interactive-TTY stdout with
  NO_COLOR unset, while pipes, redirects and NO_COLOR keep the plain usage. The
  artwork moved into the new internal/banner package — a glyph table mirrored
  line-for-line from banner.sh (sync note embedded, golden-parity test pins it)
  — so the built binary stays self-contained. Exit 2, the usage wording, `-h`
  and unknown verbs are unchanged, and the shell's opening wave is deliberately
  replaced by its final lit frame, deterministic and free of cursor-control
  codes.

- `c90887d` — queue: the built-in help for `install`, `uninstall`,
  `respond-install` and `respond-uninstall` now describes what the Go verbs do —
  rendered `opencode-queue@<repo>` units, the regenerated EnvironmentFile,
  `enable --now`, the 5-minute timer cadence, the `queue respond --watch`
  responder, and the linger hint — instead of the stale shell-era "Moved: prints
  the make target" text. The file header drops the byte-identical claim; the
  help test requires `env:` for every verb.

- `9d9ec8a` — `factory setup` appends the tooling boundary to AGENTS.md with
  exactly one blank line before the heading no matter how the file terminates
  (the old join glued the heading onto a file without a trailing newline); the
  append stays byte-additive, the section keeps its trailing newline and a
  second run is still idempotent. Adds a no-trailing-newline regression test and
  tightens the existing append test to exact equality.

- `b0e7ab0` — a README manual for the `factory` binary: a "The factory binary"
  section that covers install (make build/install), `factory setup` seeding any
  repo in one idempotent pass (the five agent labels, the append-only AGENTS.md
  tooling boundary, the issue template, the drainer units, with
  --tooling-repo/--no-install), and the file-and-drain lifecycle with a
  `factory queue` verb cheat-sheet, linking to docs/agent-queue.md and
  docs/queue-drainer.md for depth; cmd/factory also joins the configurations
  index.

- `21cf02a` — new `factory setup` command seeds a target repo with the queue
  tooling: prereq checks, fail-fast `gh repo view` probe, the five agent labels
  (missing ones only), the tooling-boundary section appended to AGENTS.md
  (heading matched line-exact, file never rewritten), the embedded agent-task
  issue template (tested equal to .github/ISSUE_TEMPLATE) and
  `factory queue install` unless --no-install. `--tooling-repo` replaces the
  boundary's tooling repo; a second run is idempotent. Adds the needs-triage
  label, help and docs sections, and 12 queue + 4 wiring tests.

- `26b5ada` — add a seconds-fast unit harness for run.sh's shell helpers
  (`test/shell/unit.sh`, `make unit`): the harness awk-extracts the named
  helpers straight out of run.sh — always testing what is committed — and drives
  them with table-driven scenarios that pin the verdict flip and the
  failure-message contracts of every `check_*` assertion plus `path_without`,
  `require_file`, `new_case`, `finish_case` and `run_case`. A deleted helper
  fails loudly with exit 2 (harness/script drift); a mutated one fails as a
  failed scenario. The `case_sandbox_cleanup` scenarios (#162/#174) skip with rc
  125 until that branch lands and activate automatically on merge. It runs ahead
  of the full shell suite in `make test`; test/README.md documents invocation,
  exit codes and filtering.

- `0a798c0` — drainer prompts and docs document jq's terminator rule for
  issue-body checkbox flips: strip the one newline jq appends to `-q .body`
  captures, write with `--body-file`, and verify with a fresh stripped capture
  (fixes phantom one-byte round-trip drift, #179)

- `cbb74c0` — test/shell/run.sh execs a byte-identical mktemp snapshot of itself
  (under `${TMPDIR:-/tmp}/opencode/run-sh`) before running any case, so a
  mid-run edit of repo files can no longer truncate the shell suite to a silent
  exit 0 with no aggregate line (issue #175). An inherited `RUN_SH_SNAPSHOT=1`
  whose path does not match `$0` re-snapshots instead of trusting the inherited
  deletion trap, mirroring the queue drainer's `opencode/queue-drain.sh` guard.
  Docs and tests updated.

- `b3be6dc` — make the shell suite self-diagnosing: a failing case's sandbox
  (its case home and stub bin) is kept under `test/shell/.last-failures/` with
  the kept path printed next to the `FAIL:` output, so a full-run failure is
  attributable without a rerun. Passing and skipped cases still clean up; a
  read-only or colliding keep location falls back to `$TMPDIR` or leaves the
  sandbox in place. Docs updated.

- `b5956e2` — Renamed the queue drainer to `factory queue` everywhere: the
  subcommand, `QUEUE_*` env vars, `opencode-queue@<slug>` systemd units, the
  state root `~/.local/share/factory/queue/<slug>` and the `opencode/queue.sh`
  shell fallback (was `queue-drain.sh`); deleted the `make queue-*` wrappers and
  added `make install`; bare `factory queue` now prints status + list; install
  migrates live state, env files and units in place.

- `65729f1` — Align agent guidance with sandbox reality for headless sessions:
  document that `/tmp/opencode/` reads and writes are allowed, that one
  `rm`-shaped deny in a compound shell command denies the whole line, and the
  sanctioned `rm`-free cleanup paths (`mv` to a trash dir, `git rm`,
  `factory queue-drain clean`) (`#157`, `#159`)

- `2e18927` — make the queue drainer checkout sync origin-based and emit
  warnings instead of skipping: the pass stops only for a missing origin remote
  or a failed fetch; wrong branch, dirty tree, unreadable HEAD and failed
  fast-forward pulls become warnings and the pass still proceeds against
  `origin/<default>`, so a parked checkout no longer freezes the queue. Slots
  build from `refs/remotes/origin/<default>` and the shell mirror derives the
  default branch once per pass (`QUEUE_DRAIN_DEFAULT_BRANCH`, then a master/main
  probe of the origin heads, else `master`), removing the last hardcoded
  `master` sites in sync, rebase and run. Docs and tests updated.

- `65729f1` — Align agent guidance with sandbox reality for headless sessions:
  document that `/tmp/opencode/` reads and writes are allowed, that one
  `rm`-shaped deny in a compound shell command denies the whole line, and the
  sanctioned `rm`-free cleanup paths (`mv` to a trash dir, `git rm`,
  `factory queue-drain clean`) (`#157`, `#159`)

- `ab2f583` — provision the pinned Go toolchain in bootstrap: new
  `go/install.sh` (manifest-verified go.dev tarball, GO_PREFIX/GO_BIN_DIR,
  --dry-run/GO_SKIP_INSTALL/FORCE_GO), wired into `setup.sh` step 6
  (`SKIP_GO=1`) and the Makefile; `sync.sh` skips it on isolated realignments; 8
  new shell cases.

- `6e4b5b2` — fix changelog fold: reflow the folded CHANGELOG.md with prettier
  after folding, in the workflow and in `make changelog` locally, so
  hand-wrapped fragments finally stick past the post-fold lint.

- `ae4a1f4` — Adds the common goldenfile `-update` flag to
  `TestBuildPromptGolden`:
  `go test ./internal/queuedrain -run TestBuildPromptGolden -update` rewrites
  `testdata/prompt.golden` from the current `buildPrompt` output, turning every
  prompt-template edit into a one-step fixture regeneration instead of manual
  byte-syncing against the raw "prompt mismatch at byte N" failure. The compare
  path and its byte-offset diagnostic are unchanged; mechanism stays local to
  the test (the flag is registered in the queuedrain test binary only); the
  shell-heredoc mirror remains intentionally hand-synced.

- `aeb5927` — queue-drain `status` reports the legacy single-repo units
  truthfully (with a migration hint) instead of `not installed` when the
  instanced unit file is absent but the legacy timer exists; respond is
  unchanged (it was born instanced). Closes the false report on pre-migration
  machines (#145).

- `3630fd7` — docs: playbooks now mandate re-injecting the `Closes #N` line when
  rewriting a PR body — GitHub evaluates closing keywords only at merge time, so
  a dropped line leaves the linked issue open after the merge (#137/#101
  lesson).

- `8feda90` — feat queue-drain: per-command help and uniform arg errors — every
  dispatched verb of `opencode/queue-drain.sh` and `factory queue-drain` answers
  `--help`/`-h` with its own section (usage, arguments, options, env knobs, one
  example; exit 0) from `@cmd:` markers kept word-for-word in sync across the
  two implementations, and invalid arguments fail everywhere with the same
  two-line `queue-drain: <message>` + usage-line error, exit 1.

- `32ff4af` — the queue-drain review watcher is now the signal responder:
  `queue-drain respond` reacts to review input, failing check runs (CI-fix
  session) and a DIRTY/BEHIND merge state against master (conflict session) on
  the drainer's open queue PRs, one session per head SHA via
  `conflicts-state.json`/`ci-state.json` keyed `<pr>#:<headSha>`, one prefixed
  comment per action, merging stays the human's. Adds `queue-drain respond`,
  `respond-install`, `respond-status`, `respond-uninstall`, the
  `QUEUE_DRAIN_SIGNALS` csv and `QUEUE_DRAIN_WATCH_SECONDS` (retired
  review-watch knob still reads); the bash mirror keeps the review signal only.

- `fc07f73` — Lints the shell test's sourcing of the runtime-generated
  `colorize_fn.sh`: `# shellcheck disable=SC1090` becomes `source=/dev/null`,
  telling shellcheck the source is an empty static file instead of following
  `./colorize_fn.sh`, which exists only after `extract_colorize_log` runs and
  made the prek shellcheck hook fail on PR #136 with SC1091.

- `95e468e` — discovery issues are now filed WITH the `needs-triage` label so
  triage sees the queue instead of a bare unlabelled issue; every other label
  stays triage's. Adds `Labels.Triage` (the four-label all-or-nothing fallback
  is untouched), the optional `QUEUE_DRAIN_LABEL_TRIAGE` knob (defaults to
  `needs-triage`, honored by both the Go drainer and the shell drainer), the
  `{{LABEL_TRIAGE}}` prompt substitution, and an idempotent warn-only
  `ensure_triage_label` guard in the shell drainer.

- `af668a1` — pin the markdownlint-cli2 pre-commit hook to v0.22.1, the last
  release whose dependency graph (markdownlint 0.40.0, engines `>=20`) installs
  cleanly on the machine's node 20 under the hook repo's `engine-strict=true`
  `.npmrc` — the same fresh install that failed with EBADENGINE on every agent
  session since the v0.23.3 bump.

- `6c0bd8b` — the review loop gains a quasi-real-time watcher: every
  `QUEUE_DRAIN_REVIEW_WATCH_SECONDS` (default 60; values under 10 fall back
  to 60) it re-checks the open queue PRs for new human review input and launches
  the review session the moment input lands, instead of waiting up to 15 minutes
  for the next drain pass. One check, two triggers: the tick and the pass reuse
  the #91 machinery exactly and share the review watermark and the drain lock,
  so no input is processed twice and no two sessions race over one input. Opt-in
  — install it with `make queue-drain-watch-install` on the PC;
  `watch-reviews --once` runs a single check cycle; `make sync` aligns installed
  watch units with the repo template without installing anything.

- `c7bae48` — Adds a display-time log colorizer to the queue-drainer: the shell
  drainer pipes its failure tails, the `queue-drain logs` follow and the `show`
  report through a shared `colorize_log` (errors red, passes green, warnings
  amber, `+`/`-`/`@@` diff prefixes, dim leading timestamps), the Go binary
  gains a matching `internal/queuedrain/colorize.go` palette, and `NO_COLOR`,
  pipes and non-TTYs keep plain byte-identical output with per-line flushes so
  `tail -f` stays live.

- `d8a658e` — gh-app-token: mint App JWTs with exp = now+540, 60s under GitHub's
  10-minute ceiling, so a local clock a few seconds ahead (NTP re-slew after
  suspend) is no longer rejected as "exp too far in the future" — the
  intermittent 401s that wedged the queue drainer between 07:10 and 07:20 EST.

- `ffedbb3` — setup.sh gains step 7, `prek install`: the same non-Go gates CI's
  prek job enforces (markdown, shell, whitespace) run at commit time in every
  clone, `SKIP_HOOKS=1` opts out, and the step degrades silently when prek is
  absent, the directory is not a clone, or the install fails, leaving
  enforcement to CI.

- `b585a3c` — the queue drainer salvages uncommitted work from a failed or
  PR-less slot before the worktree is removed: `git add -A` plus
  `git diff --cached --binary --full-index` uploads a `WIP snapshot <stamp>`
  issue artifact, keeps an on-disk `issue-<N>-<stamp>.log.wip.md` beside the
  session log, and the blocked-issue comment carries the exact restore command;
  snapshots over 4 MiB drop with a loud warning, and a dirty main checkout now
  lists the dirty files with a stash repair hint.

- `0312e03` — queue-drain: new `resume` verb relabels an open `needs-human`
  issue to `agent-ready` and, with a message, appends a
  `## Note for the retry (<UTC stamp>, operator)` section to the END of the
  issue body (the retry session's prompt is built from the body); refusal cases
  print their reason, `--dry-run` plans without writing, each run leaves one
  audit comment and one `issue-<n>-<stamp>-resume.log`;
  `make queue-drain-resume N=<n> [MESSAGE="…"]` wraps it.

- `19590e9` — feat queue-drain: richer status with next pass, pass activity and
  per-PR review lines — the `queue-drain status` enqueue line now joins what the
  timer and the review state reveal: the next pass parsed from the installed
  timer's `OnCalendar` (or `no next pass (timer inactive)`), live pass activity
  from brief non-blocking slot locks probes plus the newest session log
  (`a pass is running now (N sessions, started HH:MM)` /
  `last pass started HH:MM`), and one `queue: PR #N` line per open queue PR
  (pending human comment count, caught up with the last review session, or
  review in progress); everything is read-only — no lock, watermark or file is
  written — and every missing input degrades quietly while the command keeps
  exiting 0.

- `7d63129` — Makefile: `make test`, `make lint` and `make build` default to the
  working go toolchain — a small guard parses the required version from go.mod,
  resolves `go env GOVERSION`, and prepends `/usr/local/go/bin` to PATH when the
  resolved `go` is older than, broken against, or missing under the requirement
  (the system 1.24.x go failed with an opaque GOSUMDB toolchain-download error
  in sandboxed sessions), so fresh sessions run the Go work without re-deriving
  the PATH workaround; a root `AGENTS.md` documents the invocation where
  sessions read it. (#148)

- `b4e305c` — changelog fragments now fold themselves: a new `changelog` GitHub
  Action runs `opencode/changelog.sh aggregate` on every push to `master` (and
  on manual dispatch), lints the folded CHANGELOG.md with prek, and commits the
  fold as `github-actions[bot]`; empty-backlog pushes are no-ops, the workflow
  is serialized by a `concurrency` group, and `make changelog` remains the local
  fallback

- `f7ad322` — queue sessions now end with a self-reflection pass: after the PR
  is open and before the ONE summary comment, the session lists what went well
  (≤3 bullets) and the friction (≤3 bullets, each a concrete place + concrete
  cost; nothing to report = one line). Each actionable friction item becomes a
  `needs-triage` issue on the agent-task template (max 3 per PR,
  search-open-issues-first, discovery beats reflection — never double-filed),
  and the summary comment gains a reflection section with links to the filed
  issues; the reflection never delays the `agent-working` → `agent-done` swap.
  Mirrored in the shell fallback (`opencode/queue-drain.sh`), covered by
  `TestBuildPromptReflection`, `TestRunPromptCarriesReflection`, and a shell
  prompt test.

## 2026-12-02

- `ea1e75f` — `factory queue-drain status|list|show` gain `--watch`: after the
  first render the screen clears and the report redraws on an interval until
  Ctrl-C, which exits 0 quietly; `--watch-interval SECONDS` sets the period
  (default 10, floored at 2 to stay gentle on the GitHub API), and piped output
  stays a single render, byte-identical to the non-watch one.

- `2376b96` — Re-aligns the queue-drain doc tables that kept the CI `prek` job
  red: the repo-scoped drain edits (`8a41025`) grew cell text in the
  `docs/queue-drainer.md` knobs table and the `docs/queue-drain-go.md` command
  inventory without re-padding the pipes, tripping markdownlint MD060 (aligned
  style) and leaving prettier wanting the same reflow; re-padded with the
  hook-pinned prettier 3.1.0, wording unchanged.

- `8a41025` — Scope the queue drain per repo: state (locks, worktrees, logs,
  review-state.json) now lives under
  `~/.local/share/factory/queue-drain/<owner--repo>/` and the legacy single-repo
  logs plus review state migrate in on the next pass (locks and worktrees never
  move); `queue-drain install` ships embedded template units and renders
  `opencode-queue-drain@<slug>.service`/`.timer` plus a per-repo env file,
  `uninstall`/`status` operate per instance, the reap `pgrep` match only sees
  its own repo's sessions, session titles are slug-prefixed, and new knobs pick
  the default branch (master → main fallback) and override the four agent
  labels; the superseded repo-root unit files are removed and
  `opencode/queue-drain.sh` stays as the manual fallback.

- `56a3340` — Claims the drain queue's oldest `agent-ready` issue via a GraphQL
  `repository.issues` query (labels, OPEN, first 100, `CREATED_AT` ASC) instead
  of REST `gh issue list` label filtering, which stopped seeing fresh labels
  while GitHub's REST/search index lags mid-incident; oldest-first semantics and
  the cap are unchanged, REST label reads stay for the status count and the
  `agent-working` lists, and the `gh` test stub gains a `graphql` branch serving
  the same claim-filter semantics.

- `241dcb0` — Unbreaks the queue-drainer doc's prose wraps that kept the CI
  `prek` job red: a stray `+` from a split "tests + linter" wrap parsed as a
  list marker and forced MD004 "plus" on every dash list, an inline code span
  split across lines, a "2." line start parsed as a nested ordered item, and a
  misaligned env-var table; rewrapped lint-clean, wording unchanged.

- `a018ad2` — Restores `WorkingDirectory=@FACTORY_ROOT@` in the queue-drain unit
  template: the Go migration dropped it, so every pass ran from `$HOME` and died
  with "cannot determine the repo" until a machine drop-in; the template pins it
  again, covered by an install-render test asserting the exact rendered line,
  plus a docs line on repo resolution.

- `2c98341` — review fixes from the merge session: a claim whose issue body is
  empty now closes its slot lock after blocking the issue, so the freed slot
  stays usable within the same pass; the drain goroutines receive their task
  index and task pointer as explicit parameters instead of relying on Go 1.22+
  per-iteration loop variables.

- `8a71fe1` — the merge with master reconciles the parallel drainer (PR #121)
  with the live progress stream (PR #119): `Run` now owns one mutex-guarded
  `say` sink that writes every line to the returned report and to `Env.Progress`
  the moment it is produced, shared by claim, review and parallel session paths,
  so the live stream and the returned report always match.

- `38bf890` — the drainer runs sessions in parallel: each claimed issue takes a
  slot lock (`queue-drain-slot-<n>.lock`) plus a detached git worktree under
  `QUEUE_DRAIN_WORKTREE_DIR` (default
  `~/.local/share/factory/queue-drain/worktrees/`), capped by
  `QUEUE_DRAIN_MAX_PARALLEL` (default 2, `1` = serial). The pass lock now covers
  only housekeeping and claims and is released before sessions start; worktrees
  are removed after every session and orphaned ones are pruned at pass start
  (and by `factory queue-drain clean --apply`).

- `70d05a1` — `factory queue-drain run` streams its report lines to stdout as
  they happen again (like the shell drainer did) instead of dumping one blob
  when the pass ends: every phase line — lock, checkout sync, rebase, reap,
  review, draining, session, done/failed — now goes through a `say()` helper
  that mirror-writes to the new `Env.Progress` field (an `io.Writer`); library
  callers (nil `Progress`) keep receiving the exact same returned report.

- `8d6e604` — the queue drainer's systemd timer now ticks every 5 minutes
  (`OnCalendar=*:0/5`, was `*:0/15`): a newly labeled `agent-ready` issue waits
  at most 5 minutes instead of 15 for the next pass. The live references to the
  interval were updated in step — the timer header, `queue-drain.sh` (header +
  install/status lines), `status.sh`, the Go mirror (`internal/queuedrain`: env,
  install, help, and its two string-asserting tests), the docs (queue-drainer,
  agent-queue), and the factory skill; the PC side needs a
  `make queue-drain-install` re-install after merge.

- `2b10563` — `make build` replaces `make factory` (same CGO_ENABLED=0 go build
  recipe to build/factory) and `make clean` removes build/. `make help` is now
  generated from the Makefile itself (`##@` sections, `target: ## doc` lines)
  tinted with the banner.sh palette; docs/queue-drain-go.md rides along (renamed
  commands, fresh build figures: 3.8 MB, 4.4 s cold, 0.13 s incr).

- `d2a8ba2` — review sessions get a readable prompt: pending entries render via
  `reviewEntriesText` (id headers, unescaped bodies) instead of raw TSV lines,
  and `reviewReadFields` keeps empty fields (`strings.SplitN`), so a review body
  without a path shows its body text rather than a bogus `(file 0:…)` header.

- `ed39b2b` — queue-drain Go phase 5: the drainer folds into a single `factory`
  binary (`factory queue-drain <cmd>`); the systemd timer runs
  `build/factory queue-drain run`; `make queue-drain-*` wraps the binary; 62
  shell test cases retire from the suite.

## 2026-12-01

- `f30aa1d` — Queue-drainer Go port, phase 4b: the review pass moves to Go with
  byte parity against the shell — the manual `queue-drain review <PR>` command
  (prereqs, repo, not-open warning, drain lock, checkout sync), human-input
  collection over the review TSV (bash `IFS=$'\t' read -r` tab-collapse emulated
  exactly), the entries text and the review prompt (locked goldens generated
  from the real shell), review_launch and review_pass_once wired into the run
  pass (after reap, before pickup). New env: `QUEUE_DRAIN_BOT_USER` and
  `QUEUE_DRAIN_REVIEW_STATE_FILE`. The shell drainer stays the production binary
  until the step-5 cutover. (#108)

- `57acf09` — Makefile: `make lint` (gofmt check + go vet, local parity with the
  go job in .github/workflows/lint.yml, since prek has no Go hooks) and
  `go test ./...` inside `make test`, so the full Go suite no longer runs
  package-by-package only. (#108)

- `afb56d8` — Queue-drainer Go port, phase 4a: the drain pass (`run`) moves to
  Go with byte parity against the shell — lock, checkout sync, the phase-3
  mutative reap, the empty-body block, the headless `opencode run` launch with
  the timed-out 124 path, the session-log upload before the rc check, the return
  to master and the PR-open → `agent-done` swap. `QUEUE_DRAIN_TIMEOUT_SECONDS`
  invalid or non-positive falls back to 3600; `review` stays a stub (exit 2)
  until phase 4b. The shell drainer stays the production binary until the step-5
  cutover. (#108)

- `afd1f37` — Queue-drainer Go port, phase 3: `clean --apply`, `install` and
  `uninstall` move to Go with byte parity against the shell. The reap keeps the
  shell's edit-then-comment contract (a good relabel followed by a failed
  comment still warns and leaves the issue alone) pinned by a stub-log parity
  test; unit rendering is diff-verified against the real `sed`, including a root
  containing `&`; install/uninstall drive systemctl directly and keep the linger
  hint. The shell drainer stays the production binary until the step-5 cutover.
  (#108)

- `125d260` — Queue-drainer Go port, phase 2: `show`, `logs` and `clean --dry`
  move to Go with byte parity against the shell re-verified on live state,
  hermetic tests for each new file, and `logs` exec'ing the real `tail -f` with
  SIGINT/SIGTERM forwarded. The shell drainer stays the production binary —
  `clean --apply` exits 2 (not implemented).

- `8da4cc1` — Go spike for the drainer: `cmd/queue-drain` +
  `internal/queuedrain` re-implement `status` and `list` against the shell
  contract, `make queue-drain-spike` builds the static binary, and
  `docs/queue-drain-go.md` carries the migration plan and go/no-go call.
  Read-only on purpose — the shell drainer stays in production.

- `09868f0` — Headless sessions can finally ask. The drainer's prompt contract
  now says the interactive question tool never runs (headless, always
  cancelled); a question that meets the bar — the answer materially changes the
  implementation and cannot be assumed — goes out as ONE batched
  `**Question for the human:**` comment after pushing the WIP branch, then the
  issue flips to `needs-human` and the agent stops. The resume side (answer in
  the thread, same WIP branch) is stated for #95 to implement. Two over-broad
  negative assertions scoped to the executed relabel command shape. (#104)

- `e9b2904` — Review round on the fragment protocol: the fold-and-remove test
  now actually exercises `merge_into_section` (a pre-existing 2026-02-01 section
  receives the new entry at its top), and the fold validates the fragment body
  against the filename's own hash — a mismatched entry no longer folds, it
  aborts instead (#99).

- `2b9edc3` — Changelog fragments end the CHANGELOG.md collisions. Each change
  adds `changelog.d/YYYY-MM-DD-<hash>.md` holding its entry block instead of
  editing the shared file; `make changelog` (opencode/changelog.sh aggregate)
  folds fragments in — sections newest-first, entries by commit timestamp,
  unresolved hashes last — and deletes them, so parallel PRs never touch the
  same bytes again (#99).

- `39c4961` — Issue claims stop going zombie. Layer 1: claiming an issue
  comments the claim first, then flips `agent-ready` to `agent-working`, so a
  pass dying mid-claim leaves the issue cleanly agent-ready for a retry instead
  of an agent-working zombie with no log and no comment (seen on #89). Layer 2:
  a stuck `agent-working` claim with neither a session log nor a claim comment
  gets its age from the newest "labeled agent-working" event — epochs maxed
  globally across paginated `gh --jq` output — and is reaped after the stale
  threshold; with no resolvable evidence the claim stays untouched. Reap
  comments name their evidence source, and `reap_label_event` +
  `reap_label_event_pages` pin the fallback. (#93)

- `8e9d44f` — Queue PRs stop dirtying each other. Each pass now rebases every
  open queue PR whose linked issue is `agent-done` onto the latest `master` —
  oldest first, in a detached temporary worktree, pushed back with
  `--force-with-lease` pinned to the SHA seen at fetch time, so a branch that
  moved underneath fails the push instead of being clobbered. PRs without a
  `Closes #N` body and PRs whose issue is still `agent-working` are never
  touched. A conflicting rebase aborts, hands the issue to `needs-human`, and
  comments the conflicting files on the issue and the PR without failing the
  pass. The session prompt gains the matching contract: fetch, rebase onto the
  latest `master`, re-run the tests, and only then open the PR —
  `--force-with-lease` after that rebase is the only sanctioned force push,
  never a plain `--force`. Docs updated in `docs/queue-drainer.md` and
  `docs/agent-queue.md`; four new shell cases pin the clean rebase, the conflict
  path, the gate, and the prompt wording. (#89)

## 2026-11-30

- `6f450ae` — Finding a bug is now part of the job, not an accident: the
  drainer's session prompt gains the discovery contract. When a session meets
  something that meets the bar — real bugs, security issues, broken invariants,
  things that will bite later — outside its task's scope, it MUST file it as a
  new issue in the same repo via `gh-app-token gh issue create --repo`, not
  ignore it or scope-creep the task. Anti-spam: search the open issues first,
  link an existing issue instead of duplicating, mention in-doubt findings in
  the summary comment (see #77), and file at wrap-up with the PR and summary.
  Discovery issues follow the agent-task template and carry no labels (triage
  owns labels). Docs and the factory skill describe the rule; a new
  `queue-drain-prompt-discovery` shell case pins the instruction, the bar, and
  the anti-spam lines. (#85)

- `f6a9199` — The factory sign drops its rainbow for steampunk metals: the
  letter-by-letter lighting walks gold → amber → brass → copper → bronze → rust
  → iron grey (`220 214 178 173 137 124 240`); animation, unlit grey and the
  gates (TTY-only, NO_COLOR, show-once) are untouched. New
  `banner-steampunk-palette` shell case audits the animated render: the banned
  rainbow codes 46/51/201 are absent and all seven lit codes appear. (#86)

- `7929712` — The queue-drain snapshot self-delete now applies only to the
  genuine snapshot child. A run that inherited `QUEUE_DRAIN_SNAPSHOT=1` (any
  drainer-child command) armed the `rm -f -- "$0"` EXIT trap with `$0` set to
  the real script and deleted it on exit. The parent exports the mktemp snapshot
  path as `QUEUE_DRAIN_SNAPSHOT_PATH`, and a run self-deletes only when
  `QUEUE_DRAIN_SNAPSHOT` is set, `QUEUE_DRAIN_SNAPSHOT_PATH` is set and `$0`
  equals it byte-for-byte; every other combination fails closed to
  snapshot-then-exec. New shell case `queue-drain-snapshot-env-inherited`
  (inherited env on the real script, the bare issue repro on a copy, a
  genuine-child positive control); snapshot cases scope `TMPDIR` to a
  case-private dir so a suite run can never remove a live drainer's snapshot.
  `docs/queue-drainer.md` documents the gate. (#79)

- `ef4fdbf` — The drainer reaps stuck `agent-working` claims: a claim is stale
  when no live session process references the issue and its newest log (or, with
  no log, the "Queue drainer picked" claim comment) has been quiet longer than
  `QUEUE_DRAIN_REAP_STALE_MINUTES` (default 120). Each pass self-heals after
  sync_checkout — stale claims are relabeled `needs-human` with the explanatory
  comment (requeue stays on the human via `agent-ready`), a failed reap only
  warns and the pass continues, and a new `clean` subcommand runs the same
  sweep: dry-run by default, explicit `--apply` under a non-blocking lock. 12
  new shell cases + stub knobs; `docs/queue-drainer.md` updated.

- `2b6e4f2` — The drainer attaches each agent session's log to the issue as a
  GitHub Issue Artifact (`gh issue artifact create`), for successful and failed
  sessions alike; the artifact name `Agent session log <stamp>` correlates with
  the log file's timestamp, a failed upload only warns on the journal (the pass
  never flips because of it), and `gh < 2.103.0` fails fast in `check_prereqs`.
  Four new shell cases; `docs/queue-drainer.md` updated.

- `335d040` — Secrets-management spec answering issue #70: adopt sops with the
  age backend for repo-borne secrets (encrypted in-tree with `.sops.yaml` rules,
  decrypted on use, ~$0, agent-friendly — each canvas holds a short-lived age
  identity, no bearer token on every host); 1Password documented as the upgrade
  path (about `$110/yr` Business, about `$299/yr` Team Starter Pack) once
  headless scale justifies it; bare age rejected as standalone. Extras: GitHub
  push protection + secret scanning are free on this public repo, and the
  pre-commit scanner lineage is gitleaks → Betterleaks (v1.10.1). Spec only —
  implementation tracked as a separate TODO.

- `104d518` — Stage 2 of the task queue is built: the drainer
  (`opencode/queue-drain.sh` + systemd service + timer, a pass every 15 min on
  the PC) picks up the oldest `agent-ready` issue, claims it (`agent-working`),
  runs it headless with `opencode run --standalone --auto --archived` behind a
  lock and a 1 h timeout, then verifies an open PR with `Closes #N` exists —
  anything else (empty body, timeout, no PR) is labelled `needs-human` with a
  comment. `make queue-drain*` targets, `make sync` + `make status` coverage,
  `docs/queue-drainer.md`, 24 shell cases. Machine side still to do:
  `make gh-app-install`, then `make queue-drain-install` on the PC. Note: the
  connector push stripped the executable bit from `opencode/queue-drain.sh`,
  `sync.sh` and `status.sh` — restored in a follow-up commit from a real clone
  (`ca3e1b1`).
- `7f8bff2` — The labels sync gains its weekly run: the workflow now also
  triggers on a schedule (Mondays 07:00 UTC, after the measure and versions
  crons) so labels edited by hand in the UI get reverted to
  `.github/labels.yml`. Push, dry-run on pull requests and manual dispatch are
  unchanged.
- `d341371` — The queue's labels are code now: `.github/labels.yml` declares
  `agent-ready` / `agent-working` / `needs-human` (name, color, description) and
  `.github/workflows/labels.yml` syncs them with
  crazy-max/ghaction-github-labeler v6 on every push to master that touches the
  file (dry-run on pull requests, `skip-delete: true` so GitHub's default labels
  are never removed). The sync runs with the repo's `GITHUB_TOKEN`
  (`issues: write`) — no PAT, no App involvement. `docs/agent-queue.md` points
  at the YAML as the single source of truth. Note: the workflow file itself
  could not be pushed through the Muse GitHub App (no `workflows` permission) —
  it rides in a follow-up commit from a real clone.
- `bbc9aa9` — The factory gains a task queue: one GitHub issue = one task.
  `.github/ISSUE_TEMPLATE/agent-task.md` is the template (context, task,
  acceptance criteria, constraints, out of scope), `docs/agent-queue.md` is the
  protocol (labels `agent-ready` → `agent-working` → PR with `Closes #N` →
  `needs-human` when blocked, triage rules, manual pickup, the open permissions
  decision), and the `factory` skill points at it. Stage 1 is manual: the human
  moves the labels and pastes the issue body into the session — the App has
  `contents` + `pull_requests` only, so reading issues needs `issues: read` and
  claiming them needs `issues: write` (human step, App settings). The drainer
  cron is stage 2, not built yet. `TODOs.md` gains the P1 first-run item and the
  P2 drainer item.
- `a6a9e7c` — The GitHub App now serves opencode directly on the host, not only
  the Canvas container: `opencode/gh-app.sh` (`install` / `status` /
  `uninstall`) validates the shared key (mode 600) and App ID, links the
  `gh-app-token` helper into `~/.local/bin` and pins it as the global git
  credential helper, so `git push` works transparently and
  `gh-app-token gh pr create …` opens PRs with a fresh token. The helper
  resolves the App ID and the key from the host files when the env vars are
  unset, and `opencode/AGENTS.md` now tells the agent to suggest shipping itself
  at the end of a task (offer to commit, push and open the PR) instead of
  waiting to be asked. `make status` gains the `github app` row and
  `docs/github-app-opencode.md` documents the wiring. Machine side still to do:
  run `make gh-app-install` on the PC and verify a token mints.
- `fab4a7f` — The factory gains its own control plane: the opencode web UI over
  Tailscale. `opencode/web.sh` runs it (`run` / `install` / `status` /
  `uninstall`), `opencode-web.service` is the systemd user unit that binds the
  PC's Tailscale IPv4 on port 4096 with a password file at
  `~/.config/factory/opencode-web.env`, `make web*` targets wrap it,
  `make status` gains the `opencode web` row, and `make sync` keeps it aligned
  (restart after an opencode upgrade, unit refresh, start when down).
  `docs/web-ui.md` documents install, laptop access, password rotation and the
  tailnet-only security notes. Machine side still to do: deploy on the PC and
  confirm a session with a `todowrite` shows its todos in the web UI.
- `adfbe65` — The task queue gets its fourth label: `agent-done` (#1d76db),
  applied by the agent itself the moment its PR is open
  (`gh-app-token gh issue edit N --remove-label agent-working --add-label agent-done`).
  The label names the agent's state — "finished, awaiting review/merge" — not
  the task's final state: the issue still closes at merge, the drainer never
  merges, and `agent-done` is never applied before a PR exists (an agent that
  never opens one keeps `agent-working`, or the drainer moves it to
  `needs-human`). `build_prompt` commands the swap; `docs/agent-queue.md`,
  `docs/queue-drainer.md` and the SKILL describe the four-label lifecycle; the
  labels workflow creates the label automatically after merge. The shell suite
  grows to 154 cases, and its cases now unset `BASH_ENV` + the `QUEUE_DRAIN_*`
  vars at start — sessions spawned by the live drainer inherit
  `QUEUE_DRAIN_SNAPSHOT=1`, so the snapshot trap deleted the script under test
  mid-suite (18 cascading 127-failures, root-caused via xtrace).

## 2026-11-29

- `2d1bde4` — The openhands setup guide is English now. `openhands/README.md`
  was entirely in French; it reads in English from top to bottom (what `up`
  does, usage, host-identity migration, GitHub App wiring, ACP agent profiles,
  persistence and known limits), keeping every code block, table and file path
  as-is. This closes the gap between the codebase — whose script output, make
  targets and test harness are already all-English — and its user-facing docs.

- `46c3750` — The root README catches up with the recent toolchain: `openhands/`
  joins the list of configurations (it was missing although it is a whole
  directory) and gains a matching `### openhands` usage section; the Quick start
  now points at the root `versions.env` version pins shared by `setup.sh`, the
  openhands launcher and `opencode/setup-director.sh` (checked weekly by
  `.github/workflows/versions.yml`); and the Development section shows
  `make test` / `make help` alongside the individual suites, documents the
  TTY-only `banner.sh` sign and links to this CHANGELOG as the record of notable
  changes.

- `284b6df` — `banner.sh` now exports its `C_*` color palette in both the TTY
  and non-TTY branches, resolving the shellcheck SC2034 failure that broke CI
  `prek`. Exporting counts as a use for shellcheck, so the `disable` directive
  wasn't needed, and subshells inherit the palette as a side benefit. The other
  half of the CI failure is cleaned up alongside: CHANGELOG.md is rewrapped at
  prettier's 80 columns (`3e06236`) to satisfy the new `.prettierrc` override
  that landed on this branch.

- `(hash)` — GitHub auth is now shared across every project session and headless
  pushes self-heal. `credential_get()` (`openhands/bin/gh-app-token`) accepts
  both credential-protocol dialects — the legacy `url=` line and the parsed
  fields (`protocol=`/`host=`/`path=`/`wwwauth[]`) that git 2.46+ sends headless
  — and mints an installation-wide token when no repo is derivable instead of
  dying, so plain `git push` works again for sessions that never had the
  inline-URL workaround. The global rules (`opencode/AGENTS.md`) gain a
  `## GitHub auth` section documenting the helper, token hygiene and the
  always-stale `/tmp/opencode/gh_token`; `specs/openhands-github-app.md` §4
  records the observed wire format; and the shell suite exercises both dialects
  plus foreign-host rejection.

- `(hash)` — Canvas conversations get a condenser: the embedded opencode config
  written by `write_config()` (`openhands/openhands.sh`) now carries the
  top-level `compaction` keys (`auto`, `keep.tokens` 16384, `buffer` 25%), so
  ACP agents — which have no condenser of their own — stop failing the canvas
  condense action with 409 "No condenser configured". `ensure_config()` also
  regenerates the staged `opencode-container.jsonc` whenever its content drifts
  from the embedded heredoc: the old skip-if-exists semantics stranded existing
  installs on a stale config, the exact condition that left deployed Canvas
  without these keys.

- `c941380` — The canvas "compact context" button works for ACP agents: the new
  `openhands/acp_compact.py` (stdlib-only) patches `EventService.condense` so
  ACP agents delegate manual condensation to opencode's embedded HTTP API
  (`POST /api/session/{id}/compact`) instead of raising 409 "No condenser
  configured". It discovers the opencode serve process and its dynamic
  port/password through `/proc` (cmdline, environ, socket-inode matching), then
  polls the session's message list for the compaction message until it
  completes, fails, or outlives the wait window — every outcome except
  completion surfaces through the existing 409 path with opencode's error. The
  delegation runs off the agent server's event loop (asyncio.to_thread). Shipped
  via `openhands/Dockerfile`: the module is copied to `/opt/agent-canvas/tools/`
  (already on `OH_EXTRA_PYTHON_PATH`) and `canvas_ui_tool.py` gains an
  `import acp_compact` trigger line, covering both the agent-server and
  automation startup imports.

- `(hash)` — Configure ShellCheck to follow `versions.env` in
  `.pre-commit-config.yaml` by setting `--source-path` to `SCRIPTDIR` and `.`,
  resolving SC1091 failures on the migration branch.

## 2026-11-28

- `a6eae02` — Run Canvas as the host UID/GID via a thin derived image,
  preserving its named account/home and non-root entrypoint. Remove recursive
  workspace ACL grants and retire the legacy key-read ACL. Add explicit
  backed-up state migration and dry-run-capable repair of selected workspaces'
  UID/GID 10001 entries; leave unrelated owners and checkouts alone. Add shell
  regressions and opt-in disposable Docker tests for bidirectional Git writes
  and state migration.

- `653715d` — Renamed the repo `dotfiles` → `factory` — README (title, scope
  line, `mlhamel/factory.git` clone URL, `~` paths), `package.json` name,
  `setup.sh` banner and sysctl conf `99-factory-inotify.conf`, the maintenance
  skill dir (`opencode/skills/dotfiles` → `factory` plus frontmatter), opencode
  AGENTS.md + README, lint.yml comment, homebrew/openhands READMEs, threat-model
  scope, TODOs title with the P3 "Repo scope / name" item checked off, and test
  tempdir prefixes (`factory-*`). Deployed `~/.config/opencode` copy aligned.
  Historical records (specs, earlier CHANGELOG entries, eval fixtures,
  `.director/` runtime state) stay untouched; the git remote already points at
  `mlhamel/factory.git`.

- `a009b4f` — Document the end-to-end setup commands in `openhands/README.md`:
  place the key and App ID, run `up`/`status`, apply branch protection with a
  disposable PAT (one approval, dismiss stale, code owners, `prek`/`test`
  checks, linear history, enforce admins) and add CODEOWNERS to a repo newly
  opened to the app.

- `4d3c93f` — Require owner review on every change: `.github/CODEOWNERS`
  (`* @mlhamel`) plus branch protection on `master` — one approval, dismiss
  stale approvals, up-to-date branches with the `prek`/`test` checks, linear
  history, no force pushes, enforced for admins. Agent pushes and human pushes
  both land through a reviewed PR.

- `651bcff` — Repair OpenHands startup with the optional GitHub App: mount the
  key at `/run/openhands-github-app.pem`, outside Canvas's writable `.config`;
  validate owner and ACL permissions without rejecting the launcher's own
  read-only UID 10001 grant on the next start. Reject incompatible existing
  mounts with a restart hint, wait for the UI before configuration installation,
  surface startup logs, and avoid false missing-file reports for stopped
  containers. Shell regressions include real ACL repeatability and unsafe-ACL
  rejection on disposable fixtures.

- `0c81f0b` — GitHub App push + PR for the Canvas agent (PR
  `feat/openhands-github-app-2026-11-28`): new `openhands/bin/gh-app-token`
  helper — minted on demand, used as the container's git credential helper
  (`gh-app-token gh <args>` for `gh pr create`); key absent → `up` warns and
  continues, mode != 600 or missing App ID → `up` fails with the fix in the
  message. README with the human steps.

- `03eea65` — Migrate the OpenHands container to opencode 2.x and centralize the
  pins (PR `feat/opencode-2x-migration-2026-11-28`): `OPENCODE_VERSION=2.4.2`,
  `DIRECTOR_VERSION=v1.23.0`, `AGENT_CANVAS_VERSION=1.46.0` live only in root
  `versions.env`, sourced by `setup.sh`, `opencode/setup-director.sh` and
  `openhands/openhands.sh` (env overrides win; `measure.yml` greps
  `OPENCODE_VERSION`). The container config becomes the v2 schema (`providers` /
  `package` / `settings`) written for the pinned binary, installed via the V2
  installer (`opencode.ai/v2/install`) — a leftover 1.x in the container is
  replaced on `up`, one that survives is a hard fail, and the image tag follows
  `AGENT_CANVAS_VERSION`. `.github/dependabot.yml` now scopes to the
  `github-actions` ecosystem: Dependabot cannot edit version strings inside
  shell pins, and docker does not apply (no Dockerfile). The pins themselves get
  the new weekly drift check `.github/workflows/versions.yml` (npm latest for
  `@opencode/cli` and `@openhands/agent-canvas`, newest release tag for
  Director; a behind pin writes a summary and fails the job). Renovate with
  `regexManagers` is the noted alternative for updating `versions.env` directly,
  not built. Director verified against the pinned opencode:
  `director install --opencode`, `director doctor`, and a boot-level config +
  plugin load all exit 0. Live `openhands.sh down && up` on the Framework
  remains the human end-to-end check.

## 2026-11-26

- `60fc295` — Record stderr on failed eval runs (PR
  `fix/measure-record-stderr-2026-11-26`): the cloud runs kept failing 0/5 with
  tokens 0 and no message — `runAgent` captured opencode's stderr but `runTask`
  dropped it from the results. Each task's `run` entry now carries `errorEvents`
  and, when non-empty, `stderr` (last 2000 chars), so the next failure shows the
  actual API error instead of just exit 1. The key never appears there (the
  config carries only the `{env:...}` reference). Unit tests 29 → 30 cases in
  `test/eval/run.test.js`.

- `a79debc` — First successful cloud measurement (2026-11-27 15:40 UTC): after
  the PR #38 fix, the scheduled run passed 5/5 tasks, all scores 1.00, tokens
  108,228 total (96,630 in / 11,598 out), cost 0, ~133 s agent time (bot commit
  `a79debc`). The measurement loop is now proven end-to-end.

- `48dd4fe` — Provider package and settings for the cloud run (PR
  `fix/measure-provider-package-2026-11-27`): the 2026-11-27 run finally
  surfaced the real error — `Unsupported package for ollama/glm-5.3-flash:`
  (empty package — the message ends with a bare colon). `evalConfig` set the
  endpoint under the v1 `options` key, which opencode v2 silently ignores, and
  set no `package` at all. It now writes the v2 shape from the repo's own
  `opencode/opencode.json`: `package: "aisdk:@ai-sdk/openai-compatible"` plus
  `settings` — cloud mode
  `settings: { baseURL: "https://ollama.com/v1", apiKey: "{env:OLLAMA_API_KEY}" }`,
  local mode `settings: { baseURL: "http://localhost:11434/v1" }`. The next run
  will show whether the key reaches the provider (a 401 would mean it doesn't)
  or the model finally answers. Unit tests updated in place (`run.test.js` stays
  at 31 cases).

- `66775cd` — Record the error message from the JSONL stream (PR
  `fix/measure-record-error-2026-11-27`): the 2026-11-27 cloud run still failed
  0/5 with `errorEvents: 1` and no `stderr` — opencode writes nothing to stderr,
  the API failure lives in the JSONL `error` event (`error.data.message`), and
  the harness only counted those events without reading the message.
  `summarizeEvents` now captures the first error message (real shape
  `error.data.message`, with `error.name` / string fallbacks, truncated to 500
  chars) and each task's `run` entry records it as `error`. The stub's `fail`
  mode now emits the real opencode error shape. Unit tests 30 → 31 cases in
  `test/eval/run.test.js`.

- `26cab86` — Trailing newline on eval results JSON (PR
  `fix/measure-results-newline-2026-11-26`): the harness wrote the results file
  with `JSON.stringify` and no trailing newline, so every bot commit re-broke
  prettier (Mathieu hand-fixed two files in `39b4df4`, the next run broke it
  again on the new file). `runAll` now writes the JSON with a trailing newline,
  the committed `2026-11-26-ollama-glm-5-3-flash.json` is fixed the same way,
  and a test asserts the results file ends with `\n` (assertion added to the
  existing results-file test; `run.test.js` stays at 29 cases).

- `679685e` — Cloud model names for the scheduled measurement (PR
  `fix/measure-cloud-model-names-2026-11-26`): the first dispatched cloud runs
  failed 0/5 (tokens 0, ~2 s) because the harness sent the local `:cloud` model
  names to the direct API, which only knows names without `:cloud` (verified
  against the live `https://ollama.com/v1/models` list — 25 models, zero
  `:cloud` ids). `resolveModel` (`eval/run.mjs`) now translates the id to its
  cloud name whenever `OLLAMA_API_KEY` is set (`glm-5.3-flash:cloud` →
  `glm-5.3-flash`, `gemma4:cloud` → `gemma4:31b`) and the harness uses the
  resolved name for the config, the `-m` flag, the results file and the history,
  pinning only the cloud models in cloud mode; without the key everything is
  unchanged. A bare `glm-5.3-flash` (no `ollama/` prefix) also fails — it never
  creates a session — so the id keeps its provider prefix. Also fixed the two
  `history.test.js` assertions that pinned the committed log to exactly the two
  seed entries: the bot legitimately appends real runs, so they now assert the
  log starts with the seeds (append-only) and the SUMMARY is reproducible from
  the current log. Unit tests 26 → 29 cases in `test/eval/run.test.js`.

- `6a22310` — Measure ollama cloud models with a secret (PR
  `feat/measure-ollama-cloud-key-2026-11-26`, implements
  `specs/measure-ollama-cloud.md`): the `measure.yml` Measure step forwards the
  `OLLAMA_API_KEY` repository secret into the job environment and `evalConfig`
  (eval/run.mjs) points the pinned ollama provider at `https://ollama.com/v1`
  with an `apiKey: "{env:OLLAMA_API_KEY}"` reference whenever that env var is
  set — without it the written config stays byte-identical and keeps pointing at
  the local gateway, and the literal key never lands on disk. `{env:…}`
  expansion was verified against the pinned 2.3.0 binary with a local capture
  server; two unit tests cover the with-key and without-key config shapes (eval
  cases 24 → 26). README and TODOs note the pending real-token end-to-end run.

- `6d453d6` — Scheduled CI measurement (PR `feat/measure-gh-actions-2026-11-26`,
  implements `specs/measure-github-actions.md`): `.github/workflows/measure.yml`
  runs `eval/measure.mjs` on the full suite every Monday 06:00 UTC (cron
  `0 6 * * 1`) and on `workflow_dispatch`, then commits `eval/results/` back
  from a `measure` concurrency group (`contents: write` only). The model follows
  a fixed precedence — dispatch input > repo **variable** `EVAL_MODEL` > the
  default `opencode/big-pickle` (free, no gateway, no key; dry-run proof:
  `docs-tree-sync` pass 1.00, 18157 tokens, cost 0, 41 s, scratch
  `HOME`/results, with the always-on `providers.ollama` block in `eval/run.mjs`
  evalConfig untouched — the spec's §2 conditional fix was not needed). The
  commit-back step runs `if: always()` (a failed run is still recorded), skips
  when nothing changed, commits as `github-actions[bot]` with
  `chore(eval): record scheduled measurement $(date +%F)` and pushes
  `HEAD:refs/heads/<ref>`, working from schedule and dispatch alike. The
  workflow installs opencode 2.3.0 via the **V2** installer
  (`curl -fsSL https://opencode.ai/v2/install | bash -s -- --version 2.3.0`, the
  same pin as `setup.sh`) — the plain `opencode.ai/install` URL is V1-only,
  rejects v2.x, and V1 lacks the harness's `--standalone/--auto/--archived`
  flags (verified 2026-11-26: 1.19.6 exits 1 in ~0.3 s with an empty
  transcript). `eval/README.md` gains a "Scheduled measurement" section, a
  no-gateway note for opencode-provider models in the prerequisites, and two
  known-limit updates (`opencode run` flags now verified against the pinned
  2.3.0 binary; real evals are manual or scheduled — CI runs the mocked
  mechanics only and the weekly job spends only the free big-pickle quota unless
  dispatched with a paid model). `TODOs.md`'s P1 Evals entry records the
  outcome; `specs/README.md` already indexes the spec and the spec itself stays
  `status: draft`.

- `7717904` — Measurement v1: eval history + trend summary (PR
  `feat/measure-eval-2026-11-26`, implements `specs/measure-eval-v1.md`):
  `eval/history.mjs` defines the run entry schema (ts, agent, model, task,
  score, per-check pass map, tokens, duration, source, note) and owns two
  artifacts — the append-only log `eval/results/history.jsonl` (one JSON object
  per line, never rewritten or deduped) and `eval/results/SUMMARY.md`, a pure
  re-render of the log (per-run table plus mean score per agent × model × task,
  nulls as `—`); anything that wants to chart the history consumes the log, not
  the summary. `eval/measure.mjs` wraps the runner with the same flags/env to
  run the tasks, then assert the score, append one entry per task, and
  regenerate the summary — a failed run is still recorded, exit 1 either way.
  `eval/record.mjs` records runs done by hand outside the harness (OpenHands)
  with the same schema. New test suite `test/eval/history.test.js` covers the
  schema, the append-only log, summary/trend rendering and both CLIs against a
  stub opencode. The log is seeded with the two same-day `docs-tree-sync`
  baselines: opencode 3/3, 18372 in / 3886 out, 18.8s; openhands 3/3, tokens
  unknown (164128 total, mostly cached). `eval/README.md` gains the new files
  under Layout and a "Measuring over time" section.

- `51e8d12` — Specs docs: OKF frontmatter + index (PR
  `feat/measure-spec-2026-11-26`, follows up the same-day spec move/create
  commits): `specs/measure-eval-v1.md` gets OKF v0.3 frontmatter
  (type/title/description/tags/timestamps, `status: draft`, `generated.by` set
  to `human:mlhamel`, three `sources` with `../` relative paths into `eval/`)
  and a `## Citations` section — H2 is a deliberate deviation from OKF's
  `# Citations` because MD025 requires a single H1 and the doc already leads
  with its title; the shared `.markdownlint-cli2.jsonc` sets
  `MD025.front_matter_title: ""` so frontmatter titles don't collide with the
  doc H1; token figures are flagged as reported-by-session with no committed
  artifact backing them. New `specs/README.md` indexes the spec and the root
  README links it.

- `51e8d12` — Agent file-ownership rule (PR `feat/measure-spec-2026-11-26`):
  `opencode/AGENTS.md` gains a "File ownership" section — when an agent runs as
  a different uid than the workspace owner (Canvas agents, uid 10001), anything
  it creates inherits its uid and later breaks host-side pre-commit hooks and
  git writes (this session's `specs/README.md` + `.git/config` drifted that way
  and needed a manual chown). The rule mandates handing ownership back at
  creation time, not commit time: capture the workspace owner once (`stat`),
  then `sudo chown -hR <u>:<g> <new path>` right after each creation, including
  paths git writes under `.git/`; sudo is passwordless in the canvas and a no-op
  on the host. `bin/oh-fix` stays the manual repair for leaked sessions (its
  `--all` sweep must stay scoped away from `.opencode/node_modules`, which stays
  agent-owned by design).

- `8d22ab8` — OpenHands setup: config dir + output limit (PR
  `fix/openhands-config-output-2026-11-26`, follow-up to PR #21, which merged
  before these two fixes landed on its branch): `install_config` now creates the
  destination directory (`mkdir -p`) before `docker cp` — a fresh container has
  no `.config/opencode/` yet (opencode creates it on first run) and the copy
  fails without it — and the embedded config pins `limit.output` (65536) on
  every model. Opencode 1.19.6 rejects a config with only `limit.context`
  ("Configuration is invalid … Missing key …limit.output") and exits before the
  ACP handshake, which surfaced as "Failed to start ACP server: Connection
  closed". The `openhands-up` shell case now asserts the `mkdir -p` +
  `docker cp` + `chown` and the `output` limit.

- `7373c8e` — OpenHands setup: config copied, not mounted (PR
  `fix/openhands-config-copy-2026-11-26`): the first live run of `openhands.sh`
  failed — agent-canvas refused to start, "Browser config directory is not
  writable: /home/openhands/.config". The bind-mount of the config file into
  `.config` made that directory non-writable for uid 10001. The config is now
  copied into the container (`docker cp` + `chown 10001:10001`) on every `up`
  instead of mounted, so a recreated container always gets the current config
  and the image's `.config/opencode/` (node_modules and friends) stays intact.
  The `openhands-up` shell case now asserts the `docker cp` + `chown` instead of
  the read-only mount.

- `b7d31fa` — OpenHands one-command setup (PR
  `feat/openhands-setup-2026-11-26`): `openhands/openhands.sh` brings up Agent
  Canvas fully configured — ACL for the container user (uid 10001, recursive +
  default) on the projects dir and the persistent opencode dir, a container
  opencode config (Ollama provider → `host.docker.internal:11434`, the 9 gateway
  models pinned, GLM-5.3-Flash first) mounted read-only, the container started
  detached (`openhands-canvas`, image 1.43.0, state volume + projects +
  persistent `~/.local/share/openhands/opencode` + config), opencode installed
  inside when missing (the install lands in the persistent dir, so it is a
  one-time cost), and a health check on the UI. The embedded config uses the
  opencode v1 schema (`provider` / `npm` / `options`) because the install script
  provides 1.19.6; a 2.x container binary would need the v2 schema (`providers`
  / `package` / `settings`). The ACP preset (Custom, `opencode acp`,
  `ollama/glm-5.3-flash:cloud`) stays a one-time UI setting — there is no stable
  API to pre-seed it — but it persists in the state volume. `up` is idempotent;
  `down` / `status` / `restart` / `help` included. Tests: 3 new `openhands-*`
  shell cases (help, stubbed `up`, stubbed `status`); shell harness 40 → 43. The
  Docker steps are not covered by the harness (stub `docker`) — the first live
  run on the Framework is the real test.

- `e8d0e5d` — eval harness fixes (PR `feat/eval-harness-fix-2026-11-26`): the
  four bugs the November eval comparison exposed — tokens and cost are now read
  from `event.part` on `step_finish` (opencode 2.4.1 nests usage there; the
  top-level fields stay as a fallback, never summed), the generated
  `opencode.json` pins the gateway model list (`providers.ollama`, 9 models,
  `limit.context` 65536 each) so `:cloud` models resolve under a scratch HOME,
  the agent spawn drops `OLDPWD` and sets `PWD` to the scratch workdir, and a
  live-repo guard snapshots the repo (HEAD + `git status --untracked-files=all`)
  around each task and fails the task when the live repo moved — the harness's
  own transcript writes are excluded, and the guard skips instead of failing
  when the repo state cannot be read. Tests: 15 → 24 eval cases (pinned config,
  `event.part` tokens, agent env, guard pass/trip/ transcripts).

## 2026-11-25

- `3772605` — `bin/oh-fix` (PR `feat/oh-fix-2026-11-25`): the OpenHands
  post-task ownership fix, versioned and installed by the bootstrap —
  `opencode/bin/oh-fix` retakes files the Canvas agent (uid 10001) left behind
  in a mounted workspace (`OH_FIX_ROOT`, default `~/src/github.com/mlhamel`) and
  repairs executable bits the way the `check-executables-have-shebangs` hook
  expects (text without a shebang loses `+x`, a script with one gains it);
  `opencode/install.sh` symlinks it into `~/.local/bin` (with a `chmod +x` that
  repairs the mode when the file landed 644 from an API push, and a guard so a
  missing tool never fails the bootstrap) and `opencode/README.md` lists it in
  the `bin/` tree. Tests: 4 new `oh-fix-*` shell cases (happy path, dry-run,
  refusal outside the root, no-args repo detection) plus a symlink assertion in
  the `setup-*` cases; shell harness 36 → 40.

## 2026-11-24

- `9e28099` — TODOs: new "Agent cloud/async — OpenHands" section (PR
  `fix/openhands-todo-section-2026-11-25`): from the AI software factory
  landscape tour (2026-11-25), the trial plan for OpenHands Agent Canvas as the
  factory's async agent — local Docker trial, eval comparison against opencode,
  the ACP option, a dedicated always-on PC, and the adopt-or-drop decision.

- `71eff84` — Pre-commit: exclude `.opencode/` from the markdownlint hook (PR
  `fix/precommit-exclude-opencode-2026-11-24`): the `markdownlint-cli2` hook had
  no `exclude`, so its `**/*.md` glob swept the untracked scratch file
  `.opencode/STATE.md` and blocked a commit on opencode's own state, not on the
  changes. The hook now excludes `^\.opencode/` in `.pre-commit-config.yaml` and
  the glob list in `.markdownlint-cli2.jsonc` gains `!.opencode/**`. Verified: a
  dirty `STATE.md` is ignored while a real violation in another `.md` is still
  caught (50 files, 0 issues on a clean tree).

- `12060e4` — Shared classify() helper (PR
  `fix/shared-classify-helper-2026-11-24`): `opencode/lib/session-classify.js`
  is the one shared helper for `director.js`, `review-enforcer.js` and
  `session-nudger.js` — session classification (child/top/foreign/unknown) plus
  the server-wide event subscription, which the three plugins each reimplemented
  and had already diverged on. Converged: a turn ends on succeeded, interrupted
  OR failed (director's Stop now fires and the nudger now counts on failed
  turns), and the event loop is guarded twice everywhere (per-event catch plus
  an outer catch around the stream). The helper lives in `opencode/lib/`, not
  `plugins/` — opencode loads every file under `plugins/` as a plugin. Tests:
  new `test/plugins/session-classify.test.js` (15 cases); plugin suites grow 63
  → 83, eval 15/15, profiles 12/12, shell harness 24/24. `session-logger.js`
  keeps its own narrower `isChild` (follow-up candidate).

- `88264ba` — Git push rules fix (PR `fix/git-push-rules-2026-11-24`): the
  blanket `git push *` deny from the threat-model v1 broke the factory flow
  (agents must push branches and open PRs). `policies` and the `feature` /
  `infra` profiles now deny only the dangerous shapes — force-push, delete, push
  to `master` / `main`, bulk push — while branch pushes stay allowed (on `ask`
  in the profiles); `explore` and the eval runner keep the blanket deny. Threat
  model updated: push patterns are best-effort (abbreviated long options,
  `git -c ... push`, bare `git push` on `master` all evade them) — GitHub branch
  protection on `master` is the control that actually guarantees nothing lands
  there, and the PR could not verify its status from the VM (check the repo
  settings). Profile tests grow 10 → 12 cases.

- `990addc` — Sandbox / threat model (PR `fix/sandbox-threat-model-2026-11-24`):
  `docs/threat-model.md` (assets, adversaries, the seven-rule never-list,
  enforcement layers, known holes, v2 OS sandbox) and three per-project profiles
  in `opencode/profiles/` (`explore` read-only, `feature` default, `infra` with
  a narrow sudo allowlist), all carrying the never-list and guarded by
  `test/profiles/profiles.test.js` (10 cases). The global `opencode.json` gains
  the secret `read` / `external_directory` denies, the `git push *` deny, and a
  `policies` hard-deny for the shell half of the never-list (documented in the
  official V2 permissions doc and valid against the live config schema; verify
  with `opencode debug config` on 2.3.0 before relying on it). The eval runner's
  generated config carries the never-list too. Verified against the current
  official docs: a shell pattern ending in a space plus `*` also matches the
  bare command (the PR #2 note that said otherwise was wrong), and the default
  `external_directory` policy is allow, not ask. opencode 2.3.0 core has no
  native OS sandbox — that is v2 (`opencode-sandbox` /
  `universal-opencode-sandbox` plugins, bubblewrap / sandbox-exec). CI needs one
  line from a real clone (`node --test test/profiles/*.test.js` in the `test`
  job): the API refuses workflow files (403).

- `b355acd` — Evals v1 — reference tasks harness (PR `fix/evals-v1-2026-11-24`):
  `eval/run.mjs` (node ESM, no deps) runs each reference task in a scratch copy
  through
  `opencode run --standalone --auto --archived --format json -m <model>`, scores
  with deterministic checks only (no LLM-as-judge), and writes
  `eval/results/<date>-<model-slug>.json`. 5 reference tasks (planted one-line
  bugs, missing test cases, docs tree sync, Darwin services fail case);
  discrimination validated without a model (checks fail on the fixture
  as-shipped, pass on a manually-fixed copy). Self-tests `test/eval/run.test.js`
  (15 cases, stub opencode); CI runs the mocked mechanics only, real evals are
  manual. `modelDigest` is null in v1 (no reliable digest for ollama `:cloud`
  models — see Run reproducibility). Known limit: the `opencode run` flags were
  verified against current docs, not the pinned 2.3.0 binary — re-check with
  `opencode run --help` before a real eval. Note: the API push of the first
  commit reset all eight `.sh` files to mode 644 (same blobs, mode only) — the
  mode-only commit `7273c95` on this branch restores `+x`, and CI went green
  after it.

- `1eecb80` — macOS bootstrap parity (PR `fix/macos-bootstrap-2026-11-24`):
  `setup.sh` now runs `brew bundle` on Darwin instead of printing a manual hint
  (WARN + continue when Homebrew is missing or the bundle fails, so a packages
  failure never aborts the bootstrap); `setup-ollama.sh` installs ollama via
  Homebrew and starts the gateway with `brew services start ollama`, keeping the
  manual hint + exit 0 only when Homebrew is absent. The Brewfile gains the
  bootstrap dependencies (`python`, `jq`, `ollama`) and the `docker` cask is
  renamed `docker-desktop` (the bare `docker` token is a deprecated alias); the
  2022 `Brewfile.lock.json` (Monterey, Homebrew 3.6.7) is deleted —
  `brew bundle` regenerates it on first run. Director needs no change: the fork
  installer maps `darwin/arm64`/`darwin/amd64` and upstream v1.23.0 ships both
  tarballs. Shell harness 17 → 24 cases (Darwin simulated with a stub `uname`;
  `node --test` unchanged at 63). Known limit: no run on a real Mac yet — the
  first macOS bootstrap is still to be validated by hand.

- `ce25e09` — Automatic cloud fallback (PR `fix/cloud-fallback-2026-11-24`):
  opencode 2.3.0 has no native fallback chain — only a catalog default ("falls
  back to the newest available supported model", opencode.ai/docs/models) — so
  the fallback is a new plugin `opencode/plugins/cloud-fallback.js` built on the
  V2 `retry` hook + `switchModel` (opencode.ai/docs/build/plugins/server; same
  pattern as the community failover plugins, implemented locally with zero
  dependencies). A failed call on an ollama `:cloud` model whose error reads as
  cloud-unavailable (gateway down, model not registered / not signed in;
  401/402/403/404/502/503/504 or network/not-found/auth text) switches the
  session to local `ollama/qwen3:4b` and retries the same step, with a one-shot
  notice prompt; 429 and other errors are left to OpenCode's built-in retry. On
  the next user message the plugin probes `GET /api/tags` (2s timeout) and
  switches back to the primary cloud model when it is listed again; a manual
  model change while fallen back clears the state, and `session.deleted` drops
  it. Opt out with `CLOUD_FALLBACK=0`; tune with `CLOUD_FALLBACK_MODEL`,
  `CLOUD_FALLBACK_GATEWAY`, `CLOUD_FALLBACK_TIMEOUT_MS`.
  `cloud-fallback.test.js` adds 19 cases (44 → 63 plugin cases) and the mock
  gains a `switchModel` recorder; the shell harness is unchanged (17/17, no
  shell files touched). Known limits: a slow-but-alive cloud is not detected
  (only failures trigger the hook); a failed title / compaction call can trigger
  a session-level switch; the switch-back assumes registered cloud models show
  up in `/api/tags` (the inventory behind `ollama list`) — a wrong "yes"
  self-corrects on the next failed call. The "second provider (Z.ai direct)"
  half of the TODO item is not done.

- `df2c139` — director.js portability + overwrite detection (PR
  `fix/director-portability-2026-11-24`): the fallback binary tier no longer
  hardcodes a personal home path — it resolves from `DIRECTOR_BIN` / PATH /
  `~/.local/bin` / `~/.claude/director/bin`, all derived from `$HOME`
  (`process.env.HOME` with an `os.homedir()` fallback), with a
  `DIRECTOR_FALLBACK_BIN` override for the fallback tier; the stale comment
  about an installer placeholder substitution (which the committed code never
  used) is replaced by the real resolution. Overwrite detection is a CI
  tripwire: a test asserts the plugin source still carries its `V2 STOPGAP PORT`
  marker and no hardcoded home path, so a silent replacement of the managed file
  by `director install --opencode` fails CI (the plugin itself writes no files,
  so there is nothing to guard at runtime). `director.test.js` grows 9 → 15
  cases (HOME tiers, override precedence, no-binary degrade, marker); the 10s
  hook timeout is untouched.

- `6d4955f` — Honor `SKIP_DIRECTOR`/`SKIP_OLLAMA` in setup.sh itself (PR
  `fix/setup-skip-2026-11-24`): `setup.sh` documented both skips in its header
  but never tested them — it invoked `setup-director.sh` and `setup-ollama.sh`
  directly and unconditionally, so the skips only worked if the sub-scripts ran.
  Both steps now guard on their `SKIP_*` with the same skip messages as the
  sub-scripts. `test/shell/run.sh` grows 14 → 17 cases (both-SKIP, no-SKIP
  control, `SKIP_DIRECTOR` only) using marker sub-scripts that fail if invoked;
  the guard cases fail on the old `setup.sh`. Note: the API push of this commit
  reset `setup.sh` to mode 644 again — the mode-only commit `6111e80` on this
  branch restores `+x`.

- `dca753c` — Committed tests for plugins + shell scripts (PR
  `fix/plugin-tests-2026-11-24`): `test/plugins/` adds 38 node:test cases on a
  mock opencode ctx (review-enforcer classification/dirty-tracking/review
  gate/read-only deferral, session-nudger bands, session-logger vault fixture,
  director.js against a stub binary) and `test/shell/run.sh` adds 14 bash cases
  with stub binaries + scratch HOME (ollama local/cloud split, setup.sh
  pin/skip/drift/force, setup-director.sh pin/skip/drift); both wired into CI as
  a `test` job in `.github/workflows/lint.yml` (setup-node v7.1.0, node 24). A
  root `package.json` (`type: module`, zero dependencies) lets node:test import
  the ESM plugins. The harness surfaced a real bug: `setup.sh`,
  `opencode/setup-ollama.sh` and `opencode/setup-director.sh` were mode 644 in
  git, so direct execution failed 126 on a fresh clone — scripts are invoked via
  `bash` in the harness; the mode-only commit `4a1eec9d` on this branch restores
  `+x`.

- `5e9e137` — Software-factory review fixes (PR
  `fix/software-factory-review-2026-11-24`): `setup-ollama.sh` splits the
  routing table — local models are pulled (hard error on failure), `:cloud`
  models only register their manifest (warning + `ollama signin` hint on
  failure, since a cloud pull downloads no weights); `skills/workflow/SKILL.md`
  `/bless` template moves to the native V2 `permissions` array (`edit`/`shell`,
  last-match-wins); `setup.sh` pins `OPENCODE_VERSION=2.3.0` (latest 2026-11-24,
  `--version` flag) and `opencode/setup-director.sh` pins
  `DIRECTOR_VERSION=v1.23.0` (latest upstream 2026-10-27), with drift-from-pin
  notes in both skip branches; `TODOs.md` gains the full review backlog. Two
  first impressions were corrected during verification: a `:cloud` pull is
  manifest-only and does not fail as such, and the V1 `/bless` template is still
  normalized by opencode V2 — both are alignment work, not broken-config fixes.

## 2026-11-17

- `d15677e` — setup.sh step 2 stops re-downloading opencode on every bootstrap:
  script-managed installs now print `SKIP … already installed` and leave the
  binary alone unless `FORCE_OPENCODE=1` (which reinstalls the latest release),
  winding down the always-curl self-heal from 0bbbcd4 that the V1→V2 migration
  made unnecessary — setup.sh was re-fetching opencode on every run, which the
  owner flagged as noise (`SKIP_OPENCODE=1` full-step skip and the dpkg/brew/npm
  hard-fail hints unchanged); verified by a 5-case PATH-sandboxed shadow harness
  (fresh installs once, idempotent skip zero curl calls, FORCE curls once,
  deb-owned exits 1 with removal hints, SKIP_OPENCODE skips) + `prek`
  (shellcheck/prettier), `@review` APPROVE

- `ce14c1a` — opencode.json: drop the `git push *` shell deny so agent-shell
  push falls under the existing `shell * → allow` base rule (owner hit
  `Permission denied: shell` on `git push -u origin feat/00-pr-workflow`; V2
  rules are last-match-wins with configured denies absolute, so no saved
  approval could have overridden the deny;
  `rm`/`sudo`/`curl | bash`/`wget | bash` denies untouched); verified live —
  `opencode debug config` serves permissions without the push deny and
  `git push --dry-run` executes, picked up by the running service's config
  watcher (no reload/restart needed)

- `035cf79` — setup.sh hardens opencode config staleness end-to-end: new step 1
  raises `fs.inotify.max_user_watches` to `1048576` via an idempotent sysctl
  guard (SKIP when runtime ≥ target AND `/etc/sysctl.d/99-dotfiles-inotify.conf`
  already matches; Linux-only; WARN-not-fail with rc 0 on sudo failure; mktemp →
  `sudo install -m 0644` → `sudo sysctl -p`, deliberately no pipe into sudo),
  and the config-deploy step (now 3/6) ends with
  `command -v opencode && opencode reload` so the running service re-parses
  after every deploy instead of silently serving a stale watch — the durable fix
  for the 2026-11-16 ENOSPC root cause (358 `failed to subscribe` watcher
  failures left `~/.config/opencode` unwatched and the service serving a
  pre-rebalance parse); steps renumbered 1–6, `OS` hoisted; verified by a 6-case
  sudo-shadow harness (Darwin SKIP, persisted SKIP, raise→done, warn→rc 0, idem
  SKIP, live reload) + `prek` (shellcheck/prettier), `@review` APPROVE with 2
  accepted minors (mktemp abort edge, /proc TOCTOU)

## 2026-11-16

- `b11be0c` — Agent roster rebalance: the default Build agent drops to the
  fast/cheap tier — top-level `model` in `opencode.json` switches to
  `ollama/glm-5.3-flash:cloud` and `agents.plan` pins Plan to it too (Plan rode
  the default and had been burning the heavy `glm-5.3:cloud` on planning turns);
  the heavy tier becomes a named opt-in — `agents/build-flash.md` renamed to
  `agents/build-no-flash.md` re-pinned to `glm-5.3:cloud`, README
  tree/build/review sections and the token-optimization §5 routing table synced
  (whose titles row was stale on `glm-5.2:cloud` since 5221be2)

- `0fc6b67` — /progress command ships live progress reporting server-wide: thin
  `commands/progress.md` trigger + `skills/progress/SKILL.md` procedure —
  inventory via `opencode api get /api/experimental/job` (background
  shells/subagents/images) and `/api/session/active` (executing sessions
  anywhere on the machine), self-exclusion via `$OPENCODE_SESSION_ID`,
  running-subagent child-session dedup, one S4-quantified line per item (kind ·
  cmd · status · elapsed, log path / counts only when a countable marker
  exists), deep-dives via the shell-output window with a `/tmp/opencode` log
  fallback for buffered pipelines and a newest-messages probe (title, agent,
  `.tokens`, last activity) for subagents/sessions; `$ARGUMENTS` filters and
  deep-dives only the matches, zero matches fall back to what-is-running (the
  jobs endpoint carries in-flight jobs only, so finished items are never
  reconstructed); indexed in AGENTS.md toolkit + README dependency table

- `0118940` — apt/Aptfile: `jq` enters the regen now that it is marked manual
  (`/progress` dependency — `opencode api` output trimming); the regen also
  captured 4 machine-drift packages (libasound2-dev libudev-dev openssh-server
  pwgen) — regen output, machine truth

- `5221be2` — agents: add explicit `model: ollama/glm-5.3-flash:cloud` to the
  `ask` agent and bump the `title` agent from glm-5.2 → glm-5.3-flash:cloud

## 2026-11-15

- `0bbbcd4` — setup.sh installs OpenCode **V2**: step 1 always runs the official
  V2 curl installer (`https://opencode.ai/v2/install` — per docs/migrate-v1 it
  replaces a curl-installed V1 binary and installs the latest release; the old
  `opencode.ai/install` URL is V1-only and rejects v2.x, and the old
  skip-if-installed guard kept a V1 binary forever, surfacing as "V2 permissions
  are not supported by OpenCode V1"), aborts step 1 with removal hints when
  opencode is dpkg/brew/npm-managed (the installer replaces only curl-installed
  binaries), and no longer skips on re-runs so every bootstrap self-heals a
  stale install; `@review` REQUEST CHANGES ([major] managed-install regression,
  [minor] failure-tolerant version probe) → fixed → APPROVE

## 2026-11-13

- `ff4e32a` — SSSM §4 progress-discipline rewrite: live-run status must be one
  quantified line (`<cmd> · <log> · <done>/<total> · elapsed`, counts from a
  fresh grep of the log in the same turn — "on the final suites" is not a count)
  with the log path always named so the human can `tail -f` it, uncountable
  runner output made countable first (verbose/list option or stage markers),
  notification-turn replies poll ALL live background jobs before writing,
  `/dev/null` redirects replaced by `/tmp/opencode/` logs, and polling instead
  of waiting blind on the completion notification — after an opaque "still
  running — on the final suites" reply on a cargo workspace re-test buried
  216-passed/0-failed progress three greps away in the live log; passed
  `@review` (APPROVE)

## 2026-11-11

- `6ab705a` — SSSM cap raised in two steps (2026-11-10: double to 32768,
  2026-11-11: again to 65536): `limit.context: 65536` on every model under
  `providers.ollama.models` (uniform, incl. local `qwen3:4b` by owner call
  despite its ≈32k native window, since `ask-local` rarely runs), `compaction`
  fires at 49152 (buffer 25% of the capped window, recent tail
  `keep.tokens: 16384`); narrative numbers synced in
  `agent_sssm_instructions.md`, the README posture note, and TODOs P3

## 2026-11-10

- `06139a0` — New `ask-local` agent: read-only Q&A run entirely on-box through
  `ollama/qwen3:4b`; `edit` and `bash` denied so it cannot modify anything, and
  change requests are redirected to the Build agent.

## 2026-11-09

- `414ed82` — SSSM short-context posture: `limit.context: 16384` on every model
  under `providers.ollama.models`; `compaction` retuned to fire at 12288 (buffer
  25% of the capped window, recent tail `keep.tokens: 4096` — the old keep-15k
  tail exceeded the entire new threshold); a forward-looking state-brief prompt
  pinned onto the hidden `compaction` agent; new `agent_sssm_instructions.md`
  (persistent `.opencode/STATE.md` logbook, single-file reads capped at 80 lines
  via ripgrep plus targeted slices, verbose terminal output to `/tmp/opencode/`
  inspected by `grep`/`head`/`tail`, action-observation-state loops) loaded
  every session via `instructions[]` — after NVIDIA's "You don't need long
  context" (arXiv:2611.05306: later tokens up to 7× costlier to generate,
  frequent compaction around a carried state holds accuracy), deliberately
  inverting the "pinned, not tuned" stance under which auto-compaction never
  fired on the 1M-window default models

- `84194bf` — Restore the agent todo checklist after the V2 upgrade:
  `"experimental": { "todo": true }` in `opencode.json` re-adds the `todowrite`
  tool and renders task steps in the session, the active-todo pill, and the TUI
  right sidebar — default-on in V1 but experimental/opt-in in V2 (changelog
  v2.1.0, 2026-10-20), so the steps panel silently vanished on the v2.2.x
  upgrade; no permission rule needed (base policy allows all actions, shell deny
  list untouched); desktop Todo view is behind the same flag

## 2026-11-03

- `1a5745c` — Add `build-flash` agent (`agents/build-flash.md`, primary,
  `ollama/glm-5.3-flash:cloud`): a fast/cheap build tier alongside the heavy
  default — glm-5.3-flash is Z.ai's 18B-active flash model (~10× cheaper than
  glm-5.3, 1M context, multimodal, only ships as `:cloud`); model registered
  under `providers.ollama.models` so `setup-ollama.sh` pulls it on fresh
  machines and the routing table stays the single source of truth, routing-table
  row added to token-optimization SKILL.md §5, README tree now lists the build
  agents (`build-local.md` was missing from it) plus a budget-build section;
  pulled on this machine already, end-to-end smoke test passed
  (`build-flash · glm-5.3-flash:cloud`)

## 2026-11-02

- `e895663` — Pin `compaction` block in `opencode.json` to upstream defaults
  (auto, `keep.tokens` 15000, `buffer` "15%"), measured before tuning per the
  token-optimization loop: model windows are 1M (glm-5.3/5.2) and 256k
  (kimi-k2.7-code/qwen3:4b) so the default 15% buffer triggers at ~890k/~218k,
  oc-tokens shows top sessions peak a few hundred k of live context, and the DB
  holds exactly one compaction part ever (manual, `auto:false`) — any buffer
  value is inert for this model set, so the block documents posture and buys
  immunity to upstream default drift (the 16k floor is drift-prone); declined
  `agents.compaction.model`→glm-5.2 (a compaction summary is session memory,
  load-bearing for Director sessions) and `experimental.background_compaction`
  (experimental, held summaries lost on restart)

## 2026-10-28

- `e7ace1f` — Rename `opencode/plugin/` → `opencode/plugins/` (the v2 plugin
  dir), pure rename; prek/prettier excludes and README/TODOs path references
  updated to match

- `86bb8e7` — Migrate `opencode.json` to the v2 config schema: `small_model` →
  `agents.title.model`, `provider` → `providers` (`package`/`settings` instead
  of `npm`/`options`), `permission.bash` map → flat `permissions` array; drop
  `@warp-dot-dev/opencode-warp` (V1 plugin API only — v2 refuses to load it,
  every startup logged a warning); `setup-ollama.sh` reads `providers` (with
  `provider` fallback); gitignore machine-local v2 artifacts
  `cli.json`/`service.json` (the latter holds the opencode service password);
  token-optimization SKILL.md routing row updated

- `e15bc33` — Port the four plugins to the opencode v2 plugin API:
  `ctx.event.subscribe` (server-wide stream — every per-location instance
  verifies the session's location to avoid double-firing), prompt-hook text
  prepends replace V1 `chat.message` part injection, `session.execution.*`
  events replace the removed `session.idle`; `session-nudger` counts turns
  in-memory (bar 25 turns ≈ the old 50-message spiral bar); `review-enforcer`
  exempts `~/.opencode/plan` writes and read-only agents, clears dirty on failed
  executions; `director.js` is a stopgap port (upstream ≤ v1.16.0 embeds the V1
  API — the next `director install --opencode` overwrites it once upstream ships
  V2); README migrated to the v2 reality (Warp notifications → removal note,
  plugin sections document turn counting)

- `9132e32` — Port `bin/oc-tokens` to the v2 DB schema: the v1
  `session`/`message` tables froze at the 10-27 v2 switch and `immutable=1`
  skipped the WAL, so the weekly audit had been reading a museum — blind to
  every v2 session; now reads `session_v2`/`session_message` (msg counts filter
  to user+assistant; v2 also stores idle/synthetic/system/compaction marker
  rows), opens `mode=ro` WAL-aware with a pre-checkpoint immutable fallback, and
  reconciles the frozen v1 tables via a per-session max view — a stale v2 row
  from the 10-24 trial run had silently erased 3.22M input / 439 msgs
  ("Committing changes to repos" dropped out of the all-time top-10) and five
  never-migrated v1-only @review sessions would have vanished; footer caveat:
  v2's openai-compatible provider path records cacheRead/cost as 0 even when
  prefix caching works; verified live (146 sessions / 174.5M input restored,
  `--days` windows include current sessions); @review verdict APPROVE

## 2026-10-19

- `2c6df45` — Fix broken end-of-turn injections in `review-enforcer.js`:
  `client.prompt.add` no longer exists on the opencode SDK client (it is
  `session.prompt` now) — every verdict-gate call silently threw into the
  plugin's error swallow, so the @review gate had degraded to a silent no-op
  after some past opencode upgrade. Caught by the session-nudger smoke test (A/B
  against a live `opencode serve`: baseline showed no injection; after the call
  fix the gate path works)

- `2c6df45` — Add `plugin/session-nudger.js`: end-of-turn one-shot nudge (via
  `client.session.prompt`) each time a top-level session crosses a new multiple
  of the 50-msg spiral bar — recommends `/session-handoff` + fresh session,
  reply capped at two sentences; subagents excluded, band state in-memory,
  `SESSION_NUDGER_THRESHOLD` tunes the bar, `SESSION_NUDGER=0` opt-out; enforces
  token-optimization skill §3 (top 4 sessions = ~89% of input burn at 200–1000+
  msgs); verified live against `opencode serve` (silent below band, fires once
  per band, re-fires at next band); README section + SKILL.md §3 note, TODOs
  checked off

- `2c6df45` — Make the token-optimization environment reproducible on a fresh
  machine: `opencode/setup-ollama.sh` installs the ollama gateway (official
  script) and pulls every model from `provider.ollama.models` in opencode.json
  (single source of truth with the routing table), chained into `setup.sh` step
  5 (after packages) with `SKIP_OLLAMA=1`; track `opencode/.gitignore` (drop
  self-ignore line) so the fresh clone keeps the ingestion boundary instead of
  surfacing node_modules/package junk; README gateway section + fresh-machine
  prereq row

- `cde66b6` — Integrate `token-optimization` skill from the Rust game-engine
  session findings: renamed + frontmatter so the loader surfaces it, corrected
  ingestion to ripgrep `.gitignore`/`.ignore` semantics (opencode has no
  `.opencodeignore`), generalized game-specific data paths, tied to the
  oc-tokens loop; apply routing via `small_model: glm-5.2:cloud` + `tool_output`
  caps (400 lines / 20480 bytes) in opencode.json; wired into
  AGENTS.md/README/TODOs

## 2026-10-04

- `298771c` — Fix diagrams agent review findings: render output to pre-existing
  `/tmp/opencode/` (no mkdir), basename `<name>` mapping, skip render check when
  `mmdc` missing, `audit` as exact sole argument, report permission failure on
  `docs/diagrams/` creation

- `7d71d16` — Add diagrams agent + `/diagrams` command (Mermaid maintainer:
  minimal-diff updates to `docs/diagrams/*.mmd`, canonical node IDs, mandatory
  render check, `kimi-k2.7-code:cloud`, `steps: 15`); document in
  README/AGENTS.md; gitignore local `.director/` state

- `d1640e5` — Switch review agent to Kimi (`ollama/kimi-k2.7-code:cloud`,
  registered in opencode.json) and add tool-call budget: single `git diff` up
  front, max 5 tool calls, `steps: 10` backstop; README updated

- `48aa04f` — Add `opencode/bin/oc-tokens`: token-efficiency report from the
  opencode SQLite DB — top sessions by input tokens, spiral detection
  (message-count threshold), per-agent/model efficiency, health baselines;
  read-only, `--days`/`--spiral`/`--db` flags; born from the gemma4 review-loop
  investigation (877/839-msg spirals vs ~8 healthy)

## 2026-10-02

- `35e73e3` — Add @warp-dot-dev/opencode-warp npm plugin to global
  opencode.json: native Warp notifications (task complete, permission requests,
  tool status) via OSC 777; no-op outside Warp

- `d79a54a` — Add review enforcement (P3): plugin/review-enforcer.js tracks
  sessions with substantive edits, nudges on the next user message, and gates
  end-of-turn on a @review verdict or explicit waiver; injection-based,
  REVIEW_ENFORCER=0 opt-out; AGENTS.md working-style rule added

- `d2e3114` — Fix CI: pin actions/checkout to real v7.0.1 commit SHA

- `1b07651` — Complete all six P2 TODOs: CI lint workflow (j178/prek-action);
  apt/sources.sh vendor repo bootstrap (7 repos, deb822, idempotent, --dry-run);
  Aptfile curation 242→114 (dpkg-essential + runtime-lib\* filters, curated
  exclude.txt); OBSIDIAN_VAULT parameterization for /session-handoff +
  session-logger plugin; skills/dotfiles maintenance playbook; "install
  opencode" verified covered by setup.sh

- `e0329a7` — Pin changelog hash for ollama provider entry

- `59949b5` — Define the ollama provider in global opencode.json (baseURL +
  curated cloud models); plain `opencode` now starts on glm-5.3:cloud without
  `ollama launch`

## 2026-10-01

- `4bff9a7` — Add `setup.sh` unified bootstrap (opencode binary → config symlink
  → Director → apt packages, per-step SKIP\_\* overrides); complete full-history
  secrets audit (clean); check off both P1 TODOs

- `f889e09` — Add `CHANGELOG.md`: dated log of notable changes, backfilled from
  git history

- `f8fe827` — Add `TODOs.md`: deferred setup, apt, toolkit, and housekeeping
  work

- `3021d36` — Add `apt/` section: Aptfile (242 pkgs) +
  `generate.sh`/`install.sh` for Debian/Ubuntu

- `6f249d8` — Add prek/pre-commit linting: markdownlint, shellcheck, prettier,
  hygiene hooks

- `54368b7` — Add `opencode/setup-director.sh`: idempotent Director install +
  opencode wiring

- `32b7a48` — Add `homebrew/README.md`: macOS-only scope, fresh-Mac setup
  instructions

- `142b0f5` — Remove obsolete Ruby 2.3.3 pin from Gemfile

- `efed976` — Address documentation review: fix rake instructions, document
  prerequisites, unify deploy paths

- `feb661a` — Document custom agents (`ask`, cross-model `review`) in READMEs

- `10bad28` — Add cross-model review agent (Gemma via ollama); rename `agent/` →
  `agents/`

- `def1fff` — Document repo layout and deploy instructions in README

- `cdf69d7` — Add `Ask` agent (read-only Q&A primary agent)

- `0244f37` — Merge Homebrew dotfiles with opencode toolkit (unrelated
  histories)

- `9e1f962` — Add portable opencode toolkit: rules, commands, skills, plugins

## 2022-10-28

- `5169160` — Update deps.

## 2017-07-16

- `b7da91e` — Adds ways of updating dependencies

- `7ee7acf` — Adds basic Rakefile for restoring installed package

## 2017-07-14

- `8039580` — Removes sub git

- `cac0ad1` — Adds more stuff and organize things by applications

## 2017-07-13

- `2065225` — Adds atom packages

## 2016-10-04

- `f6c6bec` — Adds fish configuration
