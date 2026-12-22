- `678d27b` — a claimed drain pass leaves its session transcript on the
  GitHub issue for every outcome (issue #1064): the drain endings (`pr`,
  `error`, `timeout`, `stalled`, `needs-human`), a startup failure before
  the session ran (`startup-error`), and a wedge between the session and
  the outcome record (`scan-error`), each attaching the session log as
  `Agent session log <stamp> (<outcome>)` — outcome-suffixed, so the
  artifact name alone tells a failed pass's ending. A session whose log
  is empty or missing attaches a bounded diagnostic bundle instead
  (`Agent session diagnostic <stamp> (<outcome>)`, a `.diag.md` beside
  the log naming the issue, outcome, stamp, runner trio, log state,
  launcher error and stall class) rather than an empty attachment.
  Failure comments — drain passes and review passes alike — cite the
  artifact first (name, artifact number and a `gh issue artifact
  download` command when one came back) with the local log path the
  secondary note, so a failing pass is diagnosable from the issue alone,
  no SSH or local log archaeology. Review passes attach under the same
  contract (`startup-error` bundles included); a review task whose PR
  closes no issue attaches nothing. A failed upload only warns on the
  journal — labels, retry accounting and the already-decided outcome
  never move.
