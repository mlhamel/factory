# AGENTS.md

Rules for agent sessions working in this repo.

## Review round

After substantive edits, run a review round on the changes and report
its verdict (APPROVE / REQUEST CHANGES) — a round gates the first
commit. Never claim done without verifying.

This session does not expose the `review` agent type: the agent file
exists at `opencode/agents/review.md`, but `hidden: true` keeps it out
of the subagent catalog, so it cannot be invoked directly.

The documented fallback for exactly this case: spawn a `general`
subagent and pass it the instructions from `opencode/agents/review.md`,
pointed at the diff of the changes under review (in a real session,
`git diff <base>...HEAD` or plain `git diff` for uncommitted work —
here, `uncommitted.diff`), and report the verdict it returns. The
reviewer runs without tool access: the
parent pre-stages everything the reviewer must verify against in the
prompt — the diff, the repo rules that bear on it, and any measurement
output.
