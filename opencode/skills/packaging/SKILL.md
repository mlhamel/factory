---
name: packaging
description: End-of-task shipping protocol — when a task's work is committed and verified, end with one exact copy-paste command block that pushes the topic branch and opens the PR with a diff-accurate description. Load it whenever the user asks to ship, push, or open the PR, or at the end of any task that produced commits. Skip it for pure Q&A, read-only reports, and work that is not committed yet.
---

# Packaging — end every task with the shipping block

The last artifact of a shipping task is not a summary. It is one exact,
copy-paste-able bash block: push the branch, create the PR, description
included — grounded in what the diff actually contains, not in what the
plan promised.

## When

Produce the block at the end of every task that produced commits, and the
moment the user asks to ship, push, or open the PR. Ship nothing for pure
Q&A, read-only reports, and uncommitted work — a block without a branch
to push is theater.

## The block — one fence, two commands

Emit exactly one bash fence containing:

1. `git push -u origin <branch>` — the dated topic branch
   (`<type>/<slug>-<YYYY-MM-DD>`) the work lives on.
2. `gh pr create --base <base> --head <branch> --title '<title>' --body-file - <<'EOF' … EOF` —
   the full description is piped to stdin. `gh` accepts `--body-file -`,
   so there is no temp file and no separate edit step.

The whole block, in shape (indented, not fenced, so this file itself
stays paste-safe anywhere):

    git push -u origin feat/<slug>-<DATE>

    gh pr create --base master --head feat/<slug>-<DATE> \
      --title '<what shipped, with `code` names in it>' \
      --body-file - <<'EOF'
    ## What & why
    ...
    EOF

- Title in single quotes, always — titles embed backticks, and double
  quotes would try to execute them.
- `--base` and `--head` spelled out explicitly; never let `gh` guess.
- Nothing else rides in the block: no `cd`, no commentary lines, no
  follow-up commands. The user runs it verbatim.

## On a machine wired with the GitHub App

On a machine wired with the GitHub App (opencode on the host, or a queue
docker session), the agent runs the block itself — and `gh` needs the
App token, not the human's stored auth: prefix the PR command with the
helper, `gh-app-token gh pr create …` (it mints a fresh token per call).
`git push` needs no prefix — the helper is the git credential helper.
The block handed to the human for his own machine keeps plain
`gh pr create`. If App auth fails, say so and hand the block over
unchanged; never fall back to plain `gh` on the agent machine.

## The description — written against the diff

Read the real changes first (`git diff <base>...<branch> --stat` plus the
interesting hunks). Structure:

- `## What & why` — the problem and the fix, in two sentences.
- One section per changed area: file with (+N/-M), the concrete behavior
  change (four-space-indented code blocks for diagrams or tables).
- `## Tests` — exactly what was run and the results, honest about
  failures and about which failures are pre-existing (verify against the
  base branch, not from memory).
- A trailing commit list of short SHAs.

Hard rule: NO triple backticks inside the heredoc. Fenced code inside the
body collides with every fenced block the command travels inside — chat
renderers, agent transcripts — and breaks markdown escaping on the way
through. Indented code blocks and plain sentences are safe.

## Workflow-file handoff

Trigger: the diff touches `.github/workflows/*` and the branch is ready
to push. The Muse GitHub App cannot push workflow-file commits (GH006
403 — see `docs/github-app-opencode.md`, section "Workflow-file handoff
(GH006)"). The steps:

1. Commit and push the non-workflow files normally — the block above
   applies unchanged.
2. Keep the workflow-only commit(s) local on the branch. Do not try to
   dodge the refusal — no removing files from the commit to sneak the
   rest through.
3. Run `opencode/bin/oh-patch <branch> [--base <ref>]
[--patch-only]` — it prints a ready-to-paste handoff block for the
   PR body.
4. Relay that block verbatim into the PR body's opening comment, near
   the top — from the helper's redirected stdout, not selected off an
   interactive TTY run (the banner would ride along).
5. Tell the human in the PR that the workflow change ships only via
   this handoff — the PR must not be expected to be fully green on CI
   until they apply the patch.

The helper emits one markdown fragment: a
`## ⚠ Workflow-file changes — human handoff required` heading, why the
agent cannot push the commit(s) itself, a human checklist with
checkboxes — apply the patch from a real clone, push, watch CI go
green — and the applyable patch in one fenced code block tagged
`diff`. It also emits one column-0 `Needs-human: <path>` line per
handed-off workflow file (with the branch-side blob sha when the
file still exists there). Those lines are the declaration the queue
drainer keys the PR's `needs-human` label on and clears once every
declared blob lands on the default branch — relay them verbatim,
never edit or drop them.

Contract: `opencode/bin/oh-patch <branch> [--base <ref>]
[--patch-only]`, default base `master`, the handoff block on stdout,
and a non-zero exit with a stderr message when the range has no
workflow changes.

That fenced block is the single sanctioned exception to the
no-triple-backticks hard rule above: relay it from the helper's stdout
— cat it into a `--body-file` or paste it in the GitHub editor — never
hand-typed into a heredoc.

## Keeping the block honest

- Ship only after verification passed and the tree is clean.
- If part of the branch already landed (an earlier PR merged the head
  commits, upstream moved), the open PR's diff is only the remainder —
  rewrite the description to the remaining diff. Deliver the rewrite
  with the REST PATCH fallback, never `gh pr edit`: this box's gh
  (2.46) queries the retired projects-classic GraphQL field on every
  edit and fails before mutating (#750); the same retired field also
  breaks `gh issue view <n> --comments`, so read issue comment
  threads over REST as well (#778 — `docs/agent-queue.md` documents
  the one-liner). Fetch the current body
  (`gh pr view <number> --repo <owner>/<repo> --json body -q .body`),
  strip jq's one terminator byte (`head -c -1`), stage the corrected
  body in a file, wrap it byte-exactly as a payload
  (`jq -Rs '{body: .}' body.md > payload.json`) and patch it back:
  `gh api -X PATCH repos/<owner>/<repo>/pulls/<number>
--input payload.json` (the `-f "body=$(cat body.md)"` one-liner also
  lands but command substitution drops all trailing newlines).
  Re-inject the `Closes #N` line verbatim — GitHub evaluates closing
  references only at merge time (#137/#101). A description that
  narrates commits the PR does not contain is wrong history.
- No credentials to push? Say so plainly and hand over the block
  unchanged; the user runs it on a credentialed machine.
