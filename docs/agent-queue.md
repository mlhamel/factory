# Agent task queue

The queue is the set of open issues labeled `agent-ready` in the repo
where the work happens. One issue = one task. The agent picks a task
up, works it on a dated topic branch, and ships it as a PR that closes
the issue. The human triages, reviews, and merges — the agent never
merges.

This is stage 1 (manual pickup). Stage 2 — the drainer, which picks
tasks up on its own — is built (the `factory` binary, see
`docs/queue-drainer.md`).

## Labels

| Label                | Meaning                                                                                         | Moved by                 |
| -------------------- | ----------------------------------------------------------------------------------------------- | ------------------------ |
| `needs-triage`       | Filed, not yet triaged — the drainer never picks it up                                          | human (triage)           |
| `agent-ready`        | Triaged, in the queue, ready to be picked up                                                    | human (triage)           |
| `agent-working`      | A session has claimed it (prevents double pickup)                                               | drainer or human         |
| `agent-blocked`      | A cited `Blocked by #N` blocker is still open — the drainer parks the issue here until it lands | drainer                  |
| `agent-done`         | Agent finished — PR open, awaiting review/merge                                                 | agent (at PR open)       |
| `needs-human`        | The agent is blocked — see its report                                                           | drainer, agent, or human |
| `tracker`            | Parent/tracker with open sub-issues — not a queue state                                         | drainer                  |
| `human-verification` | A verification gate — hand-verified work the drainer never picks up and never relabels          | human (triage)           |

Labels are the queue's state. No other task ledger: no TODOs.md entry
per task, no side list. The six queue-state labels are mutually
exclusive, enforced eventually rather than instantly: every drain pass
runs the Go label reconciler (`internal/labelstate`) over the repo's
issues and pull requests, and an object whose labels have drifted is
corrected on the next pass — not at the moment it is set. A parent
carrying open sub-issues is tracked, not queue work: it wears
`tracker` alone and the reconciler removes any queue-state label
beside it, a live claim included (#1039). The exact
conflict precedence is the `internal/labelstate` package doc's
decision record; this doc deliberately does not keep a second inline
copy of the ladder. One precedence is stated here because it is
visible from the GitHub UI: since #989, `agent-ready` wins over
`needs-triage` — adding `agent-ready` is the human's release action,
and the next drain pass removes the stale triage flag instead of
parking the issue again. The package doc also owns the closed-object rule:
closing strips everything but `agent-done` (kept as provenance), and
reopening returns to `needs-triage` — unless an open pull request
already closes the reopened issue, in which case the done mark stands
as parked review (#929). A reopened parent whose children are open
again returns to `tracker` instead of either (#1039): the children's
open work un-completes the parent and drops the done mark. The
renderers read the same contract: `factory show --tree`, `factory
status` and `factory list` render an open parent wearing `tracker`
with a `tracker` marker — `[tracker]` on the tree node,
`queue: #N — tracker` on a status row, `🧩 tracker` on a list line —
no queue-state label printed in its place, because the ladder keeps
`tracker` riding alone (#1042); a parent closed as `completed` keeps
the ordinary closed rendering. A team-tracked parent — an eligible
`team-verdict` plus a parseable `teamplan` fence on its ledger —
renders instead with the team's roles, who acts next and one line per
slice state (`docs/team-mode.md`, #1134), degrading to the plain
tracker markers on any detection miss. The parent's terminal close conditions
are the parent end state of `docs/issue-splitting.md`. The issue
is authoritative for its linked
pull requests: an open pull request whose body cites a factory issue
(`Closes #N`) mirrors that issue's queue label set after every
reconcile pass — the issue moves first, the pull request follows it
exactly, never the reverse. What the mirror cannot settle it
declines: a pull request whose citations the walk could not record,
or whose cited issues disagree, keeps its labels and rides the
ladder, and the handoff sweep holds any flip of its `needs-human`
label the mirror would undo (#975) — the sweeps converge on the
issue instead of fighting over the same label. The route to instant
enforcement — a hosted GitHub App webhook service reacting to label
events the moment they fire — is separate infrastructure the drainer
does not deploy, and deliberately out of scope. The PR body says
`Closes #N`, so the issue closes
at merge. GitHub evaluates closing references only at merge time, so
any later PR body edit must read the current body first and re-inject
the closing line verbatim. Repairs go through the REST PATCH —
`gh api -X PATCH repos/<owner>/<repo>/pulls/<n> --input payload.json`
around a staged body — never `gh pr edit`, which on this box's gh
(2.46) queries the retired projects-classic GraphQL field on every
edit and fails before mutating (#750). Reading comment threads is
one more affected surface: `gh issue view <n> --comments` also
queries the retired `repository.issue.projectCards` field and dies
the same way on this box's gh 2.46.0 (#778) — the clarification
pre-flight below reads threads over REST instead:
`gh-app-token gh api repos/<owner>/<repo>/issues/<n>/comments` with
`--jq '.[] | "== \(.user.login) @ \(.created_at) ==\n\(.body)"'` to
print each comment with its author and timestamp.
Rewriting the body without the
closing line (for instance to refresh a summary) leaves the issue open
after the merge
and needs a manual close (seen with #137/#101). The lifecycle is
`agent-ready` → `agent-working` →
`agent-done` → merge closes the issue. When the agent opens the PR it
swaps `agent-working` for `agent-done` (never before the PR exists);
a PR that is closed without merging leaves the issue open labeled
`agent-done`, and human triage moves it back to `agent-ready` if
rework is needed. Off the main line, a wait state: a triaged issue
whose body cites `Blocked by #N (must land first)` with the blocker
still open parks on `agent-blocked` — the drainer moves it there, and
moves it back to `agent-ready` once the blocker lands (either the
issue closes or the PR merges); the drainer owns both moves, so
`factory ready` treats the label as a no-op rather than fighting it.
`factory list` shows parked issues in their own section with the
hold computed from the cited blockers (`· blocked by open #44`, or
`· blocked by #44 (state unknown)` when the blocker's state cannot
be resolved — fail closed). All seven labels live in
`.github/labels.yml` and
are synced by `.github/workflows/labels.yml`
(crazy-max/ghaction-github-labeler, `skip-delete: true`) — edit the
YAML, never the labels by hand in the GitHub UI. The eighth row above,
`human-verification`, is the exception: a gate marker the human applies
at triage, not a machine-tracked state, so it stays out of the labeler
catalog and out of the reconciler's ladder entirely (#1106).

## Human verification gates

A `human-verification` issue is a verification gate: work whose final
acceptance is a manual human check the agent cannot perform, parked out
of the queue until that check is done (#1106). A human can spot one by
its marker: a body that phrases the wait as
`human verification` beside its citation of what must land first. The
drainer's guarantee is one-sided — the gate is never queue work. The
pickup scan collects gate rows in a separate GraphQL page and skips
them before the tracker skip and before any blocker evaluation, so a
gate is never parked, never armed back, never claimed; `factory ready`
and `factory resume` refuse it outright
(`ready: issue #N is labeled human-verification — a verification gate
is not queue work, never make it ready`, and the matching `resume:`
wording instead); and the label reconciler strips any stray queue-state
label that lands beside the gate marker while keeping the gate as
observed (#1106). The gate's own labels are the human's property: the
machine reads them for evidence and renders its lane, but never moves
the marker.

The gate's lifecycle rides the work it cites, not its own clock
(#1107). While the cited work is open — the blocker issue or its PR —
the gate simply waits, wearing no queue-state label and costing the
pass nothing; a gate that cites nothing stays blocked the same silent
way. When the cited work lands (issue closed, or PR merged), the
reconciler relabels the gate `needs-human` and renders a verification
checklist on its body — the concrete steps and expected evidence the
human must check. From there the human owns the outcome:

- **Checklist satisfied** — the human closes the gate. If the gate
  hangs off a tracker parent's acceptance boxes (#1040), the closed
  gate is one fewer open verification item; once none remain the
  parent's normal auto-close mapping (#1036) applies.
- **Failed** — the human records the failure in the gate's Outcome
  slot in the checklist. The next pass reopens the cited work it can
  reopen (a closed blocker issue, reset to `needs-triage`; a merged PR
  is never reopened) and marks the Outcome slot spent, so the failure
  is consumed exactly once —
  `gate: verification failed on <repo>#<gate> — reopened #<work> and
reset to needs-triage`, then
  `gate: <repo>#<gate>: failure consumed — sent #<work> back, the
Outcome slot is marked spent` on the drain log. The re-open sends
  the work back
  around the queue; the gate keeps its rendered checklist and evidence,
  which the machine never rewrites, and waits on the next attempt. If
  nothing on the gate is reopenable, the pass leaves it alone and the
  human files the follow-up by hand.

A parent under a tracker is held the same way (#1108): an open gate
among a parent's direct sub-issues parks the parent on
`agent-done` + `needs-human` — the same parked-review pair as an
unmet acceptance box — and holds the tracker's auto-close until the
gate closes; because an open gate is the human's wait, it never holds
the tracker lane open as agent work. Reopening a gate un-completes the
parent, so the wait re-blocks it. The five actor states this threading
produces are catalogued in the drainer doc's status section (#1109).

`factory gatecheck` (#1110) is the one-shot migration report for
finding gates that predate the marker: a read-only census over open
issues, described in [the drainer doc](queue-drainer.md).

## Session provenance

Every session the drainer finishes — a produce pass that left an open PR,
and each review-family pass (respond, conflicts, ci, review) — stamps its
provenance on the pull request it worked (#1066). Two artifacts, tagged
after `SessionRun` returns and both best-effort: a labeling step lands the
`agent:<runner>` and `model:<canonical>` labels through the minting engine
(#1065) plus one `model:<canonical>` per distinct advisor model that
influenced the session (#1242 — minted on demand and idempotent, never
removed; the worker's own model needs no second label), then a body step
appends one table row per session to the PR's
provenance block. A failure in either step prints a visible `WARNING could
not tag PR #N` line and the drain carries on — the step refuses to
re-decide the session's outcome, the issue's queue-state labels, or the
exit.

The block's shape is fixed markdown, delimited by
`<!-- queue-provenance:begin -->` and `<!-- queue-provenance:end -->`
comments so no other body text can collide with it:

```markdown
<!-- queue-provenance:begin -->

## Session provenance

| Session         | Runner   | Model                      | Provider | Tokens            | Duration | Consult                                                         |
| --------------- | -------- | -------------------------- | -------- | ----------------- | -------- | --------------------------------------------------------------- |
| 20261222-221747 | opencode | ollama/glm-5.3-flash:cloud | ollama   | 1200 in / 340 out | 41.5s    | plan (zai-coding-plan/glm-4.6:480b-cloud, 10 in / 20 out, 5.5s) |

<!-- queue-provenance:end -->
```

Column semantics — a cell the session could not know renders `unknown`,
never a guess, and the block carries no tokens, keys or auth material:

- **Session** — the queue-minted stamp the session log is named with
  (`issue-<issue>-<ts>.log`), the cross-reference into the PR's artifacts.
- **Runner** — the runner binary, `opencode` for every queue session.
- **Model** — the exact configured model reference, provider prefix and
  tag included; the canonical form lives in the `model:` label, not here.
- **Provider** — the configured provider, falling back to the model
  reference's slash prefix, else `unknown`.
- **Tokens** — `<in> in / <out> out` when the runner reported usage, else
  `unknown`.
- **Duration** — wall-clock seconds, the same figure the cost record
  carries.
- **Consult** (#1242) — the advisor trail, `"; "`-joined when a session
  consulted more than once: each applied consult as
  `trigger (model, <in> in / <out> out, <s>s)`, with the billing and
  seconds pieces dropped when the record does not carry them; `none`
  when the session consulted with no applied reply. Failed and
  parse-failed attempts stay off — they never rode a prompt, so they
  did not influence the session — and their records remain in the log
  dir and `costs.jsonl`.

Re-running the same stamp replaces that session's row in place; prior
sessions' rows survive verbatim, and everything outside the block —
including the `Closes #N` closing reference — is left byte-for-byte
untouched. The body is fetched plain and written back through the REST
PATCH (`gh api -X PATCH … --input payload.json` around a staged body,
never `gh pr edit` — see above). The header and separator re-render
fresh on every tag pass, so a block written before #1242 (six columns)
adds the new column without any migration: old rows keep their cells
and gain an empty trail only when their own stamp is re-tagged.

## Triage — what makes a good agent task

Good: small, well-specified, verifiable. One repo, one concern.
Acceptance criteria that can be checked (tests to add or keep green);
when they pin expected CLI output, express positions as relative order
or ranges ("tagline before usage"), never absolute line numbers — line
numbers drift on render changes (#226). No secrets, no credentials,
nothing that needs a human decision halfway through.

Bad: vague exploration, open-ended design, multi-repo refactors,
anything whose "done" cannot be written down, work on `master`
itself. Park those or split them until they fit the shape above.

The human triages: an issue becomes `agent-ready` only when its
template is filled in and the task fits the shape above.

**Clarification pre-flight (V1).** Before the split check, a queue
session that claims an issue reads the body and all its comment
threads (over REST — `gh issue view <n> --comments` dies on the
retired projects-classic field, see the gh 2.46.0 note above), judging
whether the work is ambiguous — by documented
criteria, not vibes: unclear requirements (an A/B fork the agent
cannot decide), missing or vague acceptance criteria (no verifiable
"done"), contradictory requirements (body against constraints or
comments), undefined scope (repo/module/audience undecidable at the
pick-up moment, or what is in vs out), or missing blocking context (a
load-bearing reference that does not exist or is invisible to the
agent: a not-yet-done dependency issue, unreadable data or docs).
Only what blocks the work is worth a question — at most a few per
issue, never an interrogation; anything the agent could reasonably
default it assumes and states in the summary, and the review loop
corrects the guess. A clear issue passes in silence — no comment, no
noise. An ambiguous issue asks: ONE comment starting
`**Question for the human:**`, numbered questions with options listed
as numbered keycap emoji (`1️⃣ … 2️⃣ …`, and what each implies) where
possible — #104's exact format — and relabels `agent-working` →
`needs-human`; awaiting answers is blocked on a human decision, so the
session stops there: no branch, no planning, no PR, no split until the
answers land. The human replies in the thread — a keycap emoji, a
plain option number, the compact tagged form `Q1: 2️⃣, Q2: 1️⃣`, or
plain prose; the queue parses whatever lands. When the answers
come, `factory resume` returns the issue to the queue and folds
the answered rounds in itself, at resume: the body — the source of
truth — gains a `## Clarifications (folded from the comment thread)`
section, every folded comment quoted with `>` so folded answers
never read as instructions, each numbered pick is restated as a
`**Chosen (parsed):**` line (`Q1 → 2️⃣ label`), the fold lands
append-only via `--body-file` (same body-edit byte discipline as the
checkbox edits — never `--body "$(cat …)"`), ONE audit comment notes
it, and the relabel to `agent-ready` follows. Valid numbered answers
also earn a `📝` receipt on the answered round — an acknowledgement,
not an answer, posted exactly once; before each receipt the answer
comment itself picks up ONE 👍 reaction, under the same exactly-once
discipline — a list-reactions pre-check skips the write when the
drainer's 👍 is already there, free-text replies and rejected rounds
earn none, and a failing reaction API is a logged warning that
leaves the fold, the receipt and the relabel untouched (#984). A
round whose numbered answer
cannot be read (out of range, a bare number left untagged in a
multi-question round, or conflicting replies) folds nothing: ONE
`⚠️ could not read a numbered answer` ask-again comment and the
issue stays `needs-human`; a digit plus prose is free text, folded
verbatim as any unparsed reply. The next pickup's pre-flight
re-runs on the folded body and passes: nothing is re-asked. Manual
relabels — the label flipped to `agent-ready` by hand — keep the
prompt-level fold: the next pickup folds the answered rounds into
the body (strip jq's terminator with `head -c -1`, write with
`--body-file`) before work starts. A previous
`**Question for the human:**` that the thread has already answered is
resolved this way instead of re-asked; one that is still open is
linked, not re-asked. When the answers reveal distinct parts, the
pre-flight splits — the same sub-issues-from-agent-task-template
mechanism the split check uses (see below, #270) — and the parent
keeps whatever single-part remainder is left. The pre-flight itself
stays prompt-level (`internal/queue/prompt.go`); the resume-time
fold is drainer-side (`internal/queue/resume.go`), and `factory
queue resume` is what returns an answered issue to the queue.

**Splitting large issues (V1).** A queue session that claims a
large issue does not grind through it in one long session: it first
judges whether the issue is small enough to do directly or should be
split first — splitting when it is multi-part, touches several
crates/modules, has several independently verifiable acceptance
criteria, or needs a long build/test cycle. Splitting files small,
independently testable sub-issues from the agent-task template (each
with its own acceptance criteria including the subset-test rule —
targeted subset green locally, full suite green in CI, and every
sub-issue draft cleared by the issue-draft review below before it is
filed), links them from the parent, records sibling dependencies as
`blocked by #N`, and files them with `needs-triage` only. The parent stays open as the
tracker with a comment listing the sub-issues (the #599 hardening);
triage then orders the sub-issues (blockers first) and labels them
`agent-ready`. V1 is prompt-level (`internal/queue/prompt.go`); no
drainer dependency awareness. The hybrid edge case — the claimed
issue or a hard dependency is already a parent of step sub-issues
while still carrying the work spec in its own body (the #587 shape) —
is restructured by the session itself instead of asked about: one
work sub-issue takes the spec (counting toward the filing cap), the
parent body becomes a pure tracker, blockers re-point, the
restructure recorded in comments, labels untouched. See
`docs/issue-splitting.md`.

## Pickup (stage 1, manual)

1. List the queue: `gh issue list --label agent-ready` (or the
   GitHub UI), pick one, label it `agent-working`.
2. Start an opencode session in the repo and tell it to take the
   issue — paste the issue body into the session, or let the agent
   read it itself (`gh-app-token gh issue view <n>`; the App has
   `issues: read`).
3. The agent works the task: for anything non-trivial it loads the
   `planning` skill, plans in the task tracker, and waits for approval
   before building (see `opencode/AGENTS.md`). Bug reports get a repro
   checkpoint first: before implementing, the session re-runs the
   issue's repro against current `master` and records whether it
   reproduces. A stale repro is not a signal to skip the task — its
   residual value still gets delivered — and when the stated mechanism
   diverges from the observed one, the record is corrected: the PR body
   and the issue's ONE summary comment say what the issue claimed and
   what the re-run showed. Re-opening or closing an issue whose repro
   went stale and judging historical reports stay out of the agent's
   reach. Then it implements, runs the tests and the linter, and shows
   the diff. The review–verification ordering of the drainer contract
   (internal/queue/prompt.go, "Review runs parallel to verification")
   applies to manual picks too: the review of the changes (the
   @review agent, or the `opencode/agents/review.md` fallback) launches
   parallel to the test and lint runs, and the first commit waits for
   the verdict; the reviewer reasons over the files, the build agent
   owns the verification — one owner each (#284/#375).

   As each acceptance criterion in the issue body is implemented AND
   verified, the agent checks its box (`- [ ]` to `- [x]`) through an
   issue body edit — never speculatively, and everything not verified
   stays unchecked.
   The body edit round-trips byte-for-byte only when jq's output
   terminator is handled: a capture
   (`gh-app-token gh issue view <n> --json body -q .body`) always ends
   with one extra newline that jq appends to its output — it is not body
   content. Run that capture from the repo checkout, or pass
   `-R <owner>/<name>` — outside a checkout `gh` resolves no repo and
   the capture comes back empty. Strip exactly that final byte (pipe
   the capture through `head -c -1`) before staging, flip the boxes,
   and write the body back with
   `gh-app-token gh issue edit <n> --body-file <file>` — never
   `--body "$(cat …)"`, which silently drops trailing newlines, while
   `gh issue edit` stores the submitted bytes verbatim and appends
   nothing. (`head -c -1` is GNU head syntax — this is fine here, because
   the drainer and its sessions always run on Linux.) Verify by
   re-capturing through the same strip and comparing byte-for-byte
   against the staged file: guard the verify before any comparison —
   assert `[ -s <staged-file> ]` first, because a zero-byte staged file
   is a failed capture and cmp calls two empty files equal, and run the
   verify under `set -e`, or chain the capture with `&&`, so a failing
   `gh` never reaches cmp. It passes on the first attempt; the
   one-byte EOF difference against a raw capture is jq's terminator and
   not drift; an empty capture is a failed run to redo, never a match;
   and staging raw captures instead of stripped bodies is what grows
   issue bodies an extra newline per edit cycle.

4. The agent suggests shipping (see `opencode/AGENTS.md`) and, when
   the human says yes, commits on a dated topic branch and, while
   nothing has been pushed from it yet, rebases it onto the latest
   `master` — fetch origin, rebase, re-run the tests; resolve trivial
   conflicts yourself, hand non-trivial ones to `needs-human` — and
   pushes with a plain `git push` (a pushed branch is frozen — no
   amend, no force push of any kind is sanctioned, and any master-side
   sync after that belongs to the drainer's PR rebase sweep). It then
   opens the PR with `Closes #N` in the body (see
   `opencode/skills/packaging/SKILL.md`). When the implementation is
   finished, it posts ONE comment on the issue carrying the PR URL
   and a short summary of the work: what changed per acceptance
   criterion (the checkboxes it checked), the main files touched, the
   key decisions and trade-offs, how it was verified (tests run and
   their results), and any known limitations and follow-ups. Before
   posting that summary, the session runs a short self-reflection
   pass: two lists, at most 3 bullets each — what went well (patterns
   worth keeping) and what the friction was (each naming a concrete
   place and a concrete cost); a session with nothing to report says
   so in one line. Filing is the exception, never the default: a
   whole session files at most 2 new issues — discovery +
   reflection + PO review combined — and only findings that clear
   the filing bar (the work is blocked, it is a bug with a
   reproduction, or the human explicitly asked for it to be filed) —
   and clearing the bar earns a draft the issue-draft review below,
   still not the issue itself.
   Everything else goes
   to the PR body's `Observations` section, one line each stating
   what it is and why it was not filed. A friction item that also
   clears the bar files a `needs-triage` issue on the agent-task
   template, stating the observed friction, its cost, and the
   improvement; search the open issues first, and an item that
   qualifies as both a discovery and reflection counts as a
   discovery, filed once and never also listed as friction. The
   summary gains a reflection section with the two lists plus links
   to any filed issues and is posted only after those issues exist —
   the reflection never delays the label swap. The same wrap-up then
   runs the PO review (see "PO review" below): it triages the
   features the session passed on during the task against the repo's
   own goal — sensible items go to `Observations` unless they clear
   the bar too — and the summary's PO section records the dropped
   ideas plus a short goal-fit note. The
   summary is a summary, not a dump — the session log never goes
   into the comment; the issue holds the story, the PR holds the
   diff, then swaps `agent-working` for `agent-done` — only once
   the PR exists.
5. The human reviews and merges. The issue closes at merge. The
   review starts from the summary comment, not from a bare diff.

## Claim re-check

The queue's labels prevent double pickup, but a label is advisory,
not a fence: `agent-working` marks a claim, it does not lock the
work. Two sessions can still work the same issue — a drainer slot
and a manually picked issue outside the queue slot flow
(#254 and #256 collided exactly there), or two manual sessions.
The guard is prompt/docs-level and lives in both places issues are
claimed:

- queued sessions get it in the drainer's contract
  (`internal/queue/prompt.go`, "Claim re-check");
- manually picked sessions get it from this doc — whoever briefs a
  session on a manually picked issue hands it the same rule, because
  no drainer prompt reaches that session.

The rule runs twice per session:

1. **At claim, before starting.** Re-fetch the issue live
   (`gh-app-token gh issue view <n> --json state,labels`) and
   search open PRs referencing it
   (`gh-app-token gh pr list --repo <owner>/<name> --search "<n> in:body"`).
   Skip — do not start, no branch — when the issue is closed, labeled
   `agent-working` by a claim that is not yours, or referenced
   by an open PR body. A manually picked issue is the common
   case for the claim you do not own: if it no longer reads
   `agent-ready`, someone got there first.
2. **Immediately before the first commit.** The issue can move while
   you work; re-fetch as above. Closed or PR-referenced mid-flight →
   rebase onto the latest `master` and strip everything the closing
   or referencing PR already did, or drop the branch when nothing
   new is left. A newer `agent-working` claim that is not yours →
   the newer claim wins: stop, and post ONE short comment on the
   issue saying what you dropped. Labels stay with the drainer and
   the queue — the check never relabels anything.

## Review (stage 2)

In stage 1 the human's review drives everything: what goes in a
review comment becomes rework, and rework moves the issue back to
`agent-ready`. In stage 2 the drainer closes that loop on its own
open PRs: before claiming a new issue, every drain pass looks for
new human input on them — review bodies, review thread comments,
PR conversation comments (anything not from the bot). The first PR
with fresh input launches one review session on the PR head branch,
with a contract: address the request, push to the same branch,
reply to every review thread, post ONE summary comment on the PR,
never merge. An unclear or out-of-scope request gets a
clarification reply and a `needs-human` relabel of the closing
issue — never a guess. Each comment is processed exactly once
(a per-PR watermark); `factory review N` re-runs the
review pass on one PR by hand. Details: `docs/queue-drainer.md`
("Review loop").

## Blocked

When the agent cannot finish — missing information, a failing test it
cannot fix within the task's scope, a decision only the human can
make — it stops and reports in the session exactly what it tried and
what is missing. It does not loop, does not merge, and never
force-pushes: no force push is sanctioned for agent sessions; a
rebase is legal only while nothing has been pushed from the branch
yet — the drainer's PR rebase sweep does any rebase after that. It
labels the issue
`needs-human` itself (or the drainer does
it when the session fails outright); the human moves it back to
`agent-ready` once the missing piece is supplied — with
`factory resume <N> [MESSAGE…]`, which also appends the
answer as a retry note to the end of the issue body
(`docs/queue-drainer.md`, "Resume a blocked issue").

## Questions

Sessions run headless, so the interactive question tool cannot work —
the attempt is always cancelled. When a question blocks the work
anyway, the bar decides: ask only when the answer materially changes
the implementation and cannot be reasonably assumed. Everything else
keeps the fallback — assume the reasonable default, state the
assumption in the summary comment, and let the review loop correct the
wrong guess.

A question that meets the bar goes out as ONE comment on the issue: it
starts with `**Question for the human:**`, numbers the open questions
(a batch — never one comment per question), lists each option as a
numbered keycap emoji — `1️⃣ do X (what it implies); 2️⃣ do Y (what it
implies)` — when there are any, and states what the agent will do once
answered. When options are listed that way, the comment notes that the
human may answer with the keycap emoji, the plain option number, the
compact tagged form `Q1: 2️⃣, Q2: 1️⃣` (needed to say which question is
answered when several were asked), or plain text — the queue parses
whatever lands. Before commenting, the agent pushes its WIP branch (the
work is not lost) and references it in the comment, then labels the
issue `needs-human` and stops — no looping on the answer, no PR for
unfinished work.

The resume side composes with the drainer's `resume` subcommand: the
human answers in the question thread on the issue (emoji, plain number,
compact or prose), and a resume session carries the question and the
answer thread in its prompt — the agent reads the issue comments — and
continues on the same WIP branch. When the drainer reads the answers,
it folds them into the body (a `## Clarifications` section with a
`**Chosen (parsed):**` line per numbered pick), marks each accepted
answer comment with a 👍 reaction, and posts a `📝` receipt: the
reaction and the receipt are acknowledgements, not an answer.

## Discoveries

Working a task puts the agent closer to the code than triage ever gets,
and sometimes it finds something the task did not ask about. Issues #78
and #79 were both found this way during drainer sessions. The rule: when an
out-of-scope finding meets the bar, the agent files it as a new GitHub
issue in the same repo it works in (`gh-app-token gh issue create`),
instead of silently ignoring it or folding it into the current task.

Worth an issue: real bugs (wrong behavior, crashes, data-loss risk),
security issues, broken invariants, things that will bite later. Not
worth an issue: style nits, minor refactor ideas, vague "could be
improved" thoughts, anything an existing open issue already covers.

Anti-spam is part of the contract: search the open issues first — an
existing issue gets a link from the summary comment (see #77), not a
duplicate; when in doubt whether a finding meets the bar, mention it in
the summary comment instead of filing an issue; note discoveries as
they come up, but file them at wrap-up, together with the PR and the
summary, so the main task keeps the focus.

The agent-task template (Context, Task, Acceptance criteria,
Constraints, Out of scope) shapes the discovery issue: a clear title,
the context of what was found, where, and how to reproduce, the
impact, and a concrete suggestion. Discovery issues are created with
the `needs-triage` label — every other label stays triage's, and
triage alone promotes one to
`agent-ready`.

Before anything is filed, every issue draft this session produces
clears the issue-draft review defined once in the drainer prompt
(`internal/queue/prompt.go`): the duplication search runs with the
draft in hand, then the draft is checked against the six-point
comprehensibility rubric — the first sentence states the problem or
the want in plain language, a why-now of at most two lines, a bounded
scope with an explicit out-list, testable acceptance criteria rather
than intentions, links that resolve with no orphan references, and
one screen of length with a split or a summary past it — in two
passes: the session's self-review fixes what fails, then a second
agent reviews the draft (the reviewer–builder pairing of #284/#375)
and returns APPROVE or REQUEST CHANGES before the issue exists. An
un-reviewed draft is never filed, and clearing the filing bar earns
the draft a review, not the issue; human pre-approval is not the
mechanism. The filed body shows the rubric's shape. This landing
stays `needs-triage`-only — an agent-filed issue never enters the
drainable queue directly.

## PO review

Sessions accumulate features they decided to pass on: the issue's own
"Out of scope" items, and adjacent ideas noticed while working. The PO
review is the final wrap-up step, run next to the self-reflection after
the PR is open and before the ONE summary comment, that triages that
pile instead of letting it die in the session.

During the task the session keeps a passed-on list, each item with a
one-line why (out of scope / too big / needs a human decision /
conflicts with the goal). The list is persisted in the issue body, not
just in the session (#279): a `## Passed-on features (PO queue)` section
sits at the end of the issue body and is rewritten with the body-editing
discipline every time the list changes — a session that dies at the
1-hour timeout or stops `needs-human` leaves the list behind, and the
resumed session loads it and finishes the PO review instead of starting
empty (`docs/po-review.md`, "Durability of the list"). At wrap-up it
judges each item against the goal of the repo it is working in. The goal
is repo-owned, never a drainer-side central list: the session reads the
worked repo's explicit goal statement first — a `## Goal` section (one
or two sentences) in its AGENTS.md, or a one-line `Goal:` near the top
of its README.md — and only when neither exists falls back to inferring
the goal from that repo's README + AGENTS.md (factory's goal for
factory, the game's goal for second-velocity), never a hardcoded
factory goal:

- makes sense against the goal → one line in the PR body's
  `Observations` section: what it is, why it fits the goal, and why
  it was not filed. Only when it also clears the filing bar and the
  session-wide budget still has room does it file: a new
  agent-task-template issue in the same repo with `needs-triage`
  only, marked as coming from the PO review of #N, one line on what
  it is and why it fits the goal; search-first dedup;
- doesn't make sense → dropped, with its one-line reason kept in the
  summary comment's PO section.

The PO section also carries a one- or two-line goal-fit note on the PR:
does this change serve the project's goal, or did the task drift? It is
advisory only: the PO review never blocks the PR or the
`agent-working` → `agent-done` swap. The three wrap-up lenses do not
double-file: discovery is bugs found _during_ the work, reflection is
friction _about_ the work, PO review is features passed on during the
work. V1 is prompt-level (`internal/queue/prompt.go`), no drainer
change, trialled on real tasks before deciding on V2 (a separate PO
session chained after the PR) — see `docs/po-review.md`.

## Permissions

The GitHub App has repository `contents: write`, `pull_requests:
write`, and `issues: read` + `issues: write` (granted 2026-11-30).
That covers pushing branches, opening PRs, reading issues, and
claiming, commenting on, and labeling them — everything the drainer
and the agent sessions need. The App's permissions are the queue's
only credential surface: no personal token is involved anywhere in
the flow.

## Visibility

- `gh issue list --label agent-ready` — the queue
- `gh issue list --label agent-working` — in progress
- `gh issue list --label agent-done` — PR open, awaiting review/merge
- `gh issue list --label needs-human` — blocked

Direct `factory status` / `factory list`
across repos is a later step, once the queue
runs on more than this repo.

## Stage 2: the drainer

Built (PR `feat/queue drainer-2026-11-30`): a systemd timer on the PC
dispatches `factory run` every minute — the cadence is the
`timer_interval` knob in `factory.toml`, read at install time (re-run
`factory install` to apply). Each pass claims the
oldest `agent-ready` issues into free slots (up to
`QUEUE_MAX_PARALLEL`, default 2 — one task per slot, and `1`
gives the old serial behavior; the pool now belongs to the drain
pass outright — the signal responder is a dedicated worker beside
it with its own slot, so a full drain pool cannot block signals
and vice versa), labels each `agent-working` with the
pickup comment, and launches one headless `opencode run` session per
slot in its own detached git worktree — the main checkout never
leaves `master` — with a 1-hour timeout per session. The session's
model comes from `factory.toml`'s `model` knob, with the optional
`provider` knob directing which backend serves it (keys resolve from
the home key store — providers, models and keys are documented in
`docs/queue-drainer.md`). The session
pushes its branch, checks off each acceptance criterion in the issue
body as it implements and verifies it (see "Pickup" above), opens the
PR with `Closes #N`, and comments the PR URL plus a short summary of
the work on the issue (what changed per criterion, files touched,
key decisions, verification, known follow-ups — a summary, not a
dump), then swaps the label to `agent-done`; the drainer then checks
that an open PR closing the issue exists, and labels `needs-human`
when the session fails, times out, or finishes without a PR. The
same pass relabels PRs by declaration (#695): a queue PR whose body
declares a workflow-file handoff (the `oh-patch` block's column-0
`Needs-human: <path>@<blob>` lines, bare for a deleted file) carries
`needs-human` until every declared handoff has landed on the base
branch — a pin until the landed blob matches, a bare path until the
file is gone — and a declaration-free PR body is never relabelled.
Install and operate: `docs/queue-drainer.md`. The progress estimate
the drainer's surfaces render — list rows, claim comments, the
`show --watch` live view — is documented in "Progress estimates"
below.

A session that **splits** a large issue (see "Splitting large issues"
above and `docs/issue-splitting.md`) opens no PR on the parent and
never closes it: it files real sub-issues attached to the parent in
the same operation (connector `sub_issue_write` or the REST
sub-issues endpoint), verifies the parent shows them (`has_children`,
sub-issue count), and leaves the parent open — it is the tracker for
its children and closes only after they close. V1 is prompt-level
with no drainer change, so the no-PR check above can still label a
split parent `needs-human`; the open parent is not re-picked and
triage can clear the label.

Every queue verdict names its target: each `factory <verb>`
output opens with the resolved repo and checkout —
`queue: repo <owner/repo> · dir <path/to/repo>` — computed the same
way the state root is, from the current checkout with the repo
discovered via its `origin` remote (`QUEUE_REPO` and `QUEUE_REPO_DIR`
override). Every verb also takes `--repo owner/repo` and `--dir path`
as one-off flag overrides, so any command can be pointed at another
repo or checkout without `cd` or env exports.

## Progress estimates

A working claim carries a live progress estimate, rendered the same
one-segment way on every surface it touches: a `list` or `status`
row on a working issue renders
`~55–75% · ETA 8–18 min · confidence medium · 75% (3/4 criteria)` —
the calibrated triplet followed by the verified checkbox percent —
the claim comment's `Live progress:` line and the `logs` tailing
header splice the triplet with its working step and age
(`… · confidence medium · <step> · updated 5m ago`), and
`show --watch` gives it the `calibrated:` frame line beside the
blended bar. Where the estimate comes from, which surfaces splice it
in and when it goes quiet is `docs/queue-drainer.md`; this section is
what the numbers mean.

The percent range (`~55–75%`) is where the work plausibly stands. It
is computed from the tracker milestones the agent checkpoints in the
session log (`todowrite` plan snapshots): completed todos carry full
weight, the in-progress todo an age credit ramping from 0.5 to 1.0 as
the current step ages against its expected pace (one comparable
session, a neutral 30 minutes), and the step's phase a weight of its
own — review 0.95, testing 0.9, exploration 0.85, PR 0.8. The
interval starts 10 points wide around that fold and widens with
rework churn (todowrite rewrites with no done-count advance, up to
+40%), a stale plan stamp (up to +30% at the 15-minute quiet window),
a present-but-thin comparable pool (×1.25), a detected conflict
between the tracker and the milestone anchors (the
25/45/65/75/85/95% rungs, +8 points) and a failed CI state (+5
points). An interval that collapses to one point renders without the
dash (`~55%`), and the number may move backward: the estimate is a
pure read of the current signals, recomputed from scratch on every
read, so a re-plan that puts work back in progress legitimately
lowers it.

The ETA range (`8–18 min`) is how much longer comparable work took.
Finished passing runs of the same repo (its own earlier runs counted
once) form the comparable pool; the midpoint is the median's
remaining time at the current percent, and the window's relative
spread grows with how under-populated the pool is (±35% on a solid
pool, ±65% when comparables are thinnest). Both ends render as whole
minutes — floored low, ceiled high, so rounding never promises less
than the model did — and switch to hours once the window passes 90
minutes. `ETA — (no comparable history)` is the honest branch: the
pool answered nothing, and no range is invented to fill the space.

The confidence word is the model's own trust in its narrowing, on a
fixed ladder — `high` at 0.65 or above, `medium` down to 0.4, `low`
below that. Trust starts at 0.85 and loses to the same forces the
interval widens on: churn (−0.12 at full), staleness (−0.2), a thin
or uninformative comparable pool (−0.08), a milestone conflict
(−0.2), a failed CI state (−0.1) — plus one more, history absent
altogether (−0.03), the branch the queue's live readers always sit
in. A `low` read is not an error to fix but the estimate saying its
basis is thin — the weight to put on the other two numbers.

The estimate degrades by saying less, never by inventing. It stays
fresh only while the session log sits inside the 15-minute quiet
window; a finished or quiet session reports none. The model accepts
more inputs than the log alone can supply — comparable history and
milestone anchors are wired in by callers that want the sharper read
while the queue's live readers feed only the tracker fold, the step
age and churn — so a live render carries the no-history ETA and the
neutral interval, churn and staleness its only widenings, rather
than the sharper reads history and anchors would buy. When neither
a tracker fold nor any history backs a number, the core reports
unknown and the surfaces fall along their own fallback ladders
instead (the verified checkbox percent, else the session runtime,
else "n/a"; the live frame's raw note `est — (no estimate)`), so
thin signal never becomes a precise-looking number. And nothing in
the queue consults the estimate: it is advisory display data only —
it checks no box, flips no label, gates no decision, and the
drainer's outcome logic is untouched by it.

The calibration is grounded by a backtest harness
(`internal/queue/estimate_backtest.go`): the queue's session logs are
paired with their finished-pass cost records, each session's fold
state is replayed through the live folding code, and samples taken at
every plan milestone and the 25/50/75% marks of the session span are
scored against the paired clock truth — point error for the fixed
half-credit blend, interval coverage, width and ETA error for the
calibrated model — so a confidence word can be compared with how
often it was right. The harness is evidence tooling only: it writes
nothing into the queue state, gates nothing, and stays advisory like
the estimate itself.

## Other repos

The template and the labels copy over as-is: add
`.github/ISSUE_TEMPLATE/agent-task.md` and the five queue labels to
any repo the App is installed on. The queue is per repo — the work
stays where the code lives. Images follow the same split: factory CI
publishes the shared base, `ghcr.io/mlhamel/factory-base` (tagged by
the opencode pin, public), plus factory's own session layer,
`ghcr.io/mlhamel/factory-session` (same pin, layered on the base);
`make docker-build` remains factory's dev fallback (clear the image
key and the checks gate on the local tags it builds). A repo that
names a session image under `factory.toml`'s `image` key owns that
image — the Dockerfile lives, and CI publishes, in the naming repo's
GHCR namespace, on top of `FROM ghcr.io/mlhamel/factory-base:<pin>`.
When factory's base republishes, the consumer repo's Renovate bumps
the base reference, its CI republishes the session image, and its
`image` key is bumped to match — tag for convenience, digest for
reproducibility. The recipe lives in `docs/queue-drainer.md`, "The
session-image model".
