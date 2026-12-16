# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- suite header: self-snapshot exec (issue #175) ----------------------------

# Runs whenever the suite filters for it, including inside the child suites of
# case_suite_self_snapshot: every assert must read like the shell parsing the
# exec-ed snapshot clone, not a live-editable path.
case_self_snapshot_guard_asserts() {
  new_case
  local snapshot="${RUN_SH_SNAPSHOT_PATH:-}" original="${RUN_SH_SCRIPT:-}"
  if [ -z "${snapshot}" ]; then
    echo "  FAIL: RUN_SH_SNAPSHOT_PATH is exported by the guard" >&2
    CASE_FAILED=1
  fi
  if [ -z "${original}" ]; then
    echo "  FAIL: RUN_SH_SCRIPT carries the original script path" >&2
    CASE_FAILED=1
  fi
  if [ "$0" != "${snapshot}" ]; then
    echo "  FAIL: \$0 is the exec-ed snapshot copy (got ${0})" >&2
    CASE_FAILED=1
  fi
  if [ ! -f "${snapshot}" ]; then
    echo "  FAIL: the snapshot copy exists while the run is live" >&2
    CASE_FAILED=1
  fi
  if [ ! -f "${original}" ]; then
    echo "  FAIL: the original script path still exists" >&2
    CASE_FAILED=1
  fi
  if ! cmp -s "${snapshot}" "${original}"; then
    echo "  FAIL: the snapshot copy is byte-identical to the original" >&2
    echo "  HINT: live run.sh diverges from the suite snapshot — was run.sh edited while the suite was running?" >&2
    CASE_FAILED=1
  fi
  if [[ "${snapshot}" != *"/opencode/run-sh/"* ]]; then
    echo "  FAIL: the snapshot lives in opencode/run-sh under TMPDIR" >&2
    CASE_FAILED=1
  fi
  finish_case
}

# The guard's contract, end to end: a copy of the suite reaches its aggregate
# line through the snapshot exec, an inherited snapshot marker whose path
# cannot match $0 makes the child re-snapshot instead of arming the cleanup
# trap against a foreign file (issue #79), and snapshots take themselves away.
case_suite_self_snapshot() {
  new_case
  local child_run child_log rc diverged_snapshot
  child_run="${CASE_HOME}/run.sh"
  cp -- "${ROOT}/test/shell/run.sh" "${child_run}"
  # The runner sources cases/ next to the script file (issue #848): a suite
  # copy without its cases tree cannot reach its aggregate line.
  cp -R -- "${ROOT}/test/shell/cases" "${CASE_HOME}/cases"
  # Scope the children's snapshots into this case's home: no cross-talk
  # with any other suite running concurrently.
  export TMPDIR="${CASE_HOME}/tmp"
  mkdir -p "${TMPDIR}"
  child_log="${CASE_HOME}/child.log"
  bash "${child_run}" suite-self-snapshot-guard > "${child_log}" 2>&1
  rc=$?
  check_rc 0 "${rc}" "a copy of the suite runs to its aggregate line"
  check_contains "${child_log}" "shell tests: 1 passed, 0 failed, 0 skipped" \
    "the child prints the full aggregate line"
  check_not_contains "${child_log}" "FAIL:" "the child reports no failed case"
  if ! cmp -s "${child_run}" "${ROOT}/test/shell/run.sh"; then
    echo "  FAIL: the suite copy is left untouched after the run" >&2
    CASE_FAILED=1
  fi
  # An inherited marker naming a foreign path must not arm the cleanup trap
  # against it: the child re-snapshots (its $0 is the copy, not the marker's
  # path) and the foreign file survives.
  cp -- "${ROOT}/test/shell/run.sh" "${CASE_HOME}/precious.sh"
  child_log="${CASE_HOME}/inherited.log"
  RUN_SH_SNAPSHOT=1 RUN_SH_SNAPSHOT_PATH="${CASE_HOME}/precious.sh" \
    bash "${child_run}" suite-self-snapshot-guard > "${child_log}" 2>&1
  rc=$?
  check_rc 0 "${rc}" "an inherited marker with a mismatched \$0 re-snapshots (issue #79)"
  check_contains "${child_log}" "PASS: suite-self-snapshot-guard" \
    "the re-snapshot child runs its filtered case"
  if ! cmp -s "${CASE_HOME}/precious.sh" "${ROOT}/test/shell/run.sh"; then
    echo "  FAIL: the file the stale marker named is never deleted" >&2
    CASE_FAILED=1
  fi
  # A live edit diverges run.sh from the in-flight snapshot; the guard must
  # still fail the run and pin the cause with the #227 hint. Armed markers
  # ($0 is the snapshot copy) pointing RUN_SH_SCRIPT at an already-diverged
  # file replay the same observed state: deterministic, no mid-run edit race.
  cp -- "${ROOT}/test/shell/run.sh" "${CASE_HOME}/run-diverged.sh"
  printf '# live edit\n' >> "${CASE_HOME}/run-diverged.sh"
  mkdir -p "${TMPDIR}/opencode/run-sh"
  diverged_snapshot="$(mktemp "${TMPDIR}/opencode/run-sh/run-sh.XXXXXX")"
  cp -- "${ROOT}/test/shell/run.sh" "${diverged_snapshot}"
  # The trusted-inherited snapshot ($0 == RUN_SH_SNAPSHOT_PATH) skips the
  # re-snapshot, so it sources cases/ next to itself too (issue #848).
  cp -R -- "${ROOT}/test/shell/cases" "${TMPDIR}/opencode/run-sh/cases"
  child_log="${CASE_HOME}/diverged.log"
  RUN_SH_SNAPSHOT=1 RUN_SH_SNAPSHOT_PATH="${diverged_snapshot}" \
    RUN_SH_SCRIPT="${CASE_HOME}/run-diverged.sh" \
    bash "${diverged_snapshot}" suite-self-snapshot-guard > "${child_log}" 2>&1
  rc=$?
  check_rc 1 "${rc}" "the guard fails the run when live run.sh diverges (#227)"
  check_contains "${child_log}" "FAIL: the snapshot copy is byte-identical to the original" \
    "the divergence is reported by its own assert"
  check_contains "${child_log}" \
    "HINT: live run.sh diverges from the suite snapshot — was run.sh edited while the suite was running?" \
    "the divergence hint prints beside the FAIL (#227)"
  check_contains "${child_log}" "shell tests: 0 passed, 1 failed, 0 skipped" \
    "the diverged child still reaches its aggregate line"
  # Snapshot copies clean up after themselves: the children are gone,
  # they took their mktemp copies with them.
  find "${TMPDIR}/opencode/run-sh" -name 'run-sh.*' > "${CASE_HOME}/leftover.log"
  check_empty "${CASE_HOME}/leftover.log" "no snapshot copies remain after the children exit"
  finish_case
}
