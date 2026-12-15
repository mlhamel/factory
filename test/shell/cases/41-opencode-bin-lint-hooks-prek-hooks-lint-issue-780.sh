# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- opencode/bin/lint-hooks: prek hooks lint (issue #780) -------------------

# Scratch-repo recipe for the lint-hooks cases: script copied beside a
# minimal tracked tree so a case can never touch the live tree. nogit=1
# leaves the tree outside any git work tree (prek needs one, the script
# skips); dirty=1 leaves a tracked file modified after the commit (the
# fixer hooks in the real config would rewrite it, so the script skips).
# Both paths end in a commit so `git status --porcelain` is trustworthy.
hooks_lint_fixture() {
  local root="$1" nogit="${2:-0}" dirty="${3:-0}"
  mkdir -p "${root}/scripts"
  printf '#!/usr/bin/env bash\necho hi\n' > "${root}/scripts/hi.sh"
  # shellcheck disable=SC2153
  cp "${ROOT}/opencode/bin/lint-hooks" "${root}/"
  if [ "${nogit}" -eq 0 ]; then
    git -C "${root}" init -q -b main
    git -C "${root}" add -A
    git -C "${root}" -c user.email=case@example -c user.name=case commit -qm fixture
    if [ "${dirty}" -eq 1 ]; then
      printf '# uncommitted change\n' >> "${root}/scripts/hi.sh"
    fi
  fi
}

# hooks_lint_fake_prek DIR — prek stand-in for PREK_BIN or the case PATH:
# records its argv (the exact invocation the script runs) to
# PREK_ARGV_FILE when set, prints one Failed hook line when PREK_FAULT is
# set, exits ${PREK_EXIT} (default 0, findings exit 1 like the real prek,
# a prek-infra exit >1 carries an env-build error line).
hooks_lint_fake_prek() {
  local dir="$1"
  cat > "${dir}/prek" <<'FAKE'
#!/usr/bin/env bash
[ -n "${PREK_ARGV_FILE:-}" ] && printf '%s\n' "$*" > "${PREK_ARGV_FILE}"
if [ -n "${PREK_FAULT:-}" ]; then
  printf 'shebang-check...................................Failed\n'
  exit 1
fi
if [ "${PREK_EXIT:-0}" -gt 1 ]; then
  printf 'prek: environment build failed (uv unavailable)\n'
fi
exit "${PREK_EXIT:-0}"
FAKE
  chmod 0755 "${dir}/prek"
}

case_lint_hooks_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean hooked tree exits 0"
  check_empty "${CASE_HOME}/out.log" "clean run forwards nothing"
  check_empty "${CASE_HOME}/err.log" "clean run prints no skip warning"
  finish_case
}

case_lint_hooks_findings() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_FAULT=1 ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "findings fail the lint (exit 1)"
  check_contains "${CASE_HOME}/out.log" "shebang-check" \
    "prek's finding output reaches the make log"
  check_contains "${CASE_HOME}/err.log" "prek reported hook findings under ." \
    "findings verdict names the repo"
  finish_case
}

case_lint_hooks_ci_parity_invocation() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && unset PREK_BIN PREK_EXIT PREK_FAULT; PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "PATH-resolved prek runs the hooks"
  check_contains "${dump}" "run --show-diff-on-failure --color never --all-files" \
    "invocation matches CI's prek line with colors muted for the make log"
  finish_case
}

case_lint_hooks_no_prek() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  ( cd "${root}" && unset PREK_BIN; PATH="$(path_without prek)" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "absent prek skips the stage (exit 0)"
  check_contains "${CASE_HOME}/err.log" "no executable prek" \
    "skip names the missing prek"
  check_contains "${CASE_HOME}/err.log" "skipping the hooks lint" \
    "skip points at CI's gate"
  finish_case
}

case_lint_hooks_prek_bin_not_executable() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  printf '#!/usr/bin/env bash\n' > "${CASE_BIN}/dull"
  chmod 0644 "${CASE_BIN}/dull"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/dull" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "unusable PREK_BIN is a setup error (exit 2)"
  check_contains "${CASE_HOME}/err.log" "PREK_BIN is not executable" \
    "setup error names the unusable binary"
  finish_case
}

case_lint_hooks_dirty_tree() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}" 0 1
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "dirty tracked tree skips rather than lets fixers loose (exit 0)"
  check_contains "${CASE_HOME}/err.log" "uncommitted changes" \
    "skip names the dirty tree"
  check_empty "${dump}" "prek is never invoked on a dirty tree"
  finish_case
}

case_lint_hooks_no_git() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}" 1 0
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "non-git tree skips (exit 0)"
  check_contains "${CASE_HOME}/err.log" "is not a git work tree" \
    "skip names the missing git root"
  check_empty "${dump}" "prek is never invoked outside a work tree"
  finish_case
}

case_lint_hooks_prek_error() {
  new_case
  local root="${CASE_HOME}/repo" dump="${CASE_HOME}/argv.log"
  hooks_lint_fixture "${root}"
  hooks_lint_fake_prek "${CASE_BIN}"
  : > "${dump}"
  ( cd "${root}" && PREK_BIN="${CASE_BIN}/prek" PREK_EXIT=3 PREK_ARGV_FILE="${dump}" ./lint-hooks . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "prek infra failure skips, not fails (exit 0)"
  check_contains "${CASE_HOME}/err.log" "prek run failed (exit 3)" \
    "skip carries prek's own exit code"
  check_contains "${CASE_HOME}/err.log" "prek: environment build failed" \
    "prek's own output reaches the make log"
  finish_case
}

case_lint_hooks_usage() {
  new_case
  local root="${CASE_HOME}/repo"
  hooks_lint_fixture "${root}"
  ( cd "${root}" && ./lint-hooks -x ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "unknown option is a usage error"
  check_contains "${CASE_HOME}/err.log" "usage: lint-hooks [dir]" \
    "usage line printed on stderr"
  ( cd "${root}" && ./lint-hooks "${CASE_HOME}/missing" ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 2 "${rc2}" "missing directory is a setup error"
  check_contains "${CASE_HOME}/err2.log" "not a directory" \
    "setup error names the bad path"
  finish_case
}

run_case "hooks-lint-clean" case_lint_hooks_clean
run_case "hooks-lint-findings" case_lint_hooks_findings
run_case "hooks-lint-ci-parity-invocation" case_lint_hooks_ci_parity_invocation
run_case "hooks-lint-no-prek" case_lint_hooks_no_prek
run_case "hooks-lint-prek-bin-not-executable" case_lint_hooks_prek_bin_not_executable
run_case "hooks-lint-dirty-tree-skip" case_lint_hooks_dirty_tree
run_case "hooks-lint-no-git-skip" case_lint_hooks_no_git
run_case "hooks-lint-prek-error-skip" case_lint_hooks_prek_error
run_case "hooks-lint-usage" case_lint_hooks_usage
