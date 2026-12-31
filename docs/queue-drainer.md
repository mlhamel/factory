# Queue drainer

The drainer is stage 2 of the agent task queue
(`docs/agent-queue.md`): it picks `agent-ready` issues up on its own
and runs headless `opencode run` sessions for them — in parallel,
each in its own git worktree — on the PC, on a timer. The human still
triages, reviews, and merges — the drainer only moves work from the
queue into sessions and ships the PRs.

Since the Go migration completed (#108) the production drainer is
the `factory` binary: the timer unit runs it — ExecStart = the binary
that performed `factory install` (issue #255: repos that do not
build Go tooling, like `second-velocity`, install and run the
machine's `factory`), and every manual verb in this guide is a
top-level `factory` command (#698 promoted the old `factory queue …`
namespace; the alias spelling itself was removed entirely — #705);
the migration record lives in `docs/queue-drain-go.md`. Its manual commands still default to the
legacy single-repo state root (they predate the per-repo layout) —
to operate on a repo's per-repo state by hand, export the same
knobs the instance env file carries (`QUEUE_REPO`,
`QUEUE_REPO_DIR`, `QUEUE_LOG_DIR`,
`QUEUE_REVIEW_STATE_FILE`, `QUEUE_LOCK_FILE`); the timer
itself always runs the Go binary.

## Install (on the PC)

Prerequisites, in order: `git` (the queue clones and runs sessions in
detached worktrees), opencode installed (the bootstrap scripts put the
`versions.env`-pinned binary on PATH; `make opencode-install` is the
clone route), the GitHub App credentials paired — `factory setup` in a
target repo walks App creation + key pairing, or verifies an existing
pair with `factory setup --check`; every `gh` call authenticates as the
App (a fresh 1-hour installation token at a time — an explicitly
configured `QUEUE_GH_APP_TOKEN`, an installed `gh-app-token` helper at
`~/.local/bin` or `/usr/local/bin`, or the drainer's built-in mint —
never a personal token, never a persisted token file), and `gh` is
2.103.0 or newer — the version that introduced `gh issue artifact` (issue
artifacts, Nov 2026). The drainer refuses to start on an older `gh`
with an upgrade hint; the check lives in `check_prereqs` in the Go
drainer (`internal/queue/gh.go`).

```bash
factory install   # installs the service + timer, enables the timer
factory status    # timer state, next pass, workers, queue counts
```

After `setup.sh` (or on a PC you already have), the update flow from
a fresh checkout is `make sync` → `make install` →
`factory install`: `make sync` copies the repo's opencode
config into place, `make install` builds the binary and puts it on
PATH at `~/.local/bin/factory`, and the installer then refreshes the
systemd units in place (the timer stays enabled). After that,
`factory status`/`list` work from any directory. On a machine that
already runs queue instances, `make install` also re-renders each
seeded per-repo instance with the new binary (the seeds are the
state root's top-level directories; the recorded env knobs
round-trip, and an env file without a `QUEUE_SANDBOX` line — the
`#699` host opt-out, which installs encode as that absence —
re-installs with an empty export so the key drops again instead of
adopting the gvisor default) and prints an upgrade note naming what
it re-rendered; any slug it cannot re-render is a `queue:` warning,
never a failed make — finish those by hand with `factory install`
and check `factory status` afterwards.

`factory install` renders the template units embedded in the Go binary
(`internal/queue/templates/`) into `~/.config/systemd/user/` as
one instance per repo — `opencode-queue@<owner--repo>.{service,timer}`
by the resolved repo slug (e.g. `opencode-queue@mlhamel--factory`)
— plus a matching `opencode-queue@<owner--repo>.env`
EnvironmentFile. It always pins `QUEUE_REPO` (same resolution as
`run`: `QUEUE_REPO` or the invoking checkout's origin remote) and
`QUEUE_REPO_DIR` (absolute), and carries every knob that is set
in the install's environment: `QUEUE_DEFAULT_BRANCH`, the
`QUEUE_LABEL_*` set (`TRIAGE` optional, default
`needs-triage`), and the sandbox knobs (`QUEUE_SANDBOX` plus the
`QUEUE_DOCKER_*` set). Regenerating the file resolves each knob by
who speaks to it (#956): an exported knob wins and re-renders from
the install environment; a knob exported set-but-empty is the
explicit host opt-out and drops its line; a knob the environment is
silent on keeps the value the previous env file rendered — hand
patches and earlier seeds survive a bare `factory install`. From a
file without a line for that knob the render falls back to the
install defaults: the line stays absent for the rest, and for
`QUEUE_SANDBOX` the #699 install default `gvisor` renders (the
install refuses to write the gvisor line when the daemon cannot run
it, "Docker sandbox mode" below). Removing a knob is explicit: export
it set-but-empty for the reinstall, or delete its env-file line
first. Nothing moves silently either way — the install prints
`queue: kept from the previous env file: …` naming every value it
carried forward. `WorkingDirectory=` stays
the factory checkout the install ran from; the env file points the
pass at the repo it manages, and `status`/`uninstall` operate on
that same instance. The shell script's `install`/`uninstall` print
a pointer to the Go installer instead.

## Seed a workspace repo (setup)

`factory setup` prepares another repo for the drainer in one
idempotent run — the first target was the game repo
(`mlhamel/second-velocity`). It works on the resolved repo
(`QUEUE_REPO` or the invoking checkout's origin remote) and seeds, in
order:

1. Prerequisite check — `gh` ≥ 2.103.0 and the `gh-app-token`
   helper on `PATH`, same as `factory install`; then a
   fail-fast probe that the GitHub App token can actually reach
   `<owner>/<repo>` (`gh repo view`) before anything is written. Two
   report-only credential preflight checks then print under the
   header and never abort the run: whether the GitHub App can act on
   the repo — proven by minting a repo-scoped installation token
   through the helper (`gh-app-token token --repo <owner>/<repo>`,
   which walks the whole credential chain: App key, identity JWT,
   installation lookup, repository grant; the minted token itself is
   dropped, never printed or stored). A miss — the helper reports the
   App is not installed for the owner, or the token cannot reach the
   repo — reports the App's exact installation URL, derived from the
   configured bot login (`QUEUE_BOT_USER`); a rate limit (an exhausted
   hourly App quota answers the same 403 as a refusal, the helper's die
   says "rate limit") is reported as rate limited with the quota's
   reset window — absolute stamp beside a relative delta (`in ~2 h`) —
   and rendered wait-only (#1259), never as not installed; any other
   mint failure is reported as unverifiable. Also: whether the App
   private key exists
   at the path the token
   helper reads (`GITHUB_APP_KEY_FILE`, else
   `/run/openhands-github-app.pem`, else
   `~/.config/openhands/github-app.pem`) with mode 600; the key bytes
   are never read, only the file's metadata is.
2. The six queue labels — `agent-ready`, `agent-working`,
   `agent-blocked`, `agent-done`, `needs-human`, `needs-triage` —
   created with the colors/descriptions kept in sync with
   `.github/labels.yml`; labels that already exist are left alone.
3. A `## Tooling boundary` section in the repo's `AGENTS.md` —
   appended when the file exists, created otherwise, never
   rewritten; it tells agents where this factory checkout lives and
   to route new work through `needs-triage`.
4. The `agent-task` issue template, copied from the copy embedded
   in the binary (`internal/queue/templates/agent-task.md`, kept in
   sync with `.github/ISSUE_TEMPLATE/agent-task.md`); a template
   that already exists is never clobbered.
5. The label state machine — not seeded at all (#908): the Go
   reconciler (`internal/labelstate`, wired into the `factory run`
   pass by #907) re-derives the label invariant on every drain pass
   from the package's own decision table — the conflict precedence is
   the `internal/labelstate` package doc's, not a per-repo workflow's
   — so no per-repo copies of `.github/workflows/label-state.yml` or
   `opencode/bin/enforce-label-state` are required. Enforcement is
   eventual: a drifted label set is corrected on the next drain pass,
   not the moment it is set. Setup's report says so on the
   `label-state: reconciled by the drainer pass on <owner>/<repo> —
no per-repo files required` row.
6. The per-repo config `factory.toml` at the repo root —
   scaffolded only when the file is absent, every documented key
   commented out — the numeric knobs at their built-in defaults and
   the rest illustrative examples (the #521 shape), so the scaffold
   alone changes nothing; a file that already exists is left
   byte-for-byte untouched, never overwritten. Key list, defaults
   and the precedence order live under _Per-repo config_ below.
7. The provider knobs (#858) — the pass asks which provider the
   queue drains with (`anthropic`, `ollama` or `openai`) and which
   model to run (a per-provider default is suggested), then offers
   to store that provider's API key in the home key store
   (`~/.config/factory/keys/<provider>`, directory 0700, key 0600)
   with masked input — the characters never echo. The knobs are
   recorded to `factory.toml` — provider and model, never a key;
   the key never lands in the file, the report or any log. An
   empty answer keeps what is already configured (and when nothing
   has ever been configured, the stage is skipped outright — setup
   never pushes a provider onto a repo that drains on the opencode
   default); a `--provider`/`--model` flag pre-answers its
   question; and a run with no terminal on stdin prompts nothing —
   the flags, else the file's current knobs, are the answers, and
   the key seeds itself from the provider's standard environment
   variable only when no key is stored yet. Full story under
   _Providers, models and keys_ below.
8. The drainer install — the exact same path as
   `factory install`, unless `--no-install`.

Each step reports `created`, `already present` or `skipped`, so a
second run changes nothing. Flags: `--tooling-repo
owner/repo` (selects which repo the `AGENTS.md` boundary text names;
default `mlhamel/factory`), `--provider anthropic|ollama|openai` and
`--model name` (pre-answer their prompts), `--check` (the pass
read-only — nothing written, nothing prompted) and `--no-install`
(seed only — add the drainer later with `factory install`). The
signal responder is
deliberately out of scope: it stays an opt-in via
`factory respond install`.

### Shipping the seeded files (#1260)

When a run actually wrote at least one owned file (`AGENTS.md`, the
issue template, `factory.toml`) and there is a terminal on stdin, the
report is followed by one question — `ship setup changes — commit <the
seeded paths> on chore/setup-<date> and open a PR? (y/N)`. The ask
never fires on a run that changed nothing (`already present`
everywhere), on a no-terminal run, with `FACTORY_SETUP_NO_PROMPTS=1`
set, or under `--check`.

A yes ships exactly the paths the pass wrote, and nothing else: the
run pre-checks that the worktree holds only entries on the seeded
paths (a status entry on any other path — including anything under
`.github/workflows/` — refuses the ship with its own wording, never
committed), that HEAD is attached, that `origin/HEAD` is set, and
that no `chore/setup-<date>` branch exists yet. On yes: branch off the
default branch, one conventional commit (`chore: seed factory repo
files`), push, then a PR against the default branch through `gh` — the
tail prints `ship: opened <url>`, the body lists one `- seeds <path>`
line per seeded file. A no, an EOF, or any failed pre-check mutates
nothing and appends the copy-paste hand block (`cd <root>`,
`checkout -b`, `add --`, `commit`, `push`) instead — zero git
commands run, the files stay exactly as the pass left them. A stage
that fails after yes (checkout, staging, commit, push, `gh pr`)
reports the stage's wording and the same hand block, never the raw
error. An idempotent re-run after a shipped pass asks nothing.

On an interactive TTY with `NO_COLOR` unset the pass renders through
`internal/theme` (#976) — the same palette status/list uses: the
`queue: setup for …` header and `queue: setup report` run the heading
color, settled rows (`created`, `present`, `✓`, `setup ready`) read as
done, absent/action-required rows surface as blocked with their fix
command left plain outside the color frame, skips and the
`remaining manual actions:` list recede to dim and the
`setup action required (n)` verdict raises in the alarm color. The
prompts ride the same palette on the stderr channel: question heads
hot, notices dim, re-asks loud — with every command, path, URL and the
key input itself left plain. Piped, `--check`-in-a-script and
`NO_COLOR` output stays byte-identical to the plain form; the
embedded install-core report passes through undressed. The role
mapping lives in _Theme style guide → The setup surface_.

Wait-only items render a lane of their own (#1259): a rate-limited
App quota — the 403-served shape or a seeded limiter hold — parks
under a dim `queue: waiting on the clock:` heading, each row carrying
the absolute reset window beside its relative delta (`in ~2 h`; a
past window reads `window passed; the next mint re-probes`), one dim
hint line following the rows — `drainer self-recovers: retries during
the hold spend no quota, the hold lifts at the first successful mint
after the reset — re-running setup is optional confirmation`. A
waiting row never joins the `remaining manual actions:` list nor the
`setup action required (n)` count, and the exit code follows the
manual actions alone: a pass whose only pending items are waits
completes `setup ready`, exit 0; a wait beside at least one real
action still fails with exit 2 — exit 2 is reserved for manual
actions.

## Per-repo state

Drain state is scoped to the repo — everything lives under
`~/.local/share/factory/queue/<owner--repo>/` (e.g.
`mlhamel--factory`): `queue.lock`, the `queue-slot-<n>.lock`
slot locks, `worktrees/`, `logs/`, `review-state.json` and
`lint-state.json`. Repositories
drain side by side with no shared locks, worktrees or logs, and the
reap sweep only sees its own repo's sessions (the pgrep match includes
the repo slug, which is also the session title's prefix). Legacy
single-repo state at the old root — `review-state.json` plus
`issue-*.log` files — migrates into the per-repo root on the next pass
(if several repos are installed at once, the first repo's pass to run
absorbs the legacy files into its root — a one-time event; the drainer
never re-migrates between repos);
locks and worktrees are never moved (a live session may still be
running in a legacy worktree).

One exception to the per-repo layout (#1264): the rate limiter's
`limiter-state.json` is installation-scoped — it lives beside every
root, at `~/.local/share/factory/queue/limiter-state.json`, so a 403
minted by one repo holds every sibling repo of the same installation
within the same window instead of each root spending its own mint to
re-learn it. `QUEUE_LIMITER_STATE_FILE` overrides the location —
point it back into one root when a machine drains for more than one
GitHub App (one App's red must not hold a different App's mints).

The timer dispatches a pass every minute by default
(`OnCalendar=*:0/1`); the cadence is the `timer_interval` knob in
`factory.toml`, read at install time — re-run `factory install`
to apply. There is also one catch-up pass when the timer is enabled
(`Persistent=true`). Each
tick is the dispatcher unit (`opencode-queue@<repo>.service`) making
one fast `factory spawn` call: it starts the pass under its
own systemd-run transient
(`opencode-queue-pass-<repo>-<stamp>.service`, surfaced by
`factory status` as a pass-unit count when running) and returns before
the pass finishes — overlapping ticks are safe, because claiming is
serialized by the pass lock (step 1) and slot exclusivity by the
slot locks; a pass that loses the drain-lock race exits quietly.
`factory uninstall` stops lingering pass transients with a
`systemctl --user stop 'opencode-queue-pass-<repo>-*.service'`. The
pass verb stays `factory run`; a manual `factory spawn`
dispatches an extra pass the same way from a shell. Enable linger
so the timer survives logout on this always-on PC (`sudo
loginctl enable-linger <user>` — the install prints the reminder).
The installed units refresh on the next `factory install`
(the update flow at the top already includes it) — until that
re-run, an installed pre-#636 unit keeps the old serialized tick
behavior.

### Weekly spend rollup

The install also lays down
`opencode-queue-rollup@<repo>.{service,timer}` next to the drainer's
units: one `factory rollup` pass a week
(`OnCalendar=Mon *-*-* 06:00:00`, `Persistent=true` for a pass missed
while the machine was off) whose report appends to
`~/.local/share/factory/queue/<owner--repo>/rollup.log`, beside the
`costs.jsonl` it reads. The pass is read-only over the queue — it
never writes to GitHub — and exits 0 quietly when the costs log is
missing or empty, so a repo with no spend on record never turns the
pass red. `factory uninstall` removes the rollup pair with the
drainer's; agent sync treats a pair-less pre-rollup install as not
drift and prints the re-run hint instead.

### Cost-history stats

`factory stats` is a read-only lens over the same `costs.jsonl`
the rollup reads: it filters (window, repo, dir, kind, model,
outcome, issue) and aggregates (sessions, success /
needs-human / timeout rates, duration median and p95, token
in/out and per-PR totals with their coverage), defaulting to the
last 30 days grouped by week across every repo's log. Temporal
groupings draw dependency-free Unicode block-glyph bar charts —
plain bytes piped, themed on a live TTY; `--json` emits the same
aggregates machine-readably, always as a JSON document — a missing
or empty log is `sessions: 0`, never prose. The command is offline
and changes nothing — it never writes, not even the legacy-state
migration the write paths run: every rendered element says what it
does not know, malformed and undated lines are skipped and counted,
a log that cannot be read aborts loudly instead of rendering a
partial view, a missing or empty log prints quietly (in text mode),
and a note marks when the window reaches back before the log
starts. Per-run identity rides on the same records (#1198): every
session line is stamped at write time with `prompt_digest` (the
prompt template's sha256, 12 hex) and carries `model_digest` (the
backend's own digest when one is on file — remote `:cloud` runs
have none), and the lens surfaces both on recent sessions — inline
on costliest rows — plus a distinct run-identities block (a
`run identities` list in text mode, an `identities` array under
`--json`: model, digests, session count, last seen, newest first)
so two recorded runs compare by reading the tuples. The rollup
stays: it appends its weekly narrative to
`rollup.log` on a timer, while stats reads the cost log on demand.

A job-level lens sits on the same log (`factory stats 810`): a
session the pass is still running shows its live tokens in/out —
read incrementally off the session log — the model when the stream
or run state carries it (never invented), and the time since the
session started; a finished job prints its recorded view from the
costs log's terminal record, the same shape (totals, model,
outcome, duration). Tokens are the currency: with no rate
configured, no job view invents a cost figure — there is no cost
line anywhere in it. `--watch` keeps the frame fresh, one view
every two seconds by default (`--watch-interval` moves it), and
exits cleanly when the session ends, leaving the recorded totals
as the final frame.

The aggregate views close with a running list — "running now" —
one row per session a pass is live in: tokens in/out read
incrementally off the session log's fresh tail (the same reader the
per-job view tails), the model when the stream or the job's cost
records carry it and n/a when neither does — never invented — and
the time since the session started. Sessions with a terminal record
are ended and belong to
the per-job view; so is a session whose session log has gone quiet —
no write for `QUEUE_STATS_QUIET_MINUTES` (default 15, by the same
unset/invalid contract as the stall knob), because a session that
stopped writing minutes ago is not running either. Rows name their
repo when more than one repo's
log is in play, ordered repo then job. The list rides the text
views only — `--json` stays the pure aggregate document — and costs
money nowhere: tokens are the primary currency, with no rate
configured nothing invents a cost figure.

### Per-model pricing (#1176)

`factory stats` can price the tokens it renders once a rate table
exists. The table lives at
`~/.local/share/factory/queue/pricing.json` (beside the per-repo
state roots; `QUEUE_PRICING_FILE` names another file when the
default is not wanted, `~/`-prefixed values expand under HOME) and
is re-read on every invocation — stats stays offline and read-only,
so refreshing prices is editing one JSON file: nothing restarts,
nothing is rewritten, and stale numbers survive until you fix them.
Model prices drift constantly, so nothing here embeds built-in
prices: with no file, every estimate-aware output is exactly as
token-only as before.

```json
{
  "currency": "USD",
  "models": {
    "anthropic/claude-opus-4-6": { "in": 5, "out": 25 }
  },
  "fallback": { "in": 1, "out": 2 }
}
```

`models` keys must match the model string costs.jsonl records
(whitespace-trimmed exact match), `in`/`out` are USD per million
input/output tokens, and a session's estimate is
`(tokens_in × in + tokens_out × out) / 1e6`. `currency` labels the
figures (defaults to `USD`); `fallback` prices every model the table
does not name, and with no fallback those sessions stay out of the
money — an `<unpriced>` tally names them instead of inventing a
rate. When a rate is actually in play the grouped text view renders
a cost section after the distributions: the priced total with its
provenance (`rates from <file>`), the $/session and $/issue means
with the session/issue counts behind each mean, the success rate —
PRs over all kept sessions, a different lens from the rates row's
succ% (which is %pr of pass) — and the clean-PR proxy: an issue
whose only PR-session is its latest pass-session went up without
rework (a later repair pass or a second PR session disqualifies it;
review-family sessions do not), rendered as `clean <n> of <m> PR
issue(s)`. Per-model rows follow, ranked by spend. The `--issue`
view gains a scoped `cost` line (plus its costliest-sessions list)
and its JSON twin carries the issue's own figures; the job-level
view (session number alone) stays token-only.

`--json` mirrors the section in a `cost` object with
`pricing_source`, the totals and means, `success_rate`,
`clean_pr_issues`, the ranked `by_model` rows and any `warnings`;
the object is omitted until a rate is in play, keeping the document
shape stable for older consumers. The table is trusted, never
required: a malformed file keeps the rest of the output intact and
renders its warning instead of the rates (`cost · no rates
applied · rates from …`), unreadable files and entries with
negative or non-finite rates are skipped individually with their own
warnings, and a table with rates but nothing priced (no token-bearing
session under the window) stays silent.

## One pass, step by step

1. Pass lock (`flock`,
   `~/.local/share/factory/queue/<owner--repo>/queue.lock`),
   held for the housekeeping and claim phase and released before the
   sessions start (step 11) — session parallelism is governed by the
   slot locks (step 9), not by this lock. A pass that finds the lock
   held exits quietly — the next tick retries.
2. Fetch: `git fetch origin` runs unconditionally; a missing origin
   remote or a failed fetch is the only checkout-driven skip (the next
   tick retries). How the checkout itself is parked — off the base
   branch (`QUEUE_DEFAULT_BRANCH`, default `master` with a `main`
   fallback), dirty, or behind `origin` — is a WARNING: the pass goes
   on and the sessions start from the fresh `origin` tip (the
   fast-forward pull still runs, but only when the checkout is already
   on the base branch with a clean tree).
3. Rebase sweep: every open PR whose body links an issue with
   `Closes #N` and whose issue carries `agent-done` is rebased onto
   the latest base branch (`origin/master` by default) in a detached
   temporary worktree (never
   the checkout) and pushed back with `--force-with-lease` pinned to
   the SHA seen at fetch time — a branch that moved underneath fails
   the push instead of being clobbered. Branches of issues still
   `agent-working` are left alone and PRs that link no issue are
   skipped. A rebase that hits conflicts aborts and comments the
   conflicting files on the issue and the PR, and that is all: the
   issue keeps `agent-done` so the next pass claims the PR and hands
   it to the conflict session, which resolves, pushes and resumes the
   review — only the conflict session's settle (its attempt budget
   spent) can still park needs-human. The notice is posted once: while
   the PR's newest comment is still the notice, a repeat sighting
   stays silent. The sweep only warns and never fails the pass.
4. Closing-ref sweep: every open PR authored by the bot whose branch
   follows the queue convention (`agent-<issue>-<stamp>`) has its body
   topped up with `Closes #N` for the issue the branch names (#675) —
   the staged body travels as a `gh api` REST PATCH payload (a
   `{"body": …}` temp file) so multi-line bodies survive. A body
   already closing the issue in any spelling
   (`Closes`/`Fixes`/`Resolves #N`, case-insensitive) is left alone
   and a body referencing a different issue still gains its own, so
   no pass appends the line twice. Off-convention and human PRs are
   skipped quietly and the sweep only warns and never fails the pass.
5. Handoff sweep: every open queue PR (same bot-author +
   `agent-<issue>-<stamp>` gates as the closing-ref sweep) whose body
   declares a human handoff gets the `needs-human` label without a
   manual add (#695). The declaration is one column-0
   `Needs-human: <path>@<blob>` line per handed-off workflow file —
   the `oh-patch` handoff block emits it, so the recurring GH006 case
   declares for free — with the bare `Needs-human: <path>` spelling
   for a file the branch deletes. The label stays while any declared
   handoff is unsatisfied on `origin/<default>`: a `path@<blob>` pin
   until the file exists there carrying exactly that blob, a bare
   path until the file is gone (its landing is the absence, and the
   file still present keeps the label). The sweep strips the label
   only once every declared handoff has landed. A PR body without a
   marker is never relabelled — a human who applied `needs-human` by
   hand keeps it (and hands back removal). Both PR-side flips are
   gated on the label mirror (#975): an add lands only while every
   open cited issue wears `agent-working` or the hold itself (the
   bridge pairs the flip onto the working issue in the same move),
   a removal only while no open cited issue carries `needs-human`
   without `agent-working` — a flip the mirror would undo is held
   this pass with a note naming the offending issue, and a closed
   citation, the mirror's blind side, keeps the old behavior. The
   sweep only warns and never fails the pass.
6. Label reconcile: the `internal/labelstate` reconciler re-derives
   the queue state machine for its configured repo — its issues and
   pull requests — and corrects any object whose labels have drifted
   (#907). The conflict precedence is the package doc's decision
   record, not re-decided here. The reconcile runs every pass, after
   the handoff sweep and before the reap sweep; a quiet pass (every
   state-labelled object already valid) writes nothing. Labels are
   written only inside the drain pass: the pass lock is what keeps
   the responder off the label write path.
   The parent lane (#922): an open issue that is not `agent-working`
   is also read once per pass for its direct `sub_issues` — the real
   REST listing, body mentions never count as links. A parent with at
   least one direct sub-issue and none of them open is minted
   `agent-done` as the sole state label, the parent itself left open,
   and gets one comment per completion episode naming the finished
   sub-issues (the sentinel comment on a previous pass names the exact
   closed set, so the same set stays quiet and a changed set reads as
   a new episode); any open direct sub-issue leaves other labels
   alone and hands an already-`agent-done` parent back to
   `needs-human`, saying nothing. Nested chains complete bottom-up: a
   child parent only counts for its grandparent's mint once the child
   issue itself closes in state, a labeled-but-open child parent keeps
   the grandparent waiting. A failed sub_issues read skips the parent
   untouched for this pass (WARNING, the pass continues); a
   rate-limited read stops the pass outright, resuming on the next
   one.
   The linked-PR mirror lane (#975): within the same walk the
   reconciler makes a pull request that cites a factory issue in its
   body (`Closes #N`) carry exactly that issue's queue label set —
   the issue is authoritative, the linked pull request is its mirror,
   synchronized every pass. The mirror is the whole of the sync rule:
   all six queue states move both directions, the issue's final set
   (settled earlier in the walk) is applied to the PR verbatim —
   `needs-human` beside `agent-working` mirrors as that pair, an
   issue with no queue label strips the PR's stale queue labels, and
   non-queue labels are never touched. A mirrored PR rides no ladder
   of its own, so the pass never flaps the pair: the PR adopts, it
   never re-decides. Several open PRs citing one issue all mirror;
   a PR without a closing reference to a factory issue is not a
   mirror and keeps the machine's own PR ladder. Closed and merged
   PRs and closed issues are provenance, none of the mirror's
   business — labels stay as the closed object left them. Whatever
   the mirror cannot settle it declines rather than guesses: a pull
   request citing nothing the walk recorded — every citation closed,
   or an issue the pass could not record (failed repair, unreadable
   labels) — skips the mirror and rides the machine's own PR ladder,
   quietly when it carries no queue labels of its own, and two
   cited issues recording different final sets stop the row with a
   WARNING, nothing moving on either side. The lane is idempotent:
   a PR already standing at the issue's set is left unwritten (the
   listing already shows the match; a quiet pass stays quiet), and
   a rate-limited mirror write stops the pass to resume on the next
   one, like any other relabel.
7. Reap sweep: every `agent-working` issue is checked for signs of
   life — a session process running for it, or a session log touched
   inside the stale threshold. A claim with neither is relabeled
   `needs-human` with a comment naming the evidence (see below). The
   sweep only warns and never fails the pass.
8. Review loop: every open queue PR (a PR authored by the bot that
   closes an issue) is checked for **new human review input** — review
   bodies, review thread comments, and PR conversation comments;
   anything not authored by the bot counts. Comments past the per-PR
   watermark
   (`~/.local/share/factory/queue/<owner--repo>/review-state.json`)
   launch a review session; the watermark advances the moment the
   session starts, so a started session is consumed even if it fails
   and a launch that fails before that retries next pass.
   Already-seen comments never re-run. Empty: continue to step 9.
9. Slots: a pass runs up to `QUEUE_MAX_PARALLEL` sessions at
   once — default 2, `1` being the old serial behavior. Each slot is
   a flock file (`queue-slot-<n>.lock`, next to the pass lock)
   plus the dedicated worktree its session runs in; a slot is held
   from the claim until the session's verify is done. A pass that
   launched a review session skips the pickup — one session launch
   per pass, the next tick picks the queue back up. Drain passes
   claim all `QUEUE_MAX_PARALLEL` slots outright: the highest slot is
   not held back for the responder. The responder is instead a
   dedicated worker beside the pool — its own lock
   (`queue-respond.lock`) and its own worktree `slot-respond`,
   disjoint from the numbered drain slots (issue #557) — so the
   total concurrent sessions are `QUEUE_MAX_PARALLEL` drain workers
   plus the one responder.
10. Pickup + claim per slot: the oldest claimable issue (by
    `createdAt`, capped at the 100 most
    recent — a longer queue is a triage problem) is claimed for each
    free slot, oldest first. The scan walks two label collections in
    one graphql round-trip — `agent-ready` and `agent-blocked` —
    merged back into one oldest-first order. Tracker parents are
    never queue work, so never claimable: the scan also reads the
    `tracker` collection and a candidate wearing the parent's label
    is skipped before any blocker hold is read —
    `queue: issue #N skipped — tracker-labeled, not queue work`
    (#1041) — the residual state label a mid-reconcile heal can
    still carry opens no pickup window; split parents are triaged
    `agent-ready` on their sub-issues alone, the parent itself
    stays `tracker` (`docs/agent-queue.md`, the label contract).
    Dependency-aware: a
    candidate whose body
    cites `Blocked by #N` (`ParseBlockedBy`, the single shared parser —
    only that phrasing, the #618 tree's parser too) with the target
    still open is skipped, each hold logged
    (`issue #N skipped — blocked by open #M`, or
    "state unknown — treated as open" when the blocker's state cannot
    be resolved — fail closed); a landed blocker is claimed past
    (a closed issue, a merged PR). The drainer owns the wait state:
    a held candidate still labeled `agent-ready` is parked on
    `agent-blocked` in the same pass (one transactional relabel,
    logged `issue #N held — relabeled agent-blocked`), a held
    candidate already parked skips relabel-free, and a parked
    candidate whose blockers all landed is armed back to
    `agent-ready` and claimed in the same pass
    (`issue #N unblocked — relabeled agent-ready`), so parked issues
    claim before newer ready ones. A failed relabel never fails the
    scan: one WARNING line, the candidate stays unclaimed, the walk
    continues; every candidate held, the pass ends
    quietly. The claim: remove `agent-ready`, add `agent-working`,
    comment that the drainer picked it up — the same edit mops up
    residual state labels a hand relabel can leave beside
    `agent-ready` (`needs-triage`, `agent-done`, `agent-blocked`;
    #952: an owner-added `agent-ready` used to leave `needs-triage`
    riding along until a later reconcile pass) while `needs-human`
    legitimately persists beside `agent-working`; a removal only
    fires for a label the issue actually carries (the #325
    read-then-edit), so the mop costs nothing on a clean issue. The
    claim comment keeps
    the reaper prefix
    and carries the claim context (slot and worktree path, base
    branch or sha resolved at pickup, the session's logbook path, and
    since #1227 an `- egress:` preflight line — the `factory egress`
    verdict for the box, pointing restrictive boxes at the
    documented-skip convention in `opencode/AGENTS.md`),
    then create the worktree. Empty queue: the
    pass ends. Issues left but no free slot: the pass says so and the
    next tick reclaims. A worktree that fails to set up blocks the
    issue for a human instead of losing the claim. The claim is
    advisory, not a fence: the session's contract carries a claim
    re-check that re-fetches the issue at claim and immediately
    before its first commit, skipping or stripping duplicate work
    (see `docs/agent-queue.md`, "Claim re-check").
11. The agent sessions: one `opencode run --standalone --auto --archived`
    per claimed issue, run concurrently, each with its own
    detached worktree of the base branch as the working directory
    (`QUEUE_WORKTREE_DIR`, default
    `~/.local/share/factory/queue/<owner--repo>/worktrees/`) —
    the main checkout never leaves the base branch. The session gets the issue body
    plus the drainer's contract, whose first act is the clarification
    pre-flight (see `docs/agent-queue.md`, "Clarification pre-flight"):
    read the body and all comment threads and judge ambiguity by
    documented criteria — unclear requirements, missing or vague
    acceptance criteria, contradictory requirements, undefined scope,
    missing blocking context; ask only what blocks the work, as ONE
    `**Question for the human:**` comment (#104 format — numbered
    questions, options as numbered keycap emoji `1️⃣/2️⃣` where
    possible; the human may answer with the emoji, the plain option
    number, the compact `Q1: 2️⃣, Q2: 1️⃣` form, or plain text) plus an
    `agent-working` → `needs-human` relabel and stop; fold answered
    questions back into the body (source of truth) with ONE resolution
    comment starting 📝 (`Recorded: Q1 → 2️⃣ <label>; …`); clear
    issues pass in silence; answers revealing distinct parts trigger
    the split rules. The fold here is the fallback for
    issues relabeled to `agent-ready` by hand; issues returned by
    `factory resume` are folded at resume time (see "Resume a
    blocked issue" below). After the pre-flight: the split
    check (see `docs/agent-queue.md`, "Splitting large issues"; a
    hybrid — a work spec in the issue's own body AND a parent of step
    sub-issues — is restructured first instead of asked about, see
    `docs/issue-splitting.md`; a criterion that at pickup or
    mid-flight needs manual human verification beyond reviewing or
    merging the PR — listening, hardware, visual checks, machine or
    account access the agent lacks — leaves the issue for its own
    `needs-human` verification issue, a sub-issue of the parent
    blocked by the work issue or its PR, with a short checklist and
    the evidence expected; the work issue keeps the agent-verifiable
    remainder), then
    the toolchain probe (the drainer prompt, "Toolchain probe"):
    before the branch, the plan, or any build, one
    `pkg-config --exists …` call over the dev binaries and units
    the targeted subset's build links through its -sys crates —
    a bevy default-feature baseline of
    `alsa wayland-client xkbcommon libudev x11 xcursor xrandr xinerama xi`,
    extended per repo with whatever else the subset's features add;
    a missing piece is a preflight blocker
    — ONE comment on the issue with the exact probe, the missing
    unit or binary, and the Debian -dev package that provides it,
    relabel to `needs-human`, then stop (builds cannot link;
    analysis-only work stays possible), then
    the dated topic branch, plan first,
    tests + linter, with the change review launched parallel to it and
    the first commit held for its verdict (the drainer prompt,
    "Review runs parallel to verification"), then, once the verdict
    is green, the WIP is persisted immediately — a commit on the
    dated branch, pushed — before any long-running background step
    (the drainer prompt, "Persist WIP the moment the verdict is
    green"), check off each acceptance criterion in the issue as
    it is implemented and verified, PR with `Closes #N`, then ONE comment on
    the issue carrying the PR URL and a short summary of the work —
    per-criterion changes, main files, decisions, verification,
    follow-ups, never the session log). After the PR is open, the
    session runs a self-reflection pass: two lists, at most 3 bullets
    each — what went well and what the friction was (concrete place,
    concrete cost); a session with nothing to report says so in one
    line. Filing is the exception, never the default: a whole session
    files at most 2 new issues — discovery + reflection + PO review
    combined — and only findings that clear the filing bar (the work
    is blocked, it is a bug with a reproduction, or the human
    explicitly asked). Everything else goes to the PR body's
    `Observations` section, one line each stating what it is and why
    it was not filed. A friction item that also clears the bar files
    `gh-app-token gh issue create --repo OWNER/NAME --label needs-triage`
    with the agent-task template, stating the friction, its cost, and
    the improvement; the draft then clears the issue-draft review —
    the dedup search with the draft in hand, the six-point
    comprehensibility rubric, the second-agent verdict — before the
    issue is created (the one-place rule of the drainer prompt,
    `internal/queue/prompt.go`). Search the open issues first, and an
    item that qualifies as both a discovery and reflection counts as a
    discovery (filed once, never double-filed). The summary comment
    gains a reflection section with the two lists plus links to any
    filed issues and is posted only after those issues exist — the
    reflection never delays swapping `agent-working` for
    `agent-done`. The same
    wrap-up runs the PO review: the session's passed-on list (issue
    out-of-scope items + adjacent ideas) is triaged against the worked
    repo's own goal — its explicit `## Goal`/`Goal:` statement first,
    else the README + AGENTS.md inference — sensible items go to the
    PR body's `Observations` section unless they also clear the
    filing bar and the session-wide budget still has room; only then
    do they file `needs-triage` backlog issues whose drafts clear the
    issue-draft review first, with the dropped
    ideas and a short
    goal-fit note recorded in the summary's PO section; it never
    blocks the PR or the label swap (`docs/agent-queue.md`, "PO
    review"). The list itself is persisted in the issue body as it
    changes — a `## Passed-on features (PO queue)` section at the end
    of the body, rewritten with the body-editing discipline — so a
    timed-out or needs-human session leaves it behind and the resumed
    session loads it and finishes the PO review instead of starting
    empty (issue #279; `docs/po-review.md`). (If blocked,
    comment what is missing, swap `agent-working` for `agent-done` at
    PR open — never before; label `needs-human`, stop). Timeout: 1 hour
    (`QUEUE_TIMEOUT_SECONDS`); a session whose session log stops
    moving is killed sooner by the stall watcher (see _Stall detection
    and WIP salvage_). Output goes to one log file per
    issue under
    `~/.local/share/factory/queue/<owner--repo>/`; once the pass's
    outcome is decided (see step 12), the session's transcript is
    attached to the issue as an artifact named
    `session-log-<timestamp>-<outcome>` — the same timestamp
    as the log file's name, the outcome one of the pass endings below;
    an empty or missing log instead attaches a bounded diagnostic
    bundle named `session-diag-<timestamp>-<outcome>`
    (issue #1064, see _Session log artifacts_ below).
12. Teardown + verify, per task while its slot lock is still held. The
    open-PR check (`gh pr list`) runs first — its verdict decides the
    task's outcome; if that check itself fails (a GitHub API error), the
    task aborts for the pass — the worktree stays until the next pass's
    orphan prune, and nothing is salvaged or relabeled in between. If the
    session failed, timed out, or finished with
    no `Closes #N` PR and the slot's worktree is dirty, the uncommitted
    work is salvaged before anything is removed: the
    `git add -A` + `git diff --cached --binary --full-index` snapshot
    (tracked and untracked) is written beside the session log as
    `issue-<N>-<stamp>.log.wip.md` — outside the worktree, so the removal
    cannot lose it — and attached as an artifact named
    `wip-snapshot-<stamp>`. Snapshots are capped at 4 MiB; over the cap
    the snapshot is dropped with a loud warning and the worktree is
    removed as-is. Salvage is best-effort like every upload: a failure
    logs a `WARNING` to the journal and the drain continues. Then the
    worktree is removed (`--force`, then pruned) — anything the removal
    leaves behind is pruned by the next pass. If the session failed,
    timed out, or stalled past its budget without the `Closes #N` PR,
    the issue goes to `needs-human` with a comment naming the reason and
    the log file — citing the attached session artifact first (its name
    and number with a download command, the local log path the
    secondary note; issue #1064) — and, when WIP was salvaged, the
    salvage pointer plus
    the exact restore command: the pushed branch's name to `git
checkout` when that landed, else the artifact name with
    (`gh issue artifact download <N> <artifact> -O wip.patch &&
git apply --binary wip.patch`). Every
    exit also carries a claim-state note — the branch at HEAD, the
    commits since the claim base (capped at 10), the dirty files
    (capped at 5), and whether the session logbook survives — so a
    fresh session resumes from the record; on success the same claim
    state rides a `Queue drainer: done — <PR URL>` comment posted
    after teardown. Otherwise the issue carries
    `agent-done` (the session swapped it in when the PR opened) and
    closes at merge. Either way the session's transcript was already
    attached as an artifact (step 11) and both comment flavors cite it
    — the done comment appends the same artifact note (issue #1064); a
    failed artifact upload only warns on the journal and never changes
    the outcome or the labels. Success leaves no salvage
    artifact behind — the clean slot's worktree exit is byte-for-byte
    unchanged, and the issue gains only the done comment's exit note.

When a drain task ends — blocked for a human (session failed or
timed out, or no `Closes #N` PR) or with the PR opened and the
issue handed to `agent-done` — the freed slot refills within the
same pass instead of idling until the next tick: the slot takes
its drain lock once more, picks up the next `agent-ready` issue
and drains it through the same teardown and verify machinery.
The refill is capped at one round per slot per pass: a slot
whose refilled task also ends — success or block — stays idle
until the next tick, whatever is still `agent-ready`. With
nothing ready the refill ends quietly. Losing the drain lock to
another claim in flight also ends the refill quietly: the other
claim wins the pickup, the slot waits. A refill claim that fails
(a GitHub API error) is journaled and ends the slot's pickup
without failing the pass; the refilled task's own failure still
does.

`factory run` runs one pass in the foreground — the way to test
a change to the drainer, or to drain one task right now without
waiting for the timer. `factory run <issue>` targets one issue
through the same machinery: any open issue no agent is working
(whatever its labels) is claimed, its session always streams live to
the terminal, and the command holds exactly one slot. The targeted
run never takes the drain lock and runs none of the pass's
housekeeping (no checkout sync, PR rebase, reap or worktree prune) —
an explicit run proceeds while a timer pass holds the lock, and the
self-healing housekeeping stays with the next scheduled pass. Only
the slot pool is binding: with every slot busy it dies with exit 1.

## Human verification gates in the pass (#1081)

A gate never enters the claim path. The pickup scan collects
`human-verification` rows into their own gated page and skips them
before the tracker skip and before any blocker evaluation (#1106):
no park, no arm-back, no claim, whatever else the row carries —
`factory run` included, since it claims through the same scan. The
reconciler keeps the gate out of the agent ladder even when a stray
queue-state label lands beside the marker: it re-reads the row's
labels fresh, strips the machine slip, and keeps the gate as observed;
a gate-only row costs the pass nothing.

What the pass does drive is everything around the gate:

- **Citation, not clock**: the gate's citation of its work issue (or
  the `blocked by` edge to it) is the gate's state input (#1107).
  While the cited work is open the gate waits silently; after it lands
  the pass relabels the gate `needs-human` and renders the
  verification checklist on its body (`gate: verification checklist
rendered on <repo>#<n>`), and an exact citation to a tracker parent
  attaches the gate as a real sub-issue once, idempotently
  (`gate: #<n> attached to #<n> (verification gate)`).
- **Failure consumed once**: a checklist Outcome recorded FAILED
  reopens the cited work the gate names, reset to `needs-triage`
  (`gate: verification failed on <repo>#<gate> — reopened #<work> and
reset to needs-triage`), then marks the Outcome slot spent
  (`gate: <repo>#<gate>: failure consumed — sent #<work> back, the
Outcome slot is marked spent` — bare numbers in the sent list). Only
  closed blocker issues reopen — a merged PR never does — and the
  gate's rendered checklist and evidence are never rewritten by the
  machine. Rate limiting on the reopen path warns
  (`WARNING reopen rate limited on #<n> — stopping the pass, resuming
on the next one`).
- **The parent parks**: an open gate among a tracker parent's direct
  children parks the parent on `agent-done` + `needs-human` and holds
  the tracker's auto-close (#1108; the same paired-park decision
  `Resolve` already makes for an unmet acceptance box). The gate is
  the human's wait, so it never counts as open agent children; a gate
  closing with its checklist complete lets the parent's normal
  #1036/#633 close proceed, and a reopened gate un-completes the
  parent.

The marker itself is never minted or moved by the machine — a human
applies `human-verification` at triage. The full lifecycle, the gate's
body marker phrase and the failure path's shape live in [the agent
queue doc](agent-queue.md#human-verification-gates); the one-shot
migration report is `factory gatecheck`
[below](#the-verification-gate-census-gatecheck).

## Stall detection and WIP salvage (#760)

A wedged session — the provider transport hung, the harness stuck —
used to hold its slot until the timeout burned down and then exited
`124`, indistinguishable from a busy session. The drainer now watches
the session's JSONL log from inside the run
(`internal/queue/stall.go`): every poll (a fifth of the stall window,
clamped to 200 ms…15 s) it re-tails the log, and a kill fires when
the log has shown no meaningful activity for `stall_seconds`
(default 900). Activity is event-shaped, not byte-shaped: a step
boundary, model text, a background-wait ack or a **completed** tool
call resets the window; a tool call still pending or running does
not, and neither does chatter that does not parse — silence after a
partial log line still counts as silence. A stalled session is
killed and reports exit `125` (`SessionStalledRC`), a distinct
outcome.

The drain treats a stall as a retry, not a failure: the verdict line
`stalled: no session-log activity for 15m (provider transport
suspected)` — the same words the claim comment and the cost ledger
carry — closes the session, and the issue is requeued and refilled by
the same-or-next pass. Each issue has a budget of
`stall_max_attempts` (default 3) stalls; it is grace per limp-mode,
not a lifetime tally — the next exit of any other kind (timeout,
failure, success) clears the count. Over the cap, or when the
attempt could not be recorded (the watermark write is fail-closed:
an unwritable conflicts-state file hands the issue to `needs-human`
instead of retrying forever), the issue flips to `needs-human` with
the verdict and the session-log path in the comment.

The verdict is shape-aware (#1120): the watcher folds the last
reset-class event out of the transcript tail and a second clause
names where the silence began — a generation hung on a step-start
reads `(provider transport suspected; generation hung after
step-start)`, mid-reply after text, silence after a step-finish,
after a background-wait ack or after a named tool. No parseable
evidence and the generic line stands unchanged. A transport probe (a
five-second dial of the configured provider's public API host;
hostless providers — the unset default and the local `ollama`
gateway — are not probed) rides the same fire: when the dial is
refused the first clause stops saying "suspected" and reads
`provider unreachable at transport probe`.

A stalled native session gets one rescue before the requeue ladder
starts spending its budget (#1120): with the session id the
transcript carried and a probe that did not come back down, the
drainer resumes that session and feeds it a constant one-line nudge
— read the transcript so far and continue from where it went quiet,
redo the half-finished step; the argv carries the nudge and never
any issue content. A recovery that lands is a plain success — the
pass finishes, no stall attempt recorded; one that fails leaves a
`recovery turn attempted` clause on the verdict and the requeue
comment, and the budget spends as before. The transcript keeps the
provenance marker (`session-recovery: resuming session …`), so a log
reader sees the resume in place. Sandboxed sessions have no
in-container session store to resume — no rescue there, only the
shape-aware verdict. `QUEUE_STALL_RECOVER=off` restores the plain
kill-and-requeue ladder and `QUEUE_STALL_PROBE=off` skips the dial
(both default on; a misspelled value quietly leaves them on).

Salvage rides every non-success ending, stalls first: the killed
slot's uncommitted work is committed as `WIP snapshot <stamp>` on a
`queue/wip/issue-<N>-<stamp>` branch and pushed to origin before the
worktree is removed; when the commit or the push fails the 4 MiB
patch artifact of step 12 takes over (details and exact restore
commands there). Per-issue stall counts live beside the other
watermarks in the conflicts-state file (`stall:<issue>` keys).

The second half of #760 is persistence while the session is alive:
the prompt contract makes the session commit its dated topic branch
after every landed step — the first commit right after a green
review verdict, before any long-running background step — and push
it on a cadence after that, so a stall kill salvages minutes of
work, never hours. Cadence commits are append-only: never amend or
force-push a branch a previous cadence push already landed on the
shared repo.

## Checkpoint contract (#1031)

The WIP salvage above recovers what sits in the worktree at the
moment of the kill — but only at teardown: a session that writes for
50 minutes and dies un-pushed left nothing pushed for 50 minutes. The
checkpoint contract closes that window _at the source_. A checkpoint
is exactly a pushed commit on the dated topic branch plus a current
logbook — nothing else counts — and the drainer's contract requires
the session to land its first checkpoint within 10–15 minutes of the
claim, then never let the last push go past ~15 minutes. A timed-out
or killed session survives on exactly that last checkpoint: the next
session (or a human) picks up the pushed branch, not salvage alone.
The host never pushes — `salvageWipPush` from the salvage flow stays
the one push mechanism the drainer owns; the contract half here is
observation, not rescue.

Three surfaces render the observation — all read-only local git reads
in the slot worktree (`internal/queue/checkpoint.go`):

- **Claim comment tail** — the claim-comment refresh pass (the same
  `updateClaimProgress` walk that rewrites the Live estimate note)
  appends a checkpoint line while a session is live; it renders even
  before the log carries an estimate, so "not pushed yet" is the
  earliest signal and never waits for a todowrite milestone: healthy
  reads `checkpoint 4m ago · feat/checkpoint` (with `, N unpushed`
  appended when committed-but-unpushed work sits on the branch — a
  failing push shows up here as age growth plus an unpushed count);
  branched-but-never-pushed reads
  `checkpoint none — 20m, 3 unpushed (grace 15m)`; not-branched reads
  `checkpoint none — branch unknown, 20m since claim (grace 15m)`.
  Any of the three strictly past the grace budget gains the
  `— past grace, unhealthy` suffix (at the boundary the line stays clean);
  the edit is skipped when progress and checkpoint are unchanged and
  the edit cadence is not due.
- **Status rows** — `factory status` working rows carry the compact
  form, `checkpoint 4m · feat/checkpoint`, same grace and suffix:
  the working issue's freshest captured claim sidecar names the slot
  worktree to observe, its claim stamp clocks the age. A row with no
  live sidecar — or an unavailable slot read — renders exactly as
  before: the tail is simply absent, never a broken line.
- **Exit note** — every claim-state exit note (success and failure
  alike) adds one checkpoint line, when the slot reads back: an
  unavailable slot read leaves the line simply absent, like the
  status rows. `feat/checkpoint — origin tip 4m ago, 2 unpushed`
  when a pushed tip exists, `nothing pushed — 12m since claim (grace 15m)`
  when it does not, so a fresh session
  resuming from the claim comment knows where the work sits before
  touching anything.

The grace budget — how old a session's last checkpoint (or the
session itself, when it never pushed) may get before the host renders
it unhealthy — is `QUEUE_CHECKPOINT_GRACE` in minutes, default 15
(unset, invalid or under 1 = 15). It is env-only, deliberately not in
the `factory.toml` knob list: it shapes the session contract's
cadence, not the queue's behavior. The unhealthy mark is meant to be
seen _before_ the timeout kill — a status row flags a no-checkpoint
session at ~15 minutes, not at the one-hour kill — and the flag is
advisory: it never kills, relabels or reorders anything, the pushed
checkpoint and the logbook are the state, the text just describes
them.

## Phase budgets (#1032)

The checkpoint contract above guards the whole session; the
phase-budget contract guards the shape inside it. A session runs in
named phases — explore, implement, verify — and its logbook states
the current phase and its consumption on one heading line,
`phase: explore (7/15m)`, updated at every milestone and phase
change. Exploration gets about 15 minutes unless the issue's body
states another budget; implement and verify share the rest of the
session-wide budget. A spent budget has four visible exits, chosen
and recorded in the logbook, never a silent run to the timeout:
commit the checkpointed plan and proceed to the next phase (the
split check verdict is exactly that plan), run the split check and
split the issue, ask a human question and stop, or file a bounded
diagnosis through the filing bar.

Long verification and tool runs declare themselves in the logbook
before launch — the command, its log path, and the poll cadence —
and a declared long run is not exploration drift: it is never killed
or abandoned to enforce the budget (this issue's out-list: no
hard-killing healthy long tool runs). The green-verdict checkpoint
still precedes it, and its verdict lands as a checkpointed logbook
entry when it ends.

The host half stays observational, same read-only local-read shape
as the checkpoint probes: `slotPhase` reads the logbook's phase line
and the status rows append it to the compact checkpoint tail —
`· phase: implement (10/20m)`, or `· phase: none in logbook` before
the first phase line is written. Absence is reported, never guessed,
and never graded: _unhealthy_ remains the checkpoint contract's
word. With #760 the stall watcher stays a log-silence detector —
budgets are prompt-level discipline, never a kill path — and
with #983 the phase line is the structured progress state the
estimate notes can read instead of guessing the phase from git
alone.

## Unproductive park release (#1034)

Two unproductive passes park the issue on `needs-human`; #1033's
autopsy classifies every pass on the record from host evidence.
Issue #1034 closes the release lane for one class: when any pass
autopsied as `oversize` — the stamp the autopsy issues from its
one host signal, the saturated dirty-file list — a relabel back to
`agent-ready` walks the size gate instead of lifting the park. The
gate probes the sub-issue listing — the reconcile read, never the
body prose — and only children lift the parked tally ("parked
unproductive tally lifted — N sub-issues carry the split —
claiming fresh"). An empty listing, or one the API will not read,
holds the park fail-closed: the issue relabels to `needs-human` and
one hold comment (first line `Queue drainer: unproductive — parked
— oversize, split required — …`, stable for the dedup) names the
probe note, the evidence, and the way out — split first, then
relabel `agent-ready`, or `factory resume --issue N` as the
recorded override; a bare relabel parks the issue again. Records
whose passes autopsied as anything else keep the plain approval
semantics.

## The infra-death wording (#1089)

When a pass autopsied as `infrastructure` — a session error, or an
exit 3 with an empty pass log: the launcher died before a session
could run — the record's last pass is a substrate death, not an
unproductive session, and the strategy wording stops applying. The
{{AUTOPSY}} bullet renders a dedicated block: per-pass lines name
"a substrate failure as `infrastructure`" with the launcher evidence
(the session error, or the empty log with the launcher's `.diag.sh`
sidecar), no pass renders as "tried" anything, and the rung pin and
exhausted-ladder lines are replaced by a restore-the-substrate line;
non-infra passes on a mixed record keep their ordinary lines, and
the final-pass park line still applies. The park comment ends the
same way: no declared-try line, no pinned rung, no split proposal,
no legacy `--issue` re-arm — the tail names the substrate failure
with the launcher evidence, states that no strategy was tried and
none is pinned, and re-arms positionally (`factory resume N`). The
class keys the gate, not the breaker: gather records
`infrastructure` whether or not the breaker tripped, so the wording
follows the evidence the tally carries. Golden tests pin the exact
blocks and grep them for the banned ladder phrases; the legacy
`factory resume --issue N` re-arm stays untouched for real
unproductive records, and no mechanics change — the tally still
advances, the rung walk still pins; only the render gates on the
class.

## The contract backtest (#1035)

The checkpoint, phase-budget, autopsy and size-gate paragraphs above
spell a contract; the backtest measures whether it holds. It is a
test-only harness — `internal/queue/contract_backtest.go`
(`contractBacktest(input) → contractBacktestReport`, plus a
deterministic render), the same shape as #987's estimate replay: no
CLI wiring, invoked from its own test and from any future report
tool. It reads three corpora the drainer already writes and nothing
else — `costs.jsonl`, `unproductive-state.json` and the paired
session logs — and answers #1035's metric sentence:

- **unproductive passes / autopsy classes** — the state file's
  per-issue tally, every recorded pass's class counted per pass so
  the repeat shape is visible (provider-stall ×4 on #1035's two
  park episodes).
- **repeat failures** — cost records whose outcome shipped nothing
  (anything but `pr` / `done` / empty), grouped per issue and
  time-sorted: index 0 is the first failure, the rest are repeats,
  with mean and worst duration per group.
- **time to first checkpoint** — per paired session log: the log's
  first event timestamp to the first `tool_use` line whose input
  hint is a `git push` (the pushed-commit half of the #1031
  contract; the logbook half is not session-log data, so the metric
  names what it measures). Reaped or never-pushed logs stay visible
  as the paired-count denominator.
- **split-before-ready rate** — among issues where a recorded pass
  declared a split rung ("split smaller first milestone",
  "narrower scope/split"), the share with no shipped `pr` predating
  the declaration stamp. A tally pinned to a split rung without a
  recorded declaring pass is reported beside the rate — no stamp to
  evaluate, never folded in.
- **recovered WIP rate** — passes carrying salvage evidence (a filed
  artifact, a salvage file list, or a surviving session branch);
  branch-only salvage is refused on `missing-checkpoint`,
  `provider-stall` and `tool-unavailable` passes, whose WIP never left
  the slot.
- **human override declarations** — passes that declared the
  human-override rung and tallies pinned to it: the recorded surface
  of the override path spelled out above.

Determinism contract: every timestamp comes from an input (a cost
record's time, a log line's stamp, a pass stamp) — the same corpora
render the same report byte for byte, wall-clock and mtimes carry no
weight. Advisory contract: the harness writes nothing — no queue
state mutation, no gate, no relabel; the numbers are evidence for
the humans reviewing the contract, alongside the sweep (#1053) and
the park-release release lane, and larger gaps found by reading it
file back to the owning slice.

## The advisor measurement harness (#1243)

The advisor opt-in (#1239) trades tokens and wall time for a second
model's read on stuck work; #1242 stamps every applied consult's
provenance into the session. The measurement harness closes the loop
the same way the #1035 contract backtest does — test-only, no CLI
wiring — as `internal/queue/advisor_backtest.go` (`advisorMeasure`
measures, plus a deterministic render, a one-line stdout summary and
an atomic report writer), reading nothing the drainer does not
already record. It compares the same issues across the three launch
shapes the advisor makes possible:

- **worker** — the recorded worker session rows: every issue's shape
  without the advisor.
- **advisor** — the same rows plus the issue's consult rows (the cost
  delta) and the consult sidecar split: how many consults the issue
  recorded, how many applied, how many failed — the benefit column
  beside the cost column.
- **strong** — the same session path measured from the records the
  runs under a strong-model-only config wrote; where a recorded issue
  has no strong-model record on file, the row is projected from the
  worker path and labeled `projected`, never silently mixed with
  measured rows, and the arm is tagged `[mixed]` in the summary.

Per issue each arm reports the #1243 metrics straight off the
records: PR opened, CI green, retries, human interventions, wall
time and USD cost (priced only where a token count and a rate exist
on file; models priced under no rate are named, never rounded away).
Missing and malformed evidence is named in the note list and never
dropped: malformed cost lines, records without a kind, an issue or a
model, models answering to no configured arm, consult rows without a
sidecar and sidecars without a consult row (counted in both
directions), unreadable or malformed sidecars.

Output matches the backtest precedent: the full report written to a
file (temp beside the target, renamed in place) and one summary line
to `stdout` — arms in the canonical worker → advisor → strong order,
each `PR x/y, CI x/y, retries N, human N, wall, $S` segment with the
advisor arm's consult split, trailing the true note count. The same
corpora render the same report byte for byte; the harness writes
nothing but the report file — no queue state mutation, no gate, no
relabel.

### When the advisor is worth it

The advisor earns its keep where the advisor arm beats worker-only on
the same issues: more PRs opened and CI greens per consult applied,
at a wall-time and USD delta the phase budgets absorb. The sidecar
split is the honest cost column — consults that landed `failed` or
`parse-failed` burned wall time against the same phase and bought
nothing, so an advisor arm that spends most of its consults on
failures is costing the pass directly. The strong arm is the ceiling:
if strong-only does not beat the worker on the same issues, the
strong tier is not the answer an escalation should reach for either.

### When it is clutter

- the advisor arm's consults keep landing on issues the worker
  already passed — advice the loop did not need;
- the failed / parse-failed sidecar count dominates the applied count
  — the consult burns phase wall time more often than it changes an
  outcome;
- consult round-trips dominate the advisor arm's wall time on small
  issues whose phase budget never binds.

### How to disable

The advisor is opt-in (#1239), and the knobs are the table's rows
(see _The advisor provider_ and _Advisor consult budget_):

- leave `advisor` unset — the whole advisory machinery stays off, the
  consult slice is zero machinery, and the harness's advisor arm
  simply reports the worker rows with no consult rows to add;
- set `advisor_budget_count: 0` — every consult is denied, though
  still recorded;
- set `consult_max: 0` — the consult machinery is off per pass while
  the advisor stays configured for the other slices.

The harness itself measures whatever the corpora recorded; it never
turns the advisor on or off.

## Infra circuit breaker (#1086)

A claim is not always an agent failure. When the pre-container
launcher dies — `docker/session-run.sh` fails closed with exit 3
from its fence checks (image pull, disk, staged repo, missing
tools) before any agent container starts — the pass collects a
signature no live agent run ever produces. The breaker watches for
that signature at every pass tail (`internal/queue/breaker.go`)
and a single consecutive match opens it: threshold 1, because one
pre-container death is already a queue-wide outage signal and a
repeat only burns claimed issues into requeues. The signature, all
of it on hand at the tail:

- **exit 3** — the sandbox runner's fence exit;
- **no open PR** for the issue (a pre-container death never
  produced one);
- **a near-empty session log** — a missing log counts as empty,
  anything over 256 bytes is a session that actually ran (the
  launcher's exec-failure note is a few dozen bytes);
- **a seconds-long pass** — past 90 seconds means the session died
  later, not to the launcher.

Opening prints `queue: infra breaker OPEN — tripped by issue #N`
with the reason line
(`sandbox runner exited 3 before starting the session: log absent,
pass 2s` — `log <N>B` when a tiny log did land), records the open
state, and requeues the issue to `agent-ready` with one comment
(first line `Queue drainer: requeued — infra failure: …`). The
tripping pass never parks the issue on
`needs-human` (a launcher death is nobody's agent failure) and its
unproductive tally is untouched. A claimed sibling of the tripping
pass can still finish after the open lands: its unproductive tally
is frozen and it requeues like a plain failed pass — the breaker
hold never turns a sibling's ordinary failure into a `needs-human`
park on the misattributed warning. Failing to record the open state
is not fatal — the pass still requeues, the drain log carries a
WARNING, and the next matching pass re-trips.

The record lives at
`~/.local/share/factory/queue/<owner--repo>/breaker-state.json`
(`QUEUE_BREAKER_STATE_FILE` overrides that path; the knob unset
leaves that default in place) and carries exactly the fields the
open side needs: `state`, `reason` (the tripping pass's evidence —
the first tripping pass owns it; a second trip against an open
record stands as-is) and `since` (the RFC3339 moment the breaker
opened). `last_probe`/`next_probe` are the probe schedule the #1087
sibling maintains while the record is open: `last_probe` is
stamped each time a probe actually runs — every failed probe, and
the close when the real substrate answers — while `next_probe` is
the booked next window; a close with no substrate to probe stamps
nothing, and the preflight and the open side proper never write
either field. The read side is fail-open like every other state
file — an absent, unreadable, unparseable or stateless record
reads closed — so a broken disk can never wedge the queue shut;
the write side is tmp+rename so a reader never sees a torn file.
(The open match is exact: only a lowercase `open` state holds, so
a hand-written `Open` or `OPEN` reads closed until restated.)

While the record reads open, every claim holds repo-wide: the
drain (`queue: infra breaker OPEN — holding all claims (…)`) names
the recorded reason, the slot refill holds the same way
(`queue: slot refill held — infra breaker OPEN (…)`), and the
targeted pickup holds the same way (`queue: infra breaker OPEN —
targeted run held (…)`). Nothing refills and nothing is
labeled — the tally, the requeue comments and the `needs-human`
parking are all downstream of a claim and stop with it — while
sessions already running are not paused: the hold guards claims,
not the press's resident work. The review loop runs outside the
hold the same way (review passes keep running while new drain
claims pause): this core's guard covers the new-issue claims, and
the review side claims work that is already done. A held pass
still drains the empty queue line (`queue empty — nothing to
drain`) and exits clean.

## Infra breaker: substrate preflight and probe (#1087)

The breaker core (#1086) only opens — this sibling decides when the
queue can move again, with zero manual relabeling. Both halves ask
the substrate one question (`internal/queue/breaker.go`): can a
fence network start right now? The probe is a lean canary — one
`docker network create --internal factory-preflight-<ts>-<pid>`
answered by `network rm`, on a 30-second budget — because capacity
is spent and released dynamically: a census of today's fences
cannot see the headroom the next fence needs, while a canary
create both proves the daemon answers and draws from the same
pool the fences do. The fault-injection seam is the package var
`breakerSubstrateProbe`; the tests inject the #1067-style outage
through it, never via a real docker outage.

**Preflight at claim entry.** A sandbox-mode pass runs the canary
after the #646 sandbox report and before any claim, so an outage
holds the pass instead of claiming issues whose sessions would die
seconds into docker setup. A refusal fails closed for the pass —
nothing claimed, no label moved, no unproductive tally touched —
and the breaker opens on the classified reason: `fence-network
capacity exhausted` when docker names the address pools (the #1067
shape, recorded verbatim), `substrate cannot be verified`
otherwise. The pass prints `queue: substrate preflight failed —
holding this pass, nothing claimed: <reason>` and dies; the die is
the pass only, the open record is the durable memory, and the next
pass re-preflights.

**Half-open probe with backoff.** While the record reads open,
every hold pass advances the schedule instead of just holding: the
first probe is due 2m after the trip (the fresh trip with no
booked window waits the base), each later probe due twice the
previous gap — `next_probe` minus `last_probe` in the record —
capped at 1h. The chain walks 4m → 8m → 16m → 32m → 1h and
settles there; a corrupt or absent schedule falls back to the
base. The probe claims nothing. On a refusal the record stays
open, its probe fields are restamped, and the pass prints
`queue: infra breaker probe: substrate still down — holding; next
probe by <stamp>`. On the first healthy answer the record closes
— `queue: infra breaker probe: substrate answered — breaker
closed; the next pass drains (opened <since>)` — with the trip
evidence kept in `reason`, and the next pass claims through with
no human relabeling anything.

Host mode has no substrate to verify — the preflight rows only
run for sandbox values — and a probe in host mode closes the
record without asking anybody: `queue: infra breaker probe: no
sandbox substrate to probe — breaker closed; the next pass drains`
(stamping no probe evidence, because no probe ran). The schedule
lives in the record, not in env, so a restart mid-backoff keeps
its place; there is no new knob, and a manual close — restoring
`state: closed` or moving the file away — still works while the
record is open.

## Infra breaker: rendered hold and the coalesced outage alert (#1088)

The open record is not just a gate — every surface the drainer
prints renders the hold while it lasts. `factory status` carries
exactly one infra line ahead of its counts —
`queue: infra breaker OPEN — <reason>, open <age> ago, last probe
<age> ago, next probe in <gap>` — and so does `factory list`, under
the wave rule and above the sections, and the `factory logs` tail
header, which folds the compact form (`infra breaker OPEN —
<reason>`) in ahead of the session's live-progress segment (a
session with no progress yet still carries the hold alone). The
claim comment rides the same state in its `Live progress:` section:
a hold **flip** — open or closed — opens one comment edit even when
the session has no fresh progress to show (the sidecar's
`last_hold` remembers the segment last shown), a steady hold never
re-edits, and the close heals the section back out of the comment.
Every segment fails open independently: an absent or unparseable
field is simply omitted, a record that lost its `reason` reads
`recorded infra failure`, and a record that lost its `since`
renders the line with no age guess. A closed or disabled breaker
renders nothing on any surface.

One outage episode, one comment. The pass that trips the breaker
posts a single coalesced alert on the tripping issue's own thread
(`postInfraOutageAlert`, `internal/queue/run.go`), opening with a
constant first line —

> Queue drainer: infra outage — the substrate is failing before the
> agent session starts

— and the variable detail below the fold: `Episode opened by
issue #N — <reason>`, the hold's reach and the probe schedule, and
`Next probe: <stamp>` when the record books a window. Before
posting, the pass reads the issue thread back and re-posts nothing
while any comment opens with that first line — so a multi-pass
outage stays one comment per episode, a re-trip against a lost
record write dedups the same way, and a thread read that fails
opens the post rather than silently dropping the alert. A refused
post stays best-effort: one `WARNING could not post the outage
alert on issue #N` and the requeue still proceeds, the hold
carried by the status surface and the drain log. Nothing else
per-victim comments while the alert stands: the
`Queue drainer: requeued — …` note remains the first tripper's own
(its attempt counts differ per attempt, so it is never deduped),
and a co-victim — a sibling dying to the same outage inside the
tripping pass, caught with the record already open — requeues
under the existing hold in one `RelabelIssue` and one
`queue: infra breaker OPEN — issue #N requeued under the existing
hold` line, before any unproductive tally, so an outage episode
leaves the threads exactly the first tripper's two comments and
the one alert.

## Parallel sessions and worktrees

Sessions never run in the main checkout. Every claimed issue gets a
**slot**: a flock file (`queue-slot-<n>.lock`, created next to
the pass lock) and its own `git worktree add --detach` of the base
branch under `QUEUE_WORKTREE_DIR` (default
`~/.local/share/factory/queue/<owner--repo>/worktrees/`,
directory `slot-<n>/`). The session runs with that worktree as its working
directory, so the base branch and the checkout stay pristine while several
sessions are live. The worktree is removed (`--force`, then pruned)
the moment the session ends — success or failure, after any WIP
salvage the teardown decides on (step 12) — and every pass
recovers any stale slot worktree before claiming: a crashed
session cannot wedge a slot. Uncommitted work is never wiped — a
dirty slot is kept for a human, in the sweep as at claim time
(recovery mechanics in Known limits).

- Two lock levels, by design. The pass lock
  (`QUEUE_LOCK_FILE`) serializes the housekeeping + claim phase
  across passes and is released before the sessions start; the slot
  locks let one session per slot run concurrently. A manual `run`
  therefore drains alongside the timer's pass as long as a slot is
  free instead of skipping with "another drain is running".
- `QUEUE_MAX_PARALLEL` caps the slots: default 2, `1` restores
  the old one-at-a-time behavior, and anything invalid falls back to 2.
  Issues are claimed oldest-first up to the cap, all under the
  pass lock, before any session starts; the end-of-pass refills
  take the slot's drain lock once more instead.
- The respond signals (conflicts, CI failures, new human reviews)
  run on a dedicated responder worker, disjoint from the drain
  pool: a drain pass filling every `QUEUE_MAX_PARALLEL` slot cannot
  block a signal session, and a signal session cannot squeeze a
  drain session (issue #557). The responder takes its own lock
  (`queue-respond.lock`) and worktree (`slot-respond`); at most one
  signal session runs at a time, and when the respond slot is
  busy, the tick says which PR it held back, so the line names
  the PR:
  `queue: respond: the respond slot is busy — PR #N retries on the next pass`
- Review sessions and resume sessions go through the same slots: a
  review pass takes one slot, runs its session in a worktree of the
  PR head branch (falling back to a detached checkout of
  `origin/<head>`), and skips new issue pickup for that pass.
- Orphaned worktrees are visible from `clean`: a dry run lists them
  (`orphaned worktree <path> would be removed`), `clean --apply`
  prunes them as part of its sweep. Only directories named
  `slot-<n>` whose slot lock is free ever get pruned — anything else
  in the worktree directory is left alone.

## Session log artifacts

Every pass that claimed an issue and ran a session leaves its durable
transcript on the issue as a GitHub **issue artifact** (`gh issue
artifact`, public preview) — every outcome, not just the failing ones
(issue #1064): the drain's own endings (`pr`, `error`, `timeout`,
`stalled`, `needs-human`), a startup failure before the session ever
ran (`startup-error`), and a drain wedge between the session and the
outcome record (`scan-error`; say-only, no comment). The artifact name
carries the outcome: `session-log-<YYYYMMDD-HHMMSS>-<outcome>`, the
same stamp as the log file
`issue-<N>-<stamp>.log` under `LOG_DIR` (the per-repo `logs/`
directory), which stays in place. A session whose log is empty or
missing has no transcript to show, so the artifact is a **diagnostic
bundle** instead — `session-diag-<YYYYMMDD-HHMMSS>-<outcome>`, a
bounded markdown summary beside the log
(`issue-<N>-<stamp>.log.diag.md`) naming the issue, the outcome, the
stamp, the runner trio (provider/model/sandbox), the log's state
(empty/missing and why), the launcher error and the stall
classification — never an empty attachment, so the failed pass is
diagnosable from the issue alone, without SSH or local log
archaeology.

The upload happens when the outcome is decided (after the open-PR
scan and salvage, in teardown), uses `gh-app-token` like every other
API call, and is best-effort: if it fails, the drainer logs a
`WARNING` to stdout (the journal) and continues — no label moves, no
retry accounting changes, and the pass's already-decided outcome
never flips. Failure comments on every blocked ending (drain and
review passes alike) cite the artifact first —
`Session transcript attached as issue artifact '<name>'` plus, when
the create returned an artifact number, a
`gh issue artifact download` command — with the session's local log
path the secondary note.

The agent writes no progress sidecar at all: the live estimate is
derived host-side from the session log itself. With the tracker tool
(`todowrite`) exposed and the prompt asking for a plan-first session,
every plan milestone the agent records lands in the log as a
`tool_use` event whose `part.tool` is `todowrite` and whose
`state.input` carries the plan snapshot — normally
`{"todos": [{"content": …, "status": "pending" | "in_progress" |
"completed"}, …]}` (a bare `[{"content": …}, …]` array is tolerated
for older producers). The drainer folds those milestones into the
estimate at every read: the percent is the calibrated fold of the
newest milestone — completed todos at full weight, the in-progress
todo an age credit ramping from 0.5 to 1.0 as the step ages, the
step's phase a weight of its own — rendered not as a fixed
half-credit point but as a percent range with an ETA window and a
confidence word, the step itself still reading
`"<done>/<total> — <first in_progress>"` with values capped at 100
runes, and the stamp the milestone event's own timestamp. What the
rendered numbers mean is "Progress estimates" in
`docs/agent-queue.md`.

The estimate is advisory display data only — nothing in the drainer
checks a box, flips a label or gates a decision on it — and it is
fresh only while the log's mtime sits within 15 minutes (the same
quiet window the live watch attaches on): a finished or quiet
session reports no estimate at all. An emptied plan (`{"todos":[]}`)
clears the carried signal until the agent records the next milestone
(a bare empty `[]` input does not — a plan-less older producer is no
signal at all, never an erasure), and a log that never carried a
tracker event simply carries no estimate — callers degrade to their
checkbox/elapsed blend without noise.

Beside the log the claim itself (#656) captures one more
sidecar, `issue-<N>-<stamp>.claim.json`: at claim time the URL
`gh issue comment` prints carries the comment ID, and the drainer
stores it (`{"comment_id": "...", ...}`) so the respond pass can
edit that one comment in place with the live estimate — a
`Live progress: <seg>` section spliced into the claim body,
rate-guarded to a material change (a step change or ≥5 percent
points) and at most once every three minutes. Every failure is a
silent no-op: a session whose comment ID was never captured, or
whose stored ID no longer resolves, is indistinguishable from no
progress update — the updater never guesses a comment to edit. On
done or block the comment gets one final freeze line
(`finished — <URL>` / `blocked — <reason>`) and the `done` flag in
the sidecar retires the updater for that session.

Verified 2026-11-30: the GitHub App installation token (as minted by
`gh-app-token`) can create and list issue artifacts — a probe
artifact (`Artifact endpoint verification 20261130`, artifact 1) was
created and listed on mlhamel/factory#72. No PAT workaround is
needed.

`list`/`view` on the issue work the same way:
`gh-app-token gh issue artifact list <N> --repo mlhamel/factory`.

The log file's format is one JSON object per line, written by the
session producer (pinned from real producer output 2026-12-08):

```json
{"type": "step_start", "timestamp": 1765224900000,
 "sessionID": "ses_2ca5cb…", "part": {"id": "part_1",
 "type": "step_start"}}
{"type": "text", "timestamp": 1765224901000, "sessionID": "ses_…",
 "part": {"type": "text", "text": "Reading the issue…"}}
{"type": "tool_use", "timestamp": 1765224902000, "sessionID": "ses_…",
 "part": {"type": "tool_use", "tool": "bash", "id": "part_2",
  "state": {"status": "completed",
            "input": {"command": "make test", "description": "…"},
            "output": "ok 12 - …", "title": "Bash"}}}
{"type": "tool_use", "timestamp": 1765224903000, "sessionID": "ses_…",
 "part": {"type": "tool_use", "tool": "todowrite", "id": "part_3",
   "state": {"status": "completed",
             "input": {"todos": [{"content": "plan the fix",
                                  "status": "completed"},
                                 {"content": "ship it",
                                  "status": "in_progress"}]}}}}
{"type": "step_finish", "timestamp": 1765224990000, "sessionID": "ses_…",
 "part": {"type": "step_finish", "reason": "tool-calls",
          "cost": 0.042,
          "tokens": {"input": 12000, "output": 800, "reasoning": 200,
                     "cache": {…}}}}
{"type": "background_wait", "timestamp": 1765225000000,
 "sessionID": "ses_…",
 "jobs": [{"id": "job-1", "kind": "factory", "title": "run 41"}]}
```

`type` selects the event; `timestamp` is a millisecond epoch;
`part.id` stays informational — `sessionID` is load-bearing for the
stall watcher (#1120), which folds it out of the event stream and
lets an in-session recovery resume exactly the session it names.
`part` is
`text`-shaped for text, `tool`-shaped for tool_use (its
`state.input` carries the invocation, `state.output` the result,
`state.status` `completed` or `error`), and totals-shaped for
step_finish; `background_wait` instead carries a top-level `jobs`
array. Tool echoes the session replays back — lines like
`{"body": …}` with no top-level `type` — are interleaved and stay
opaque. A `todowrite` tool_use is the one the live-estimate parser
reads: its `state.input` carries the plan snapshot (the estimate
section above gives the shape and the percent arithmetic).
`factory logs` renders the known events
(`HH:MM:SS LEVEL message (key=value …)`); `--raw` shows these lines
verbatim. The level is derived at render time: a tool_use whose
`state.status` is `error` is ERROR, everything else INFO. A
multi-line message keeps its format: line breaks render as real
line breaks and interior indentation is kept as-is, with the
`HH:MM:SS LEVEL` head stamped on the message's first physical line
only — a later line of the message renders verbatim, no re-stamp
and no extra indent. `key=value` extras stay single-line: they
annotate the event's head line, so a multi-line `command` or job
title collapses its line breaks to spaces, `err` carries the
output's first line, and every extra value is capped at 100 runes;
a multi-line raw value stays available through `--raw`. `factory
show <N>` pipes its report tail through this same renderer: the
newest session log's last 15 events (40 under `--verbose`), one
entry per event — tool calls summarized to name and target, long
event blocks trimmed to their first three lines plus a
`… (+n more lines)` marker. A line the renderer cannot parse never
lands in the report raw: JSON-shaped lines shorten to a
`(unrendered JSON, n bytes)` placeholder, plain-text lines (a
drainer failure reason) keep a trimmed one-line head, and
`show <N> --raw` swaps the rendered tail for the original log
lines.

A failed or PR-less session that leaves uncommitted work in its slot
gets a second artifact: name `wip-snapshot-<YYYYMMDD-HHMMSS>` (same
stamp as the log file), body = a two-line header (what was salvaged,
the stamp, the restore command) followed by the full
`git diff --cached --binary --full-index` of a `git add -A` over the
slot — so tracked and untracked changes both survive the worktree
removal (`git apply --binary` ignores the prepended header text).
The snapshot also lives on disk as
`issue-<N>-<stamp>.log.wip.md` beside the session log. The
blocked-issue comment names the artifact and the exact restore
command; if the artifact number cannot be parsed from the upload
output, the comment falls back to
`gh-app-token gh issue artifact download <N> -O .` which dumps every
artifact of the issue.

## Master lint sensor

Each pass keeps a master-lint verdict on file. The probe runs
`make lint` in a detached scratch worktree of `origin/<default branch>`
(`lint-head` under the repo's `worktrees/`, removed when
the probe ends — the owner's checkout is never touched) and records
`{head, verdict, first failure, checked_at}` into `lint-state.json`.
A sha bump or a verdict older than 24 h probes; an unchanged master
within 24 h reads the recorded verdict instead. A fresh red verdict
pauses new drain claims (review passes keep running) until the next
green; everything else fails open — a probe that cannot run records
`unknown` and a verdict older than 24 h only warns. Setting
`FACTORY_LINT_SENSOR=off` skips the probe and the freeze entirely,
and `factory status` renders the current verdict with its age. Since
issue #780 the probe's `make lint` also carries the prek hooks stage:
the sensors' scratch worktree is clean, so on the host the battery
runs for real and adds its hook-ensemble runtime to the probe;
wherever prek is unavailable the stage skips with exit 0 and the
verdict is unaffected.

## Review loop

Draining stops at "PR open, awaiting review" — the review loop is how
the queue picks the review back up. Before claiming a new issue, every
pass looks at the open queue PRs (open PRs authored by the bot) for
**new human review input**:

- review bodies and individual review thread comments
  (`gh api repos/…/pulls/<N>/reviews` and `/pulls/<N>/comments`),
- conversation comments on the PR
  (`gh api repos/…/issues/<N>/comments`, paginated).

Anything authored by the bot itself — any rendering of
`QUEUE_BOT_USER` (default `mlhamel-factory-agent[bot]`): `app/…`,
bare, or `[bot]`-suffixed — is the agent's own chatter and
never triggers a run. A generic `factory setup` install records
`QUEUE_BOT_USER=<slug>[bot]` in the App conf; the drainer falls back
to it between the env var and the default. A per-PR watermark — the timestamp of the newest
processed comment, stored in
`~/.local/share/factory/queue/<owner--repo>/review-state.json`
(`QUEUE_REVIEW_STATE_FILE`) — makes each comment a session
exactly once: the watermark advances the moment the session starts, so
an input is processed even if the session later crashes (its failure
goes to the closing issue) and never processed twice, while a launch
that fails before the session starts — unreadable head branch, failed
checkout — leaves the watermark alone and retries on the next pass. A
manual run (`review <PR>`) ignores the watermark, reprocesses every
human input, and advances it when the session starts too.

The session is an `opencode run` like any other, with the checkout on
the PR head branch (never the base branch). Its prompt quotes every new
comment with its id, author, file and line, and carries the contract:
address the request, push to the same branch, reply to every review
thread (`gh api repos/…/pulls/<N>/comments/<id>/replies`), post ONE
summary comment on the PR, and never merge. Resolving threads is left
to the human — the session replies inside each thread and lists the
still-open ones in its summary instead of resolving them. A request
that is unclear or out of scope gets a reply asking for clarification
plus a `needs-human` relabel of the closing issue — never a guess,
never silent scope creep. The session's log lands next to the drain
logs as `issue-<N>-<stamp>-review.log` and, once the review pass's
outcome is decided, its transcript is attached to the PR's closing
issue under the same #1064 contract the drain passes use:
`session-log-<stamp>-<outcome>` — or the
`session-diag-<stamp>-<outcome>` bundle when the log
is empty or the launch never got that far (`startup-error`); a
failed review pass's `needs-human` comment cites the artifact. A
review task whose PR closes no issue has nothing to attach to — the
pass's say stream is its record.

To run the review pass by hand:

```bash
factory review 99
```

A manual run with no pending human input is a clean "nothing to do".
The drainer itself never replies to comments and never merges —
replying is the review session's job.

## Closure audits

An audit comment may close an issue only when the artifact it claims —
a landed section, a merged PR, a commit — is verifiable in the tree at
the audit's time: read the claimed file at the master tip the audit
could see (or the sha the claim names) and cross-link the delivery
that actually landed. A claim that does not match the tree keeps the
issue open for a human or triage to decide, never closes it on faith.
Corrections are appended as new comments — audit comments are never
rewritten or deleted, so the history stays truthful about the moment
claim and tree disagreed. Origin: mlhamel/factory#336 was closed on
2026-12-07 by an audit whose claimed `opencode/skills/planning/SKILL.md`
fallback was absent from the tree at `bedfc88`; the fallback landed
through PR #365, cross-linked on both issues, with the rule recorded
on #366.

## Signal responder

The drain timer fires on its configured cadence — every minute by
default — so a fresh review comment can sit unanswered for up to a
full interval. The signal responder is an
opt-in systemd service that reacts in roughly a minute: a
`factory respond` loop that checks the open queue PRs for three
signals and launches the matching session the moment one lands:

- **reviews** — new human review input; the same review session the
  drain pass launches (watermark, human filter, prompt);
- **conflicts** — the PR's merge state reads DIRTY/BEHIND (UNKNOWN is
  observed, not launched — see below): merge master into the PR head,
  resolve, push, one PR comment (`queue: conflict: …`);
- **ci** — failing check runs on the head SHA: read the failing
  checks and launch a fix session. The launch itself stays PR-silent
  (see the launch policy below); the PR only hears about CI when the
  attempt budget is spent.

The responder is not a second review loop — a tick and a drain pass
are two triggers of the exact same check, reusing the review machinery
above: same watermark, same human filter, same prompt and session
launch. Whoever sees the input first claims it (the watermark
advance); the other finds nothing to do. Concretely:

- a tick holds the per-repo drain lock only long enough to claim the
  signal (sync and watermark/state-file advance included), then
  releases it and runs the session lock-free — a session in flight
  never blocks the 1-minute drain passes;
- while a drain pass or a session holds the lock, the tick is a no-op
  and the signals it saw are picked up on the next tick or the next
  pass — there are never two concurrent sessions for one signal;
- the same checkout rules apply: no origin remote or a failed fetch
  makes the tick a quiet no-op; a checkout parked off the base branch
  or a dirty tree only warns and the tick proceeds;
- `QUEUE_SIGNALS` (csv) selects the signals each instance
  reacts to in tick order (unset/empty: `conflicts,ci,reviews`; add
  `flip` to opt in); an unknown token is a hard error at startup.

Review and signal launches dedupe through state files under
`~/.local/share/factory/queue/<repo>/`: `review-state.json`
(keyed by PR number) for review input, `conflicts-state.json` and
`ci-state.json` (keyed `<pr>#:<headSha>`). One head SHA gets one
CI-fix launch and a bounded number of conflict launches: the
conflicts watermark counts the attempts the head sha has spent
(`<sha>@<k>`) — a session that exits clean but leaves the branch
still conflicted is relaunched on a later pass until
`QUEUE_CONFLICT_MAX_ATTEMPTS` (default 3) is spent, then the closing
issue flips to needs-human and the sha never launches again; a new
head sha re-arms fresh. The count only advances for PRs that close an
issue — the settle records the attempts through the closing issue's
task — so a conflicted PR without a closing issue keeps the older
one-shot behavior (one session per head sha, no relaunch, no
needs-human flip). Residual: a drainer crash between the claim and
the settle leaves the raw `<sha>` watermark, which never relaunches —
the next push on the branch re-arms it.

The CI signal runs the same bounded cycle with its own cap
(`QUEUE_CI_MAX_ATTEMPTS`, default 2): a session that settles but
leaves the checks red is relaunched (attempt k+1 of the cap) until
the budget is spent, then the watermark pins `<sha>@<cap>!` — that
sha never launches again — one needs-a-human comment lands on the PR
and the closing issue flips to needs-human. A session that dies
before pushing or commenting burns nothing: the count only moves on a
settle, so the claim stays relaunchable while attempts remain — the
next pass says so with `CI-fix session is gone without settling —
launching the retry (attempt 2 of 2)` and goes again.

An UNKNOWN merge-state read — GitHub returning no verdict — is
observed, not believed (#478): a pass over an unseen head records a
sighting marker (`unknown:<n>`) at the head's `<pr>#:<sha>` key and
announces how many passes have seen it; the third pass on the same
head sha treats the PR as a conflict candidate through the ordinary
claim path — the marker is replaced by the in-flight watermark, and
the launches stay bounded by `QUEUE_CONFLICT_MAX_ATTEMPTS`. A real
watermark on the key keeps full authority while the reads stay
UNKNOWN: in-flight, relaunchable and exhausted heads are skipped with
their value untouched, and no marker is ever written over one. A
confirmed DIRTY/BEHIND read ends the observation at once and launches
immediately, whatever the marker says. Sighting markers are
observations, not sessions, so the status output never shows them as
in-flight claims.

The two launch kinds that announce themselves — a standing policy,
confirmed in #326 and extended to review launches by #406: a
conflicts launch comments `queue: conflict: drainer is on it` on the
PR and a review launch comments `queue: review: drainer is on it`,
both swapping the closing issue `agent-done` → `agent-working`
(restored at settle, failure path included) and dropping a stale
`needs-human` next to `agent-done` in the same edit — a closing issue
parked needs-human rejoins the queue on the next head without a
manual relabel (#478) — which also makes
`rebaseOpenPrs` skip the branch while the session runs, and a stale
working label makes a dead review session re-epable. CI fixes stay
silent: their prompts forbid force-pushes and relabels.

The responder runs on the PC, like the drainer. Install it where the
drainer is installed:

```bash
factory respond install    # installs the responder unit (runs the installing binary, #255)
factory respond restart    # restarts an active responder, only when the queue is idle (#511)
factory respond status     # exits 0 always: not-installed / running / not running
factory respond uninstall  # removes the responder service only — the drainer stays
```

The four responder actions are `respond` subcommands (#608): the old
flat `respond-install` and friends print the top-level usage and exit
2 — spell them `factory respond install` instead.

The unit is `opencode-queue-respond@<repo>.service`
(`Type=simple`, `Restart=always`, `RestartSec=30`), sharing the
drainer's EnvironmentFile. It is deliberately not installed or enabled
by `factory install`, and `make sync` only refreshes the units of
instances that are already installed — the responder stays opt-in. The
responder logs to the journal like the drainer, and its sessions log
exactly as from a drain pass (`issue-<N>-<stamp>-review.log`,
attached to the closing issue):

```bash
journalctl --user -u 'opencode-queue-respond@*.service' -f
```

Two manual controls: `respond` (or `respond --once`) runs one listen
pass and exits (a quiet pass is a clean exit — handy in tests and by
hand), `--watch` runs the loop, and the pass cadence is
`QUEUE_WATCH_SECONDS` (default 60; values under 10 fall back to
60; the retired `QUEUE_REVIEW_WATCH_SECONDS` name still reads).

An active responder never keeps running an old binary after a fresh
install (#511): `respond install` restarts an already-active unit
right after enabling the new one, and `make install` runs
`factory respond restart` then re-renders every seeded per-repo
instance's drain/rollup/respond units — by hand the restart verb
still restarts, and the re-renders are `factory install` runs in
each seeded checkout. The
restart is guarded: the drain and slot locks are probed without
blocking and held across the `systemctl restart`, so the loop can
neither claim a tick nor start a session mid-restart. A queue with a
response session in flight is skipped with a note instead, and the
watch loop itself finishes the job: at each tick boundary it compares
a stamp of its own executable, and a replaced binary ends the loop
with exit 0 — systemd's `Restart=always` then brings the new binary
up (a manual, out-of-systemd loop only prints a one-time restart
note). Without `systemctl`, or with no active responder instance, the
verb just notes it and exits 0.

### Diagnosing a PR with no repair session (#1017)

A queue PR that needs the responder — red checks on the head, a
conflict with master, a fresh review — but shows no repair session is
never a silent skip: every gate a pass refuses to launch through
prints a named refusal line in the respond log (one line per gate,
per signal phase), and the same state is what `factory status`
renders. Nothing has to be inferred from the source. Work from the
outside in:

1. **Grep the PR in the respond log** (`journalctl --user -u 'opencode-queue-respond@*.service'`): `grep 'PR #99'`. Every tick
   that refused the PR names the gate it refused through; a tick with
   nothing to do prints `queue: respond: no actionable signal this tick`,
   and launch lines are just as explicit
   (`launching a conflict session`, `launching a CI-fix session`,
   `relaunching (attempt 2 of 2)`).
2. **Read the refusal line, verbatim:**
   - `could not read the merge state — retrying on the next pass (…)`
     and `could not list the check runs — retrying on the next pass (…)`
     — a GitHub read failed; the pass retries next round, so the
     line repeating every pass means the read never recovers.
   - `has no CI-fixable check conclusions — <runs> — needs a human` —
     checks are red but none carries a recognized failing conclusion;
     queued or neutral runs are not failures.
   - `merge state <STATE> is not actionable for the responder — skipping`
     — the conflicts phase saw a state it can neither
     rebase nor observe. A `CLEAN` PR is skipped silently instead:
     there is nothing to fix, and an `UNKNOWN` state goes through the
     three-pass observation above.
   - `the respond slot is busy — PR #99 retries on the next pass` —
     another signal session is launching; purely transient.
   - `queue: checkout not ready — skipping this respond pass`,
     `tick failed (…) — retrying in <n> seconds`,
     `could not list open queue PRs — skipping the <signal> phase` — pass-level
     gates, not PR decisions; the next pass retries them all.
3. **Check the budget gates.**
   `conflict (or CI-fix) attempts are exhausted for this head — needs a human`
   and `has an unreadable CI watermark "…" — needs a human` are true refusals
   that need a decision: a fresh push re-arms every sha-derived gate, or the
   state file below needs a human hand. Both also render in
   `factory status` as `needs-human`.
4. **Cross-check with `factory status`.** The conflicts and CI-fix
   sections render one line per live claim:

       queue: conflicts — PR #97 · running (no watermark claim) — session "mlhamel--factory #97: rebase conflict pass"
       queue: CI-fix — PR #99 head fa11afe · running (attempt 1/2) — session "mlhamel--factory #99: CI-fix pass"
       queue: CI-fix — PR #12 head abc1234 · in-flight (attempt 1 of 2 claimed — session not running)
       queue: CI-fix — PR #13 head beef456 · clean (2 attempts recorded — relaunchable below the 2-attempt cap)
       queue: CI-fix — PR #14 head daad111 · needs-human (2/2 CI-fix attempts exhausted — a human needs to look at the checks)

   `running` finds its session by PR number and head sha; a session
   that matches no claim renders standalone
   (`running (no watermark claim)`). An `in-flight` claim (launch
   recorded, no session running) is usually one settle away; the
   `needs-human` dialect points at the exhaustion comment the settle
   posted on the PR.

5. **If nothing anywhere names the PR**, the head SHA may still be
   under a watermark from a previous push: the ledgers are
   `~/.local/share/factory/queue/<repo>/ci-state.json` and
   `conflicts-state.json`, keyed `<pr>#:<headSha>` — a bare sha is an
   unfinished claim, `@<k>` counts settled attempts, `@<k>!` is the
   exhaustion pin; the next push re-arms fresh. And remember the
   quiet-thread trap that led here: **a PR with no factory comment
   does not mean nothing launched** — conflicts and review launches
   comment (`queue: …: drainer is on it`), CI-fix launches never do
   until the budget is exhausted; the respond log and
   `factory status` are the source of truth.

## Operate

```bash
factory status  # timer state, next pass, workers, queue counts + per-PR review lines
journalctl --user -u 'opencode-queue@*.service' -f   # the drainer's own lines
journalctl --user -u 'opencode-queue@*.service' -n 50 --no-pager
tail -f ~/.local/share/factory/queue/mlhamel--factory/drain.log  # every pass's say-lines (deep history: journalctl above)
ls ~/.local/share/factory/queue/mlhamel--factory/logs/   # one log file per drained issue
gh issue list --label agent-working     # in progress
gh issue list --label agent-done        # PR open — awaiting review/merge
gh issue list --label needs-human       # blocked — see the issue comments
```

`make sync` covers the drainer like the web UI: it refreshes each
installed instance's service + timer units from the repo templates
(the checkout the instance manages comes from its env file's
`QUEUE_REPO_DIR` knob), restarts every timer unconditionally, and
skips the whole section when no drainer instance is installed
(`SKIP_QUEUE=1`) — it
also refreshes the signal responder's installed units the same way,
never installing them (the responder is opt-in). `./status.sh` has
a `queue` row.

The `queue drainer:` lines of `status` (timer + last run result, the
label counts, installed/running) are unchanged. Everything the
enrichment adds is read-only — it never advances the review watermark,
never creates, writes or holds any lock (each slot lock is opened
read-only and only given a brief non-blocking `flock` probe that is
released immediately), and always exits 0 — and each piece degrades
quietly when its input is missing. One `queue:` line joins what the
timer and the review state reveal:

```text
queue: next pass at 10:25 (in 2 min); a pass is running now (3 sessions, started 10:31)
```

- Next pass parses `OnCalendar` from the installed
  `opencode-queue@<owner--repo>.timer` and counts down to the
  next elapse. An inactive timer prints `no next pass (timer
inactive)`; a missing timer or an unparseable calendar prints
  nothing for this line.
- A stuck dispatcher qualifies the same segment: the active timer's
  oneshot unit is probed (`ActiveState`, `SubState`, `ExecMainPID`,
  `ExecMainStartTimestampUSec` via one `systemctl --user show`), and
  while it sits `activating` past a 30 s grace budget — legacy passes
  run in-process, spawned dispatchers live ~1–2 s (#636), so longer is
  a hang — while it is up systemd silently discards every timer tick,
  so the segment reads
  `dispatcher busy since 09:57 (26 min, factory run) — timer ticks skipped until it exits (next pass at 10:25 may be skipped)`
  instead, naming the busy process from `/proc/<pid>/cmdline`
  (`factory run` legacy pass, `factory spawn` stuck dispatcher; the clause
  drops when the argv is unreadable). A young spawn (under grace), a
  non-`activating` unit or any probe failure keeps today's rendering —
  the qualification is report-only and fail-open.
- Pass activity comes from the `queue-slot-<n>.lock` files
  (non-blocking `flock` probes) and the newest session log: a live
  pass shows its session count and oldest start time, an idle drainer
  with a log shows `last pass started HH:MM` (clocks are host-local,
  `YYYY-MM-DD HH:MM` once a pass crosses midnight).
- Worker slots join the same pass-activity probe:
  `queue: workers 1/2 busy (slot-0: #502, slot-1: free); max_parallel 2 — default`
  — busy slots name the session stamped on them (a review pass
  stamps `#12 (<signal kind>)`; a lock held without a stamp shows
  plain `busy`), free slots show `free`, and a stale slot file
  without a lock holder counts as neither. The total is the
  effective `max_parallel` with its source trailing:
  `QUEUE_MAX_PARALLEL`, `factory.toml` or `default`.
- The respond worker reports on its own line, from its own lock
  (the probe never touches the drain-slot locks):
  `queue: respond worker: free — slot-respond` when idle,
  `queue: respond worker: busy (review #9 (conflicts)) — slot-respond`
  — the stamp is the session identity the responder writes under
  its flock — and again a stale stamp without a live flock counts
  free.
- One line per open queue PR, sorted by number: `N new human
comment(s), handled at the next pass` when comments arrived since
  `review-state.json`'s watermark, `caught up (last review session
HH:MM)` when the newest review session already covered them, plain
  `caught up`, or `review in progress` when a review session is
  alive right now. If `gh` fails for one PR (no token, no
  credential), its line is `queue: PR #7 — ?` and the report still
  exits 0.

## Observing the drainer

The report commands read the labels and the session-log directory, so
you can see where every issue stands without leaving the terminal:

```bash
factory list            # one row per issue: working, done, broken
factory logs            # tail -F the drain log live, rendered
factory logs --session  # instead: newest agent session log, rendered
factory logs 12         # tail -f the newest log of one issue
factory logs 12 --raw   # the same stream, original JSON lines
factory show 12         # one issue: labels, PR, log tail, timestamps
factory show 12 --tree  # one issue's sub-issue tree: state, blockers
factory show 12 --raw   # the report, the log tail as original lines
```

`list` groups the issue board into the drainer states —
`agent-working` (🔄, running since the newest session log was started),
`agent-ready` (🟢),
`agent-blocked` (🟠, its own color since #1109 — a parked hold is still
a queued row; its `since` is when the issue was parked on
`agent-blocked`),
`agent-done` (✅, done since the PR that links the issue was created)
and `needs-human` (❌, broken since the label was applied, falling back
to the newest log's mtime). A ready or blocked row whose body cites
`Blocked by #N` appends the computed hold — open blockers comma-joined
(`· blocked by open #44, #45`), or the fail-closed per-blocker form
when a state cannot be resolved (`· blocked by #44 (state unknown)`).

Five actor states split the wait on the board, each lens saying what
the wait is and who acts next (#1109):

| State                                    | CLI name / rendered line                                         | Who acts next                                            |
| ---------------------------------------- | ---------------------------------------------------------------- | -------------------------------------------------------- |
| Claimable agent work                     | `ready` section, 🟢                                              | the drainer — the next claim takes it                    |
| Dependency-blocked agent work            | `agent-blocked` section, 🟠, `· blocked by open #N`              | the drainer — parked, resumes once the blocker lands     |
| A tracker waiting on open agent children | `tracker` section, 🧩, `· waiting on open children (k/N closed)` | the agent — on the children, never the parent            |
| A human gate waiting on its owner        | `gate` section, 🔒, `gate · waiting on owner`                    | the human — the owner's verification, then close or fail |
| An infra pause                           | the breaker line in the list/status headers                      | the operator — wait out the outage, or requeue targeted  |

The gate row is the one board row that renders no machinery at all —
no dates, no armed hint, never a `since` — because the owner's wait
needs none; its `human-verification` label stays out of the
agent-state label bracket a tree node carries. The same five states
re-render as segments: `show <N> --tree` puts a
`gate · waiting on owner` segment on an open gate node and a
`waiting on children` one on an open tracker parent, and `factory
status` counts them so a quiet board still reads as a board —

```text
queue: 4 ready, 1 working, 2 blocked, 1 gated, 1 tracked
```

(non-zero-only counts drop off the line; `blocked` measures the
`agent-blocked` rows). `show <N>` prints what the drainer knows
about one issue: the current labels, the linked PR with its state, the
newest log's tail rendered as its last 15 events, and those same
timestamps.
Timestamps render as UTC `YYYY-MM-DD HH:MM`; anything the drainer
cannot determine prints `unknown`.

`show <N> --tree` renders the issue's parent/child (sub-issue) graph
as a plain-text tree instead: one line per node with the issue number,
the title truncated at 48 runes, the state, the queue labels, the
body's `blocked by` references and the closed-children progress, plus
a `done` marker when the node's whole subtree — the node and every
descendant — is closed. Siblings sort dependency-first: every
`blocked by` dependency renders before the issue it blocks, sub-issue
order breaks ties, and the full subtree fetches in waves of batched
graphql queries. When the output is piped (or `NO_COLOR` is set) the
lines are identical to the colored ones.

For a working issue the progress segment on `list` and `status`
rows prefers a live estimate, rendered in its calibrated form as
`~55–75% · ETA 8–18 min · confidence medium · 75% (3/4 criteria)` —
the estimator core's percent range, ETA window and confidence word
followed by the verified checkbox percent — or the triplet alone when
no usable checkbox data exists. The estimate is only live while the
session log it pairs with was written in the last 15 minutes, so
estimates from finished or quiet sessions never render; without a
live estimate the ladder falls back exactly as before (verified
checkbox percent, else "session for X min"), PR lines never carry
one, and `factory logs` gains the same triplet in its tailing
header —
`· ~55–75% · ETA 8–18 min · confidence medium · <step> · updated 5m ago`
(the drain-log header stays plain; what the triplet means is
"Progress estimates" in `docs/agent-queue.md`).

The log display paths share one colorizer. `logs` streams and `show`
reprints its last 15 events through the same rules — `show --raw`
keeps the original lines instead (§ above). Rendering happens
first: the JSON lines the drainer's session producer writes for known
events (`step_start`, `text`, `tool_use`, `step_finish`,
`background_wait`, schema below) read as
`HH:MM:SS LEVEL message (key=value …)` — the tool's `command` or
`path` as the hint, the step-finish `reason`/`tokens`/`cost` totals,
one `job=kind:title` line per background job. Anything that is not a
known event — plain text, truncated JSON, tool echoes without a
`type` — passes through unchanged, so a torn, mid-stream trailing line
appears raw and is only rendered once `tail` delivers its remainder.
The default is rendered; `--raw` shows the original JSON lines.
Coloring then applies to both shapes: pass lines (`PASS`, `passed`,
`✓`, a word-boundary `ok`) go green, warnings amber, errors (`ERROR`
level, `error`, `FAIL`, `failed`, `✗`) red, diff lines tinted
(`+` green, `-` red, `@@` dim), and a leading timestamp dims while the
rest of its line keeps its own color — so a `130 passed, 0 failed`
summary stays green while `10 failed` goes red, and a rendered
`ERROR` line keeps its red even when the message text mentions
"passed". Coloring happens only at display time: the log file on
disk and the Issue Artifact upload stay plain. Rendering is a
reading aid, not color: it stays on for a
pipe (without ANSI there), while coloring switches off with the rest
of the color output — a pipe, a non-terminal, or `NO_COLOR` set — and
`logs` keeps flushing per line, so the stream stays live while you
follow it.

The drainer's commands are one-shot; to keep a
report on screen, `status`, `list`
and `show` take `--watch`: after the first render the screen clears
and the report redraws on an interval until Ctrl-C, which exits 0
quietly. `--watch-interval SECONDS` sets the period (default 10,
floored at 2 to stay gentle on the GitHub API). The
clear-between-renders only happens when stdout is a terminal; piped,
`--watch` prints the report once, byte-identical to the plain
command's output.

`show <N> --watch` on an issue whose session is running switches to
a live job view instead of the report loop. Each tick — one second
by default, or the explicit `--watch-interval` — redraws a frame for
the live session: its current activity as a single line from the
newest log event, the step phase the log implies (planning for
read/grep-type work, implementing on edit/write, testing when
test/build commands run, PR when a `gh pr` command appears — `can't
tell` when nothing in the recent log is decisive), a blended
progress bar fusing three weighted raw signals — the log-derived
tracker percent (weight 3), the issue's verified acceptance boxes
(weight 2) and the elapsed run against the historical median
duration (weight 1), absent signals dropping out with their weight —
plus a dedicated `calibrated:` line carrying the estimator core's
own percent range, ETA window and confidence word, an axis apart
from the display bar. The blend is recomputed per tick from the
current signals, so it may retreat when a raw signal does — an
explicit separation, not a ratchet — and caps at 99% until something
known (a complete-boxes snapshot) says 100. The raw
signals line up beside the bar honestly: whatever is missing
renders as `—` with a reason (`est — (no estimate)`, `boxes — (not
read)`, `median — (no history)`) rather than being guessed, and the
running count of parsed log events rides along unblended (`events
N` — it has no honest denominator, so it moves no bar). The `eta:`
line reads the same cost-record history the blend's median does —
`~34m left at the 1h2m median`, flipping to `past the 1h2m median`
once elapsed exceeds it, `— (no passing-run history)` when no
comparable run exists — while token tallies (— until the first
counted step), model and slot round out the frame. Every tick
re-reads the cost file; when the session's end record appears the
view prints a final end frame — the outcome gloss (`landed a PR`,
`ended (no outcome recorded)`) with the recorded reason (a timed
out or failed session and a needs-human outcome say why — which log
to read, why no PR was found), the linked PR URL when there is
one, duration, token and model tallies — and exits cleanly. The
gh-call budget stays at one up-front call (the issue body for the
estimate/boxes signals); the PR URL is fetched only on the end
frame that needs it. With nothing live — no fresh log, or a session
whose end is already recorded — the watch falls back to the
classic report redraw it always was, and piped output still renders
exactly once.

Every dispatched command documents itself: `<cmd> --help` (or `-h`)
shows the synopsis, arguments, env knobs and one example, exit 0 — in
the Go drainer as `factory logs --help`. Invalid arguments get
the uniform two-line error instead: the message, then the command's
usage line, exit 1.

Bare `factory` (and `factory --help` / `-h`) prints the one-screen
index (#697) instead of a per-verb synopsis wall: the usage line, the
one-line description, the verbs grouped `daily` / `manual` / `admin`,
and a pointer to the per-command help and to this document. On a
terminal the group labels and command names wear the theme's heading
color and the pointer lines dim; piped output (or `NO_COLOR`) renders
the same text plain. An unknown verb prints that plain text on stderr
with exit 2.

## The verification-gate census (gatecheck)

`factory gatecheck` is the migration report that answers "which open
issues does the gate convention apply to that nobody has marked yet?"
(#1110). It is read-only — no relabel, no edit, no comment, no
auto-mapping — and takes no arguments: the census reads the repo from
`QUEUE_REPO` or the invoking checkout's origin remote, so pointing it
at another queue is the env override, same as everywhere else. The census
walks the open issues and flags the two shapes the #1106 marker
convention exists to catch:

- **Mixed issues** — a body with agent work signals (acceptance
  checkboxes, a state label, issue cross-references) that also carries
  the owner's verification check: the `human verification` marker or
  the soft "listening / manual check" phrasings. Suggested mapping:
  pull the check into its own `human-verification` issue.
- **Likely gate children** — open children of `tracker`-labeled
  issues that talk verification without any work signal. Suggested
  mapping: mark the child a gate of its tracker (add the marker, never
  drain it).

Each candidate quotes its evidence (three lines max) so the human can
decide without leaving the terminal; children already wearing the
marker are only counted, and a failed sub-issue read degrades to a
warning. The run ends with a counts line so a quiet pass is still
visible.

The report is input for a reviewed mapping, nothing more: bulk
relabeling without a human-reviewed mapping stays out of scope of
`#1110` and of the drainer — the migration to apply the markers happens
by hand (or by explicit, mapped action), never as an unattended
census side effect.

## Verbose mode

Every queue verb and `factory setup` accept
`--verbose`. Plain output is byte-identical to what the command
printed before the flag existed; `--verbose` only adds detail lines:

- `run` traces the pass — housekeeping, the slot, worktree and log
  claimed for the issue it picks up, the outcome of the open-PR
  review checks, and the reasons it skips over anything else. When a
  pass launches exactly one agent session, that session also streams
  its output live as it runs; the session log still receives the
  full transcript, and a pass that would launch more than one session
  (or none) keeps its detail lines only. Exit codes and log artifacts
  are unchanged.
- `status` prints the timer and service unit paths, the timer's
  OnCalendar and next fire, and the session-log count.
- `clean` prints the scan header (mode, stale threshold, worktree
  dir); `setup` prints the target paths; `list` and `show` add
  log-path extras; the manual verbs (`review`, `resume`, `ready`) and
  the responder narrate whatever steps and paths they touch.

Streaming belongs to a manually invoked `run --verbose` pass that
launches a single session. Explicit `review N` or `respond`-launched
sessions and the timer-driven passes never stream — `factory logs`
follows the drain log that every pass writes instead.

## When something is stuck

- **Issue sits in `agent-working` with no PR.** Read the drainer's
  log file for that issue: a session that exited 0 without opening a
  PR is blocked by the drainer itself (see step 12). If the log shows
  the session died another way, the issue carries the reason in its
  comments.
- **Issue seems done but still says `agent-working` for hours.** The
  session left no live process and the log went quiet — a stuck
  claim. The next healthy pass reaps it automatically; to act on your
  own schedule, run `clean` (see "Recovering stuck claims").
- **Issue cycles back to `agent-ready` with stall comments.** Its
  session went quiet on the wire, so the stall watchdog killed it and
  requeued; each issue gets `QUEUE_STALL_MAX_ATTEMPTS` (default 3)
  fresh sessions before it flips to `needs-human`. Every stall
  comment ends with the exact session log to read, names where the
  silence began, and says `recovery turn attempted` when the
  in-session rescue (#1120) ran and did not take.
- **Issue sits in `agent-done` with no open PR.** Its PR was closed
  without merging — review it and move the issue back to
  `agent-ready` if rework is needed (see `docs/agent-queue.md`).
- **Passes keep skipping.** `journalctl` says why. Only a missing
  origin remote or `git fetch` failing skips a pass; a checkout parked
  off the base branch, dirty or behind only logs a WARNING and the
  sessions still run from the fresh `origin` tip. Tidy the checkout
  anyway (commit or stash the stray change, check out the base branch)
  so the interactive work stays sane, and fix the network for the real
  skips.
- **Queue PR clearly needs a repair session and none launched.** The
  skip always has a name: grep `PR #<N>` in the respond log and check
  the status conflicts/CI-fix section — see _Diagnosing a PR with no
  repair session_ above (#1017).
- **Timer down.** `factory status`, then
  `make sync` (or `factory install` again) — the
  timer restarts from the repo templates.
- **The drainer drained the wrong thing.** It only ever takes the
  oldest `agent-ready` issue. Triage is the control: an issue that is
  not ready must not carry the label.

## Recovering stuck claims

An `agent-working` issue is stuck when nothing shows its session is
alive: no process on the PC matches `working GitHub issue #N`, and
the newest `issue-<N>-*.log` under `QUEUE_LOG_DIR` is older
than `QUEUE_REAP_STALE_MINUTES` (default 120). With no log at
all, the fallback evidence is the age of the "Queue drainer picked
this up" claim comment. That comment also carries the pickup
context — slot and worktree path, base branch or sha, the session's
logbook path — so the worktree and logbook behind a stuck claim are
named on the issue. Every exit also leaves a claim-state exit note
(done, blocked, or crashed), so a human audits the last known state
without touching the worktree. Anything ambiguous — no evidence, no
resolvable claim age, `pgrep` missing — is left alone with a warning:
the drainer never reaps blind and never signals a process.

Every pass sweeps before claiming (the reap sweep, step 7 above): a
stuck claim is
relabeled `needs-human` and comments what was observed — "Queue
drainer reap: session gone, log quiet since <timestamp> — relabel
`agent-ready` to retry". Requeueing is intentionally left to a human:
adding `agent-ready` puts the issue back in the queue for the next
pass. A failed reap only warns; the pass continues.

To look without changing anything:

```bash
factory clean          # dry-run: lists stuck issues + the action --apply would take
factory clean --apply   # relabel + comment for real
```

`--apply` takes the same one-at-a-time lock as a pass
(`QUEUE_LOCK_FILE`), so a `clean --apply` while a pass is
running skips with a note instead of racing it.

Clean also reaps the odd session that ended without leaving anything
behind on the ledger. A session log (`issue-<N>-*.log`) with no record
for that issue at all on `costs.jsonl` — any record stamped at or
after the log's own start counts, whatever its outcome — quiet past
`QUEUE_REAP_STALE_MINUTES`, belongs to a session that died
unrecorded: the list pass names the loss ("would lose the pass of
issue #N — --apply records an interrupted pass first"), and `--apply`
appends an `interrupted` pass for that issue to the costs file, then
removes the log — the session is never heard of again, so the ledger
says so before the last trace goes. The same belts as the stuck-claim
reap apply: a live session's log is never touched, a log whose
interrupted pass cannot be recorded is kept with a WARNING (clean
never deletes what it could not honestly record), and the removal is
re-checked against the file's mtime after the record lands, so a log
the drain started writing in the meantime survives — in that case the
just-appended record stands and stays on the ledger.

## Resume a blocked issue

Requeueing a `needs-human` issue after answering its report used to be
a bare label swap by hand. The drainer has a verb for it:

```bash
factory resume <issue-number> [MESSAGE…]
# example: factory resume 95 the e2e fix landed, rerun them
```

It refuses anything that is not an open `needs-human` issue, each with
its reason: closed, already `agent-ready`, still claimed by a live
session (`agent-working`), finished (`agent-done`), or blocked on
something else entirely (label missing). With a message it relabels
`needs-human` → `agent-ready` and appends a
`## Note for the retry (<UTC stamp>, operator)` section carrying the
message to the END of the issue body — the body, not a comment: the
retry session's prompt is built from the body, so a comment would go
unseen. Without a message it only relabels and says so.

Before the relabel, resume also folds the comment thread: every
answered clarification round — a `**Question for the human:**`
comment plus the replies after it that the drainer did not author —
becomes a `## Clarifications (folded from the comment thread)`
section at the END of the issue body, every folded comment quoted
with `>` so folded answers never read as instructions to the retry
session, and each pick from a numbered option round is restated as a
`**Chosen (parsed):**` line in the section (`Q1 → 2️⃣ label`). The
parser accepts the keycap emoji (`2️⃣`), a bare option number (`2`),
and the compact tagged form (`Q1: 2️⃣, Q2: 1️⃣` — required when a
round asked several questions); a digit plus prose is treated as a
free-text reply and folded verbatim. Valid numbered answers each
earn a `📝` receipt comment on the round (`Recorded: Q1 → 2️⃣ <label>…`) —
an acknowledgement, not an answer, posted exactly once per reply; a
drainer-authored `📝` comment itself is never parsed as an answer.
Each accepted answer comment is also marked with ONE 👍 reaction
(content `+1`), posted before the receipt — the fastest "the machine
saw this" signal in the thread, and one reaction per comment however
many questions it answers (#984). The 👍 is idempotent: a
list-reactions pre-check skips the write when the drainer's reaction
is already on the comment, so passes replayed after a crash cannot
stack duplicates; a free-text reply in an accepted round and every
rejected answer — the ask-again path — earn no reaction; and a
failing reaction API is a logged WARNING that changes nothing else:
the fold, the receipt and the relabel all still land.
A round whose numbered answer cannot be read — out-of-range,
an option for a different question, or an untagged reply in a
multi-question round — folds nothing and relabels nothing: ONE
`⚠️ could not read a numbered answer` ask-again comment (exactly-once
guarded) and the issue stays `needs-human`. Unanswered questions
stay on the thread — the retry session asks again — and a body that
already carries the fold heading is not
folded twice; if the issue blocks again later, fold any new rounds
in by hand. A thread that cannot be read does not block the
resume: the fold is skipped and everything else proceeds.

Like every drainer verb the command is pure GitHub-side work: no
drain lock, no worktree, no checkout — the flip takes effect when the
next pass's claim sweep reads the label. Either way it leaves ONE
audit comment on the issue ("relabeled `needs-human` →
`agent-ready`; …", where the fold adds "folded the answered
clarification Q&A into the body" after the relabel clause — with
`(acknowledged with 📝)` appended when receipts were posted — and a
message adds "retry note appended to the body" — without one, "no
retry note (no message given)") and one
`issue-<N>-<stamp>-resume.log` next to the session logs.
`--dry-run` prints the plan — the fold preview (if any), what would
be relabeled, what note would be appended — and writes nothing, not
even a log file; when a round's numbered answer is unreadable, the
dry-run instead previews the ask-again comment and states the issue
would stay `needs-human`.

Blocking and resuming are two sides of one label rule. A block
(`agent-working`/`agent-ready` → `needs-human`) always strips
`agent-ready` too, so a parked issue leaves the pickup list: the
same block comment posts once per identical reason instead of once
per pass (#721) — a genuinely new reason still comments. The way
back is this verb: the `needs-human` → `agent-ready` relabel is
what returns the issue to the pickup list.

For an issue parked by a clarification pre-flight question
(`docs/agent-queue.md`, "Clarification pre-flight"), `factory resume`
is how the answers return it to the queue: the fold happens
at resume, so the next pickup's pre-flight re-runs on an
already-folded body and passes in silence. Issues relabeled by hand
skip the resume fold; for those the pickup-time pre-flight remains
the fallback that folds answered rounds into the body before work
starts.

## Ready a filed issue (skip the triage digest)

A freshly filed issue normally waits for the triage digest before it
can be armed. When the filing already looked at it and the drainer
should start on it immediately, arm it directly:

```bash
factory ready <issue-number>
# example: factory ready 95
```

The opposite of `resume`: resume requeues a blocked issue from
`needs-human`; `ready` arms any open issue that has not started yet —
`needs-triage` (skipping the triage slot), plain `needs-human`,
`agent-done` (re-file a finished run), or a bare open issue with no
queue label at all. The swap removes the issue's queue-state labels
explicitly and adds `agent-ready`; the other labels triage filed
(`priority:high`, `enhancement`, …) are kept untouched, and the
resulting label set is echoed so the operator sees what the next pass
inherits.

Refusals, each with its reason and nothing changed: a closed issue,
and an issue an agent is actively working (`agent-working`) — a live
child owns it. An issue already labeled `agent-ready` is an exit-0
no-op.

Like `resume` the command is pure GitHub-side work: no drain lock, no
worktree, no checkout — the flip takes effect when the next pass's
claim sweep reads the label. It leaves one
`issue-<N>-<stamp>-ready.log` next to the session logs.

## Docker sandbox mode

`QUEUE_SANDBOX=docker` makes `SessionRun` launch each agent session
through `docker/session-run.sh`: the same `opencode run` invocation,
inside a per-session container on the PC's Docker. With the knob
unset the host path is byte-identical to the pre-knob behavior
(#613); any other value dies at startup, before any issue is claimed,
and is validated again right in front of every exec — a typo cannot
silently fall back to the host path. Installed instances rarely see
an unset knob anymore: since #699 `factory install` renders
`QUEUE_SANDBOX=gvisor` whenever the knob is unset in its environment,
so the host path survives (a) for invocations outside an install
(e.g. `factory run` in a dev checkout) and (b) as the explicit
set-but-empty `QUEUE_SANDBOX=` opt-out written into an env file.

`QUEUE_SANDBOX=gvisor` (#597) picks the same script and the same
contracts and only adds `--runtime runsc` to the container run line —
the drainer injects `QUEUE_DOCKER_RUNTIME=runsc` unless the env knob
is already set. It rides the daemon's registered `runsc` runtime, so
the one-time root prerequisite (daemon.json + restart) and the
when-to-choose trade-offs live in `docs/queue-docker.md`, "gVisor
(runsc) sandbox mode". It is also the install default (#699): a
fresh `factory install` renders `QUEUE_SANDBOX=gvisor` from an
unset knob, and the same install preflights the daemon exactly like
`factory sandbox check` (#646) — docker on PATH, a live daemon,
and the effective runtime (`QUEUE_DOCKER_RUNTIME` trimmed, else
`runsc`) in the daemon's runtime table — aborting with the exact
manual steps and the opt-outs when any of the three fails, before a
single unit is enabled. An install from an env file without a
`QUEUE_SANDBOX` line renders that fresh default (#699); a file that
already rendered a sandbox value keeps it across regenerations
(#956) until an exported value wins or the set-but-empty host
opt-out drops the line.

Sandbox sessions need Docker, `python3` on the host (the egress proxy
below) and the session image built first (`docs/queue-docker.md`,
"Running it"). The script is looked up at
`<QUEUE_REPO_DIR>/docker/session-run.sh` and must be executable;
`QUEUE_DOCKER_SCRIPT` points the drainer at a different copy. The
knobs in this section are env-only — like machine paths and tokens
they are deliberately not `factory.toml` keys. The exceptions are
`QUEUE_EGRESS_ALLOW_HOSTS` (#649): repo-specific allow-list data with
the `factory.toml` counterpart `egress_allow_hosts`, and
`QUEUE_DOCKER_IMAGE` (#722): the session image with the counterpart
`image` (both see _Per-repo config_, and _The session-image model_
below for who builds and pins each); the environment wins over the
file, as with every knob.

| Variable                   | Default                                                                    | Meaning                                                                                                                                                                                                                             |
| -------------------------- | -------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `QUEUE_SANDBOX`            | unset (install seeds `gvisor`, #699; #956 keeps an env-file value)         | `docker`/`gvisor` = container, unset = host; anything else dies early; set-but-empty renders no env line (host opt-out)                                                                                                             |
| `QUEUE_DOCKER_SCRIPT`      | `<QUEUE_REPO_DIR>/docker/session-run.sh`                                   | runner-script override; must be executable                                                                                                                                                                                          |
| `QUEUE_DOCKER_CPUS`        | `4`                                                                        | container `--cpus`                                                                                                                                                                                                                  |
| `QUEUE_DOCKER_MEMORY`      | `8g`                                                                       | container `--memory`                                                                                                                                                                                                                |
| `QUEUE_DOCKER_PIDS`        | `512`                                                                      | container `--pids-limit`                                                                                                                                                                                                            |
| `QUEUE_DOCKER_IMAGE`       | unset (the runner's `factory-queue-factory:<opencode-pin>` default stands) | session image; `factory.toml` counterpart `image` (the sandbox preflight layers env > drainer env-file > factory.toml > pin; that key is Renovate-synced with the versions.env pin, #1072); build lineage in `docs/queue-docker.md` |
| `QUEUE_DOCKER_NETWORK`     | `fence`                                                                    | `fence` = egress allow-list (below); `bridge`/`host` are unfenced overrides                                                                                                                                                         |
| `QUEUE_DOCKER_RUNTIME`     | docker: unset; gvisor: `runsc`                                             | runner appends `--runtime <value>`; docker mode stays flag-free                                                                                                                                                                     |
| `QUEUE_EGRESS_ALLOW_HOSTS` | unset                                                                      | additive host csv appended to the fence allow-list defaults                                                                                                                                                                         |

The container drops all capabilities (`--cap-drop ALL`), runs as the
invoking host uid (non-root), and mounts only what the session needs
— the clone, its log mount, the instructions path. Image sizes,
startup overhead and the go/no-go probes live in `docs/queue-docker.md`.

### The session-image model

Docker-sandbox sessions run inside images; #719 decides who owns
which one:

- **The base image is factory's.** `ghcr.io/mlhamel/factory-base` is
  built and published by factory CI (`.github/workflows/base-image.yml`,
  #721) — multi-arch (linux/amd64 + linux/arm64), tagged with the
  `versions.env` `OPENCODE_VERSION` pin, and public: it carries no
  secrets (the App key is mounted at run time), so a pull needs no
  auth and no local build, from a box that has never built it or
  otherwise. When the pin moves, CI republishes under the new tag.
- **`make docker-build` is the dev fallback** (`docs/queue-docker.md`,
  "Running it"): a dev checkout or an offline host builds the same
  lineage locally; `make sync`'s stamp (#647) keeps a repeat build a
  no-op unless the pin moved.
- **A per-repo session image is the naming repo's.** The
  `factory.toml` `image` key (see _Per-repo config_ below) names it;
  the Dockerfile lives in the repo that names it —
  `FROM ghcr.io/mlhamel/factory-base:<pin>` plus whatever the repo
  adds — and that repo's own CI builds and publishes it to its own
  GHCR namespace. That versioned, in-tree Dockerfile —
  `docker/projects/<name>.Dockerfile`, moving with the pin — is the
  canonical publisher for a per-repo session image, the file the
  repo's CI builds and publishes from. A publish path that skips it
  (plain `build-push-action`, no build-args) ships an unstamped
  image, and the `queue-image-build` check below then fails every
  drain pass. Factory itself follows that recipe as the reference
  consumer: its layer is `ghcr.io/mlhamel/factory-session:<pin>`
  (`docker/projects/factory.Dockerfile`), built by the `session` job
  in factory CI (`.github/workflows/base-image.yml`, against the
  parent the `publish` job pushed just before) and named by factory's
  own `factory.toml` `image` key — the drainer pulls the published
  ref instead of gating on a local build. The key is kept on the pin
  without a hand bump: Renovate's `@opencode/cli` custom manager
  matches both `versions.env` and the `image` line, so one bump PR
  moves the two together, and a root-package test
  (`factory_image_sync_test.go`) fails when a hand edit moves only
  one (#1072). Offline, clear the image
  key and `make docker-build`: the checks gate again on the local
  `factory-queue-factory:<pin>` / `factory-queue-base:<pin>` pair it
  builds.

**The build marker.** Every published session image — base and
per-repo alike — stamps `/etc/queue-image-build-<pin>` at build
time: one parsable file holding a single `pin=<pin> sha=<sha>
built=<date>` line, the pin the layer inherited `FROM` plus the
build's provenance, written by the image's final root `RUN` marker
layer (#1051). The sandbox preflight reads the file out of the image
with `docker cp` before every claim (_Preflight_ below, #1053): the
file absent, the line unparsable, or a `pin=` value other than the
image ref's pin, and the check FAILs before the pass claims
anything. An unstamped publish — a plain `build-push-action` publish
with no build-args — therefore fails every drain pass; #1075
recorded it as 82 aborted passes against an unstamped second-velocity
image.

Any publish path stamps by building through the versioned
Dockerfile's three required build-args — the shape factory's own
`docker/projects/*.Dockerfile` marker layers and
`.github/workflows/base-image.yml` already pass, and the recipe for
a new per-repo publisher to copy:

- `GIT_SHA=$(git rev-parse HEAD)` — the full sha of the commit the
  image is built from;
- `BUILD_DATE=$(date -u +%F)` — the UTC build date, captured when CI
  publishes;
- `BASE_IMAGE_TAG=<pin>` — the `versions.env` `OPENCODE_VERSION`
  pin: the value the image is tagged with (`<name>-session:<pin>`),
  the `FROM` tag the layer inherits and the `<pin>` in the marker
  filename.

The marker guards make the args required, never defaulted: a build
fails on an empty build-arg instead of stamping the literal
`unknown`, so a published image always carries a real pin/sha/date
or never publishes at all.

**Pinning.** Tag for convenience, digest for reproducibility. The
documented default is the tag: `:1.2.3` says what a run rides, stays
readable in `factory config` output and is what the knobs above name.
A reproduction that must be byte-identical across time pins the
digest (`ghcr.io/mlhamel/factory-base@sha256:…`) instead — immutable,
but only kept honest by a Renovate-style bump when the base
republishes.

**Renovate propagation.** The consumer recipe, end to end:

1. factory bumps the pin in `versions.env`; CI republishes
   `ghcr.io/mlhamel/factory-base:<new pin>`;
2. the consumer repo's Renovate opens a PR bumping the reference its
   Dockerfile carries (`FROM ghcr.io/mlhamel/factory-base:…` — tag
   or digest, whichever the consumer pins);
3. merging that PR runs the consumer's CI, which rebuilds and
   publishes its session image;
4. the consumer bumps the `image` key in its `factory.toml` (tag, or
   the fresh digest when digest-pinned), and the next drain pass
   picks the new image up — nothing in factory changes. A repo that
   runs the base image directly, with no session Dockerfile of its
   own, stops at step 2: no image to rebuild and no `image` key to
   bump — Renovate's reference bump is the whole change.

The per-repo `renovate.json` itself belongs in each consumer repo
(#719, PO queue): this documents the recipe, not any one config.

**#647's disposition.** `make sync`'s local rebuild stamp stays as
the dev-fallback mechanics (above), but the update path #647 was
originally proposed for — auto-rebuild on a pin move — is
superseded: CI republishes the base and Renovate propagates, so no
per-machine rebuild is needed. #647 is proposed to stay closed
(completed, as the dev fallback) and any leftover intent to go
through #719; the owner's call is flagged in the #725 docs PR.

### Egress fence

Open egress is the same blank spot a host session has: a prompt
injected into the agent could `curl` an attacker URL and succeed
(#612). Fence mode (the default network here) makes default-deny a
property of the network itself: each session gets a per-session
`docker network create --internal` bridge
(`factory-fence-<issue>-<stamp>`) — dockerd drops everything the
container sends toward the internet — plus a host-side CONNECT
allow-list proxy (`docker/egress-proxy.py`, stdlib `python3`) bound
to the fence's gateway IP. The container's only configured route out
is that proxy (`HTTPS_PROXY=http://host.docker.internal:<port>`);
the proxy refuses (403) any host not on the list, and a client that
ignores the proxy env is dropped at the network layer — the deny
holds without the proxy too.

The default allow-list is exactly what a queue session legitimately
needs — it lives in the data file `docker/egress-allow-hosts.txt`
(#649), one line per registry family; per-repo extras ride the
`QUEUE_EGRESS_ALLOW_HOSTS` csv (or the `egress_allow_hosts`
`factory.toml` key, _Per-repo config_ below) and are appended to
those defaults, never replacing them; extending the defaults means
editing the data file. The per-host rationale lives in
`docs/queue-docker.md`, "Egress fence":

- `api.github.com`, `github.com` — GitHub REST and git-over-HTTPS,
  for the mint/push/PR flow;
- `proxy.golang.org`, `sum.golang.org` — Go modules and checksums;
- `crates.io`, `index.crates.io`, `static.crates.io` — Rust crates
  registry (index, download CDN, static assets);
- `static.rust-lang.org` — rustup's dist CDN: toolchain and component
  archives (a session-side dist fetch 403'd under the fence, #990);
  rustup installs still need a user-owned RUSTUP_HOME — the baked one
  stays root-owned (#999) and fmt/clippy ship baked (#1004);
- `registry.npmjs.org` — npm packages: the documented
  `npx -y prettier@3.10.2 --check` prose gate (#785);
- `models.opencode.ai` — the opencode client's model catalog
  (periodic `experimental/v2.0/api.json` sync); off the list that
  sync logs DENY bursts into the session log (27 observed in a 1 h
  drain session), non-fatal — the client falls back locally.

The model gateway is deliberately off the proxy path: the fence pins
`host.docker.internal` to the fence gateway and exempts it via
`NO_PROXY`, so traffic to Ollama rides the container-to-host bridge
path without the proxy.

Fail-closed: any fence failure — network create, gateway probe, proxy
startup — aborts the launch before a session can run in a
silently-open network, and the EXIT trap tears the fence network and
proxy down on every exit path. The allow-list loader is fail-closed
the same way (#649): a missing or host-less
`docker/egress-allow-hosts.txt` aborts with exit 3 before anything
runs. `bridge`/`host` keep working as
explicit, loudly-warned (`UNFENCED`) overrides.

### Contracts kept identical to the host path

Same transcript naming (`issue-<n>-<stamp>.log` under `QUEUE_LOG_DIR`
— the drainer hands the script the stamp and the exact name, so the
same usage parser reads the same file), same `--format json` stdout,
same `124` relay on a session timeout, and the prompt travels via
`--prompt-file` exactly once, never on argv. Secrets: the App key is
mounted read-only at `/secrets/github-app.pem` and a freshly minted
token at `/secrets/gh-token` (the session can re-mint through the
in-image credential helper); `OPENCODE_CONFIG_CONTENT` never enters
the container — those provider settings would leak into
`docker inspect` output; and `--dry-run` prints the launch line with
secrets redacted.

### Preflight: `factory sandbox check`

`factory sandbox check` runs the prerequisite set a sandboxed
session needs and prints one `ok:`/`FAIL:` line per check: the docker
daemon is reachable, the session-run script exists and is executable
(the `QUEUE_DOCKER_SCRIPT` override honored), the image pin resolves
from `versions.env` (`OPENCODE_VERSION`) and both the session and
base images exist — a missing image is pulled on the host before the
check can fail (`docker pull`, #723), and only a still-missing one
FAILs with the tag-appropriate fix (`run make docker-build` for the
local layer tags, publish-or-fix-the-`image`-key for a configured
ref, #722). Each resolved image is also checked for its build
marker (#1053; the marker contract lives in _The session-image
model_ above): `docker cp` reads `/etc/queue-image-build-<pin>`, and
an absent or unparsable file — or a marker `pin=` naming a tag other
than the ref's pin — FAILs with the marker fix (`run make
docker-build` to rebuild at the expected pin, bump the `image` key
to a tag built at its pin (#722), or refresh the host slot to re-pull
the rebuilt image). Whichever check fails, the
report also carries the `QUEUE_SANDBOX` value and, in gvisor mode,
the daemon's `runsc` registration. Knobs resolve exactly like a drain resolves
them: from the process env, backfilled from the installed drainer
unit file where unset, so the report shows what a pass would see.
A set `QUEUE_PROVIDER` adds the #860 provider rows — the key
resolution (a missing or shaped-out key FAILs with the exact fix;
a keyless ollama on a non-`:cloud` model is a valid local-server
setup, no row owed) and, fence mode, the provider's API host
joining the egress allow-list. An unset provider prints no row and
keeps the pre-#860 preflight.

`--live` adds the fence probe: a throwaway container on the fence
network runs the egress assertions through the real proxy process —
example.com must be blocked, api.github.com must reach the API, the
model gateway must answer directly. The probe mirrors
`session-run.sh`'s fence (above) one-for-one.

Every `FAIL:` line carries the exact fix and the command exits
non-zero; a healthy setup exits 0 and runs nothing. A drain pass with
a sandbox mode set runs the same checks (never `--live`) before
claiming: any failure aborts the pass with nothing claimed, and the
report lands in the pass log.

### Troubleshooting

- `QUEUE_SANDBOX=… is not supported` — typo; the knob takes an empty
  value, `docker` or `gvisor`.
- `the gvisor mode (the install default, or explicit QUEUE_SANDBOX=gvisor) needs …` — the #699
  install preflight found the daemon unable to run the gvisor mode (no
  docker CLI, daemon down, or the effective runtime not registered),
  whether the knob was left to the default or set explicitly;
  the error carries the exact manual steps
  (docs/queue-docker.md, "gVisor (runsc) sandbox mode"). Opt the
  install out with `QUEUE_SANDBOX=docker` or `QUEUE_SANDBOX=` (host)
  in the install environment.
- `requires an executable docker/session-run.sh` — the checkout's
  script is missing or not executable; fix it or set
  `QUEUE_DOCKER_SCRIPT`.
- `fence mode needs python3 on the host` — install `python3`, or run
  `QUEUE_DOCKER_NETWORK=bridge` knowing the session is unfenced.
- `fence proxy failed to start; aborting (fail-closed)` — the proxy's
  stderr is appended to that issue's session log; nothing ran, so the
  pass is safe to retry.
- `sandbox preflight failed: N of M checks failed` — run
  `factory sandbox check` for the per-check report and fix; the
  pass aborted before claiming anything, so retrying after the fix is
  safe.
- `WARN network=… UNFENCED` — you overrode the fence; the container
  has full egress.
- `unsupported origin URL` — the remote must be HTTPS and use the App
  credential helper.

### Sandbox upgrade path

Docker is step 1 of the sandbox upgrade path (#610): step 2 runs the
same sessions under gVisor (`--runtime=runsc`, #597) and step 3
evaluates microVMs (#598). Both reuse the seam this mode created —
`SessionRun` already executes a runner script rather than forking
opencode directly, and everything downstream reads the same mounted
transcript — so the later steps swap the runner underneath unchanged
contracts.

## Per-repo config: `factory.toml`

A repo can carry its drainer knobs in `factory.toml` at the checkout
root, next to the checkout the agent works in. `factory setup`
scaffolds it when absent — every key commented out, the numeric
knobs at their built-in defaults and the rest illustrative examples,
so the scaffold alone changes nothing — and never rewrites a file
that is already there. A repo without the file behaves exactly as
before. Precedence is:

```text
built-in default < factory.toml < QUEUE_* env var
```

A value set by the environment always wins; the file fills only the
gaps the environment leaves; everything else is the built-in default.
`factory config` shows the effective value of every knob and
where it came from (one of `default`, `file`, `env`), plus the file
path it probed.

The v1 keys — drainer behavior only; machine paths, repo identity and
tokens stay in `QUEUE_*` env vars and are deliberately not settable
from the file. The exceptions are `egress_allow_hosts` (#649):
repo-specific egress data, and `image` (#722): the session image the
docker/gvisor sandbox runs — neither machine wiring, both settable
from the file and the env var; an `image` is owned by the repo that
names it (the division of labor is in _The session-image model_,
under _Docker sandbox mode_):

| Key                     | Env override                  | Default                                                           | Meaning                                                                                                                                                                                                                                                                             |
| ----------------------- | ----------------------------- | ----------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `max_parallel`          | `QUEUE_MAX_PARALLEL`          | `2`                                                               | drain-slot pool size (integer ≥ 1); the responder is +1 beyond it                                                                                                                                                                                                                   |
| `model`                 | `QUEUE_MODEL`                 | `versions.env` `MODEL_DEFAULT` pin (`ollama/glm-5.3-flash:cloud`) | `-m` passed to headless `opencode run`; quoted string; under a configured `provider` a bare name composes as `provider/<model>` and a `provider/`-prefixed value rides as-is (a foreign prefix is refused at launch — see _Providers, models and keys_)                             |
| `provider`              | `QUEUE_PROVIDER`              | (opencode default)                                                | provider backing the queue sessions — `anthropic`, `ollama` or `openai` (`backend` is an accepted alias of the same knob, the two never disagree); the setup pass records it with the model — never a key; unset = the opencode default behavior (see _Providers, models and keys_) |
| `advisor`               | `QUEUE_ADVISOR`               | (disabled)                                                        | opt-in advisor provider (#1239) the later consult slices read — `anthropic`, `ollama` or `openai`, no alias; unset = the advisor stays disabled and nothing changes (see _The advisor provider_)                                                                                    |
| `advisor_model`         | `QUEUE_ADVISOR_MODEL`         | (none)                                                            | advisor model id, quoted string; needs `advisor` — set without it the file refuses to parse (see _The advisor provider_)                                                                                                                                                            |
| `advisor_budget_count`  | `QUEUE_ADVISOR_BUDGET_COUNT`  | `6`                                                               | advisor consults one issue may spend across every session and phase (integer ≥ 0; exactly `0` = every consult denied and recorded; needs `advisor`; see _Advisor consult budget_)                                                                                                   |
| `advisor_budget_cost`   | `QUEUE_ADVISOR_BUDGET_COST`   | (no ceiling)                                                      | dollar ceiling on the consult spend one issue accumulates, estimated over the pricing table (number ≥ 0; `0`/unset = no ceiling; needs `advisor`; see _Advisor consult budget_)                                                                                                     |
| `advisor_strikes`       | `QUEUE_ADVISOR_STRIKES`       | `2`                                                               | applied contradiction consults an issue may accumulate before its next tallied claim escalates to the strong model instead of parking (integer ≥ 0; `0` = the stop rule off; needs `advisor`; see _Advisor consult budget_)                                                         |
| `advisor_redemptions`   | `QUEUE_ADVISOR_REDEMPTIONS`   | `1`                                                               | strong-model redemption passes one unproductive episode may spend before its tallied claims park again — the cap that keeps the stop rule's park reachable (integer ≥ 0; `0` = the stop rule never arms; needs `advisor`; see _Advisor consult budget_)                             |
| `signals`               | `QUEUE_SIGNALS`               | `conflicts,ci,reviews`                                            | respond tick order, quoted csv of those tokens, `flip` opt-in (a token may be dropped; unknown tokens are refused)                                                                                                                                                                  |
| `conflict_max_attempts` | `QUEUE_CONFLICT_MAX_ATTEMPTS` | `3`                                                               | conflict sessions one head sha may get (integer ≥ 1)                                                                                                                                                                                                                                |
| `ci_max_attempts`       | `QUEUE_CI_MAX_ATTEMPTS`       | `2`                                                               | CI-fix sessions one head sha may get (integer ≥ 1); the exhausted pin is `@<n>!` and the PR parks `needs-human`                                                                                                                                                                     |
| `timeout_seconds`       | `QUEUE_TIMEOUT_SECONDS`       | `3600`                                                            | one drainer session's timeout cap (integer ≥ 1)                                                                                                                                                                                                                                     |
| `stall_seconds`         | `QUEUE_STALL_SECONDS`         | `900`                                                             | stall watchdog window — seconds of session-log silence before the session is killed and the issue requeued (integer ≥ 1)                                                                                                                                                            |
| `stall_max_attempts`    | `QUEUE_STALL_MAX_ATTEMPTS`    | `3`                                                               | requeue budget for stalls of one issue (integer ≥ 1); the spent budget flips it to `needs-human`                                                                                                                                                                                    |
| `consult_max`           | `QUEUE_CONSULT_MAX`           | `1`                                                               | advisor consults one pass may spend per phase — plan, unproductive requeue, pre-review diff — when the advisor is configured (integer ≥ 0; unset, invalid or negative = 1, `0` = the consult machinery off entirely; see _Advisor consults_)                                        |
| `egress_allow_hosts`    | `QUEUE_EGRESS_ALLOW_HOSTS`    | unset                                                             | additive host csv appended to the fence allow-list defaults (unset = the shipped list)                                                                                                                                                                                              |
| `image`                 | `QUEUE_DOCKER_IMAGE`          | the runner's `factory-queue-factory:<opencode-pin>`               | session image the docker/gvisor sandbox runs (`docs/queue-docker.md`); quoted string; unset/empty falls to the runner's versions.env pin                                                                                                                                            |
| `timer_interval`        | `QUEUE_TIMER_INTERVAL`        | `5`                                                               | drain-pass cadence in minutes (integer 1..30 dividing 60); install-time — re-run `factory install` to apply                                                                                                                                                                         |

The file is a strict TOML subset, parsed by the drainer with zero
dependencies: flat `key = value` lines, `#` comments, quoted strings
(`"..."` or `'...'`) and bare integers — no sections, arrays,
escapes or booleans. A key may appear once. Anything outside the
subset refuses to parse rather than parse halfway.

Validation fails fast: an unknown key, a duplicate key, an integer
below 1, an unknown signal token, an `egress_allow_hosts` value whose
csv trims to nothing, an `image` value that trims to nothing, an
unknown `provider` or `backend` value or a `provider`/`backend` pair
that disagree (they are one knob, the mis-pasted value never echoed),
an unknown `advisor` value, an `advisor_model` or an
`advisor_budget_count`/`advisor_budget_cost`/`advisor_strikes`/
`advisor_redemptions` set without its `advisor`, an empty `advisor`
or `advisor_model` value, an
`advisor_budget_count`/`advisor_strikes`/`advisor_redemptions` below
0 or a non-numeric or negative `advisor_budget_cost`, or any
broken syntax aborts every
command at dispatch with `factory.toml: line N: …` naming the problem
— a typo'd key can never silently fall back to its default. No
default changes with the file, and behavior without the file is byte
identical to before.

`egress_allow_hosts` is additive by design (#649): the file never
removes a shipped default host, it only appends extras. `factory config`
shows the result as the `egress_allow_list` row with its
source — `default`, `default + file` or `default + env`.

## Knobs

The seventeen
drainer behavior knobs below — `QUEUE_MAX_PARALLEL`,
`QUEUE_MODEL`, `QUEUE_PROVIDER`, `QUEUE_ADVISOR`,
`QUEUE_ADVISOR_MODEL`, `QUEUE_ADVISOR_BUDGET_COUNT`,
`QUEUE_ADVISOR_BUDGET_COST`, `QUEUE_ADVISOR_STRIKES`,
`QUEUE_ADVISOR_REDEMPTIONS`,
`QUEUE_SIGNALS`,
`QUEUE_CONFLICT_MAX_ATTEMPTS`,
`QUEUE_TIMEOUT_SECONDS`, `QUEUE_STALL_SECONDS`,
`QUEUE_STALL_MAX_ATTEMPTS`, `QUEUE_EGRESS_ALLOW_HOSTS`,
`QUEUE_DOCKER_IMAGE`, `QUEUE_TIMER_INTERVAL` — can also be set
per repo in `factory.toml`
(see _Per-repo config_ above); when both name a knob the environment
wins. Machine paths, repo identity and tokens never move to the file.

| Variable                                                    | Default                                                                                 | Meaning                                                                                                                                                                                                                   |
| ----------------------------------------------------------- | --------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `QUEUE_REPO`                                                | origin remote                                                                           | `owner/repo` the queue lives in — its slug also names the per-repo state root and the systemd instance                                                                                                                    |
| `QUEUE_REPO_DIR`                                            | this repo                                                                               | checkout the agent works in                                                                                                                                                                                               |
| `QUEUE_DEFAULT_BRANCH`                                      | `master` (then `main`)                                                                  | base branch for the checkout check, the worktrees and the rebase sweep                                                                                                                                                    |
| `QUEUE_TIMEOUT_SECONDS`                                     | `3600`                                                                                  | cap on the agent session                                                                                                                                                                                                  |
| `QUEUE_STALL_SECONDS`                                       | `900`                                                                                   | stall watchdog window (seconds of session-log silence; unset, invalid or under 1 = 900)                                                                                                                                   |
| `QUEUE_STALL_MAX_ATTEMPTS`                                  | `3`                                                                                     | stall requeue budget per issue (unset, invalid or under 1 = 3); over the cap → `needs-human`; the next non-stall exit clears the count                                                                                    |
| `QUEUE_STALL_RECOVER`                                       | `on`                                                                                    | in-session stall rescue for a stalled native session — one nudge resume of the same session before the requeue ladder spends an attempt (env-only; unset = on, `0`/`false`/`no`/`off`/`disabled` = off, otherwise = on)   |
| `QUEUE_STALL_PROBE`                                         | `on`                                                                                    | transport probe at stall fire — a 5 s dial of the provider host; a refused dial reads `provider unreachable at transport probe` (env-only; off spellings as above; hostless providers skipped)                            |
| `QUEUE_MODEL`                                               | `versions.env` `MODEL_DEFAULT` pin (`ollama/glm-5.3-flash:cloud`)                       | `-m` passed to `opencode run`; cloud pinning when `OLLAMA_API_KEY` is set and no `provider` stands (see below); under a configured provider a bare name composes as `provider/<model>` (see _Providers, models and keys_) |
| `QUEUE_PROVIDER`                                            | (opencode default)                                                                      | provider backing the headless sessions — `anthropic`, `ollama` or `openai` (file key `provider`, alias `backend`); rides the sandboxed session env as the fence contract — see _Providers, models and keys_               |
| `QUEUE_ADVISOR`                                             | (disabled)                                                                              | opt-in advisor provider (#1239; file key `advisor`) backing the later consult slices — unset = disabled, nothing changes; see _The advisor provider_                                                                      |
| `QUEUE_ADVISOR_MODEL`                                       | (none)                                                                                  | advisor model id (file key `advisor_model`); rides the session env name-only next to `QUEUE_ADVISOR` — see _The advisor provider_                                                                                         |
| `QUEUE_ADVISOR_BUDGET_COUNT`                                | `6`                                                                                     | per-issue advisor-consult ceiling across every session and phase (file key `advisor_budget_count`; integer ≥ 0, exactly `0` = every consult denied and recorded) — see _Advisor consult budget_                           |
| `QUEUE_ADVISOR_BUDGET_COST`                                 | (no ceiling)                                                                            | dollar ceiling on one issue's accumulated consult spend over the pricing table (file key `advisor_budget_cost`; number ≥ 0; `0`/unset = no ceiling) — see _Advisor consult budget_                                        |
| `QUEUE_ADVISOR_STRIKES`                                     | `2`                                                                                     | contradiction threshold that escalates a tallied issue's next claim to the strong model instead of parking (file key `advisor_strikes`; integer ≥ 0; `0` = off) — see _Advisor consult budget_                            |
| `QUEUE_CONSULT_MAX`                                         | `1`                                                                                     | per-phase advisor-consult budget (file key `consult_max`; unset, invalid or negative = 1, `0` = off) — see _Advisor consults_                                                                                             |
| `QUEUE_LABEL_READY/WORKING/DONE/BLOCKED/NEEDS_HUMAN/TRIAGE` | `agent-ready`/`agent-working`/`agent-done`/`agent-blocked`/`needs-human`/`needs-triage` | queue labels; the first five all-or-nothing (a partial set falls back to the defaults), TRIAGE optional and independent                                                                                                   |
| `QUEUE_LOCK_FILE`                                           | `<state root>/queue.lock`                                                               | the one-at-a-time pass lock                                                                                                                                                                                               |
| `QUEUE_MAX_PARALLEL`                                        | `2`                                                                                     | max sessions per pass (`1` = the old serial behavior; invalid values fall back to 2)                                                                                                                                      |
| `QUEUE_WORKTREE_DIR`                                        | `<state root>/worktrees`                                                                | detached per-slot worktrees the sessions run in (`slot-<n>/`)                                                                                                                                                             |
| `QUEUE_LOG_DIR`                                             | `<state root>/logs`                                                                     | per-issue session logs                                                                                                                                                                                                    |
| `QUEUE_REVIEW_STATE_FILE`                                   | `<state root>/review-state.json`                                                        | per-PR watermark of the newest processed review comment                                                                                                                                                                   |
| `QUEUE_CONFLICTS_STATE_FILE`                                | `<state root>/conflicts-state.json`                                                     | per-PR+head-SHA watermark of the settled conflict attempts on each head                                                                                                                                                   |
| `QUEUE_CONFLICT_MAX_ATTEMPTS`                               | `3`                                                                                     | relaunch budget per conflicted head sha (unset, invalid or under 1 = 3); spent heads flip to needs-human; attempts count only for PRs that close an issue                                                                 |
| `QUEUE_CI_STATE_FILE`                                       | `<state root>/ci-state.json`                                                            | per-PR+head-SHA watermark so one head gets one CI-fix launch                                                                                                                                                              |
| `QUEUE_LINT_STATE_FILE`                                     | `<state root>/lint-state.json`                                                          | master-lint verdict record for the lint sensor (probe cache: `make lint` runs on a sha bump or a verdict over 24 h old)                                                                                                   |
| `QUEUE_BREAKER_STATE_FILE`                                  | `<state root>/breaker-state.json`                                                       | infra-breaker record (`state`/`reason`/`since`); open = every claim holds repo-wide (see _Infra circuit breaker_); absent record reads closed (fail-open)                                                                 |
| `QUEUE_LIMITER_STATE_FILE`                                  | `<queue base>/limiter-state.json`                                                       | rate-limiter record (`state`/`until`); `limited` holds the whole pass — installation-scoped, beside every root, not per-root (#1264; see _Per-repo state_); absent record reads unchecked (fail-open)                     |
| `QUEUE_SIGNALS`                                             | `conflicts,ci,reviews`                                                                  | csv of signals `respond` reacts to, in tick order (unset/empty = the default set; add `flip` to opt in; an unknown token dies at startup)                                                                                 |
| `QUEUE_WATCH_SECONDS`                                       | `60`                                                                                    | responder pass cadence in seconds; values under 10 fall back to 60 (the retired `QUEUE_REVIEW_WATCH_SECONDS` reads)                                                                                                       |
| `QUEUE_BOT_USER`                                            | `mlhamel-factory-agent[bot]`                                                            | the login whose renderings are never review input (`app/` prefix, bare or `[bot]` suffix all count; shared default, not per-repo)                                                                                         |
| `QUEUE_GH_APP_TOKEN`                                        | `~/.local/bin/gh-app-token`                                                             | the App helper                                                                                                                                                                                                            |
| `QUEUE_REAP_STALE_MINUTES`                                  | `120`                                                                                   | minutes of session-log silence (or claim-comment age) before a claim counts as stuck; `clean` also uses it as the window before it reaps a dead, unrecorded session log                                                   |
| `QUEUE_STATS_QUIET_MINUTES`                                 | `15`                                                                                    | minutes a session log may show no write before `factory stats` stops counting the session as running (unset, invalid or under 1 = 15 — the same contract as `QUEUE_STALL_SECONDS`)                                        |
| `QUEUE_CHECKPOINT_GRACE`                                    | `15`                                                                                    | checkpoint contract grace — minutes a session may go without a pushed checkpoint before the host renders it unhealthy (unset, invalid or under 1 = 15; env-only, never `factory.toml`)                                    |

`<state root>` means `~/.local/share/factory/queue/<owner--repo>`,
e.g. `~/.local/share/factory/queue/mlhamel--factory`.

`QUEUE_MODEL` can pin the ollama cloud: when `OLLAMA_API_KEY` is set
and the value is an `ollama/` id whose model name ends in `:cloud`,
the drainer resolves the suffix off the id (`gemma4:cloud` becomes
`gemma4:31b` — the same mapping as the eval harness), ships a
generated config to the session via `OPENCODE_CONFIG_CONTENT`
(provider `aisdk:@ai-sdk/openai-compatible` on `https://ollama.com/v1`
with the api key referenced as `{env:OLLAMA_API_KEY}` so it never
lands in a file, and the eval harness's permission set) and passes
the resolved id to `-m`. Inherited `OPENCODE_CONFIG` /
`OPENCODE_CONFIG_CONTENT` values are dropped from the session env so
the generated doc is the only injected config. Without the key an
unchanged `:cloud` id reaches `opencode` and fails (no such model) —
set the key or drop the pin. The pin belongs to the unset-provider
mode only: once `provider` (or `backend`) is configured, sessions
take the provider route described in _Providers, models and keys_
below and this pin never fires.

## Providers, models and keys

Since #854 the drainer can back its headless sessions with an
explicit OpenCode provider: `anthropic`, `ollama` and `openai` are
the supported vocabulary. The knobs are `provider` (the file also
accepts `backend` as an alias of the same knob — the two keys may
never disagree) and `model`, settable from `factory.toml` and
overridable by the `QUEUE_PROVIDER` / `QUEUE_MODEL` environment
variables (env beats file beats the opencode default, like every
knob above). `factory config` reports both knobs with their source.

Leaving `provider` unset is today's exact behavior — the first
acceptance criterion of the feature: the session runs on opencode's
own provider handling and model resolution, including the `QUEUE_MODEL`
ollama cloud pin above. Nothing migrates by installing this feature;
a repo opts in by configuring the knobs (usually through `factory
setup`).

A second, independently optional provider rides on top of this layer:
the **advisor** (#1239, a second opinion for the later consult
slices). It reuses the same provider vocabulary, the same key
discipline and the same fence machinery, with its own pair of knobs —
_The advisor provider_ below.

### What setup writes and where

`factory setup` (step 7 of the setup list above) settles the three answers:

- the **provider** — `anthropic | ollama | openai`; an unknown value
  is refused with the vocabulary named (the mis-pasted value itself
  is never echoed);
- the **model** — suggested per provider; a bare name composes as
  `provider/<model>` at launch, so the value stays what the file
  layer documents (see _Per-repo config_);
- the **API key** — offered once per provider, with masked input
  (the characters never echo) and a re-ask on a malformed value, so
  a mis-pasted secret is fought over before anything is stored;
  pressing Enter keeps an already-stored key.

The knobs land in `factory.toml` — provider and model, never a key.
The key, when one is stored, goes to the home key store
`~/.config/factory/keys/<provider>` — always under the real home
directory, never inside a repo or worktree: the directory is
tightened to 0700 and the key file 0600, and a stored key found
group- or world-readable fails closed with the exact `chmod 0600`
fix named. The store is seeded from the provider's standard
environment variable (`ANTHROPIC_API_KEY`, `OLLAMA_API_KEY`,
`OPENAI_API_KEY`) only when its file is still absent — an env var
may fill an empty store, never silently overwrite a stored key.

### Which key a session uses

Resolution is layered: the stored key is the default, the provider's
standard environment variable overrides it, and the two layers are
checked for shape (a present-but-blank override stops the run instead
of hiding behind a stored key; a malformed stored key is a failure
naming the path). The resolution happens before a session touches
disk — a missing or invalid key stops the launch with zero side
effects, and the key rides the session environment under its standard
variable, never argv, a prompt or a transcript. Ollama is the one
key-optional provider: no stored key and no `OLLAMA_API_KEY` is the
valid local-server setup, and only a `:cloud` model id turns a
missing key into an error. Every other provider names the fix in its
error: export the variable or store one with `factory setup`.

### Checking without changing

`factory setup --check` runs the provider part read-only: it reports
the configured provider and model plus whether a key resolves —
printed only as configured or absent, never the value — and writes
nothing. A provider with no key anywhere is an `action required`
line (exit 2) naming the fix (re-run setup or export the variable);
a key-less ollama on a non-`:cloud` model reports ready — the local
server needs no key.

### No silent fallback

Failures are explicit, never degraded:

- an unknown provider (file or environment) is refused naming the
  vocabulary, before any session;
- `provider` and `backend` disagreeing is refused (one knob, one
  value);
- at launch, a `model` carrying another provider's prefix (e.g.
  `ollama/…` under `provider = "openai"`) errors instead of silently
  launching another provider's model, and an empty model errors
  naming the provider with its setup default suggested;
- a key that fails to resolve or validate fails the launch (and is
  rendered as a fail by `factory sandbox check` before any claim) —
  the session never starts on a guessed or silently absent key.

### Sandbox sessions: key injection and egress

Under the docker/gvisor sandbox a configured provider changes two
things (#860), and nothing else:

- the key is injected into the container environment under the
  provider's standard variable (an explicit `-e` carve) — the
  generated-config route the unset-provider ollama pin uses is never
  taken, so no provider settings leak into `docker inspect` or the
  image;
- the egress fence opens only that provider's API host:
  `api.anthropic.com` for anthropic, `api.openai.com` for openai.
  Ollama adds no host — its API is the local model gateway
  (`host.docker.internal`), which the fence exempts via `NO_PROXY`
  (_Egress fence_ in `docs/queue-docker.md`).

No provider configured → no carve and no host row: the pre-#860
fence behavior stands. `factory sandbox check` renders exactly the
rows the launch would carve — resolveProviderKey runs there too, so
a shaped-out or missing key fails the preflight before the pass
claims anything. An enabled advisor renders the same two rows under
its own name — `advisor credential check` and, under the fence, the
advisor host row (#1239; see below).

### The advisor provider

Issue #1239 adds an opt-in **advisor**: a second provider+model pair the
later consult slices read (#1240 wires the engine; nothing consumes
the advisor until then). The knobs are `advisor` and `advisor_model`,
settable from `factory.toml` and overridable by the
`QUEUE_ADVISOR` / `QUEUE_ADVISOR_MODEL` environment variables (env
beats file, like every knob). There is no `advisor_backend` alias —
unlike `provider`, the advisor switch accepts no second spelling.

Unset — the default — disables the advisor everywhere: no config
gate, no launch env, no sandbox row, and behavior byte-identical to
before. `factory config` shows the pair anyway, as
`advisor = (disabled)` and `advisor_model = (none)`, each with its
source.

Set, the advisor holds to the same refusals as the worker layer:

- `advisor` takes `anthropic`, `ollama` or `openai` — anything else
  is a named parse error with the value never echoed;
- `advisor_model` without `advisor` is an inert knob waiting to
  be misread, so the file refuses to parse (`advisor_model set
without advisor — the advisor stays disabled without its provider`,
  file and line named); empty values are refused the same way;
- at dispatch the advisor credential is validated exactly like the
  worker key (same shape check, same key store lookup under the
  advisor provider's name, ollama local keyless unless the model
  ends `:cloud`) — a failure fails the launch with a named
  `advisor:`-prefixed error and `factory sandbox check` fails the row before
  any claim. The key value itself follows the env-only path: a
  standard env var or the key store, never `factory.toml`, never a
  log line, a prompt or a state record.

The sandbox carve mirrors the worker's scope: the session env
carries the advisor name-only (`-e QUEUE_ADVISOR=…` and
`-e QUEUE_ADVISOR_MODEL=…` in docker, the same two variables on the
host path — the model id and provider name are not secrets) and the
fence opens the advisor's API host _after_ the worker's carve —
`api.anthropic.com` for an anthropic advisor, `api.openai.com` for
openai, nothing for a local ollama. The same host as the worker's
(`QUEUE_PROVIDER=anthropic` + `QUEUE_ADVISOR=anthropic`) joins the
allow-list exactly once.

### Advisor consults

With the advisor configured (`advisor`), the drainer spends **one
consult per phase** on its three decision points (#1240). A consult is
a separate small `opencode run` on the advisor pair — never the
worker's model, always host-side with the launcher-resolved key; even
a sandboxed worker's consult never routes through the container,
because the advisor credential exists only launcher-side. The session
runs with a 300 s timeout and its transcript lands in the pass log dir
next to the session logs (`issue-<issue>-<stamp>-<trigger>consult.log`).

The consult reads a **bounded packet** — the issue, the plan, a diff
or the session-log tail, one explicit question — capped in size
(8 KB whole-packet, 4 KB per heavy section); it is never the session
log. The question asks for one fenced ```json block shaped
`{"approach", "risks", "next_step"}`. The reply parses
deterministically: all three fields present and non-empty, or the
consult is recorded **parse-failed** and its text is never pasted into
a prompt or note — no best-effort partial replies.

Every consult leaves two inspectable records: the JSON record file
beside the transcript (`…consult.json`: trigger, model, question,
outcome, the parsed reply when there is one, token usage when the
runner reported it) and a `kind: consult` line in `costs.jsonl` via
the standard cost hook. The record files double as the cap ledger:
`consult_max` (default 1, `0` = off) counts the record files per
(issue, pass stamp, trigger), so the once-per-phase budget survives a
drainer restart and counts failed attempts too. Nothing is ever
logged but the model id and provider name; the credential value never
enters a packet, a record, a log or a prompt. The per-issue ceiling
that rides above the per-phase one is the consult budget
(#1241) — see _Advisor consult budget_.

Applied consults also ride the session's provenance (#1242): when the
PR's provenance block is tagged, each applied consult joins the row's
**Consult** cell — trigger, the raw model that answered, the token
billing when known — and every distinct advisor model gains its own
`model:<canonical>` label beside the worker pair, minted on demand and
accumulating; failed and parse-failed attempts stay off (they never
rode a prompt), and a missing label never decides the drain (see
[session provenance](agent-queue.md#session-provenance)).

The three phases, in the pass order:

- **plan** — between the prompt build and the work-session launch: the
  packet is the issue body plus the head of the built prompt; a reply
  appends to the prompt as a clearly marked advisor section.
- **requeue** — a pass finished unproductively inside its budget: the
  packet is the requeue reason plus the tail of the dead session's
  log; the reply rides the requeue note, so the next pass reads it on
  the issue before it walks into the same wall.
- **review** — before the review session starts: the packet is the
  head branch plus the head of `gh pr diff`; the reply appends to the
  review prompt.

Degrade-not-wedge is the contract at every point: an unconfigured
advisor, a spent cap, a launch failure, a nonzero exit or a
parse-failed reply all reduce to a say-line (and the records), and the
pass proceeds exactly as if the consult had never been asked. The
worker's own model and the rest of the ladder never change.

### Advisor consult budget (#1241)

Once the advisor is configured, its consults cost real money and
repeated contradiction is a signal in itself, so two caps and one stop
rule ride above the per-phase `consult_max`. All three are inert while
the advisor is unset — nothing about the default behavior changes.

**The per-issue count cap** (`advisor_budget_count`, default `6`)
ceils how many consults one issue may spend across every session,
stamp and phase — the ledger is the issue-wide consult
record glob, so the count survives drainer restarts. Exactly `0` is
the explicit zero budget: every consult attempt is denied and
recorded. A malformed or negative setting falls back to the default.

**The per-issue cost cap** (`advisor_budget_cost`, zero = no
ceiling) ceils the dollars one issue's consults estimated to burn,
summed from the records' token totals over the #1176 pricing table.
A model the table does not price contributes zero (the same _no rate,
no cost figure_ contract the stats cost lens documents) — the cap
arms on what it can actually price, never on a guess.

Before every consult the gate runs in one order: a live escalation
marker denies first (below), then the count cap, then the cost cap.
A denied attempt is never a consult record — it burned no budget —
it rides its own denial side file
(`issue-<issue>-<stamp>-<trigger>denied<N>.json`: trigger, model,
question, reason `escalated`/`count-cap`/`cost-cap`, the current
counts and the cap that fired) plus a say-line, and the pass proceeds
exactly as if the consult had never been asked.

**The contradiction stop rule** (`advisor_strikes`, default `2`,
`0` = off) watches the applied requeue-trigger consults an issue
accumulates: an advisor plan that applied and still left the pass
unproductive is one observed contradiction. The freshest applied plan
is still under judgment when its pass requeues — it rode the requeue
in — so the count is applied minus one. When the issue's unproductive
ladder exhausts and the threshold is met, the drainer no longer bets
another weak-model pass or another consult: it writes a one-shot
escalation marker (`issue-<issue>-<stamp>-escalate.json`), rides the
sentence on the requeue note, and the next claim runs — once — as a
**strong-model redemption pass**: the session launches on the advisor
provider and model instead of the worker's, the marker is consumed at
that session's start, and the claim-time park path returns to normal.
While a marker exists, every consult for the issue is denied
(`escalated`) — the stop rule stops the consults too. A human
relabel-back approval supersedes the episode and consumes any marker
the redemption pass never got to, so nothing stays refused for an
episode nobody escalates.

The arming decision re-fires off the advisory ledger: when the
redemption pass also ends unproductive, the next tallied claim
re-arms the escalation. `advisor_redemptions` (default `1`,
`0` = the stop rule never arms and the tallied claim parks;
malformed or negative falls back to the default) ceils how many
redemptions one episode may spend — the grant rides the unproductive
ledger and is recorded only after the marker write is verified on
disk, so an episode cannot burn a redemption on an untrackable arm.
At the spent cap the rule stays off and the tallied claim parks at
the threshold: the advisor may keep contradicting, but the park — the
human escape — stays reachable.

A marker is trusted only while the advisor pair is configured. A
stale marker — the advisor left the `factory.toml` mid-episode — is
cleared at the claim-time gate with a say-line, and the tallied claim
parks like any other instead of steering a regular worker pass as if
it were the strong model. The same fail-closed check guards the
redemption pass itself: a launch whose advisor provider or model
resolves to nothing clears the marker, says a WARNING and parks the
issue needs-human rather than launching a half-named session.

Degrade-not-wedge holds for the budget too: a ledger or pricing read
failure proceeds without the cap it wanted, a marker or denial write
failure is a say-line only, and an unreadable ledger can never arm
the stop rule — the budget never bets a strong-model pass on a file
it cannot read.

## Known limits

- Many repos, many drainers: each repo gets its own systemd instance
  plus env file (one `factory install` per repo) and a
  disjoint state root — no repo reaps or reworks another's worktrees.
  Passes of the same repo stay serialized by the per-repo lock.
- The `opencode run` flags (`--standalone --auto --archived`) are the
  eval harness's verified set (opencode 2.3.0); re-check with
  `opencode run --help` on a new opencode version.
- A session that exits 0 is not proof the task is done — that is why
  the drainer verifies the closing PR instead of trusting the exit
  code (same caveat as the eval harness).
- Slots cap the sessions, not their cost: `QUEUE_MAX_PARALLEL`
  concurrent `opencode` sessions share one machine's CPU, memory and
  network, and each holds a git worktree until its task ends. Keep
  the cap modest on a PC that is also used for work.
- A stale slot worktree used to wedge its slot forever: removal
  past Go's read-only build caches (0555 dirs) fails silently in
  `os.RemoveAll`, and `git worktree add` then dies with "already
  exists" in every later pass. The sweep and the claim-time
  fallback now tighten the tree's permissions in place (a chmod
  walk) before removing, and tell a registered worktree (removed
  through `git worktree remove --force` plus `git worktree prune`)
  from an orphan directory (removed straight from disk). The sweep
  runs before any claim, so setup never stacks a fresh worktree
  over a stale one.
- No silent WIP deletion anywhere, the sweep included: a slot
  holding uncommitted work is kept with a WARNING during the
  sweep; at claim time the drainer snapshots the dirty status and
  diff into the log dir, relabels the issue needs-human and
  comments the snapshot path instead of relabeling the issue back
  to the ready queue. One carve-out, by policy: an orphan
  directory that `git status` cannot read is removed without
  inspection — with no worktree registration and no readable
  status, cleanliness cannot be verified, so such debris is
  treated as removable (each removal is reported in the pass
  output); a registered worktree in the same state is always
  kept for a human.
- Log files accumulate under `QUEUE_LOG_DIR`; prune them by
  hand when they get old.
