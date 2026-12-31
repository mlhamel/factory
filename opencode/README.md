# opencode toolkit

Personal, portable opencode configuration. Everything the agent needs to
work the way I want — rules, commands, skills — versioned in one repo.

## Architecture

```text
opencode/
├── README.md                  # You are here. Human-facing docs.
├── AGENTS.md                  # Agent rules. Loaded in EVERY session. Keep lean.
├── agent_sssm_instructions.md # SSSM discipline: per-session STATE logbook, selective reads, atomic actions, visible progress. Loaded in EVERY session.
├── opencode.json              # Global permissions (relaxed posture + secret denies + policies hard-deny)
├── profiles/                  # Per-project permission profiles (explore/feature/infra — see docs/threat-model.md)
├── agents/                    # Custom agents
│   ├── ask.md                 #   read-only Q&A primary agent
│   ├── plan.md                #   plan-before-build specialist (read-only)
│   ├── build-no-flash.md      #   heavy-build primary agent (glm-5.3:cloud)
│   ├── build-local.md         #   local-build primary agent (qwen3:4b)
│   ├── diagrams.md            #   Mermaid diagram maintainer (see below)
│   ├── build-mini.md          #   mini-build primary agent (inkling-2-small:cloud)
│   ├── ask-local.md           #   local read-only Q&A primary agent (qwen3:4b)
│   └── review.md              #   cross-model code reviewer (see below)
├── commands/                  # Thin triggers, typed in the TUI
│   ├── bless.md               #   /bless  → bootstrap any cloned repo
│   ├── new.md                 #   /new    → scaffold a fresh project
│   ├── grill-me.md            #   /grill-me → stress-test an idea through an interview
│   ├── diagrams.md            #   /diagrams → update/audit architecture diagrams
│   ├── director-*.md          #   /director-* → Director state workflow
│   └── session-handoff.md     #   /session-handoff → Obsidian checkpoint
├── bin/                       # CLI utilities (on-demand, not in every session)
│   ├── oh-patch               #   emit the human handoff block for workflow-file commits
│   └── oc-tokens              #   token-efficiency report from opencode.db
├── skills/                    # Deep docs, loaded ON DEMAND via the skill tool
│   ├── planning/SKILL.md      #   plan-first protocol: task-tracker plan before non-trivial work
│   ├── workflow/SKILL.md      #   bless/new playbooks, per-project permission profiles
│   ├── scaffolding/SKILL.md   #   per-language scaffolder reference
│   ├── grill-me/SKILL.md      #   opt-in, stateless interview entry point
│   ├── grilling/SKILL.md      #   round-based interview workflow
│   ├── token-optimization/SKILL.md  #   token-efficiency: ingestion, routing, oc-tokens loop
│   ├── packaging/SKILL.md     #   end-of-task shipping block: push + PR command recipe
│   └── factory/SKILL.md       #   maintenance playbook for this repo itself
├── lib/                       # Shared plugin helpers (not plugins — never scanned)
│   └── session-classify.js    #   session classification + server-wide event loop
├── plugins/                   # JS plugins (director state, session logger, review
│   ├── director.js            #   enforcement, session nudger, cloud fallback — see the sections)
│   ├── session-logger.js
│   ├── review-enforcer.js
│   ├── session-nudger.js
│   └── cloud-fallback.js
├── install.sh                 # Deploy: symlink into ~/.config/opencode
├── setup-director.sh          # Optional: install Director binary
├── setup-ollama.sh            # Optional: install ollama gateway + pull pinned models
├── web.sh                     # Web UI: run / install / status / uninstall (see docs/web-ui.md)
├── gh-app.sh                  # GitHub App (host): install / status / uninstall (see docs/github-app-opencode.md)
└── opencode-web.service       # systemd user unit template for the web UI
```

## The layering principle

| Layer       | Loaded        | Purpose                                          |
| ----------- | ------------- | ------------------------------------------------ |
| `AGENTS.md` | every session | lean rules + one-line index of commands/skills   |
| `skills/`   | on demand     | the deep knowledge; agent reads it when relevant |
| `commands/` | when typed    | thin triggers: "load skill X, then do Y"         |

Why: always-loaded files burn context in every session. Skills act as a
table of contents that is free until needed. Commands stay 5 lines; all
maintainable knowledge lives in SKILL.md files.

Pattern: **commands trigger, skills document.**

## Deploy

```bash
./install.sh          # from this directory; backs up an existing real
                      # ~/.config/opencode directory (symlinks are removed)
```

Manual equivalent (only if `~/.config/opencode` does not already exist):

```bash
ln -s ~/factory/opencode ~/.config/opencode
```

## Prerequisites: what works on a fresh machine

Not everything in this toolkit is self-contained. Two external
dependencies are machine-local:

| Piece                                                        | Needs                                                                                                                                                          | Without it                                                                                                                                                                                |
| ------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `/bless`, `/new`, `@ask`, `@review`                          | nothing extra                                                                                                                                                  | fully portable                                                                                                                                                                            |
| `/diagrams` + `@diagrams`                                    | `mmdc` (mermaid-cli) for the render check; diagrams degrade to syntax-unchecked edits without it                                                               | edits still apply; render verification skipped                                                                                                                                            |
| `/director-adopt`, `/director-complete`, `/director-handoff` | the [`director`](https://github.com/colinsurprenant/director) binary (`plugins/director.js` is the repo-maintained shim, not the installer's managed artifact) | commands fail; plugin no-ops harmlessly                                                                                                                                                   |
| `/session-handoff` + `plugins/session-logger.js`             | an Obsidian vault with `log_session.py` under `.opencode/skills/decision-log/`; set `OBSIDIAN_VAULT` if the vault isn't at `~/Dropbox/obsidian/general`        | command fails; plugin silently no-ops outside the vault                                                                                                                                   |
| `/progress`                                                  | `jq` (shipped via the Aptfile) to trim `opencode api` output                                                                                                   | command replies it cannot report progress                                                                                                                                                 |
| every model call (default, title agent, agents)              | the ollama gateway at `localhost:11434` with the models pinned in `opencode.json`                                                                              | requests fail — run `setup-ollama.sh`; if the cloud tier is unreachable mid-session, `plugins/cloud-fallback.js` switches to local `qwen3:4b` and switches back when the gateway recovers |

### Director setup

`setup-director.sh` installs the Director binary from upstream
[colinsurprenant/director](https://github.com/colinsurprenant/director) —
installer and binary come from that one source, and the mlhamel/director
fork is never consulted (no releases of its own; it sits behind upstream).
Idempotent — an existing healthy install is detected and skipped. Set
`SKIP_DIRECTOR=1` to skip. The opencode side — `plugins/director.js` and
`commands/director-*.md` — ships with this repo; the installer's
`director install --opencode` is deliberately not run so its managed
artifacts can never clobber the maintained copies.

```bash
./setup-director.sh
```

The plugins follow a cardinal rule — a broken hook must never break a
session — so a fresh machine degrades gracefully: Director state and
Obsidian logging are simply absent until the prerequisites are installed.

### Ollama gateway setup

`setup-ollama.sh` installs the ollama gateway via the official install
script (if missing) and pulls every model listed under
`providers.ollama.models` in `opencode.json` — the same list that drives
model routing, so the routing table is the single source of truth and the
pulled set cannot drift from it. This is what makes the token-optimization
environment (gateway + routing + oc-tokens loop) reproducible on a fresh
machine. Idempotent. Set `SKIP_OLLAMA=1` to skip.

```bash
./setup-ollama.sh
```

`setup.sh` chains it automatically (after the packages step — the model
list is parsed with `python3`). On macOS, if `ollama` is missing, the
script prints a `brew install ollama` hint and exits — a hint only,
because the package itself is owned by the Brewfile (`brew "ollama"`)
and `brew services start ollama` brings the server up.

### Ollama gateway topology

One machine hosts the gateway; the rest are clients. The decision,
recorded here so per-machine drift has nothing to fill:

- **Mac — server.** The Brewfile owns `brew "ollama"` and
  `setup-ollama.sh` pulls the routed models. The checked-in
  `opencode.json` default `http://localhost:11434/v1` is meant for this
  machine and stays a literal on purpose: an `{env:VAR}` interpolation
  with the variable unset collapses to an empty `baseURL`, which makes
  every provider init fail (`OpenAI-compatible providers require a baseURL`),
  so a bare `{env:OLLAMA_BASE_URL}` would brick machines that never export it.
- **Linux workstation (Framework) — client.** The Aptfile has no
  `ollama` entry on purpose: the gateway is remote, and a second server
  install would only drift. Run `setup.sh` with `SKIP_OLLAMA=1` on a
  machine that must not serve.
- Docker queue sessions derive their own gateway host
  (`host.docker.internal`) per session in `docker/session-run.sh` and
  never receive `OPENCODE_CONFIG_CONTENT`; nothing here changes that
  path (the sed anchor is the checked-in localhost literal).

A client machine points at the server without touching the git-tracked
file — note `~/.config/opencode` is a symlink to this repo's
`opencode/` directory, so editing the config anywhere edits it
everywhere. `OPENCODE_CONFIG_CONTENT` merges over the file config and
wins on conflicts (verified against opencode v2.6.7: a fragment with
only `providers.ollama.settings.baseURL` overrides the file value while
the rest of the provider stanza survives):

```sh
# shell profile of a client machine
export OPENCODE_CONFIG_CONTENT='{"providers":{"ollama":{"settings":{"baseURL":"http://<gateway-host>:11434/v1"}}}}'
```

`<gateway-host>` is the Mac's Tailscale name or LAN host — the same
transport the [web UI](../docs/web-ui.md) rides. The server side must
accept non-localhost traffic (`OLLAMA_HOST=0.0.0.0` in effect when
`brew services start ollama` runs); that setup is machine work, not
toolkit plumbing.

### Warp notifications (removed)

`@warp-dot-dev/opencode-warp` (native Warp terminal notifications via
OSC 777 escape sequences) was removed from `opencode.json`: it only ships
the OpenCode V1 plugin API, which opencode v2 refuses to load, so every
startup logged a `failed to load plugin` warning. Re-add the `plugins`
array entry once Warp publishes a V2-compatible version
(0.1.7 as of Oct 2026).

## Custom agents

### `ask` — read-only Q&A (`agents/ask.md`)

Primary agent that answers questions about the codebase without ever
touching it (`edit: deny`, `bash: deny`). Switch to it with **Tab**, or
use it whenever you want explanations instead of changes.

### `build-no-flash` / `build-local` — heavier build agents

The default Build agent runs `glm-5.3-flash:cloud`, the fast cloud tier
(~10× cheaper than glm-5.3, 1M context). When flash is not enough:

- **`build-no-flash`** (`agents/build-no-flash.md`) — `glm-5.3:cloud`, the
  heavy cloud tier (the old default)
- **`build-local`** (`agents/build-local.md`) — `qwen3:4b`, fully offline

Same contract as the default Build agent: small, focused changes, tests and
linter after edits. Switch with **Tab** when a task needs more muscle than
flash, or fully offline execution.

### `review` — cross-model code review (`agents/review.md`)

Subagent that reviews code using a **different model family** than the
one that wrote it. This is the whole point: a reviewer with an
independent perspective catches blind spots the author model shares.

- Pinned to `ollama/deepseek-v4.1-flash:1214-cloud` (build agent runs
  `glm-5.3-flash:cloud` — different family, so different biases)
- Tool-free: the parent pre-stages the artifacts in the prompt —
  `git diff <base>...HEAD` (plain `git diff` when uncommitted), the
  touched tests, and fixtures — and the reviewer verifies against the
  provided content only
- `edit` and bash fully denied; findings the pasted artifacts cannot
  support are `Unverifiable:` notes telling the parent what to run or
  paste, never blockers by themselves
- Severity-tagged findings (`[critical] [major] [minor] [nit]`) with a
  final verdict: APPROVE / REQUEST CHANGES / COMMENT
- Pinned verdict criteria: blocking is bugs, security, broken
  invariants, data-loss risk, or a criterion the repo itself documents
  or enforces (docs, lint, formatter, tests); undeclared formatting
  such as prose line length is at most `[nit]` and never blocks — a
  diff whose findings are all nits gets APPROVE, so verdicts don't
  drift with the reviewer model

Usage — after the build agent writes code, paste the diff, the touched
tests, and fixtures into the invocation:

```text
@review check the changes
```

The model can also invoke it automatically based on its description.

### `diagrams` — Mermaid diagram maintainer (`agents/diagrams.md`)

Subagent that keeps architecture diagrams under a project's `docs/diagrams/`
in sync with the code, invoked via `/diagrams` (incremental update for the
current diff) or `/diagrams audit` (full consistency check against the
codebase). A maintainer, not an artist:

- Minimal-diff updates to `.mmd` sources (`containers.mmd`, `context.mmd`;
  sequence diagrams only if they already exist) — never regenerates whole files
- Node IDs stay canonical (real module/class/function names) so drift is
  grep-able; display labels may be human-readable
- Writes only under `docs/diagrams/**`; bash limited to read-only git + `mmdc`
- Render check (`mmdc -i <file> -o /tmp/opencode/<name>.svg`) with max 2
  retries; failing files revert to the last renderable state; skipped with a
  note if `mmdc` is unavailable
- Pinned to `ollama/deepseek-v4.1-flash:1214-cloud`, `steps: 15` as a
  spiral backstop
- No-ops on purely internal changes (no structural effect → no edit)

Usage — after structural changes:

```text
/diagrams
/diagrams audit
```

### Review enforcement (`plugins/review-enforcer.js`)

Remembering to ask for review is the weak link; this plugin closes it:

- Sessions that make substantive edits (`edit`/`write`/`patch`) are
  tracked as "dirty"
- A **user message** while dirty injects a nudge: run `@review` on the
  outstanding changes first
- **End of turn** while dirty injects a review gate: report the reviewer's
  verdict (APPROVE / REQUEST CHANGES) or explicitly state why review is
  waived, before claiming the work done
- Subagent sessions are never gated; the gate fires once per dirty stretch
  (new edits reopen it)

It's enforcement by injection, not blocking — a misfire costs a paragraph
of context instead of wedging a session. Opt out with `REVIEW_ENFORCER=0`.

**To change the reviewer model:** edit the `model:` line in the
frontmatter. The ollama models listed in `opencode.json`'s
`providers.ollama.models` appear in `opencode models` and the `/models`
picker; add an entry there (ID must match `ollama list`) to expose more.
`ollama list` shows everything ollama has pulled, including models not
configured in opencode. For a _local_ model instead of a cloud one,
`ollama/gemma4:26b` fits 30GB RAM but is slow on CPU — only worth it
for offline use.

### Session-length nudger (`plugins/session-nudger.js`)

The `oc-tokens` report's biggest finding was session sprawl: the top 4
sessions carried ~89% of all input tokens at 200–1000+ messages, against
a healthy average of ~8. This plugin turns the skill's §3 session
discipline into an enforced rule instead of a habit:

- At end of turn (succeeded, interrupted or failed), a top-level session whose turn count crossed a new
  multiple of the spiral bar (25 turns ≈ the 50-message `oc-tokens
--spiral` bar; one turn ≈ two messages) gets a one-shot injected nudge
  via `ctx.session.prompt`: recommend `/session-handoff` to checkpoint
  the thread, then start a fresh session; the reply is capped at two
  sentences so the nudge turn only adds one short assistant reply on top
  of the usual context re-send
- Re-nudges at every band crossing (25, 50, 75, … turns); subagent sessions
  are excluded; band state is in-memory — a restart costs at most one
  re-nudge for an already-long session
- Tune: `SESSION_NUDGER_THRESHOLD` (default 25 turns, ≈ the `oc-tokens
--spiral` bar). Opt out: `SESSION_NUDGER=0`

Each nudge is a full turn, so on very long sessions it re-sends the
context once to warn about context re-sends — immediacy over economy,
deliberately. Raise the threshold if the cadence ever feels too chatty.

### Cloud fallback (`plugins/cloud-fallback.js`)

opencode has no native fallback chain — only a catalog default — so a
dead cloud tier used to stop every session until a manual switch to
`build-local`. This plugin makes the switch automatic:

- A failed call on an ollama `:cloud` model whose error reads as
  cloud-unavailable (gateway down, model not registered / not signed in)
  switches the session to local `ollama/qwen3:4b` and retries the same
  step, with a one-shot notice prompt. Rate limits (429) and other
  errors are left to OpenCode's built-in retry.
- On the next user message, the plugin probes the gateway (`GET
/api/tags`, 2s timeout): if the primary cloud model is listed again,
  the session switches back and a note is prepended to the prompt.
  Otherwise it stays local, silently.
- A manual model change while fallen back clears the state, so the
  plugin never yanks a session back against the user's choice.

Tune: `CLOUD_FALLBACK_MODEL` (default `ollama/qwen3:4b`),
`CLOUD_FALLBACK_GATEWAY` (default `http://localhost:11434`),
`CLOUD_FALLBACK_TIMEOUT_MS` (default 2000). Opt out:
`CLOUD_FALLBACK=0`. A slow-but-alive cloud is not detected — only
failures trigger the hook.

## How to extend

- New workflow → add `commands/<name>.md` (thin trigger) + a section or
  skill in `skills/`. Keep commands under ~10 lines.
- New language support → edit `skills/scaffolding/SKILL.md`, add the
  official scaffolder + test + lint tooling to the reference table.
- New personal rule → edit `AGENTS.md`. Ask: does this need to be in every
  session's context? If no, put it in a skill. Rules that must load every
  session but would bloat `AGENTS.md` go in a dedicated file wired through
  the top-level `instructions` array (see `agent_sssm_instructions.md`).
- Per-project strictness comes from `/bless`, which generates a project-level
  `opencode.json` with `edit: ask` — the global config stays relaxed.

## Idea interviews (`/grill-me`)

Run `/grill-me <idea>` to stress-test a feature, design, business decision,
or writing idea before committing to it. With no argument, the agent asks
what you want to explore. Prefer a fresh conversation with plan mode off.

The command loads `grill-me`, which delegates to `grilling`: questions arrive
in rounds, each with a recommendation, and later rounds build on your answers.
Push back, narrow the scope, or say "I don't know" when evidence is missing.
The interview writes no files and does not start implementation.

Adapted for OpenCode from [Matt Pocock's skills](https://github.com/mattpocock/skills)
([AI Hero guide](https://www.aihero.dev/skills-grill-me)), pinned to commit
`5beb35b040e3de97e54fa9e386d7e42d15c295c2`. Both imported skill directories
include the upstream MIT license. No extra dependency or model override is
required; the existing config symlink deploys the command and skills.

## Token-efficiency auditing (`bin/oc-tokens`)

opencode records per-session token accounting in a SQLite DB
(`~/.local/share/opencode/opencode.db`). `oc-tokens` turns it into a
report for the continuous-improvement loop: **measure → find the outlier
→ fix (steps cap / tighter prompt / model swap / session split) → re-measure.**

```bash
~/.config/opencode/bin/oc-tokens              # full report
~/.config/opencode/bin/oc-tokens --days 7     # last week only
~/.config/opencode/bin/oc-tokens --spiral 30  # lower loop-detection bar
```

Sections: top sessions by input tokens (context-growth suspects), spirals
(sessions above a message threshold — this is what caught the gemma4 review
loops: 877 and 839 messages vs a healthy median of ~8), per-agent/model
efficiency, and health baselines (median tokens of non-spiral sessions).

Read-only (WAL-aware `mode=ro`, pre-checkpoint fallback), safe to run while
opencode is live. Needs `python3` (stdlib only). Run it weekly or after
model/agent changes — the weekly leg is automated by a systemd user timer
(`opencode-tokens@<instance>`, installed per repo by `factory setup`
alongside the drainer and rollup units; #1201), with dated reports kept
under `opencode/reports/`.

The `token-optimization` skill holds the playbook this report feeds:
ingestion boundaries (ripgrep `.gitignore`/`.ignore` semantics, no
`.opencodeignore`), schema-not-dataset payloads, session discipline, and
model routing (`agents.title.model`, per-agent `model:` pinning).

## Interview demo script

1. `git clone <this-repo> ~/factory && ~/factory/opencode/install.sh` —
   10-second deploy
2. `cd /tmp && git clone <some-repo> && opencode` → `/bless` — agent analyzes
   an unknown codebase, codifies its conventions in AGENTS.md, adds safe
   per-project permissions
3. `cd /tmp && opencode` → `/new rust cli-app` — idiomatic official scaffolding,
   tests, then blessed
4. Talking point: "Everything I need to work with AI agents lives in one
   versioned repo — rules, commands, skills. Portable in ten seconds."
   (Demo sticks to `/bless`, `/new`, `@review` — the self-contained parts;
   director/Obsidian features need this machine's prerequisites, see above.)

## Design decisions

- **Split docs:** README = maintenance/rationale for me; AGENTS.md + skills =
  behavior for the agent. One doc for both audiences bloats agent context.
- **Short-context SSSM posture (2026-11-07, raised 2026-11-10 and
  2026-11-11):** the earlier "compaction pinned, not tuned" stance is
  inverted on purpose. Every model under `providers.ollama.models` is
  capped at `limit.context: 65536`, and `compaction` fires at 49152
  (buffer 25% of the capped window; recent tail `keep.tokens: 16384`).
  Why: auto-compaction never fired on the 1M-window
  default model, later tokens are the costlier ones to generate (up to 7× on
  frontier open-weight models), and frequent compaction around a carried
  forward-looking state brief holds accuracy on long-horizon work (NVIDIA,
  "You don't need long context", arXiv:2611.05306). The hidden `compaction`
  agent gets a custom system prompt requesting a forward-looking state brief
  (the STATE logbook additionally tracks blockers), and execution rules
  live in `agent_sssm_instructions.md`, loaded every session via the
  top-level `instructions` array.
- **Relaxed global, strict per-project:** my own repos stay friction-free;
  unfamiliar/interview repos get blessed with `edit: ask`.
- **Official scaffolders only:** never hand-roll what `uv init`, `cargo new`,
  `npm create`, `go mod init` already provide.
