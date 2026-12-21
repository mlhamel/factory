# Triage rollout

`factory triage install` wires any repo onto the standing triage
digest: it preflights the GitHub App against the target repo, writes
the caller workflow `.github/workflows/triage.yml` from the embedded
template, sets the three secrets the reusable workflow consumes
(`FACTORY_GITHUB_APP_ID`, `FACTORY_GITHUB_APP_KEY`, `OLLAMA_API_KEY`)
and the `QUEUE_MODEL` repo variable when the host env resolves one,
and prints a MANUAL block listing the exact commands for anything the
App token cannot write — workflow files and secrets are privileged
writes the app does not get (GH006), so whatever it refuses lands in
the block for the human to paste as-is. Install is a proposal, not a
gun: it exits 0 even when every step is refused, and it only errors
out on a hard preflight failure (target unreachable with the App
token) or a bad argument.

`factory triage issues` stays the manual trigger for the digest
itself; the caller workflow owns the weekly cadence. `factory triage
issues --dry-run` previews that trigger in place: it prints the
caller workflow's cron and its next fire date, the size of the open
`needs-triage` pile and the state of the standing digest issue, then
ends with `triage-dry: ok writes=0 sessions=0` — no session, no
GitHub writes, script-stable output. It is a different thing from the
session's own proposal mode: `act=0` in the reusable workflow still
launches the session and only holds back its writes, while the
`--dry-run` flag holds back both the session and every write.

## One issue — `factory triage <n>`

The other manual form is the weekly digest narrowed to a single item,
minus the ranking (issue #793): `factory triage 41` launches one
headless session scoped to that issue and posts its evaluation as one
comment on the issue — the importance tier with a one-line
impact/effort/goal-fit justification, a refined decision-ready scope
(unresolved forks named, not silently picked), duplicate/stale/
oversized flags, the concrete blockers, and exactly one
recommendation: ready to drain, needs-human (the decision Mathieu
must make), split first (the children), or close (duplicate or dead
premise). The runner parses the evaluation's final `verdict:` line
and prints it — `triage: done — posted to #41 — verdict: …`.

It proposes only: nothing is labeled, closed, or edited — the comment
is the proposal. It runs on any open issue regardless of its queue
label (`needs-triage`, `needs-human`, unlabeled, even `agent-done` —
queue-state labels say where the issue sits in the pipeline, nothing
about the request); a closed issue is refused with its state and no
session. Use it to get a second pair of eyes on one filing before
promoting or draining it, without waiting for the weekly digest.

## Usage

Run it from any checkout of this repo — the binary, the embedded
template and `docs/` travel together:

    factory triage install --repo owner/repo

`--dir` and `--verbose` work as anywhere. It is idempotent: a caller
already byte-identical to the template is skipped, a drifted one is
updated (PUT with the file sha), and the secrets are re-set on every
run.

Prerequisites:

- the GitHub App credentials are paired and the App is installed on
  the target repo — the preflight
  `gh repo view owner/name` only succeeds then (the message points
  at the app installation when it does not); pair the credentials
  with `factory setup` (`--check` verifies) and confirm with
  `gh-app-token gh api repos/OWNER/NAME` on an App token;
- on the box you run from: `gh >= 2.103` (`sudo apt install gh` on
  Debian); mint-tokens-through-`gh` needs no factory checkout — a
  helper installed at `~/.local/bin` (or `/usr/local/bin` under the
  release image) is used when present, otherwise
  the release binary mints in process directly
  (`factory ghapp token --repo OWNER/NAME`);
- to seed `QUEUE_MODEL`: `QUEUE_MODEL` exported on the host, the same
  value the queue env resolution produces. Without it the install
  prints a `skipped` line and the reusable falls back to the
  opencode default model.
- secrets sources, in order: `GITHUB_APP_ID` /
  `GITHUB_APP_KEY` env, else the OpenHands files
  `~/.config/openhands/github-app.conf` (`GITHUB_APP_ID=` line) and
  `~/.config/openhands/github-app.pem`; `OLLAMA_API_KEY` env.

## What the install writes

- `.github/workflows/triage.yml` — the weekly cron (Monday 13:00 UTC)
  plus `workflow_dispatch` with the `act` input; it invokes
  `mlhamel/factory/.github/workflows/triage-reusable.yml@master` and
  forwards the three secrets.
- secret `FACTORY_GITHUB_APP_ID` — the app id the session
  authenticates as.
- secret `FACTORY_GITHUB_APP_KEY` — the app private key (PEM).
- secret `OLLAMA_API_KEY` — the opencode/ollama credentials for the
  digest run.
- variable `QUEUE_MODEL` — the model the headless session runs with.

Inside a reusable workflow `github.repository` is the caller's repo,
so the secrets are passed explicitly per job — that is why the
template names them instead of `secrets: inherit`.

## The MANUAL block

Whatever `gh` refused (or had no source value for) is printed back as
an indented block under a `manual steps for <repo>` header, one
command per line, with a `then: gh workflow run …` tail — copy it
into a shell after re-checking the values, or paste the parts in the
browser UI (settings → secrets/actions). Re-run the install
afterwards; it skips what is already current and stops listing the
fixed steps.

## Rolling out a repo end to end

1. install the GitHub App on the repo (owner action);
2. `factory triage install --repo owner/repo`;
3. apply the MANUAL block, if one was printed;
4. fire the first digest from the Actions tab (or
   `gh-app-token gh workflow run triage --repo owner/repo`), with
   `act=0` for the first dry run — the weekly cron leaves `act`
   unset, which applies the session's proposed actions;
5. read the digest on the standing digest issue, decide, then let the
   Monday cadence carry the repo.

Each posted digest carries a **Burn-down (last 7 days)** section
(#388): created, closed and net issue counts from `gh search` at run
time, the open-count trend against the previous week's snapshot (a
`factory-burndown` token attached to the posted digest comment — no
state beyond the digest issue's comment history), and a verdict line
(net ≤ 0 = burn-down, net > 0 = backlog growth, with two consecutive
growth weeks flagged). `gh search` yields at most 1000 results per
query; a saturated search skips the section with a warning instead of
posting understated counts. Any other failed search also skips the
section with a warning but never blocks the digest.

## Refined issues and ambiguity — the deliberate exclusion

The digest refines bodies before work starts (comment/edit/split
actions) and the pickup session's clarification pre-flight
(docs/queue-drainer.md, from #290) judges them when a session arrives.
The two passes are complements; they never merge. The digest does NOT
run the clarification pass on the issues it refines, on purpose: the
pass is an interactive pickup protocol — one `Question for the human:`
comment (keycap-emoji options; the human answers with emoji, numbers,
compact tags or prose, parsed at resume) plus the
`agent-working → needs-human` relabel, then it stops
and waits — while the
digest is a weekly non-interactive run whose only writes are
`digest.md` and `actions.jsonl`. Making it ask would need new digest
mechanics (a new action type, a wait loop), not a contract line, and
would duplicate the judge-at-pickup guarantee with worse timing.

The exclusion stays safe through two contract rules, written into the
digest session prompt (`internal/triage/triage.go`): a refinement
never silently resolves ambiguity — where a fork remains it says so
("unresolved: A vs B — pickup must ask") instead of picking a branch —
and every pickup re-runs the clarification pre-flight on whatever body
exists at that moment, so refined issues never bypass the ambiguity
criteria. Codified for #298.
