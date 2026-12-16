# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- setup.sh ---------------------------------------------------------------

setup_env() {
  SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
}

case_setup_skip_pinned() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "skip path exits 0"
  check_contains "${CASE_HOME}/out.log" "already installed" "reports the installed binary"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  check_not_contains "${STUB_LOG}" "opencode.ai" "no installer download when pinned version is present"
  check_symlink_to "${CASE_HOME}/.config/opencode" "${ROOT}/opencode" "config symlink deployed"
  check_symlink_to "${CASE_HOME}/.local/bin/oh-fix" "${ROOT}/opencode/bin/oh-fix" "oh-fix installed to ~/.local/bin"
  finish_case
}

case_setup_drift() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  export STUB_OPENCODE_VERSION="2.2.0"
  stub_opencode
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "drift path exits 0"
  check_contains "${CASE_HOME}/out.log" "NOTE installed 2.2.0 differs from pinned ${OPENCODE_PIN}" "drift note names both versions"
  check_not_contains "${STUB_LOG}" "opencode.ai" "no reinstall without FORCE_OPENCODE"
  finish_case
}

case_setup_force() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  FORCE_OPENCODE=1 SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "force path exits 0"
  check_contains "${STUB_LOG}" "fake-opencode-installer args: --version ${OPENCODE_PIN}" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  finish_case
}

case_setup_fresh() {
  new_case
  PATH="$(path_without opencode)"
  export PATH
  stub_curl
  stub_dpkg
  stub_sudo
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${STUB_LOG}" "fake-opencode-installer args: --version ${OPENCODE_PIN}" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "not on PATH" "warns the binary is not on PATH yet"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  check_symlink_to "${CASE_HOME}/.config/opencode" "${ROOT}/opencode" "config symlink deployed"
  check_symlink_to "${CASE_HOME}/.local/bin/oh-fix" "${ROOT}/opencode/bin/oh-fix" "oh-fix installed to ~/.local/bin"
  finish_case
}

case_setup_skip_opencode() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  SKIP_GO=1 SKIP_OPENCODE=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_OPENCODE=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP_OPENCODE=1" "skip message"
  check_not_contains "${STUB_LOG}" "opencode.ai" "no installer download when skipped"
  finish_case
}
