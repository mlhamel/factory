# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- bin/oh-fix ------------------------------------------------------------
# oh-fix retakes ownership of files the OpenHands agent (uid 10001) created
# or rewrote in a mounted workspace. Cases call it via `bash` (the file is
# mode 644 in git, like oc-tokens) with OH_CANVAS_UID set to the current
# uid, so the fixture files count as the agent's without needing root or a
# second uid; sudo is stubbed to pass through to the real command.

oh_fix_fixture() {
  local root="$1"
  mkdir -p "${root}/sub"
  printf '# README\n' > "${root}/README.md"; chmod 755 "${root}/README.md"
  printf '#!/usr/bin/env bash\necho hi\n' > "${root}/run.sh"; chmod 644 "${root}/run.sh"
  printf 'node_modules\n' > "${root}/.gitignore"; chmod 654 "${root}/.gitignore"
  cp /bin/true "${root}/data.bin"; chmod 755 "${root}/data.bin"
  printf 'inner\n' > "${root}/sub/inner.md"; chmod 700 "${root}/sub"
  chmod 644 "${root}/sub/inner.md"
}

case_oh_fix_happy() {
  require_file || return 125
  new_case
  stub_sudo_passthrough
  local root="${CASE_HOME}/org/repo"
  oh_fix_fixture "${root}"
  # shellcheck disable=SC2153
  OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" "${root}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "happy path exits 0"
  check_mode 644 "${root}/README.md" "stray +x removed from text file"
  check_mode 755 "${root}/run.sh" "shebang script gains +x"
  check_mode 644 "${root}/.gitignore" "group-only +x removed"
  check_mode 755 "${root}/data.bin" "binary keeps its mode"
  check_mode 644 "${root}/sub/inner.md" "file inside a 700 dir is fixed"
  check_contains "${CASE_HOME}/out.log" "returned to" "summary reports the retaken entries"
  finish_case
}

case_oh_fix_dry_run() {
  require_file || return 125
  new_case
  stub_sudo_passthrough
  local root="${CASE_HOME}/org/repo"
  oh_fix_fixture "${root}"
  OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" -n "${root}" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "dry-run exits 0"
  check_mode 755 "${root}/README.md" "dry-run leaves the stray +x alone"
  check_mode 644 "${root}/run.sh" "dry-run leaves the script without +x"
  check_mode 654 "${root}/.gitignore" "dry-run leaves the group-only +x alone"
  check_contains "${CASE_HOME}/out.log" "dry-run" "dry-run says so"
  check_contains "${CASE_HOME}/out.log" "would +x" "dry-run previews the mode fixes"
  finish_case
}

case_oh_fix_refuse() {
  new_case
  stub_sudo_passthrough
  mkdir -p "${CASE_HOME}/org" "${CASE_HOME}/outside"
  OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" "${CASE_HOME}/outside" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc_nonzero "${rc}" "target outside the allowed root fails"
  check_contains "${CASE_HOME}/err.log" "outside" "refusal names the allowed root"
  finish_case
}

case_oh_fix_no_args() {
  require_file || return 125
  new_case
  stub_sudo_passthrough
  local root="${CASE_HOME}/org/repo"
  oh_fix_fixture "${root}"
  git init -q "${root}" 2>/dev/null
  ( cd "${root}" && OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)" bash "${ROOT}/opencode/bin/oh-fix" > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" )
  local rc=$?
  check_rc 0 "${rc}" "no-args run exits 0"
  check_mode 644 "${root}/README.md" "no-args run fixes the current repo"
  check_contains "${CASE_HOME}/out.log" "${root}" "no-args run reports the repo root"
  finish_case
}
