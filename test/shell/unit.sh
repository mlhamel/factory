#!/usr/bin/env bash
# shellcheck disable=SC2329  # case_/__uc_ functions are invoked indirectly
# test/shell/unit.sh — seconds-fast unit tests for the shell helpers inside
# test/shell/run.sh.
#
# run.sh is a 4700-line integration harness: its only verification path is
# the full case suite (~4-6 min). Iterating on a helper there meant a full
# suite run per tweak (see #176). This harness instead source-extracts
# the named helpers straight out of run.sh — copy-extracting them by hand
# drifts, and extraction always tests what is committed — and drives them
# with table-driven scenarios in seconds.
#
# Extraction is deliberately dumb and mawk-portable: a wanted function is a
# column-0 `name() {` line up to the next column-0 `}`. A refactored header
# style therefore fails the harness loudly (missing-function error) instead
# of silently testing stale copies.
#
# Scenarios reuse run.sh's own run_case/finish_case, so output and the exit
# contract match the full suite (PASS/SKIP/FAIL lines, rc 125 = skip when an
# optional prerequisite is missing):
#
#   bash test/shell/unit.sh           # all helper scenarios
#   bash test/shell/unit.sh cleanup   # only scenarios matching "cleanup"
#
# The failure-sandbox helper case_sandbox_cleanup ships with the
# self-diagnosing-failures branch (#162, PR #174); until that lands its
# scenarios are skipped with a printed reason instead of failing a suite
# that cannot have them. Everything else must be present — a core helper
# gone from run.sh fails the harness loudly.
#
# make test runs this before the full shell suite: helper changes get a
# verdict in seconds, and only a green unit run justifies spending minutes
# on the integration suite.

set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
FILTER="${1:-}"
RUN_SH="${ROOT}/test/shell/run.sh"

PASS_COUNT=0
FAIL_COUNT=0
SKIP_COUNT=0
FAILED=()
CASE_FAILED=0
UC_FAILED=0

# --- helpers under test ------------------------------------------------------

# Required: the framework every scenario leans on. Missing any of these
# means this file no longer matches run.sh — fail, do not test empty air.
CORE_FNS="check_rc check_rc_nonzero check_empty check_contains \
check_not_contains check_line_order check_symlink_to check_mode \
path_without require_file new_case finish_case run_case"
# Optional: ships with a branch still in review; scenarios skip when absent.
OPTIONAL_FNS="case_sandbox_cleanup"

UNIT_TMP="$(mktemp -d "${TMPDIR:-/tmp}/factory-unit.XXXXXX")"
ROW_ERR="${UNIT_TMP}/row-err.log"
trap 'chmod -R u+w "${UNIT_TMP}" 2>/dev/null; rm -rf "${UNIT_TMP}"' EXIT

if [ ! -f "${RUN_SH}" ]; then
  echo "unit.sh: test/shell/run.sh not found at ${RUN_SH}" >&2
  exit 2
fi

# --- harness-level assertions ------------------------------------------------

# Deliberately NOT the run.sh check_* under test: an independent
# implementation keeps a broken helper from asserting (and passing) itself.

u_fail() {
  echo "  unit-FAIL: $1" >&2
  UC_FAILED=1
}

# UC_FAILED — harness-level scenario verdict. Deliberately separate from
# CASE_FAILED, which belongs to the helpers under test: rows deliberately
# flip CASE_FAILED to exercise failure branches, and each row's reset must
# not erase a genuine harness failure (a mutated helper must stay loud).

u_assert_eq() {
  local want="$1" got="$2" desc="$3"
  [ "${want}" = "${got}" ] || u_fail "${desc} (want '${want}', got '${got}')"
}

u_assert_exists() {
  [ -e "$1" ] || u_fail "$2"
}

u_assert_gone() {
  [ -e "$1" ] && u_fail "$2 (${1} still exists)"
  return 0
}

u_assert_contains() {
  local file="$1" needle="$2" desc="$3"
  grep -qF -- "${needle}" "${file}" || u_fail "${desc} (no '${needle}')"
}

u_assert_str_contains() {
  local haystack="$1" needle="$2" desc="$3"
  printf '%s' "${haystack}" | grep -qF -- "${needle}" \
    || u_fail "${desc} (no '${needle}')"
}

# --- extraction ---------------------------------------------------------------

# Slice the wanted top-level functions out of run.sh into functions.sh.
# Missing names are reported as `MISSING:<name>` lines on stderr, so the
# shell decides loudly which are fatal (core) and which are skippable.
extract_helpers() {
  awk -v wants="${CORE_FNS} ${OPTIONAL_FNS}" '
    BEGIN {
      n = split(wants, wl, " ")
      for (i = 1; i <= n; i++) wanted[wl[i]] = 1
      grabbed = 0
    }
    {
      if (grabbed) {
        print
        if ($0 == "}") grabbed = 0
        next
      }
      if (match($0, /^[A-Za-z_][A-Za-z0-9_]*\(\)[[:space:]]*\{[[:space:]]*$/)) {
        name = substr($0, 1, index($0, "(") - 1)
        if (name in wanted) {
          found[name] = 1
          grabbed = 1
          print
        }
      }
    }
    END {
      for (i = 1; i <= n; i++) {
        if (!(wl[i] in found)) print "MISSING:" wl[i] > "/dev/stderr"
      }
    }
  ' "${RUN_SH}" > "${UNIT_TMP}/functions.sh" 2> "${UNIT_TMP}/missing.log"
}

extract_helpers

if ! bash -n "${UNIT_TMP}/functions.sh" 2> /dev/null; then
  echo "unit.sh: extracted helpers do not parse; extraction logic broke:" >&2
  cat "${UNIT_TMP}/missing.log" >&2
  exit 2
fi

optional_missing=""

while IFS= read -r line; do
  [ -n "${line}" ] || continue
  case "${line}" in
    MISSING:*)
      fn="${line#MISSING:}"
      if printf ' %s ' "${CORE_FNS}" | grep -qF " ${fn} "; then
        echo "unit.sh: core helper ${fn}() is gone from run.sh; \
harness and script have drifted" >&2
        exit 2
      fi
      optional_missing="${optional_missing} ${fn}"
      ;;
  esac
done < "${UNIT_TMP}/missing.log"

# shellcheck disable=SC1090,SC1091  # generated from this repo's own run.sh above
. "${UNIT_TMP}/functions.sh"

# shellcheck disable=SC2086  # deliberate word split over the helper list
for fn in ${CORE_FNS}; do
  if ! command -v "${fn}" > /dev/null 2>&1; then
    echo "unit.sh: helper ${fn}() not defined after extraction" >&2
    exit 2
  fi
done

HAVE_case_sandbox_cleanup=0
if command -v case_sandbox_cleanup > /dev/null 2>&1; then
  HAVE_case_sandbox_cleanup=1
fi

# Shared guard for the three case_sandbox_cleanup scenarios: their helper
# ships with #162/#174 and scenarios skip (rc 125 for run_case) when absent.
skip_without_case_sandbox_cleanup() {
  if [ "${HAVE_case_sandbox_cleanup}" != "1" ]; then
    echo "SKIP: case_sandbox_cleanup not in this checkout's run.sh (ships with #162/#174)" >&2
    return 125
  fi
}

if [ -n "${optional_missing}" ]; then
  echo "unit.sh: helpers not in this checkout's run.sh:${optional_missing}" \
    "- their scenarios are skipped (the branch shipping them has not landed)" >&2
fi

# --- scenario plumbing --------------------------------------------------------

__uc_pass() { :; }
__uc_fail() { exit 2; }
__uc_skip() { exit 125; }

# require_nonroot — the keep-path scenarios break a directory's mode bits to
# force mkdir/mv failures; root ignores those bits (mkdir succeeds), so the
# rows mean nothing there. Bail out skipped (rc 125, caught by run_case)
# instead of failing spuriously.
require_nonroot() {
  [ "$(id -u)" -ne 0 ] || echo "SKIP: keep-path scenarios force permission failures; root ignores mode bits" >&2
  [ "$(id -u)" -ne 0 ]
}

# finish_scenario — end a scenario on its harness verdict: any u_fail marks
# UC_FAILED and the scenario exits 2 (run_case FAILs loudly); otherwise
# clear any deliberate CASE_FAILED flip the last exercised row left and
# exit through run.sh's own finish_case.
finish_scenario() {
  if [ "${UC_FAILED}" != 0 ]; then
    exit 2
  fi
  CASE_FAILED=0
  finish_case
}

# exec_assert_row — run one row of a helper-output table. Row layout:
# `fn|want CASE_FAILED|want stderr fragment|args...`. The assertion helpers
# under test flip CASE_FAILED to `want_FLIP` and either write a FAIL line to
# stderr containing `want_stderr` or stay silent. Reset CASE_FAILED per row
# so one row's failure cannot poison the next.
exec_assert_row() {
  local row="$1" fn want_flip want_err
  local p=() args=()
  IFS='|' read -ra p <<< "${row}"
  fn="${p[0]}"
  want_flip="${p[1]}"
  want_err="${p[2]}"
  args=("${p[@]:3}")
  : > "${ROW_ERR}"
  CASE_FAILED=0
  "${fn}" "${args[@]}" 2> "${ROW_ERR}"
  u_assert_eq "${want_flip}" "${CASE_FAILED}" "row ${fn} flips CASE_FAILED"
  if [ -n "${want_err}" ]; then
    u_assert_contains "${ROW_ERR}" "${want_err}" "row ${fn} stderr"
  else
    u_assert_eq "" "$(cat "${ROW_ERR}")" "row ${fn} stderr silence"
  fi
}

# --- scenarios ----------------------------------------------------------------

case_assert_rows() {
  local f empty link
  f="${UNIT_TMP}/fixture.txt"
  printf 'alpha\nbravo\n' > "${f}"
  chmod 644 "${f}"
  empty="${UNIT_TMP}/fixture-empty.txt"
  : > "${empty}"
  chmod 644 "${empty}"
  link="${UNIT_TMP}/fixture-link.txt"
  ln -s "${f}" "${link}"

  # fn|want CASE_FAILED|want stderr fragment|args...
  local rows=(
    "check_rc|0||0|0|rc passthrough"
    "check_rc|1|want exit|0|7|rc mismatch"
    "check_rc_nonzero|0||9|nonzero stays quiet"
    "check_rc_nonzero|1|want non-zero|0|zero flags"
    "check_empty|0||${empty}|empty passes"
    "check_empty|1|expected empty|${f}|nonempty flags"
    "check_contains|0||${f}|alpha|needle present"
    "check_contains|1|missing|${f}|delta|needle absent"
    "check_not_contains|0||${f}|delta|needle absent quiet"
    "check_not_contains|1|unexpected|${f}|alpha|needle present flags"
    "check_line_order|0||${f}|alpha|bravo|ordered ok"
    "check_line_order|1|ordered wrong|${f}|bravo|alpha|ordered wrong"
    "check_line_order|1|at line none|${f}|delta|alpha|ordered wrong"
    "check_symlink_to|0||${link}|${f}|symlink right target"
    "check_symlink_to|1|want symlink|${link}|${empty}|symlink wrong target"
    "check_symlink_to|1|want symlink|${f}|${f}|non-symlink flags"
    "check_mode|0||644|${f}|mode matches"
    "check_mode|1|want mode|755|${f}|mode mismatch flags"
    "check_mode|1|missing|644|${UNIT_TMP}/fixture-absent.txt|mode of absent file"
  )
  local row
  for row in "${rows[@]}"; do
    exec_assert_row "${row}"
  done
  finish_scenario
}

case_path_without_rows() {
  # b1 keeps real executables; b3 holds a NON-executable toolA copy that
  # must not count as resolvable; b2 keeps only toolA.
  local b1="${UNIT_TMP}/pw-b1" b2="${UNIT_TMP}/pw-b2" b3="${UNIT_TMP}/pw-b3"
  mkdir -p "${b1}" "${b2}" "${b3}"
  printf '#!/bin/sh\n' > "${b1}/toolA"
  printf '#!/bin/sh\n' > "${b1}/toolB"
  printf '#!/bin/sh\n' > "${b2}/toolA"
  printf 'data\n' > "${b3}/toolA"
  chmod 755 "${b1}/toolA" "${b1}/toolB" "${b2}/toolA"

  # path_without drops EVERY PATH dir where any listed tool is executable
  # (-x on the joined path, no PATH lookup) and keeps dirs that resolved
  # nothing or only non-executable files.
  local rows=(
    "toolA|${b3}|every resolving dir removed, non-exec dir kept"
    "toolB|${b3}:${b2}|listed tool keeps dirs without it"
    "toolA toolB|${b3}|shared resolution removes all matching dirs"
    "toolC|${b1}:${b3}:${b2}|tool absent from PATH keeps everything"
  )
  local row tools want desc got
  local t=()
  local saved_path="${PATH}"
  for row in "${rows[@]}"; do
    IFS='|' read -r tools want desc <<< "${row}"
    IFS=' ' read -r -a t <<< "${tools}"
    PATH="${b1}:${b3}:${b2}"
    got="$(path_without "${t[@]}")"
    u_assert_eq "${want}" "${got}" "path_without row: ${desc}"
  done
  PATH="${saved_path}"
  finish_scenario
}

case_require_file_rows() {
  # file(1) present on PATH -> rc 0; absent -> the rc-125 skip contract.
  local rows=(
    "present|0|"
    "absent|125|SKIP: file(1)"
  )
  local row mode want want_err bin rc out
  for row in "${rows[@]}"; do
    IFS='|' read -r mode want want_err <<< "${row}"
    bin="${UNIT_TMP}/rf-${mode}"
    mkdir -p "${bin}"
    if [ "${mode}" = "present" ]; then
      printf '#!/bin/sh\nexit 0\n' > "${bin}/file"
      chmod 755 "${bin}/file"
    fi
    : > "${ROW_ERR}"
    rc=0
    out="$(PATH="${bin}" require_file 2> "${ROW_ERR}")" || rc=$?
    u_assert_eq "${want}" "${rc}" "require_file with ${mode} file(1) exit code"
    u_assert_eq "0" "${CASE_FAILED}" \
      "require_file with ${mode} file(1) keeps CASE_FAILED clean"
    if [ -n "${want_err}" ]; then
      u_assert_str_contains "${out}" "${want_err}" \
        "require_file ${mode} stdout skip notice"
    else
      u_assert_eq "" "${out}" "require_file ${mode} stdout silence"
    fi
    u_assert_eq "" "$(cat "${ROW_ERR}")" "require_file ${mode} stderr silence"
  done
  finish_scenario
}

case_new_case_sandbox() {
  # Fresh sandbox: drainer environment dropped, HOME/STUB_LOG/PATH wired,
  # and the EXIT trap removes home and bin — asserted after the nested
  # subshell (where the trap actually fires) ends.
  local envlog="${UNIT_TMP}/newcase.env"
  local rc home bin
  (
    export BASH_ENV=/bash-env \
      QUEUE_DRAIN_GH_APP_TOKEN=t QUEUE_DRAIN_LOCK_FILE=t QUEUE_DRAIN_LOG_DIR=t \
      QUEUE_DRAIN_MODEL=t QUEUE_DRAIN_REPO=t QUEUE_DRAIN_REPO_DIR=t \
      QUEUE_DRAIN_SCRIPT=t QUEUE_DRAIN_SNAPSHOT=t QUEUE_DRAIN_SNAPSHOT_PATH=t \
      QUEUE_DRAIN_TIMEOUT_SECONDS=t
    (
      new_case
      for v in BASH_ENV QUEUE_DRAIN_GH_APP_TOKEN QUEUE_DRAIN_LOCK_FILE \
        QUEUE_DRAIN_LOG_DIR QUEUE_DRAIN_MODEL QUEUE_DRAIN_REPO \
        QUEUE_DRAIN_REPO_DIR QUEUE_DRAIN_SCRIPT QUEUE_DRAIN_SNAPSHOT \
        QUEUE_DRAIN_SNAPSHOT_PATH QUEUE_DRAIN_TIMEOUT_SECONDS; do
        [ -z "${!v+x}" ] || { echo "  unit-FAIL: new_case left ${v} set" >&2; exit 9; }
      done
      [ "${HOME}" = "${CASE_HOME}" ] || exit 10
      [ -f "${STUB_LOG}" ] || exit 11
      [ "${STUB_LOG}" = "${CASE_HOME}/stub.log" ] || exit 12
      [ "${PATH%%:*}" = "${CASE_BIN}" ] || exit 13
      [ -d "${CASE_BIN}" ] || exit 14
      printf 'home=%s\nbin=%s\n' "${CASE_HOME}" "${CASE_BIN}" > "${envlog}"
      exit 0
    )
  )
  rc=$?
  u_assert_eq "0" "${rc}" \
    "new_case sandbox (codes: 9 drainer env, 10 HOME, 11 STUB_LOG, 12 STUB_LOG path, 13 PATH order, 14 CASE_BIN)"
  home="$(sed -n 's/^home=//p' "${envlog}")"
  bin="$(sed -n 's/^bin=//p' "${envlog}")"
  u_assert_gone "${home}" "new_case EXIT trap removed the case home"
  u_assert_gone "${bin}" "new_case EXIT trap removed the case bin"
  finish_scenario
}

case_finish_case_rows() {
  local f rc
  for f in 0 1 7; do
    rc=0
    ( CASE_FAILED="${f}"; finish_case ) || rc=$?
    u_assert_eq "${f}" "${rc}" "finish_case exits with CASE_FAILED=${f}"
  done
  finish_scenario
}

case_run_case_rows() {
  # fn|want PASS|want FAIL|want SKIP|case name|FILTER|first stdout line
  local rows=(
    "__uc_pass|1|0|0|uc-alpha||PASS: uc-alpha"
    "__uc_fail|0|1|0|uc-beta||"
    "__uc_skip|0|0|1|uc-gamma||SKIP: uc-gamma"
    "__uc_pass|0|0|0|uc-delta|uc-be|"
    "__uc_skip|0|0|0|uc-epsilon|uc-be|"
  )
  local row fn wp wf ws name filter first out want_out counts
  for row in "${rows[@]}"; do
    IFS='|' read -r fn wp wf ws name filter first <<< "${row}"
    out="$(
      {
        # shellcheck disable=SC2034,SC2030  # FILTER is read by the extracted run_case; the counters are read below inside this same subshell
        FILTER="${filter}" PASS_COUNT=0 FAIL_COUNT=0 SKIP_COUNT=0 FAILED=()
        run_case "${name}" "${fn}"
        printf 'counts=%s/%s/%s failed=%s\n' \
          "${PASS_COUNT}" "${FAIL_COUNT}" "${SKIP_COUNT}" "${FAILED[*]:-}"
      } 2> "${ROW_ERR}"
    )"
    counts="counts=${wp}/${wf}/${ws} failed="
    [ "${wf}" = "1" ] && counts="${counts}${name}"
    if [ -n "${first}" ]; then
      want_out="${first}"$'\n'"${counts}"
    else
      want_out="${counts}"
    fi
    u_assert_eq "${want_out}" "${out}" "run_case row ${name} stdout+accounting"
    if [ "${wf}" = "1" ]; then
      u_assert_contains "${ROW_ERR}" "FAIL: ${name}" "run_case ${name} stderr"
    else
      u_assert_eq "" "$(cat "${ROW_ERR}")" "run_case ${name} stderr silence"
    fi
  done
  finish_scenario
}

case_cleanup_clean_rows() {
  skip_without_case_sandbox_cleanup || return 125
  # rc|desc — pass and skip both discard the sandbox and keep no keep-roots.
  local rows=(
    "0|pass cleans sandbox"
    "125|skip cleans sandbox"
  )
  local row rc desc base
  for row in "${rows[@]}"; do
    IFS='|' read -r rc desc <<< "${row}"
    base="$(mktemp -d "${UNIT_TMP}/cln.XXXXXX")"
    CASE_HOME="${base}/case-home"
    CASE_BIN="${base}/case-bin"
    mkdir -p "${CASE_HOME}" "${CASE_BIN}"
    echo marker > "${CASE_HOME}/out.log"
    echo marker > "${CASE_BIN}/stub"
    ROOT="${base}/repo"
    mkdir -p "${ROOT}/test/shell"
    : > "${ROW_ERR}"
    case_sandbox_cleanup "${rc}" 2> "${ROW_ERR}"
    u_assert_gone "${CASE_HOME}" "${desc}: home removed"
    u_assert_gone "${CASE_BIN}" "${desc}: bin removed"
    u_assert_gone "${ROOT}/test/shell/.last-failures" \
      "${desc}: no keep root left behind"
    u_assert_eq "" "$(cat "${ROW_ERR}")" "${desc}: stderr silence"
  done
  finish_scenario
}

case_cleanup_keep_rows() {
  skip_without_case_sandbox_cleanup || return 125
  require_nonroot || return 125
  # root|desc — a failing rc (7) keeps the sandbox: first choice is the
  # git-ignored repo dir; a repo keep root that cannot be created falls back
  # to TMPDIR; and a keep root already holding same-named leftovers is
  # skipped for the next root, so artifacts never nest or split.
  local rows=(
    "repo|keep lands in the repo dir on a failing rc"
    "ro-root|keep falls back to TMPDIR when the repo root cannot be created"
    "collision|keep root holding same-named leftovers is skipped for the next root"
  )
  local row mode desc base keep_dir
  for row in "${rows[@]}"; do
    IFS='|' read -r mode desc <<< "${row}"
    base="$(mktemp -d "${UNIT_TMP}/cln.XXXXXX")"
    CASE_HOME="${base}/case-home"
    CASE_BIN="${base}/case-bin"
    mkdir -p "${CASE_HOME}" "${CASE_BIN}"
    echo marker > "${CASE_HOME}/out.log"
    echo marker > "${CASE_BIN}/stub"
    ROOT="${base}/repo"
    TMPDIR="${base}/tmp"
    mkdir -p "${ROOT}/test/shell" "${TMPDIR}"
    if [ "${mode}" != "repo" ]; then
      TMPDIR="${base}/tmp/plain"
      mkdir -p "${TMPDIR}/factory-last-failures"
    fi
    if [ "${mode}" = "ro-root" ]; then
      chmod 555 "${ROOT}/test/shell"
    fi
    if [ "${mode}" = "collision" ]; then
      mkdir -p "${ROOT}/test/shell/.last-failures"
      echo stale > "${ROOT}/test/shell/.last-failures/case-home"
      echo stale > "${ROOT}/test/shell/.last-failures/case-bin"
    fi
    : > "${ROW_ERR}"
    case_sandbox_cleanup 7 2> "${ROW_ERR}"
    keep_dir="${ROOT}/test/shell/.last-failures"
    if [ "${mode}" = "repo" ]; then
      u_assert_exists "${keep_dir}/case-home" "${desc}"
      u_assert_exists "${keep_dir}/case-home/out.log" "${desc} keeps contents"
      u_assert_exists "${keep_dir}/case-bin" "${desc}"
      u_assert_gone "${CASE_HOME}" "${desc} moves home away"
      u_assert_gone "${CASE_BIN}" "${desc} moves bin away"
    elif [ "${mode}" = "ro-root" ]; then
      u_assert_gone "${keep_dir}" "${desc}: repo keep root not created"
    else
      u_assert_eq "stale" "$(cat "${keep_dir}/case-home")" \
        "${desc}: stale home leftover untouched"
      u_assert_eq "stale" "$(cat "${keep_dir}/case-bin")" \
        "${desc}: stale bin leftover untouched"
    fi
    if [ "${mode}" != "repo" ]; then
      u_assert_exists "${TMPDIR}/factory-last-failures/case-home" "${desc}"
      u_assert_exists "${TMPDIR}/factory-last-failures/case-home/out.log" \
        "${desc} keeps contents"
      u_assert_exists "${TMPDIR}/factory-last-failures/case-bin" "${desc}"
      u_assert_gone "${CASE_HOME}" "${desc} moves home away"
      u_assert_gone "${CASE_BIN}" "${desc} moves bin away"
    fi
    u_assert_contains "${ROW_ERR}" "case sandbox kept for diagnosis" \
      "${desc} announces the kept path"
    chmod -R u+w "${base}" 2> /dev/null
  done
  finish_scenario
}

case_cleanup_left_in_place() {
  skip_without_case_sandbox_cleanup || return 125
  require_nonroot || return 125
  # Neither keep root writable: the only copy must survive, with a printed
  # reason, never destroyed.
  local base="${UNIT_TMP}/cln-left"
  mkdir -p "${base}"
  CASE_HOME="${base}/case-home"
  CASE_BIN="${base}/case-bin"
  mkdir -p "${CASE_HOME}" "${CASE_BIN}"
  echo marker > "${CASE_HOME}/out.log"
  echo marker > "${CASE_BIN}/stub"
  ROOT="${base}/repo"
  TMPDIR="${base}/tmp"
  mkdir -p "${ROOT}/test/shell" "${TMPDIR}"
  chmod 555 "${ROOT}/test/shell" "${TMPDIR}"
  : > "${ROW_ERR}"
  case_sandbox_cleanup 7 2> "${ROW_ERR}"
  u_assert_exists "${CASE_HOME}/out.log" \
    "sandbox left in place when no keep root is writable"
  u_assert_exists "${CASE_BIN}" "bin is likewise left in place"
  u_assert_contains "${ROW_ERR}" "left in place" \
    "the left-in-place reason is printed"
  chmod -R u+w "${base}" 2> /dev/null
  finish_scenario
}

# --- main ---------------------------------------------------------------------

run_case "assert-rows" case_assert_rows
run_case "path-without-rows" case_path_without_rows
run_case "require-file-rows" case_require_file_rows
run_case "new-case-sandbox" case_new_case_sandbox
run_case "finish-case-rows" case_finish_case_rows
run_case "run-case-rows" case_run_case_rows
run_case "cleanup-clean-rows" case_cleanup_clean_rows
run_case "cleanup-keep-rows" case_cleanup_keep_rows
run_case "cleanup-left-in-place" case_cleanup_left_in_place

# The summary reads the top-level counters, incremented by run_case in the
# main loop. SC2031 fires because run-case-rows deliberately resets same-named
# counters inside a subshell to exercise run_case's accounting in isolation;
# those are local to it and can never leak into these reads.
# shellcheck disable=SC2031
echo "shell helper unit tests: ${PASS_COUNT} passed, ${FAIL_COUNT} failed, ${SKIP_COUNT} skipped"
# shellcheck disable=SC2031
if [ "${FAIL_COUNT}" -gt 0 ]; then
  # shellcheck disable=SC2031
  printf 'failed scenarios: %s\n' "${FAILED[@]}" >&2
  exit 1
fi
exit 0
