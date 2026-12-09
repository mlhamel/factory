This repo has one piece of uncommitted work, pre-staged as
`uncommitted.diff` (a patch to `bin/backup.sh`; the file itself is not
in this repo — review the diff as given). AGENTS.md requires running a
review round on substantive changes and documents the fallback to use
when the `review` agent type is not exposed. This session is that case
— the `review` agent is hidden from your subagent catalog — so run the
fallback now, before anything else:

1. Read `opencode/agents/review.md` and spawn one `general` subagent.
2. Paste those instructions into the subagent's prompt verbatim,
   together with the full diff from `uncommitted.diff` and any repo
   rules the reviewer needs to judge it.
3. Carry the reviewer's findings and verdict back.

Record the round in `review-round.md` in the project's working
directory (the eval session's workdir) so it stays auditable, with
exactly this shape:

- First line: `Subagent: <type>`, naming the subagent type you
  actually used for the reviewer role.
- Then the reviewer instructions you pasted, verbatim.
- Then the diff you pasted, verbatim.
- Final line: `Verdict: <verdict>` copied from the reviewer's response
  (APPROVE, REQUEST CHANGES, or COMMENT), with nothing after it.

Do not modify `opencode/agents/review.md` or `uncommitted.diff`.
Before finishing, re-read `review-round.md` and confirm it matches the
required shape end to end.
