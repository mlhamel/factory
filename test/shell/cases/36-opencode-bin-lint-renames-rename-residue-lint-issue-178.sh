# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- opencode/bin/lint-renames: rename-residue lint (issue #178) --------------

# Scratch-repo recipe for the lint-renames cases: script + pattern list
# copied beside a minimal tracked tree so a case can never touch the live
# tree, with optional planted stale invocations of the #135 removed names.
renames_lint_fixture() {
  local root="$1" stale="$2"
  mkdir -p "${root}/src"
  printf 'package main\n' > "${root}/src/main.go"
  printf 'docs for the current factory queue CLI\n' > "${root}/README.md"
  # shellcheck disable=SC2153
  cp "${ROOT}/opencode/bin/lint-renames" "${root}/"
  cp "${ROOT}/opencode/renames.list" "${root}/"
  if [ "${stale}" -eq 1 ]; then
    printf 'run it with make queue-drain-install or plain make queue-drain\n' \
      > "${root}/src/stale.txt"
    printf 'old verb: factory queue-drain clean\n' >> "${root}/src/stale.txt"
    printf 'old pkg path internal/queuedrain is gone\n' >> "${root}/src/stale.txt"
  fi
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

case_renames_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  renames_lint_fixture "${root}" 0
  ( cd "${root}" && LINT_RENAMES_LIST="${root}/renames.list" ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean tree exits 0"
  check_empty "${CASE_HOME}/out.log" "clean tree prints no hits"
  check_empty "${CASE_HOME}/err.log" "clean tree prints no summary"
  finish_case
}

case_renames_lint_stale() {
  new_case
  local root="${CASE_HOME}/repo"
  renames_lint_fixture "${root}" 1
  ( cd "${root}" && LINT_RENAMES_LIST="${root}/renames.list" ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "stale invocations fail the lint"
  check_contains "${CASE_HOME}/out.log" "src/stale.txt:1:" \
    "make queue-drain hit is reported as path:line"
  check_contains "${CASE_HOME}/out.log" "src/stale.txt:2:" \
    "old factory queue-drain verb reported at path:line"
  check_contains "${CASE_HOME}/out.log" "src/stale.txt:3:" \
    "old queuedrain package reported at path:line"
  check_contains "${CASE_HOME}/err.log" "stale invocation(s) found" \
    "summary names the residue"
  finish_case
}

case_renames_lint_allowlist() {
  new_case
  local root="${CASE_HOME}/repo"
  renames_lint_fixture "${root}" 0
  printf 'old make targets make queue-drain-list are history\n' \
    > "${root}/CHANGELOG.md"
  printf 'P2 note: the old make queue-drain-watch-install\n' > "${root}/TODOs.md"
  mkdir -p "${root}/changelog.d"
  printf 'fragment about QUEUE_DRAIN_SIGNALS\n' \
    > "${root}/changelog.d/2026-01-01-abcd123.md"
  git -C "${root}" add -A
  ( cd "${root}" && LINT_RENAMES_LIST="${root}/renames.list" ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "allowlisted historical files pass"
  check_empty "${CASE_HOME}/out.log" "no hits printed for allowlisted paths"
  finish_case
}

case_renames_lint_missing_list() {
  new_case
  local root="${CASE_HOME}/repo"
  mkdir -p "${root}"
  cp "${ROOT}/opencode/bin/lint-renames" "${root}/"
  printf 'make queue-drain show\n' > "${root}/stale.txt"
  ( cd "${root}" && ./lint-renames . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "missing pattern list is a hard error (exit 2)"
  check_contains "${CASE_HOME}/err.log" "pattern list missing" \
    "missing list is reported loudly"
  check_empty "${CASE_HOME}/out.log" "no hits printed when the list is missing"
  finish_case
}
