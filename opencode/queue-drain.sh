#!/usr/bin/env bash
set -euo pipefail

# @help-begin
# queue-drain.sh — the agent task queue drainer (stage 2). A systemd timer
# runs `queue-drain.sh run` every 5 minutes on the PC: it takes the
# oldest issue labeled `agent-ready`, claims it (`agent-working`), and
# launches one headless `opencode run` session for it — one task at a
# time, behind a lock, with a timeout. The agent session pushes its
# branch, opens the PR with `Closes #N`, swapping `agent-working`
# for `agent-done` the moment the PR is open and comments the PR URL plus
# a short summary of the work on the issue; the issue closes at merge.
# The drainer listens back: each pass checks the open queue PRs for NEW
# human review input — review threads, review bodies, PR conversation
# comments, anything not from the drainer's bot user — and, when there
# is new input, runs one review session that checks out the PR head
# branch, fixes the code, pushes to the same branch, and replies to
# every review thread. The newest input seen per PR is remembered in
# review-state.json, so a comment is addressed exactly once; a manual
# `review N` reprocesses every human input on that PR and doubles as
# the retry handle.
# The drainer never merges, force-pushes only with --force-with-lease
# when it rebases an open agent-done queue PR onto the latest default
# and never re-labels anything except to `needs-human` — when a
# session fails or finishes without opening a PR, when rebasing an
# open PR hits conflicts, and when it reaps a stuck claim: an
# agent-working issue with no live session whose newest log (or, with
# no log, its claim comment) has been quiet longer than
# QUEUE_DRAIN_REAP_STALE_MINUTES, default 120 minutes.
#
#   opencode/queue-drain.sh run        one drain pass (what the timer runs)
#   opencode/queue-drain.sh status     timer state + queue counts (report, always exits 0)
#   opencode/queue-drain.sh list       one row per working/done/broken issue (report)
#   opencode/queue-drain.sh logs [N]   tail -f the newest (or per-issue) session log
#   opencode/queue-drain.sh show N     what the drainer knows about issue N (report)
#   opencode/queue-drain.sh review N   re-run every human review input on open PR N (manual)
#   opencode/queue-drain.sh respond [--watch]
#                                      the signal responder (mirror of the
#                                      Go verb): one listen pass over the
#                                      open queue PRs, review-comment
#                                      signal only — conflicts and CI run
#                                      in the Go drainer; --watch loops
#   opencode/queue-drain.sh clean      list stuck claims (reap only with --apply)
#   opencode/queue-drain.sh install    moved: make queue-drain-install
#   opencode/queue-drain.sh uninstall  moved: make queue-drain-uninstall
#   opencode/queue-drain.sh respond-status
#                                      the responder service state (report)
#   opencode/queue-drain.sh --help     this help
#
#   install/uninstall live in the Go drainer now: make queue-drain-install
#   (per-repo units opencode-queue-drain@<repo>, run without a build). The
#   signal responder ships the same way — make queue-drain-respond-install
#   creates unit opencode-queue-drain-respond@<repo> (opt-in, off by
#   default) and queue-drain-respond-status/-uninstall round it out;
#   respond-status is the only responder subcommand this script keeps
#   alongside respond itself.
#
# Knobs (env): QUEUE_DRAIN_REPO overrides the repo (default: parsed from
# the checkout's origin remote); QUEUE_DRAIN_REPO_DIR overrides the
# checkout the agent works in (default: this repo); QUEUE_DRAIN_TIMEOUT_SECONDS
# caps the agent session (default 3600); QUEUE_DRAIN_MODEL passes -m to
# opencode run (default: opencode's configured model);
# QUEUE_DRAIN_LOCK_FILE (default ~/.local/share/factory/queue-drain.lock);
# QUEUE_DRAIN_LOG_DIR (default ~/.local/share/factory/queue-drain);
# QUEUE_DRAIN_GH_APP_TOKEN (default ~/.local/bin/gh-app-token);
# QUEUE_DRAIN_REAP_STALE_MINUTES (default 120) is how many minutes a
# claimed issue's newest log — or claim comment, with no log — may sit
# quiet before the claim counts as stuck;
# QUEUE_DRAIN_REVIEW_STATE_FILE (default <LOG_DIR>/review-state.json)
# remembers the newest review input already processed per PR. Review
# sessions write their log into the same LOG_DIR as
# issue-N-<stamp>-review.log and attach it to the PR's closing issue as
# an artifact, like task sessions do.
# QUEUE_DRAIN_WATCH_SECONDS (default 60, minimum 10; the retired
# QUEUE_DRAIN_REVIEW_WATCH_SECONDS name still reads) is how many seconds
# respond --watch sleeps between passes; the responder's systemd
# unit reuses the shared environment file, so the knob reaches both the
# drainer and the responder.
# All `gh` API calls go through the GitHub App helper — never plain
# `gh` on this machine (see opencode/AGENTS.md); gh --version, the one
# local probe in check_prereqs, is the only direct call and needs no
# auth. The agent's own output goes to one log file per issue under
# QUEUE_DRAIN_LOG_DIR, and after the session — success or failure — the
# log is attached to the issue as an artifact ("Agent session log",
# same timestamp as the log file); an upload failure only logs a
# warning and never blocks the issue. The drainer's own lines go to
# stdout (the journal, under the timer).
# @help-end

# @cmd:run-begin
# usage: opencode/queue-drain.sh run
#
# One drain pass: takes the oldest `agent-ready` issue, claims it
# (`agent-working`), and launches one headless `opencode run` session
# for it — one task at a time, behind the drain lock, capped by
# QUEUE_DRAIN_TIMEOUT_SECONDS. A pass also rebases open agent-done
# queue PRs onto the default branch and reaps stuck claims. This is what the
# systemd timer runs.
# arguments: none — any argument is rejected
# env: QUEUE_DRAIN_REPO, QUEUE_DRAIN_REPO_DIR, QUEUE_DRAIN_TIMEOUT_SECONDS,
#   QUEUE_DRAIN_MODEL, QUEUE_DRAIN_LOCK_FILE, QUEUE_DRAIN_LOG_DIR,
#   QUEUE_DRAIN_GH_APP_TOKEN
# example: opencode/queue-drain.sh run
# @cmd:run-end

# @cmd:review-begin
# usage: opencode/queue-drain.sh review <PR-number>
#
# Re-runs every human review input on open PR N (manual): checks out
# the PR head branch, fixes the code, pushes to the same branch, and
# replies to each review thread. Doubles as the retry handle — unlike
# the listen pass, a manual review reprocesses every human input on
# the PR, not just the newest.
# arguments: <PR-number> — required
# env: QUEUE_DRAIN_MODEL, QUEUE_DRAIN_TIMEOUT_SECONDS, QUEUE_DRAIN_LOG_DIR,
#   QUEUE_DRAIN_LOCK_FILE, QUEUE_DRAIN_GH_APP_TOKEN
# example: opencode/queue-drain.sh review 42
# @cmd:review-end

# @cmd:install-begin
# usage: opencode/queue-drain.sh install
#
# Moved: the units live in the Go drainer now. Running this prints the
# make target and exits 1.
# arguments: none — any argument is rejected
# make target: make queue-drain-install (ships per-repo units
#   opencode-queue-drain@<repo>, run without a build)
# example: make queue-drain-install
# @cmd:install-end

# @cmd:status-begin
# usage: opencode/queue-drain.sh status
#
# Report of the drainer's state, always exit 0: whether the
# opencode-queue-drain timer is installed and active, the last pass
# result, and the agent-ready/working/needs-human issue counts.
# arguments: none — any argument is rejected
# env: QUEUE_DRAIN_REPO, QUEUE_DRAIN_GH_APP_TOKEN
# example: opencode/queue-drain.sh status
# @cmd:status-end

# @cmd:list-begin
# usage: opencode/queue-drain.sh list
#
# One row per working/done/blocked issue — agent-working, agent-done,
# needs-human — straight from the repo's issue labels.
# arguments: none — any argument is rejected
# env: QUEUE_DRAIN_REPO, QUEUE_DRAIN_GH_APP_TOKEN
# example: opencode/queue-drain.sh list
# @cmd:list-end

# @cmd:logs-begin
# usage: opencode/queue-drain.sh logs [issue-number]
#
# tail -f the newest agent session log, or the newest log for one
# issue, piped through the shared colorizer; Ctrl-C to stop.
# arguments: [issue-number] — optional; without it the newest log
# env: QUEUE_DRAIN_LOG_DIR
# example: opencode/queue-drain.sh logs 42
# @cmd:logs-end

# @cmd:show-begin
# usage: opencode/queue-drain.sh show <issue-number>
#
# What the drainer knows about issue N (report): title, state and
# labels, the newest session log, and its last 15 lines.
# arguments: <issue-number> — required
# env: QUEUE_DRAIN_REPO, QUEUE_DRAIN_LOG_DIR, QUEUE_DRAIN_GH_APP_TOKEN
# example: opencode/queue-drain.sh show 130
# @cmd:show-end

# @cmd:uninstall-begin
# usage: opencode/queue-drain.sh uninstall
#
# Moved: the units live in the Go drainer now. Running this prints the
# make target and exits 1.
# arguments: none — any argument is rejected
# make target: make queue-drain-uninstall (removes
#   opencode-queue-drain@<repo> units)
# example: make queue-drain-uninstall
# @cmd:uninstall-end

# @cmd:clean-begin
# usage: opencode/queue-drain.sh clean [--apply]
#
# Lists stuck claims: agent-working issues with no live session whose
# newest log — or claim comment, with no log — has been quiet longer
# than QUEUE_DRAIN_REAP_STALE_MINUTES (default 120). With --apply it
# reaps them to needs-human under the run pass's lock.
# arguments: none — any argument is rejected
# options: --apply — reap the stuck claims; the default only lists them
# env: QUEUE_DRAIN_REAP_STALE_MINUTES, QUEUE_DRAIN_LOCK_FILE,
#   QUEUE_DRAIN_GH_APP_TOKEN
# example: opencode/queue-drain.sh clean --apply
# @cmd:clean-end

# @cmd:respond-begin
# usage: opencode/queue-drain.sh respond [--once|--watch]
#
# The signal responder, the bash mirror of the Go verb: one listen
# pass over the open queue PRs — review signal only, conflicts and CI
# run in the Go drainer — launching one session for the first
# actionable signal. One pass and exit by default (the test aid and
# manual form); --watch loops forever.
# arguments: none — unknown flags are rejected
# options: --once — one pass (also the default); --watch — loop forever,
#   sleeping QUEUE_DRAIN_WATCH_SECONDS (default 60, minimum 10) between
#   passes
# env: QUEUE_DRAIN_WATCH_SECONDS, QUEUE_DRAIN_REPO, QUEUE_DRAIN_LOG_DIR,
#   QUEUE_DRAIN_GH_APP_TOKEN
# example: opencode/queue-drain.sh respond --watch
# @cmd:respond-end

# @cmd:respond-install-begin
# usage: opencode/queue-drain.sh respond-install
#
# Moved: the responder unit lives in the Go drainer now. Running this
# prints the make target and exits 1.
# arguments: none — any argument is rejected
# make target: make queue-drain-respond-install (ships
#   opencode-queue-drain-respond@<repo>, opt-in, off by default)
# example: make queue-drain-respond-install
# @cmd:respond-install-end

# @cmd:respond-status-begin
# usage: opencode/queue-drain.sh respond-status
#
# The responder service state (report, always exit 0): whether the
# opencode-queue-drain-respond@<repo> unit is installed and active.
# arguments: none — any argument is rejected
# env: QUEUE_DRAIN_REPO
# example: opencode/queue-drain.sh respond-status
# @cmd:respond-status-end

# @cmd:respond-uninstall-begin
# usage: opencode/queue-drain.sh respond-uninstall
#
# Moved: the responder unit lives in the Go drainer now. Running this
# prints the make target and exits 1.
# arguments: none — any argument is rejected
# make target: make queue-drain-respond-uninstall (removes
#   opencode-queue-drain-respond@<repo>)
# example: make queue-drain-respond-uninstall
# @cmd:respond-uninstall-end

# The drainer's own agent session edits this file mid-run; on every
# start, exec a byte-identical mktemp snapshot first so bash never
# parses shifting bytes. QUEUE_DRAIN_SCRIPT keeps the original path for
# ROOT, the unit templates and the banner. Only the exec-ed snapshot
# removes itself on exit: the parent exports its path as
# QUEUE_DRAIN_SNAPSHOT_PATH and $0 must match it byte-for-byte — any
# inherited QUEUE_DRAIN_SNAPSHOT=1 without that match re-snapshots
# instead (issue #79: the trap deleted the real script).
if [ -n "${QUEUE_DRAIN_SNAPSHOT:-}" ] &&
   [ -n "${QUEUE_DRAIN_SNAPSHOT_PATH:-}" ] &&
   [ "$0" = "${QUEUE_DRAIN_SNAPSHOT_PATH}" ]; then
  trap 'rm -f -- "$0"' EXIT
else
  queue_drain_self="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/$(basename -- "${BASH_SOURCE[0]}")"
  queue_drain_snapdir="${TMPDIR:-/tmp}/opencode/queue-drain"
  mkdir -p "${queue_drain_snapdir}"
  queue_drain_snapshot="$(mktemp "${queue_drain_snapdir}/queue-drain.XXXXXX")"
  cp -- "${queue_drain_self}" "${queue_drain_snapshot}"
  export QUEUE_DRAIN_SNAPSHOT=1 QUEUE_DRAIN_SCRIPT="${queue_drain_self}" \
    QUEUE_DRAIN_SNAPSHOT_PATH="${queue_drain_snapshot}"
  exec bash "${queue_drain_snapshot}" "$@"
fi

self="${QUEUE_DRAIN_SCRIPT:-${BASH_SOURCE[0]}}"
ROOT="$(cd "$(dirname "${self}")/.." && pwd)"
SERVICE_NAME="opencode-queue-drain.service"
TIMER_NAME="opencode-queue-drain.timer"
UNIT_DIR="${HOME}/.config/systemd/user"

REPO="${QUEUE_DRAIN_REPO:-}"
REPO_DIR="${QUEUE_DRAIN_REPO_DIR:-${ROOT}}"
TIMEOUT_SECONDS="${QUEUE_DRAIN_TIMEOUT_SECONDS:-3600}"
REAP_STALE_MINUTES="${QUEUE_DRAIN_REAP_STALE_MINUTES:-120}"
REAP_PGREP="${QUEUE_DRAIN_PGREP:-pgrep}"
LOCK_FILE="${QUEUE_DRAIN_LOCK_FILE:-${HOME}/.local/share/factory/queue-drain.lock}"
LOG_DIR="${QUEUE_DRAIN_LOG_DIR:-${HOME}/.local/share/factory/queue-drain}"
WORKTREE_DIR="${QUEUE_DRAIN_WORKTREE_DIR:-${HOME}/.local/share/factory/worktrees}"
BOT_USER="${QUEUE_DRAIN_BOT_USER:-mlhamel-openhands-agent[bot]}"
REVIEW_STATE_FILE="${QUEUE_DRAIN_REVIEW_STATE_FILE:-${LOG_DIR}/review-state.json}"
GH_APP_TOKEN_BIN="${QUEUE_DRAIN_GH_APP_TOKEN:-${HOME}/.local/bin/gh-app-token}"
MODEL="${QUEUE_DRAIN_MODEL:-}"
WATCH_SECONDS="${QUEUE_DRAIN_WATCH_SECONDS:-${QUEUE_DRAIN_REVIEW_WATCH_SECONDS:-60}}"
# gh >= 2.103.0 introduced `gh issue artifact` (public preview, Nov
# 2026); the drainer refuses to run on anything older.
GH_ARTIFACT_MIN="2.103.0"

# The systemd user unit runs this script with the manager's PATH, which
# lacks ~/.local/bin (the gh-app-token helper) and ~/.opencode/bin (the
# default location of `make opencode-install`). Prepend both when
# present so run/install work under systemd, not only in the shell.
if [ -d "${HOME}/.local/bin" ]; then
  PATH="${HOME}/.local/bin${PATH:+:${PATH}}"
  export PATH
fi
if [ -d "${HOME}/.opencode/bin" ]; then
  PATH="${HOME}/.opencode/bin${PATH:+:${PATH}}"
  export PATH
fi

# The "factory" sign: shared cosmetic header (banner.sh at the repo root).
# show_banner renders only on an interactive TTY (never under NO_COLOR).
if [ -f "${ROOT}/banner.sh" ]; then
  . "${ROOT}/banner.sh"; show_banner
fi

usage() {
  awk '/^# @help-begin/{on=1;next} /^# @help-end/{on=0} on' "${BASH_SOURCE[0]}"
}

log() {
  printf 'queue-drain: %s\n' "$*"
}

die() {
  printf 'queue-drain: %s\n' "$*" >&2
  exit 1
}

# Per-command help lives in the header comment as @cmd:<name> marker
# sections (one per dispatched verb). command_help prints one section
# verbatim minus the comment mark, command_usage its `usage:` line, and
# die_usage the uniform invalid-argument error: a message line plus the
# usage line on stderr, exit 1.
command_help() {
  awk -v cmd="$1" '
    index($0, "# @cmd:" cmd "-begin") { want = 1; next }
    index($0, "# @cmd:" cmd "-end") { want = 0; next }
    want { print substr($0, 3) }
  ' "${BASH_SOURCE[0]}"
}

command_usage() {
  awk -v cmd="$1" '
    index($0, "# @cmd:" cmd "-begin") { want = 1; next }
    index($0, "# @cmd:" cmd "-end") { want = 0; next }
    want && index($0, "# usage: ") == 1 { print substr($0, 3); exit }
  ' "${BASH_SOURCE[0]}"
}

die_usage() {
  printf 'queue-drain: %s\n' "$2" >&2
  command_usage "$1" >&2
  exit 1
}

# colorize_log is the one shared colorizer for every log display path —
# cmd_logs (tail -f), cmd_show (last 15) and the failure-path tails. It
# reads log lines on stdin and flushes after every line so `tail -f` stays
# live. Colors reuse the banner.sh palette (C_ERR/C_WARN/C_OK), so the
# output is plain exactly when that palette is empty — piped, NO_COLOR or
# no banner.sh — and only at display time: the log file on disk and the
# Issue Artifact upload are never touched. The pattern list is explicit:
# a leading timestamp dims, diff lines get +/−/@@ colors, and whole-line
# colors win in the order error → warn → pass, so a "failed" beats an
# "ok" on the same line ("0 failed" with no bigger zero digit stays a
# pass). Empty palette → passthrough, byte for byte.
colorize_log() {
  awk -v err="${C_ERR:-}" -v ok="${C_OK:-}" -v warn="${C_WARN:-}" -v reset="${C_RESET:-}" '
  BEGIN {
    dim = (reset == "") ? "" : "\033[90m"
  }
  {
    line = $0
    out = ""
    if (match(line, /^([0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]([ T][0-9][0-9]:[0-9][0-9](:[0-9][0-9])?)?|[0-9][0-9]:[0-9][0-9]:[0-9][0-9])/)) {
      out = dim substr(line, 1, RLENGTH) reset
      line = substr(line, RLENGTH + 1)
    }
    if (line ~ /^@@/) {
      line = dim line reset
    } else if (line ~ /^\+/) {
      line = ok line reset
    } else if (line ~ /^-/) {
      line = err line reset
    } else if (line ~ /[Ee][Rr][Rr][Oo][Rr]|FAIL|✗/ || (line ~ /failed/ && line !~ /(^|[^1-9])0 failed/)) {
      line = err line reset
    } else if (line ~ /[Ww]arn|⚠/) {
      line = warn line reset
    } else if (line ~ /PASS|passed|(^|[^[:alnum:]_])ok([^[:alnum:]_]|$)|✓/) {
      line = ok line reset
    }
    print out line
    fflush()
  }'
}

# check_prereqs fails fast when a tool the drainer needs is missing: the
# timer must report the misconfiguration instead of failing silently on
# the first gh call.
check_prereqs() {
  if ! command -v opencode >/dev/null 2>&1; then
    die "opencode not installed — re-run: make opencode-install"
  fi
  if ! command -v gh >/dev/null 2>&1; then
    die "gh not installed — install it, then re-run: make gh-app-install"
  fi
  # gh issue artifact landed in 2.103.0 (Nov 2026); an older gh would
  # drain sessions it cannot attach logs to, so it refuses to run.
  local gh_ver=""
  gh_ver="$(gh --version 2>/dev/null | head -n 1 | awk '{print $3}')" || true
  if [ "$(printf '%s\n' "${GH_ARTIFACT_MIN}" "${gh_ver:-}" | sort -V | head -n 1)" != "${GH_ARTIFACT_MIN}" ]; then
    die "gh ${gh_ver:-unknown} is too old — issue artifacts need gh >= ${GH_ARTIFACT_MIN}; upgrade gh, then re-run: make gh-app-install"
  fi
  if [ ! -x "${GH_APP_TOKEN_BIN}" ]; then
    die "GitHub App helper not found (${GH_APP_TOKEN_BIN}) — re-run: make gh-app-install"
  fi
}

# gh_app runs gh with a freshly minted App installation token. Every
# call mints its own token (1-hour, installation-scoped, never logged).
gh_app() {
  "${GH_APP_TOKEN_BIN}" gh "$@"
}

# repo_slug prints owner/repo: the QUEUE_DRAIN_REPO override, else the
# checkout's origin remote (https or ssh form). Exits 1 when neither
# yields a slug — the caller treats that as a configuration error.
repo_slug() {
  if [ -n "${REPO}" ]; then
    printf '%s\n' "${REPO}"
    return 0
  fi
  local url=""
  url="$(git -C "${REPO_DIR}" remote get-url origin 2>/dev/null || true)"
  case "${url}" in
    https://github.com/*) url="${url#https://github.com/}" ;;
    git@github.com:*) url="${url#git@github.com:}" ;;
    *) return 1 ;;
  esac
  url="${url%.git}"
  case "${url}" in
    */*) printf '%s\n' "${url}"; return 0 ;;
    *) return 1 ;;
  esac
}

# default_branch mirrors Go's EffectiveDefaultBranch: the
# QUEUE_DRAIN_DEFAULT_BRANCH override, then a probe of the origin
# heads (master, then main), else master. Resolved once per pass.
default_branch() {
  if [ -n "${DEFAULT_BRANCH:-}" ]; then
    printf '%s\n' "${DEFAULT_BRANCH}"
    return 0
  fi
  local override="${QUEUE_DRAIN_DEFAULT_BRANCH:-}"
  override="${override#"${override%%[![:space:]]*}"}"
  override="${override%"${override##*[![:space:]]}"}"
  local b="" resolved=""
  if [ -z "${override}" ]; then
    for b in master main; do
      if [ -n "$(git -C "${REPO_DIR}" ls-remote --heads origin "${b}" 2>/dev/null)" ]; then
        resolved="${b}"
        break
      fi
    done
    [ -n "${resolved}" ] || resolved="master"
    override="${resolved}"
  fi
  DEFAULT_BRANCH="${override}"
  printf '%s\n' "${override}"
}

# sync_checkout fetches origin and fast-forwards the checkout only
# when it sits on a clean default branch. Only a missing origin remote
# or a failed fetch skips the pass — a parked checkout (off the
# branch, dirty, behind) is a warning: the queue must never freeze
# over it. Sessions run in slot worktrees, so the checkout's branch
# never moves on its own.
sync_checkout() {
  local branch="" head="" upstream="" base=""
  base="$(default_branch)"
  if ! git -C "${REPO_DIR}" remote get-url origin >/dev/null 2>&1; then
    log "no origin remote in ${REPO_DIR} — skipping this pass"
    return 1
  fi
  if ! git -C "${REPO_DIR}" fetch origin 2>/dev/null; then
    log "git fetch origin failed — skipping this pass"
    return 1
  fi
  branch="$(git -C "${REPO_DIR}" rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
  if [ "${branch}" != "${base}" ]; then
    log "WARNING the checkout is on ${branch:-unknown}, not ${base} — proceeding from origin/${base}"
    return 0
  fi
  if [ -n "$(git -C "${REPO_DIR}" status --porcelain 2>/dev/null)" ]; then
    log "WARNING the checkout tree is dirty — skipping the fast-forward pull"
    return 0
  fi
  head="$(git -C "${REPO_DIR}" rev-parse HEAD 2>/dev/null || true)"
  if [ -z "${head}" ]; then
    log "WARNING could not read the local HEAD — proceeding from origin/${base}"
    return 0
  fi
  upstream="$(git -C "${REPO_DIR}" rev-parse "origin/${base}" 2>/dev/null || true)"
  if [ -n "${upstream}" ] && [ "${head}" != "${upstream}" ]; then
    if ! git -C "${REPO_DIR}" pull --ff-only origin "${base}" 2>/dev/null; then
      log "WARNING fast-forward pull failed — proceeding from origin/${base}"
    fi
  fi
  return 0
}

# oldest_ready_issue prints the number of the oldest agent-ready issue,
# or nothing when the queue is empty. The list is capped at 100: a
# longer queue is a triage problem, not a drainer problem.
oldest_ready_issue() {
  gh_app issue list --repo "${REPO}" --label agent-ready --limit 100 \
    --json number,createdAt \
    --jq 'sort_by(.createdAt) | first | .number // empty'
}

issue_body() {
  gh_app issue view "$1" --repo "${REPO}" --json body --jq .body
}

claim_issue() {
  gh_app issue comment "$1" --repo "${REPO}" --body "Queue drainer picked this up — an agent session is working it now."
  gh_app issue edit "$1" --repo "${REPO}" --remove-label agent-ready --add-label agent-working
}

block_issue() {
  gh_app issue edit "$1" --repo "${REPO}" --remove-label agent-working --add-label needs-human
  gh_app issue comment "$1" --repo "${REPO}" --body "Queue drainer: blocked — $2"
}

# reap_issue relabels a stuck claim the same way block_issue does and
# comments the evidence. The comment tells the human how to retry —
# relabeling to agent-ready is a human action, never the drainer's.
reap_issue() {
  local n="$1" since="$2" evidence="$3"
  gh_app issue edit "${n}" --repo "${REPO}" --remove-label agent-working --add-label needs-human || return 1
  gh_app issue comment "${n}" --repo "${REPO}" --body "Queue drainer reap: session gone, ${evidence} — relabel \`agent-ready\` to retry"
}

# working_issues prints the open agent-working issue numbers, or
# nothing when gh fails — an empty list reaps nothing, never blindly.
working_issues() {
  gh_app issue list --repo "${REPO}" --label agent-working --limit 100 \
    --json number --jq '.[].number' 2>/dev/null || true
}

# newest_log_mtime prints the mtime (epoch seconds) of the newest
# issue-N-*.log under LOG_DIR, or nothing when the claim has no logs —
# the claim comment is the fallback evidence then.
newest_log_mtime() {
  local newest="" f
  for f in "${LOG_DIR}/issue-$1-"*.log; do
    [ -f "${f}" ] || continue
    if [ -z "${newest}" ] || [ "${f}" -nt "${newest}" ]; then
      newest="${f}"
    fi
  done
  [ -n "${newest}" ] || return 0
  stat -c %Y -- "${newest}" 2>/dev/null || true
}

# claim_age prints seconds since the newest "Queue drainer picked"
# claim comment, -1 when there is none; the age is computed in jq
# (now/fromdateiso8601) so the shell parses no dates.
claim_age() {
  gh_app issue view "$1" --repo "${REPO}" --json comments --jq \
    '[.comments[] | select(.body | contains("Queue drainer picked")) | .createdAt] | if length == 0 then -1 else (now - (.[length - 1] | fromdateiso8601)) | floor end' \
    2>/dev/null || printf '%s\n' -1
}

# working_label_age prints the epoch second issue N was most recently
# labeled agent-working (each --paginate page's matches emit their
# epochs, the global max is taken outside so a fully-matched page
# cannot mask or shadow another) — the evidence of last resort for a
# claim with neither a session log nor a claim comment.
working_label_age() {
  gh_app api "repos/${REPO}/issues/$1/events" --paginate \
    --jq '.[] | select(.event == "labeled" and .label.name == "agent-working") | (.created_at | fromdateiso8601)' \
    2>/dev/null | sort -n | tail -n 1 || true
}

# reap_stale_issues MODE finds agent-working issues whose claim is
# stale — no live session process references the issue (the prompt's
# "working GitHub issue #N") and its newest session log (or claim
# comment, with no log, or the agent-working label event, with
# neither) has been quiet longer than REAP_STALE_MINUTES
# (default 120) — and, in apply mode, relabels them needs-human with a
# comment; list mode only reports what apply would do. It reaps never
# blindly and never fatally: a missing pgrep, a bad threshold, an
# unresolvable claim age, or a failing gh call all skip with a log
# line, and apply mode runs under the caller's pass lock so it cannot
# race a drain.
reap_stale_issues() {
  local mode="${1:-apply}" n="" mt="" age="" since="" lt="" evidence=""
  if ! command -v "${REAP_PGREP}" >/dev/null 2>&1; then
    log "reap: pgrep not found — skipping the stuck-claim check"
    return 0
  fi
  case "${REAP_STALE_MINUTES}" in
    ''|*[!0-9]*)
      log "reap: QUEUE_DRAIN_REAP_STALE_MINUTES is '${REAP_STALE_MINUTES}' — skipping the stuck-claim check"
      return 0
      ;;
  esac
  local issues=""
  issues="$(working_issues)"
  [ -n "${issues}" ] || return 0
  for n in ${issues:-}; do
    case "${n}" in
      ''|*[!0-9]*)
        log "reap: skipping non-numeric issue reference '${n}' — never reaping blindly"
        continue
        ;;
    esac
    if "${REAP_PGREP}" -f "working GitHub issue #${n}([^0-9]|\$)" >/dev/null 2>&1; then
      log "reap: issue #${n} has a live session — leaving it alone"
      continue
    fi
    mt="$(newest_log_mtime "${n}")"
    if [ -n "${mt}" ]; then
      age=$(( $(date +%s) - mt ))
      since="$(date -u -d "@${mt}" '+%Y-%m-%d %H:%M UTC')"
      evidence="log quiet since ${since}"
    else
      age="$(claim_age "${n}")"
      case "${age}" in
        -1)
          lt="$(working_label_age "${n}")"
          case "${lt}" in
            ''|*[!0-9]*)
              log "reap: issue #${n} has no session log, no claim comment and no agent-working label event — leaving it alone"
              continue
              ;;
          esac
          age=$(( $(date +%s) - lt ))
          since="$(date -u -d "@${lt}" '+%Y-%m-%d %H:%M UTC')"
          evidence="claim labeled since ${since}"
          ;;
        ''|*[!0-9]*)
          log "reap: issue #${n}'s claim age is unresolvable — leaving it alone"
          continue
          ;;
        *)
          since="$(date -u -d "@$(( $(date +%s) - age ))" '+%Y-%m-%d %H:%M UTC')"
          evidence="claim comment since ${since}"
          ;;
      esac
    fi
    if [ "${age}" -lt $(( REAP_STALE_MINUTES * 60 )) ]; then
      log "reap: issue #${n} quiet ${age}s (under the stale threshold) — leaving it alone"
      continue
    fi
    if [ "${mode}" = "list" ]; then
      log "reap: issue #${n} is stuck (quiet since ${since}) — --apply would relabel it needs-human and comment the reap"
      continue
    fi
    if reap_issue "${n}" "${since}" "${evidence}"; then
      log "reap: issue #${n} relabeled needs-human (quiet since ${since}) — relabel it agent-ready to retry"
    else
      log "reap: WARNING could not relabel issue #${n} — leaving it alone; the drain continues"
    fi
  done
  return 0
}

# upload_session_log attaches the agent session log to the issue as an
# artifact, named after the log file's timestamp so the two always
# correlate. Success and failure sessions both get one; a failed
# upload only warns on stdout (the journal) — the drain's outcome is
# already decided and must not flip because of it.
upload_session_log() {
  local n="$1" log_file="$2" stamp="$3" out=""
  [ -f "${log_file}" ] || return 0
  if out="$(gh_app issue artifact create "${n}" --repo "${REPO}" \
      --body-file "${log_file}" --name "Agent session log ${stamp}" 2>&1)"; then
    log "issue #${n}: session log attached as artifact 'Agent session log ${stamp}'"
  else
    log "issue #${n}: WARNING could not attach the session log as an issue artifact (${out}) — the drain continues"
  fi
}

# find_closing_pr prints the URL of the open PR whose body says
# Closes #N, or nothing. The packaging skill requires that line, so a
# session that finished without one has not shipped the task.
find_closing_pr() {
  gh_app pr list --repo "${REPO}" --state open --limit 20 --json body,url \
    --jq ".[] | select((.body // \"\") | contains(\"Closes #${1}\")) | .url" | head -n 1
}

# pr_head_branch prints the head branch of PR N.
pr_head_branch() {
  gh_app pr view "$1" --repo "${REPO}" --json headRefName --jq .headRefName
}

# pr_closing_issue prints the number in the PR body's Closes #N line,
# or nothing when the PR carries none.
pr_closing_issue() {
  gh_app pr view "$1" --repo "${REPO}" --json body --jq .body \
    | sed -n 's/^.*Closes #\([0-9][0-9]*\).*$/\1/p' | head -n 1
}

# open_queue_prs prints the numbers of the repo's open PRs authored by
# the bot user — the pull requests the queue drainer's own sessions
# opened. A human PR is out of scope for the review pass.
open_queue_prs() {
  gh_app pr list --repo "${REPO}" --state open --author "${BOT_USER}" --limit 100 \
    --json number --jq '.[].number'
}

# pr_review_inputs prints every review input on PR N as raw TSV:
# timestamp, kind (review | review-comment | conversation), comment id,
# author, path, line, body — with the body still escaped, because @tsv
# keeps a quoted record to one line. Three REST calls cover the three
# places a human can leave input on a PR: reviews (approve /
# request-changes / comment bodies), review thread comments (line
# comments), and PR conversation comments.
pr_review_inputs() {
  gh_app api "repos/${REPO}/pulls/$1/reviews" --paginate \
    --jq '.[] | [(.submitted_at // ""), "review", (.id|tostring), (.user.login // ""), "", "", (.body // "")] | @tsv'
  gh_app api "repos/${REPO}/pulls/$1/comments" --paginate \
    --jq '.[] | [(.created_at // ""), "review-comment", (.id|tostring), (.user.login // ""), (.path // ""), ((.line // .original_line // 0)|tostring), (.body // "")] | @tsv'
  gh_app api "repos/${REPO}/issues/$1/comments" --paginate \
    --jq '.[] | [(.created_at // ""), "conversation", (.id|tostring), (.user.login // ""), "", "", (.body // "")] | @tsv'
}

# review_unescape turns the @tsv escapes (\", \\, \n, \t, \r) back into
# real characters. The escaped backslash pair becomes a placeholder
# first, so a literal backslash-n in the text can never be mistaken for
# the newline escape; order matters. The \x01 placeholder byte needs
# GNU sed — the Linux box this drainer runs on ships it.
review_unescape() {
  sed -e 's/\\\\/\x01/g' \
      -e 's/\\n/\n/g' \
      -e 's/\\t/\t/g' \
      -e 's/\\r/\r/g' \
      -e 's/\\"/"/g' \
      -e 's/\x01/\\/g'
}

# review_watermark prints the PR's newest-seen review timestamp from
# REVIEW_STATE_FILE, or nothing when there is none. A missing or
# corrupt file reads as no watermark: input can re-trigger once, then
# the next review_advance heals the file.
review_watermark() {
  [ -f "${REVIEW_STATE_FILE}" ] || return 0
  sed -n "s/^  \"${1}\": \"\\([^\"]*\\)\",\$/\\1/p" "${REVIEW_STATE_FILE}" | head -n 1
}

# review_advance writes the PR's watermark: every entry, bot or human,
# is consumed the moment a session is launched over it, so a crashed
# review session never replays its comments. The file keeps one
# "PR": "timestamp" line per PR plus a __sentinel__ pair, which keeps
# the comma bookkeeping static; a corrupt file is rewritten fresh. The
# rewrite is atomic: the content lands in a scratch file created with
# mktemp in the same directory and is moved into place only when the
# whole rewrite succeeded — any failure leaves the previous state file
# untouched, removes the scratch file, and returns nonzero.
review_advance() {
  local tmp=""
  mkdir -p "$(dirname "${REVIEW_STATE_FILE}")" || return 1
  tmp="$(mktemp "${REVIEW_STATE_FILE}.tmp.XXXXXX")" || return 1
  if ! {
    if [ ! -f "${REVIEW_STATE_FILE}" ] || ! grep -q '"__sentinel__"' "${REVIEW_STATE_FILE}"; then
      printf '{\n  "%s": "%s",\n  "__sentinel__": null\n}\n' "$1" "$2"
    elif grep -q "^  \"${1}\": " "${REVIEW_STATE_FILE}"; then
      sed "s|\"${1}\": \"[^\"]*\"|\"${1}\": \"${2}\"|" "${REVIEW_STATE_FILE}"
    else
      sed "s|\"__sentinel__\": null|\"${1}\": \"${2}\",\\n  \"__sentinel__\": null|" "${REVIEW_STATE_FILE}"
    fi
  } > "${tmp}"; then
    rm -f -- "${tmp}"
    return 1
  fi
  if ! mv -f -- "${tmp}" "${REVIEW_STATE_FILE}"; then
    rm -f -- "${tmp}"
    return 1
  fi
}

# review_filter_human prints the PR's review input records authored by
# anyone but the bot user: raw TSV, one record per line. Records the
# bot wrote are dropped; a timestamp-less record (a pending review) is
# dropped with them.
review_filter_human() {
  local ts="" kind="" id="" author="" path="" line_no="" body=""
  while IFS="$(printf '\t')" read -r ts kind id author path line_no body; do
    if [ -z "${ts}" ]; then continue; fi
    case "${author}" in
      "${BOT_USER}") continue ;;
    esac
    printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "${ts}" "${kind}" "${id}" "${author}" "${path}" "${line_no}" "${body}"
  done < <(pr_review_inputs "$1")
}

# review_pending prints the human review input the watermark has not
# consumed yet: only human records strictly newer than the PR's
# watermark.
review_pending() {
  local wm=""
  wm="$(review_watermark "$1")"
  review_filter_human "$1" | awk -F'\t' -v wm="${wm}" 'wm == "" || $1 > wm'
}

# max_ts_field prints the newest timestamp (field 1) over the raw TSV
# records on stdin, or nothing when there are none. Zulu timestamps
# order lexically the way they order chronologically.
max_ts_field() {
  awk -F'\t' 'NF && $1 != "" && $1 > m { m = $1 } END { if (m != "") print m }'
}

# review_entries_text renders raw TSV records as the quoted block for
# the review prompt: one header line per entry carrying the ids the
# agent needs for its replies, then the unescaped body, blank line
# between entries.
review_entries_text() {
  local ts="" kind="" id="" author="" path="" line_no="" body="" label="" loc=""
  while IFS="$(printf '\t')" read -r ts kind id author path line_no body; do
    if [ -z "${ts}" ]; then continue; fi
    case "${kind}" in
      review) label="review body" ;;
      review-comment) label="review thread comment" ;;
      conversation) label="PR conversation comment" ;;
      *) label="${kind}" ;;
    esac
    loc=""
    if [ -n "${path}" ]; then
      loc=" (file ${path})"
      if [ -n "${line_no}" ] && [ "${line_no}" != "0" ]; then
        loc=" (file ${path}:${line_no})"
      fi
    fi
    body="$(printf '%s' "${body}" | review_unescape)"
    printf '[%s] %s id=%s by %s%s\n%s\n\n' "${ts}" "${label}" "${id}" "${author}" "${loc}" "${body}"
  done
}

# build_review_prompt assembles the review session prompt: the quoted
# review input plus the drainer's contract — fix the code, push to the
# head branch, reply to every input entry, and hand unclear comments
# back to the human instead of guessing. Never merge.
build_review_prompt() {
  local n="$1" head="$2" closing="$3" needs_human_rule="" quoted=""
  if [ -n "${closing}" ]; then
    needs_human_rule="relabel the PR's closing issue: gh-app-token gh issue edit ${closing} --repo ${REPO} --remove-label agent-done --add-label needs-human, and comment there what is missing"
  else
    needs_human_rule="say so in each reply and in the summary (no Closes #N line was found in the PR body, so there is no closing issue)"
  fi
  quoted="$(review_entries_text)"
  cat <<REVIEW_EOF
You are the factory's agent running a review session for pull request #${n} in ${REPO}. A human left new review input on the pull request the queue drainer's agent opened; address it, push the fixes, and answer.

The checkout is on the PR head branch (${head}). Bring it up to date first: git fetch origin && git pull --ff-only origin ${head}. If that fails because the branch carries local commits, work with the branch as it is.

Human review input:

---
${quoted}
---

Rules for this session:
- Address every comment in the input: fix the code it asks for, commit with normal commit messages, and keep pushing to ${head}. Never merge the pull request (merging is the human's action) and never force-push.
- Reply to every input entry: for a review thread comment, reply inside its thread with gh-app-token gh api repos/${REPO}/pulls/${n}/comments/<id>/replies -f body="your reply" (the id is in the entry header); for a review body or a PR conversation comment, reply with gh-app-token gh pr comment ${n} --body "...". No comment goes unanswered. Do not try to resolve review threads — resolving is the human's action; note in the PR summary which threads are still open.
- Work only with the input quoted above — it is everything the human added since the last review session; do not go hunting for more.
- A comment that is unclear or out of scope is the human's call, not yours: reply in its thread asking for clarification, then ${needs_human_rule}. Do not implement a guess, do not silently scope-creep.
- When the addressing is done, post ONE summary comment on the PR (gh-app-token gh pr comment ${n} --body "..."): what you changed for each comment, what you left alone and why, anything you found on the way. It is a summary, not a dump — never paste the session log.
- Load the planning skill if the fixes are non-trivial; run the project's tests and linter before pushing; never claim done without verifying.
- If you cannot do the work at all (auth failure, missing branch, broken checkout), still reply once to each thread with what failed, then ${needs_human_rule}, and stop. Do not loop, do not force-push, do not merge.
REVIEW_EOF
}

# worktree_add opens DIR as a detached worktree on REF, replacing any
# stale directory first — the mirror of Go's worktreeAdd. On failure
# it prints the git error for the caller to relay.
worktree_add() {
  local dir="$1" ref="$2" err=""
  mkdir -p "${WORKTREE_DIR}" 2>/dev/null || { echo "cannot create ${WORKTREE_DIR}"; return 1; }
  if [ -d "${dir}" ]; then
    git -C "${REPO_DIR}" worktree remove --force "${dir}" >/dev/null 2>&1 || true
    rm -rf "${dir}"
  fi
  if err="$(git -C "${REPO_DIR}" worktree add --detach "${dir}" "${ref}" 2>&1 >/dev/null)"; then
    return 0
  fi
  printf '%s\n' "${err}"
  return 1
}

# review_worktree_add opens DIR on the PR head branch, falling back to
# a detached worktree on origin/HEAD-BRANCH when the local branch is
# gone — the mirror of Go's reviewWorktreeAdd.
review_worktree_add() {
  local dir="$1" head="$2" err=""
  if git -C "${REPO_DIR}" worktree add "${dir}" "${head}" >/dev/null 2>&1; then
    return 0
  fi
  rm -rf "${dir}"
  if err="$(git -C "${REPO_DIR}" worktree add --detach "${dir}" "origin/${head}" 2>&1 >/dev/null)"; then
    return 0
  fi
  printf '%s\n' "${err}"
  return 1
}

# session_worktree_remove tears the session's worktree down (the
# mirror of Go's removeSessionWorktree): force-removal, prune, and a
# warning when the directory survives.
session_worktree_remove() {
  local dir="$1"
  git -C "${REPO_DIR}" worktree remove --force "${dir}" >/dev/null 2>&1 || true
  rm -rf "${dir}"
  git -C "${REPO_DIR}" worktree prune >/dev/null 2>&1 || true
  [ ! -d "${dir}" ] || log "worktrees: WARNING could not remove ${dir} — the next pass will prune it"
}

# session_run runs one agent session with PROMPT from DIR (the slot
# worktree) into the caller's stdout/stderr and returns the session's
# exit code; the log redirect stays in the caller. Same argv shape as
# the eval harness (verified against opencode 2.3.0):
# --standalone --auto --archived, prompt after --. No --format json:
# the plain transcript is more readable in the log file, and the exit
# code is the signal. Re-check with `opencode run --help` on a new
# opencode version.
session_run() {
  local dir="$1" prompt="$2" model_args=()
  if [ -n "${MODEL}" ]; then
    model_args=(-m "${MODEL}")
  fi
  (
    cd "${dir}" || exit 125
    timeout "${TIMEOUT_SECONDS}" opencode run --standalone --auto --archived "${model_args[@]}" -- "${prompt}"
  )
}

# review_blocked hands a failed review session back to the human: the
# PR's closing issue goes needs-human with the evidence. The retries
# are manual — queue-drain.sh review <PR> — never automatic.
review_blocked() {
  if ! gh_app issue edit "$1" --repo "${REPO}" --remove-label agent-done --add-label needs-human; then
    log "review: WARNING could not relabel issue #${1} needs-human — the drain continues"
  fi
  gh_app issue comment "$1" --repo "${REPO}" --body "Queue drainer: review session failed — $2"
}

# review_launch runs the agent review session for one PR over the raw
# TSV input records on stdin: opens the session worktree on the PR
# head branch, advances the PR's watermark to the newest record on
# stdin, launches the session from that worktree, attaches the log to
# the PR's closing issue, and tears the worktree down. The main
# checkout is never touched. The watermark moves exactly once, when the
# session starts: a started session is consumed even if it fails
# (review_blocked hands it to the human when a closing issue exists),
# while a launch that fails before the session starts leaves the
# watermark alone so the records retry on the next pass. Returns 1 only
# for that pre-session failure.
review_launch() {
  local n="$1" entries="" head="" closing="" stamp="" log_file="" prompt="" reason="" rc=0 dir=""
  entries="$(cat)"
  if ! head="$(pr_head_branch "${n}")" || [ -z "${head}" ]; then
    log "review: cannot read the head branch of PR #${n} — skipping"
    return 1
  fi
  closing="$(pr_closing_issue "${n}")" || closing=""
  dir="${WORKTREE_DIR}/slot-0"
  if ! review_worktree_add "${dir}" "${head}"; then
    log "review: checkout of ${head} failed — skipping PR #${n}"
    return 1
  fi
  stamp="$(date +%Y%m%d-%H%M%S)"
  log_file="${LOG_DIR}/issue-${closing:-${n}}-${stamp}-review.log"
  prompt="$(build_review_prompt "${n}" "${head}" "${closing}" <<<"${entries}")"
  if ! review_advance "${n}" "$(printf '%s' "${entries}" | max_ts_field)"; then
    log "review: could not write the watermark for PR #${n} — skipping (the records retry next pass)"
    session_worktree_remove "${dir}"
    return 1
  fi
  log "review session for PR #${n} — log: ${log_file}"
  session_run "${dir}" "${prompt}" >"${log_file}" 2>&1 || rc=$?
  session_worktree_remove "${dir}"
  if [ -n "${closing}" ]; then
    upload_session_log "${closing}" "${log_file}" "${stamp}"
  fi
  if [ "${rc}" -ne 0 ]; then
    if [ "${rc}" -eq 124 ]; then
      reason="the review session timed out after ${TIMEOUT_SECONDS}s — see ${log_file}"
    else
      reason="the review session exited ${rc} — see ${log_file}"
    fi
    log "PR #${n} review failed: ${reason}"
    tail -n 20 "${log_file}" 2>/dev/null | colorize_log || true
    if [ -n "${closing}" ]; then
      review_blocked "${closing}" "${reason}"
    fi
  fi
  return 0
}

# review_pass_once runs the review phase of a drain pass: the first
# open queue PR whose human review input is newer than its watermark
# gets exactly one review session, with the watermark advanced when the
# session starts so a crashed session never replays its comments. One
# session per pass; the caller then skips picking new issues. Returns
# 0 when a session was consumed and 1 when nothing was pending or the
# session could not start — the caller then picks up new issues.
review_pass_once() {
  local prs="" n="" entries=""
  prs="$(open_queue_prs)" || {
    log "review pass: could not list open queue PRs — skipping the review phase"
    return 1
  }
  for n in ${prs}; do
    entries="$(review_pending "${n}")"
    if [ -z "${entries}" ]; then
      continue
    fi
    log "review pass: new human review input on PR #${n} — launching a review session"
    if review_launch "${n}" <<<"${entries}"; then
      return 0
    fi
    return 1
  done
  return 1
}

# respond_tick is one listen cycle of the responder, mirroring the Go
# respondTick: behind the drain lock, sync the checkout and run one review
# pass (watermark advance, human filter included) — the same
# review_pass_once the 5-minute pass composes, so the responder and a
# drain pass share the watermark and can never launch two sessions for
# one input. Unlike Go's respondTick, which claims the input under
# the lock and then releases it to run the session lock-free, this
# tick keeps the lock while review_pass_once runs the session too:
# bash's check-and-launch is one indivisible function and splitting it
# would duplicate the machinery this reuses. The bash mirror's tick
# covers the review signal only — the conflict and CI signals stay in
# the Go drainer. A drain pass in flight makes the tick a no-op (the
# lock-busy input is retried next tick, exactly like Go's respondTick);
# the lock releases before the tick returns in every path so the
# inter-pass sleep never holds it.
respond_tick() {
  mkdir -p "$(dirname "${LOCK_FILE}")"
  exec 9>"${LOCK_FILE}"
  if ! flock -n 9; then
    log "another drain is running — skipping this respond pass"
    return 0
  fi
  if ! sync_checkout; then
    log "checkout not ready — skipping this respond pass"
    flock -u 9
    return 0
  fi
  # review_pass_once returns nonzero for a quiet pass (nothing new)
  # exactly as it does for a pr-list failure or a failed launch; every
  # one of those already logs its own line, so the tick stays a normal
  # cycle — like Go's tick returning nil for busy and empty checks —
  # and the responder keeps ticking either way.
  review_pass_once || true
  flock -u 9
  return 0
}

# cmd_respond runs the responder, the bash mirror of the Go verb: one
# listen pass over the open queue PRs (review signal only) every
# WATCH_SECONDS (default 60, minimum 10, so a hot loop can never
# hammer GitHub) with --watch, or a single pass and exit by default
# (the test aid and manual form; --once names it explicitly).
# check_prereqs and the repo slug resolve once at startup, like the Go
# Respond; each pass is respond_tick. install/status/uninstall live in
# the Go drainer (make queue-drain-respond-install) — only status is
# mirrored here.
cmd_respond() {
  local once=1 arg
  for arg in "$@"; do
    case "${arg}" in
      --once) once=1 ;;
      --watch) once=0 ;;
      *) die_usage respond "unknown flag ${arg} — respond takes only --once and --watch" ;;
    esac
  done
  check_prereqs
  REPO="$(repo_slug)" || die "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo"
  case "${WATCH_SECONDS}" in
    ''|*[!0-9]*) WATCH_SECONDS=60 ;;
  esac
  if [ "${WATCH_SECONDS}" -lt 10 ]; then
    WATCH_SECONDS=60
  fi
  mkdir -p "${LOG_DIR}"
  if [ "${once}" = 1 ]; then
    respond_tick
    return 0
  fi
  log "respond started — checking every ${WATCH_SECONDS} seconds (signals: reviews; conflicts and CI run in the Go drainer)"
  while true; do
    respond_tick || log "respond: tick failed — retrying in ${WATCH_SECONDS} seconds"
    sleep "${WATCH_SECONDS}"
  done
}

# cmd_respond_status reports the responder service state (report,
# always exits 0), mirroring the Go RespondStatus lines.
cmd_respond_status() {
  [ $# -eq 0 ] || die_usage respond-status "respond-status takes no arguments"
  local repo="" respond="" state="unknown"
  repo="${REPO}"
  [ -n "${repo}" ] || repo="$(repo_slug 2>/dev/null || true)"
  if [ -n "${repo}" ]; then
    respond="opencode-queue-drain-respond@${repo//\//--}.service"
  fi
  if [ -z "${respond}" ] || [ ! -f "${UNIT_DIR}/${respond}" ]; then
    printf 'respond: not installed — re-run: make queue-drain-respond-install\n'
    return 0
  fi
  if command -v systemctl >/dev/null 2>&1; then
    state="$(systemctl --user is-active "${respond}" 2>/dev/null || true)"
    state="${state:-unknown}"
  fi
  printf 'respond: service %s\n' "${state}"
  if [ "${state}" = "active" ]; then
    printf 'respond: running (a listen pass ~every 60 seconds)\n'
  else
    printf 'respond: not running — re-run: make queue-drain-respond-install\n'
  fi
  return 0
}

# build_prompt assembles the session prompt: the issue body plus the
# drainer's contract. The heredoc is unquoted so $n, $REPO and $body
# expand; the static text carries no backticks or $(...) so nothing in
# it is re-evaluated, and the body is data, never code.
build_prompt() {
  local n="$1" body="$2"
  cat <<PROMPT_EOF
You are working GitHub issue #${n} in ${REPO} as the factory's agent task queue drainer. The issue body follows.

---
${body}
---

Rules for this session:
- Work in this repo checkout, on a dated topic branch (see opencode/AGENTS.md and the packaging skill).
- Load the planning skill for anything non-trivial: plan first, then build.
- Run the project's tests and linter before finishing; never claim done without verifying.
- The issue body carries acceptance-criteria checkboxes. As each criterion is implemented AND verified, check its box: fetch the current body with gh-app-token gh issue view ${n} --json body, flip only each done criterion's - [ ] to - [x], and write the body back with gh-app-token gh issue edit ${n} --body ..., preserving everything else byte-for-byte. Do this as each criterion lands, or at the latest before opening the pull request.
- Never check a box speculatively or for work that was only attempted: leave unchecked everything that is not implemented and verified. If the body edit fails, say so in your final comment instead of silently skipping it.
- Before opening the pull request, fetch origin and rebase your dated topic branch onto the latest master, then re-run the tests on the rebased branch. Resolve trivial conflicts yourself; when a conflict is non-trivial, label the issue needs-human, report what conflicts, and stop. The only sanctioned force push is --force-with-lease on your own branch after that rebase — never a plain --force.
- When the work is done, push the branch and open a pull request with Closes #${n} in the body, then comment the PR URL on issue #${n} — post ONE comment on issue #${n} with the PR URL and a short summary of what you did.
- The summary is short and scannable, one section each: what changed per acceptance criterion (name the checkboxes you checked), the main files touched, the key decisions and trade-offs made along the way, how the work was verified (tests run and their results), known limitations and follow-ups if any, and a reflection section — the went-well and friction lists from the self-reflection pass, with links to the friction issues you filed. Post the ONE summary comment only after the reflection issues exist, so the links resolve.
- The summary is a summary, not a dump: never paste the session log into the comment — the full log lives in the Issue Artifact (see #72).
- The moment that pull request is open, swap the label to hand the review over to the human: gh-app-token gh issue edit ${n} --remove-label agent-working --add-label agent-done. Apply agent-done only once the PR exists — if you never get to open one, the issue keeps agent-working or the drainer moves it to needs-human, never agent-done.
- Never use the interactive question tool in a session — the run is headless and the attempt is always cancelled. Ask a question only when the answer materially changes the implementation and cannot be reasonably assumed; for everything else keep the fallback: assume the reasonable default, state the assumption in the summary, and let the review loop (see #91) correct it.
- When a question meets that bar, push your dated topic branch first (the WIP is not lost), then post ONE question comment on issue #${n} — never one comment per question — that starts with **Question for the human:**, numbers the open questions, gives each the options (A/B, with what each implies) when there are any, states what you will do once answered, and references the pushed branch. Then relabel: gh-app-token gh issue edit ${n} --remove-label agent-working --add-label needs-human, and stop. Do not loop on the answer, do not merge, do not open a pull request for unfinished work.
- If you cannot finish — missing information, a decision only the human can make — comment on issue #${n} exactly what you tried and what is missing, label the issue needs-human, and stop. Do not loop, do not merge, do not re-label anything else.
- If during the task you discover something out of scope that genuinely deserves attention, you MUST file it as a new GitHub issue in the same repo with gh-app-token gh issue create --repo ${REPO}, instead of ignoring it or folding it into the current task.
- The bar for a discovery issue: real bugs (wrong behavior, crashes, data-loss risk), security issues, broken invariants, things that will bite later. NOT worth an issue: style nits, minor refactor ideas, vague "could be improved" thoughts, anything an existing open issue already covers.
- Anti-spam: search the open issues first (gh-app-token gh issue list --repo ${REPO} and gh-app-token gh search issues --repo ${REPO}) and, if one already covers it, link the existing issue from the summary comment instead of creating a duplicate. If in doubt whether it meets the bar, mention it in the summary comment on issue #${n} (see #77) instead of creating an issue. Note discoveries as they come up, but file them at wrap-up together with the PR and the summary, so the main task keeps the focus.
- A discovery issue follows the agent-task template (Context, Task, Acceptance criteria, Constraints, Out of scope), with at minimum a clear title, the context (what was found, where, how to reproduce), the impact, and a concrete suggestion. Create it WITH the ${QUEUE_DRAIN_LABEL_TRIAGE:-needs-triage} label so triage sees it — every other label stays triage's.
- Once the pull request is open and before you post the ONE summary comment, run a short self-reflection pass on this session: two lists, each at most 3 bullets — what went well (patterns worth keeping) and what the friction was (what made the work harder). No forced invention: a session with nothing to report writes one line saying so.
- Every friction bullet names the concrete place and the concrete cost observed: which file, tool, doc, or step, how long something took, what had to be worked around. Vague "could be improved" thoughts are not friction.
- Reflection is friction about the work itself — the setup, tooling, docs, and process this session had to deal with. Discovery (above) stays the rule for real bugs and broken invariants found during the work; when an item qualifies as both, file it once — as a discovery issue — and do not list it as friction too.
- Each actionable friction item becomes a new issue with gh-app-token gh issue create --repo ${REPO} --label ${QUEUE_DRAIN_LABEL_TRIAGE:-needs-triage}, using the agent-task template like a discovery issue; each issue states the observed friction, the concrete cost, and the concrete improvement. The bar is concrete, observed friction whose fix would make the next feature easier — when in doubt, say it in the summary comment instead of filing.
- File at most 3 reflection issues per pull request; anything past the cap stays listed in the summary comment. Search the open issues first and link an existing issue from the summary instead of creating a duplicate. Reflection issues belong to triage: they carry only ${QUEUE_DRAIN_LABEL_TRIAGE:-needs-triage} and are never labeled agent-ready.
- The reflection never holds the pull request hostage: it runs after the PR is open, and a missing reflection never delays removing agent-working and adding agent-done.
- Never merge. Merging is the human's action.
PROMPT_EOF
}

# rebase_open_prs keeps open queue PRs reviewable across passes:
# every open PR whose linked issue is labeled agent-done is rebased
# onto the latest default branch and pushed with --force-with-lease pinned to
# the SHA seen at fetch time, so a branch moved underneath by its
# agent fails the push instead of being clobbered. PRs whose issue is
# still agent-working are left alone, PRs that do not link an issue
# with Closes #N are skipped, and a conflicting rebase aborts,
# relabels the issue needs-human and comments the conflicting files
# on the issue and the PR. The rebase runs in a detached temporary
# worktree — never the checkout — and everything here only warns: the
# pass itself cannot fail because of it.
rebase_open_prs() {
  local prs="" done_issues="" base=""
  base="$(default_branch)"
  if ! prs="$(gh_app pr list --repo "${REPO}" --state open --limit 50 \
      --json number,headRefName,createdAt,body \
      --jq 'sort_by(.createdAt)[] | [.number, .headRefName, (.body // "")] | @tsv')"; then
    log "pr rebase: WARNING could not list open pull requests — the pass continues"
    return 0
  fi
  [ -n "${prs}" ] || return 0
  if ! git -C "${REPO_DIR}" fetch origin 2>/dev/null; then
    log "pr rebase: WARNING git fetch origin failed — the pass continues"
    return 0
  fi
  if ! done_issues="$(gh_app issue list --repo "${REPO}" --label agent-done --state open \
      --limit 100 --json number --jq '.[].number')"; then
    log "pr rebase: WARNING could not list agent-done issues — the pass continues"
    return 0
  fi
  mkdir -p "${TMPDIR:-/tmp}/opencode"
  local num="" branch="" body="" issue="" rest="" re='Closes #([0-9]+)' wt="" expected="" push_out=""
  local conflicts=""
  while IFS=$'\t' read -r num branch body rest; do
    [ -n "${num}" ] || continue
    issue=""
    if [[ "${body}" =~ ${re} ]]; then
      issue="${BASH_REMATCH[1]}"
    fi
    if [ -z "${issue}" ]; then
      log "pr rebase: PR #${num} does not close an issue with Closes #N — skipping"
      continue
    fi
    if ! printf '%s\n' "${done_issues}" | grep -qx "${issue}"; then
      log "pr rebase: PR #${num} issue #${issue} is not agent-done — skipping"
      continue
    fi
    expected="$(git -C "${REPO_DIR}" rev-parse "refs/remotes/origin/${branch}" 2>/dev/null || true)"
    if [ -z "${expected}" ]; then
      log "pr rebase: WARNING PR #${num} head branch ${branch} is not on origin — skipping"
      continue
    fi
    if ! wt="$(mktemp -d "${TMPDIR:-/tmp}/opencode/queue-rebase.XXXXXX" 2>/dev/null)"; then
      log "pr rebase: WARNING could not create a worktree dir for PR #${num} — skipping"
      continue
    fi
    if ! git -C "${REPO_DIR}" worktree add --detach "${wt}" "refs/remotes/origin/${branch}" >/dev/null 2>&1; then
      log "pr rebase: WARNING could not open a worktree for PR #${num} — skipping"
      rm -rf "${wt}"
      continue
    fi
    if ! git -C "${wt}" rebase "origin/${base}" >/dev/null 2>&1; then
      conflicts="$(git -C "${wt}" diff --name-only --diff-filter=U 2>/dev/null | tr '\n' ',' | sed 's/,$//' || true)"
      git -C "${wt}" rebase --abort >/dev/null 2>&1 || true
      git -C "${REPO_DIR}" worktree remove --force "${wt}" >/dev/null 2>&1 || true
      rm -rf "${wt}"
      git -C "${REPO_DIR}" worktree prune >/dev/null 2>&1 || true
      log "pr rebase: conflicts rebasing PR #${num} (${branch}) — handing issue #${issue} to needs-human: ${conflicts:-none reported}"
      gh_app issue comment "${issue}" --repo "${REPO}" \
        --body "The queue drainer tried to rebase ${branch} onto the latest ${base} and hit conflicts in: ${conflicts:-none reported}. The issue is now labeled needs-human — rebase the branch by hand, resolve the conflicts, and re-run the tests before reopening the review." >/dev/null 2>&1 || true
      gh_app pr comment "${num}" --repo "${REPO}" \
        --body "The drainer's rebase onto the latest ${base} hit conflicts in: ${conflicts:-none reported}. The linked issue was relabeled needs-human." >/dev/null 2>&1 || true
      if ! gh_app issue edit "${issue}" --repo "${REPO}" --remove-label agent-done --add-label needs-human >/dev/null 2>&1; then
        log "pr rebase: WARNING could not relabel issue #${issue} to needs-human — the pass continues"
      fi
    elif ! push_out="$(git -C "${wt}" push --force-with-lease="refs/heads/${branch}:${expected}" origin "HEAD:refs/heads/${branch}" 2>&1)"; then
      git -C "${REPO_DIR}" worktree remove --force "${wt}" >/dev/null 2>&1 || true
      rm -rf "${wt}"
      git -C "${REPO_DIR}" worktree prune >/dev/null 2>&1 || true
      log "pr rebase: WARNING --force-with-lease push failed for PR #${num} — the branch moved since the fetch (${push_out}) — skipping"
    else
      git -C "${REPO_DIR}" worktree remove --force "${wt}" >/dev/null 2>&1 || true
      rm -rf "${wt}"
      git -C "${REPO_DIR}" worktree prune >/dev/null 2>&1 || true
      log "pr rebase: PR #${num} rebased onto the latest ${base} and pushed with --force-with-lease"
    fi
  done <<< "${prs}"
}

# ensure_triage_label keeps the triage label resident (the
# QUEUE_DRAIN_LABEL_TRIAGE knob, default needs-triage): every
# discovery issue lands with it, so triage sees the queue (idempotent,
# warn-only — a missing label never fails the pass).
ensure_triage_label() {
  local name="${QUEUE_DRAIN_LABEL_TRIAGE:-needs-triage}"
  if gh_app label list --repo "${REPO}" --search "${name}" --limit 100 --json name --jq '.[].name' | grep -qx "${name}"; then
    return 0
  fi
  if gh_app label create "${name}" --repo "${REPO}" --color E99695 --description "Created by agents — needs human triage"; then
    log "triage: created label ${name}"
  else
    log "triage: WARNING could not ensure the ${name} label exists — discovery issues may land unlabeled"
  fi
}

cmd_run() {
  [ $# -eq 0 ] || die_usage run "run takes no arguments"
  check_prereqs
  REPO="$(repo_slug)" || die "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo"
  mkdir -p "$(dirname "${LOCK_FILE}")"
  exec 9>"${LOCK_FILE}"
  if ! flock -n 9; then
    log "another drain is running — skipping this pass"
    return 0
  fi
  if ! sync_checkout; then
    log "checkout not ready — skipping this pass"
    return 0
  fi
  # Between-session housekeeping: rebase every open queue PR the agent
  # already finished (agent-done) onto the latest default branch, so a
  # PR that waits for review never drifts. Warn-only — never fails the
  # pass.
  rebase_open_prs || log "pr rebase: WARNING the rebase sweep failed unexpectedly — the pass continues"
  # Discovery issues are filed with the triage label (see
  # build_prompt, QUEUE_DRAIN_LABEL_TRIAGE) — make sure the label
  # exists before any session can create one.
  ensure_triage_label
  # Self-heal before claiming: reap stuck agent-working claims. The
  # phase only warns — it never fails the pass or blocks new work.
  reap_stale_issues apply || log "reap: WARNING the stuck-claim sweep failed unexpectedly — the pass continues"
  # Review phase first: fresh human review input on the bot's open
  # queue PRs beats new work. One review session per pass; when one
  # launches, no new issue is picked until the next pass.
  if review_pass_once; then
    log "review pass launched a session — skipping new issue pickup until the next pass"
    return 0
  fi
  local n="" body="" prompt="" log_file="" stamp="" rc=0 pr_url="" reason="" dir="" err=""
  n="$(oldest_ready_issue)"
  if [ -z "${n}" ]; then
    log "queue empty — nothing to drain"
    return 0
  fi
  log "draining issue #${n}"
  body="$(issue_body "${n}")"
  if [ -z "${body}" ]; then
    block_issue "${n}" "the issue body is empty — fill in the template, then label it agent-ready again."
    return 0
  fi
  claim_issue "${n}"
  mkdir -p "${LOG_DIR}"
  stamp="$(date +%Y%m%d-%H%M%S)"
  log_file="${LOG_DIR}/issue-${n}-${stamp}.log"
  prompt="$(build_prompt "${n}" "${body}")"
  dir="${WORKTREE_DIR}/slot-0"
  if ! err="$(worktree_add "${dir}" "refs/remotes/origin/$(default_branch)")"; then
    block_issue "${n}" "queue-drainer could not set up the worktree ${dir} — ${err}"
    return 0
  fi
  log "agent session for #${n} — log: ${log_file}"
  session_run "${dir}" "${prompt}" >"${log_file}" 2>&1 || rc=$?
  session_worktree_remove "${dir}"
  # The session produced a log — attach it to the issue whatever the
  # exit code was, so failures are as inspectable as successes.
  upload_session_log "${n}" "${log_file}" "${stamp}"
  if [ "${rc}" -ne 0 ]; then
    if [ "${rc}" -eq 124 ]; then
      reason="the agent session timed out after ${TIMEOUT_SECONDS}s — see ${log_file}"
    else
      reason="the agent session exited ${rc} — see ${log_file}"
    fi
    log "issue #${n} failed: ${reason}"
    tail -n 20 "${log_file}" 2>/dev/null | colorize_log || true
    block_issue "${n}" "${reason}"
    return 0
  fi
  pr_url="$(find_closing_pr "${n}")"
  if [ -z "${pr_url}" ]; then
    reason="the agent session finished but no open PR with Closes #${n} was found — see ${log_file}"
    log "issue #${n}: ${reason}"
    block_issue "${n}" "${reason}"
    return 0
  fi
  log "issue #${n} done: ${pr_url}"
  return 0
}

# cmd_review runs the review pass on one PR by hand: every human input
# on that PR is reprocessed (the watermark is ignored — this doubles
# as the retry handle), and the watermark advances only after the
# launch. "Nothing to do" exits 0.
cmd_review() {
  local n="${1:-}" entries="" prs=""
  [ $# -eq 1 ] || die_usage review "review: expected a PR number"
  case "${n}" in
    ''|*[!0-9]*) die_usage review "review: expected a PR number" ;;
  esac
  check_prereqs
  REPO="$(repo_slug)" || die "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo"
  mkdir -p "$(dirname "${LOCK_FILE}")" "${LOG_DIR}"
  exec 9>"${LOCK_FILE}"
  if ! flock -n 9; then
    log "another drain is running — skipping this review"
    return 0
  fi
  if ! sync_checkout; then
    log "checkout not ready — skipping this review"
    return 0
  fi
  prs="$(open_queue_prs)" || prs=""
  if [ -n "${prs}" ] && ! printf '%s\n' "${prs}" | grep -qx -- "${n}"; then
    log "warning: PR #${n} is not an open queue PR right now — processing anyway"
  fi
  entries="$(review_filter_human "${n}")"
  if [ -z "${entries}" ]; then
    log "no human review input on PR #${n} — nothing to do"
    return 0
  fi
  log "manual review of PR #${n} — reprocessing every human input"
  review_launch "${n}" <<<"${entries}"
}

# cmd_clean reports stuck agent-working claims (the default) and reaps
# them with --apply. The apply path takes the run pass's non-blocking
# lock so a clean can never race a drain; the live-session probe is
# what covers a session that outlived a dead pass.
cmd_clean() {
  local arg mode="list"
  for arg in "$@"; do
    case "${arg}" in
      --apply) mode="apply" ;;
      *) die_usage clean "clean: unknown argument '${arg}'" ;;
    esac
  done
  command -v gh >/dev/null 2>&1 || die "gh not installed — install it, then re-run: make gh-app-install"
  [ -x "${GH_APP_TOKEN_BIN}" ] || die "GitHub App helper not found (${GH_APP_TOKEN_BIN}) — re-run: make gh-app-install"
  REPO="$(repo_slug)" || die "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo"
  if [ "${mode}" = "apply" ]; then
    mkdir -p "$(dirname "${LOCK_FILE}")"
    exec 9>"${LOCK_FILE}"
    if ! flock -n 9; then
      log "another drain is running — skipping this reap"
      return 0
    fi
  fi
  reap_stale_issues "${mode}" || log "reap: WARNING the stuck-claim sweep failed unexpectedly"
}

cmd_install() {
  die "install moved: make queue-drain-install (the Go drainer ships per-repo units: opencode-queue-drain@<repo>)"
}

cmd_status() {
  [ $# -eq 0 ] || die_usage status "status takes no arguments"
  if [ ! -f "${UNIT_DIR}/${TIMER_NAME}" ]; then
    printf 'queue drainer: not installed — re-run: make queue-drain-install\n'
    return 0
  fi
  local timer_state="unknown" result="unknown"
  if command -v systemctl >/dev/null 2>&1; then
    timer_state="$(systemctl --user is-active "${TIMER_NAME}" 2>/dev/null || true)"
    timer_state="${timer_state:-unknown}"
    # A oneshot service is inactive between runs; its Result says
    # whether the last pass succeeded.
    result="$(systemctl --user show "${SERVICE_NAME}" -p Result --value 2>/dev/null || true)"
    result="${result:-never ran}"
  fi
  printf 'queue drainer: timer %s, last run %s\n' "${timer_state}" "${result}"
  if [ -x "${GH_APP_TOKEN_BIN}" ] && command -v gh >/dev/null 2>&1; then
    local repo="" ready="" working="" blocked=""
    repo="$(repo_slug 2>/dev/null || true)"
    if [ -n "${repo}" ]; then
      ready="$(gh_app issue list --repo "${repo}" --label agent-ready --limit 100 --json number --jq 'length' 2>/dev/null || true)"
      working="$(gh_app issue list --repo "${repo}" --label agent-working --limit 100 --json number --jq 'length' 2>/dev/null || true)"
      blocked="$(gh_app issue list --repo "${repo}" --label needs-human --limit 100 --json number --jq 'length' 2>/dev/null || true)"
      printf 'queue drainer: %s ready, %s working, %s blocked\n' "${ready:-?}" "${working:-?}" "${blocked:-?}"
    fi
  fi
  if [ "${timer_state}" = "active" ]; then
    printf 'queue drainer: running (a pass every 5 minutes)\n'
  else
    printf 'queue drainer: not running — re-run: make queue-drain-install\n'
  fi
  return 0
}

cmd_uninstall() {
  die "uninstall moved: make queue-drain-uninstall (removes opencode-queue-drain@<repo> units)"
}

# log_stamp pulls the timestamp out of a session log filename
# (issue-12-20261130-091500.log -> 20261130-091500), including the
# review-suffixed form (issue-12-20261130-091500-review.log).
log_stamp() {
  local tail=""
  tail="${1##*/}"
  tail="${tail#issue-}"
  tail="${tail#*-}"
  tail="${tail%%.log}"
  tail="${tail%-review}"
  printf '%s\n' "${tail}"
}

# stamp_to_display renders a filename stamp as UTC YYYY-MM-DD HH:MM, or
# unknown when the arg is not a stamp.
stamp_to_display() {
  case "$1" in
    [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9])
      printf '%s-%s-%s %s:%s\n' "${1:0:4}" "${1:4:2}" "${1:6:2}" "${1:9:2}" "${1:11:2}"
      ;;
    *) printf 'unknown\n' ;;
  esac
}

# iso_to_display renders a GitHub ISO timestamp as UTC YYYY-MM-DD HH:MM.
iso_to_display() {
  local out=""
  out="$(date -u -d "$1" '+%Y-%m-%d %H:%M' 2>/dev/null || true)"
  if [ -n "${out}" ]; then
    printf '%s\n' "${out}"
    return 0
  fi
  case "$1" in
    [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]*)
      if [ "${#1}" -ge 16 ]; then
        printf '%s\n' "${1:0:10} ${1:11:5}"
        return 0
      fi
      ;;
  esac
  printf 'unknown\n'
}

# newest_log_in_dir prints the newest session log for one issue in DIR.
# Retries name their files with a later stamp, so the lexically last
# match wins (zero-padded stamps sort chronologically).
newest_log_in_dir() {
  local dir="$1" n="$2" f="" best=""
  for f in "${dir}"/issue-"${n}"-*.log; do
    [ -f "${f}" ] || continue
    best="${f}"
  done
  if [ -n "${best}" ]; then
    printf '%s\n' "${best}"
  fi
}

# newest_log_any prints the newest session log across all issues.
newest_log_any() {
  local dir="$1" f="" best="" stamp="" best_stamp=""
  for f in "${dir}"/issue-*.log; do
    [ -f "${f}" ] || continue
    stamp="$(log_stamp "${f}")"
    if [ -z "${best}" ] || [ "${stamp}" \> "${best_stamp}" ]; then
      best="${f}"
      best_stamp="${stamp}"
    fi
  done
  if [ -n "${best}" ]; then
    printf '%s\n' "${best}"
  fi
}

# issues_with_label prints "#<number> <title>" per issue carrying LABEL.
issues_with_label() {
  gh_app issue list --repo "${REPO}" --label "$1" --limit 100 \
    --json number,title \
    --jq '.[] | "#\(.number) \(.title)"' 2>/dev/null || true
}

# linked_pr prints the PR whose body closes issue N as newline-separated
# url/state/createdAt/mergedAt (empty when no PR mentions it). Newlines
# never appear in the four fields; tabs may, so field positions do not
# depend on them.
linked_pr() {
  # single-quoted jq program: the shell must not eat $pr
  # shellcheck disable=SC2016
  gh_app pr list --repo "${REPO}" --search "Closes #${1}" --state all --limit 10 \
    --json url,state,createdAt,mergedAt \
    --jq '.[0] as $pr | if $pr == null then empty else [($pr.url // ""), ($pr.state // ""), ($pr.createdAt // ""), ($pr.mergedAt // "")] | .[] end' \
    2>/dev/null || true
}

# working_since renders the start of issue N's newest session (the stamp
# in the newest log filename), unknown without a log.
working_since() {
  local log_file=""
  log_file="$(newest_log_in_dir "${LOG_DIR}" "$1")"
  if [ -n "${log_file}" ]; then
    stamp_to_display "$(log_stamp "${log_file}")"
  else
    printf 'unknown\n'
  fi
}

# done_since renders when issue N moved to agent-done: the linked PR's
# created time, unknown without a PR.
done_since() {
  local pr="" created=""
  pr="$(linked_pr "$1")"
  if [ -z "${pr}" ]; then
    printf 'unknown\n'
    return 0
  fi
  created="$(printf '%s\n' "${pr}" | sed -n 3p)"
  if [ -n "${created}" ]; then
    iso_to_display "${created}"
  else
    printf 'unknown\n'
  fi
}

# broken_since renders when issue N was labeled needs-human: the label
# event on the issue timeline, else the newest log's mtime, else
# unknown.
broken_since() {
  local out="" log_file="" mtime=""
  out="$(gh_app api "repos/${REPO}/issues/$1/timeline" --paginate \
    --jq '[.[] | select(.event == "labeled" and .label.name == "needs-human") | .created_at] | last // empty' \
    2>/dev/null | sort | tail -n 1 || true)"
  if [ -n "${out}" ]; then
    iso_to_display "${out}"
    return 0
  fi
  log_file="$(newest_log_in_dir "${LOG_DIR}" "$1")"
  if [ -n "${log_file}" ]; then
    mtime="$(stat -c %Y -- "${log_file}" 2>/dev/null || true)"
    if [ -n "${mtime}" ]; then
      date -u -d "@${mtime}" '+%Y-%m-%d %H:%M' 2>/dev/null || printf 'unknown\n'
      return 0
    fi
  fi
  printf 'unknown\n'
}

# list_section prints one label's rows: a count header, then per issue
# a number/title line and the emoji/timestamp/log line.
list_section() {
  local label="$1" emoji="$2" rows="" line="" n="" title="" count=0
  rows="$(issues_with_label "${label}")"
  if [ -z "${rows}" ]; then
    printf '%s (0)\n  none\n' "${label}"
    return 0
  fi
  count="$(printf '%s\n' "${rows}" | wc -l)"
  printf '%s (%s)\n' "${label}" "${count}"
  while read -r line; do
    n="${line%% *}"
    n="${n#\#}"
    title="${line#* }"
    list_row "${label}" "${emoji}" "${n}" "${title}"
  done <<< "${rows}"
}

# list_row prints the two-line entry for one issue.
list_row() {
  local label="$1" emoji="$2" n="$3" title="$4" log_file="" since="" then_ts=""
  log_file="$(newest_log_in_dir "${LOG_DIR}" "${n}")"
  since="$(working_since "${n}")"
  printf '  #%s %s\n' "${n}" "${title}"
  case "${label}" in
    agent-working)
      printf '    %s since %s · log %s\n' "${emoji}" "${since}" "${log_file:--}"
      ;;
    agent-done)
      then_ts="$(done_since "${n}")"
      printf '    %s since %s · done %s · log %s\n' "${emoji}" "${since}" "${then_ts}" "${log_file:--}"
      ;;
    needs-human)
      then_ts="$(broken_since "${n}")"
      printf '    %s since %s · broken %s · log %s\n' "${emoji}" "${since}" "${then_ts}" "${log_file:--}"
      ;;
  esac
}

cmd_list() {
  [ $# -eq 0 ] || die_usage list "list takes no arguments"
  check_prereqs
  if [ -z "${REPO}" ]; then
    REPO="$(repo_slug)" || die "cannot resolve the repo — set QUEUE_DRAIN_REPO or add an origin remote"
  fi
  printf 'queue-drain list (%s)\n' "${REPO}"
  list_section agent-working 🔄
  list_section agent-done ✅
  list_section needs-human ❌
}

cmd_logs() {
  local n="${1:-}" log_file=""
  [ $# -le 1 ] || die_usage logs "logs takes a single issue number"
  case "${n}" in
    ''|*[!0-9]*)
      if [ -n "${n}" ]; then
        die_usage logs "issue number must be numeric (got ${n})"
      fi
      log_file="$(newest_log_any "${LOG_DIR}")"
      ;;
    *)
      log_file="$(newest_log_in_dir "${LOG_DIR}" "${n}")"
      ;;
  esac
  if [ -z "${log_file}" ]; then
    if [ -n "${n}" ]; then
      die "no log file for issue #${n}"
    fi
    die "no session logs yet in ${LOG_DIR}"
  fi
  log "tailing ${log_file} (Ctrl-C to stop)"
  tail -f "${log_file}" | colorize_log
}

cmd_show() {
  local n="${1:-}"
  [ $# -eq 1 ] || die_usage show "show: expected an issue number"
  case "${n}" in
    ''|*[!0-9]*) die_usage show "show: expected an issue number" ;;
  esac
  check_prereqs
  if [ -z "${REPO}" ]; then
    REPO="$(repo_slug)" || die "cannot resolve the repo — set QUEUE_DRAIN_REPO or add an origin remote"
  fi
  if ! gh_app issue view "${n}" --repo "${REPO}" --json number,title,state >/dev/null 2>&1; then
    die "issue #${n} not found in ${REPO}"
  fi
  local row="" title="" state="" labels="" pr=""
  row="$(gh_app issue view "${n}" --repo "${REPO}" --json title,state,labels \
    --jq '.title, .state, ([.labels[].name] | join(", "))' 2>/dev/null || true)"
  title="$(printf '%s\n' "${row}" | sed -n 1p)"
  state="$(printf '%s\n' "${row}" | sed -n 2p)"
  labels="$(printf '%s\n' "${row}" | sed -n 3p)"
  printf 'queue-drain show #%s (%s)\n\n' "${n}" "${REPO}"
  printf '#%s %s (%s)\n' "${n}" "${title}" "${state}"
  printf 'labels: %s\n' "${labels}"
  pr="$(linked_pr "${n}")"
  if [ -n "${pr}" ]; then
    local pr_url="" pr_state="" pr_created="" pr_merged=""
    pr_url="$(printf '%s\n' "${pr}" | sed -n 1p)"
    pr_state="$(printf '%s\n' "${pr}" | sed -n 2p)"
    pr_created="$(printf '%s\n' "${pr}" | sed -n 3p)"
    pr_merged="$(printf '%s\n' "${pr}" | sed -n 4p)"
    printf 'pr: %s (%s, created %s' "${pr_url}" "${pr_state}" "$(iso_to_display "${pr_created}")"
    if [ -n "${pr_merged}" ]; then
      printf ', merged %s' "$(iso_to_display "${pr_merged}")"
    fi
    printf ')\n'
  fi
  printf 'working since: %s\n' "$(working_since "${n}")"
  case "${labels}" in
    *agent-done*) printf 'done since: %s\n' "$(done_since "${n}")" ;;
  esac
  case "${labels}" in
    *needs-human*) printf 'broken since: %s\n' "$(broken_since "${n}")" ;;
  esac
  local log_file="" lines="" tail_out=""
  log_file="$(newest_log_in_dir "${LOG_DIR}" "${n}")"
  if [ -z "${log_file}" ]; then
    printf 'log: none yet\n'
    return 0
  fi
  lines="$(wc -l < "${log_file}")"
  lines="${lines// }"
  printf 'log: %s (%s lines)\n' "${log_file}" "${lines}"
  tail_out="$(tail -n 15 -- "${log_file}" 2>/dev/null || true)"
  if [ -n "${tail_out}" ]; then
    printf 'last 15 lines:\n'
    printf '%s\n' "${tail_out}" | colorize_log | while read -r line; do
      printf '  %s\n' "${line}"
    done
  fi
}

# Per-command help: `<cmd> --help`/`-h` prints that command's help
# section and exits 0, before any argument parsing — for every
# dispatched verb, moved verbs included.
case "${1:-}" in
  run|review|install|status|list|logs|show|uninstall|clean|respond|respond-install|respond-status|respond-uninstall)
    if [ $# -ge 2 ]; then
      for _arg in "${@:2}"; do
        case "${_arg}" in
          -h|--help) command_help "${1}"; exit 0 ;;
        esac
      done
    fi
    ;;
esac

case "${1:-}" in
  run) shift; cmd_run "$@" ;;
  review) shift; cmd_review "$@" ;;
  install) cmd_install ;;
  status) shift; cmd_status "$@" ;;
  list) shift; cmd_list "$@" ;;
  logs) shift; cmd_logs "$@" ;;
  show) shift; cmd_show "$@" ;;
  uninstall) cmd_uninstall ;;
  clean) shift; cmd_clean "$@" ;;
  respond) shift; cmd_respond "$@" ;;
  respond-install)
    die "install moved: make queue-drain-respond-install (the Go drainer ships opencode-queue-drain-respond@<repo>)"
    ;;
  respond-status) shift; cmd_respond_status "$@" ;;
  respond-uninstall)
    die "uninstall moved: make queue-drain-respond-uninstall (removes opencode-queue-drain-respond@<repo>)"
    ;;
  -h|--help|"")
    usage
    if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
      exit 0
    fi
    exit 2
    ;;
  *)
    printf 'usage: %s {run|review|install|status|list|logs|show|uninstall|clean|respond|respond-install|respond-status|respond-uninstall} [--help]\n' "${self}" >&2
    exit 2
    ;;
esac
