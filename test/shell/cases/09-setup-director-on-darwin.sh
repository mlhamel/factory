# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- setup-director.sh on Darwin --------------------------------------------
# setup-director.sh itself is OS-agnostic; the OS-specific part is the
# fork installer, which maps uname to the upstream asset name. The fake
# installer logs the os/arch it sees, so this case proves the Darwin
# values reach it. Upstream ships darwin_arm64 and darwin_amd64
# tarballs (verified against the release download URLs).

case_director_darwin() {
  new_case
  director_fixture
  PATH="$(path_without director)"
  export PATH
  stub_curl
  stub_uname
  STUB_UNAME_S=Darwin STUB_UNAME_M=arm64 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin fresh install exits 0"
  check_contains "${STUB_LOG}" "fake-director-installer os=Darwin arch=arm64" "installer sees Darwin/arm64"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup message"
  finish_case
}
