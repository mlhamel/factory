# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- setup.sh packages step on Darwin ---------------------------------------
# Darwin is simulated with a stub uname; the brew stub records every call.

case_setup_packages_darwin() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  stub_brew
  STUB_UNAME_S=Darwin SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin packages path exits 0"
  check_contains "${STUB_LOG}" "brew bundle --file=${ROOT}/homebrew/Brewfile" "brew bundle called with the repo Brewfile"
  check_contains "${CASE_HOME}/out.log" "[inotify] SKIP Darwin — Linux-only" "inotify skipped on Darwin"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  finish_case
}

case_setup_packages_darwin_no_brew() {
  new_case
  PATH="$(path_without brew)"
  export PATH
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  STUB_UNAME_S=Darwin SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin without brew exits 0"
  check_contains "${CASE_HOME}/out.log" "WARN Homebrew not found" "warns Homebrew is missing"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap continues without brew"
  check_not_contains "${STUB_LOG}" "brew bundle" "no bundle attempted without brew"
  finish_case
}

case_setup_packages_darwin_bundle_fail() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  stub_brew
  STUB_UNAME_S=Darwin STUB_BREW_BUNDLE_RC=1 SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "failed bundle does not abort the bootstrap"
  check_contains "${CASE_HOME}/out.log" "WARN brew bundle failed" "warns the bundle failed"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes despite the failure"
  finish_case
}

case_setup_packages_darwin_skip() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_uname
  stub_brew
  STUB_UNAME_S=Darwin SKIP_PACKAGES=1 SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_OLLAMA=1 bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_PACKAGES=1 exits 0 on Darwin"
  check_contains "${CASE_HOME}/out.log" "SKIP_PACKAGES=1" "skip message"
  check_not_contains "${STUB_LOG}" "brew bundle" "no bundle attempted when skipped"
  finish_case
}
