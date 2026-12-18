# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- status.sh ----------------------------------------------------------------
# status.sh is a report: exit 0 always, mutates nothing. Captured output
# is plain (the banner palette is TTY-only) with the ✅/⚠️/❌ markers intact.
# Host ollama is real, so every case stubs curl; faked ollama presence comes
# from stub_ollama, absence from path_without.

case_status_all_aligned() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_gh
  stub_factory
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  install_queue_units
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 0 down" "summary tallies a fully aligned machine"
  check_contains "${CASE_HOME}/out.log" "answering (localhost:11434)" "ollama row probes the gateway"
  check_not_contains "${CASE_HOME}/out.log" "⚠️" "aligned machine has no degraded rows"
  check_not_contains "${CASE_HOME}/out.log" "❌" "aligned machine has no down rows"
  check_not_contains "${CASE_HOME}/out.log" "queue sandbox" "the WSL2 posture row stays native-silent (#805)"
  if grep -q "$(printf '\033')" "${CASE_HOME}/out.log"; then
    echo "  FAIL: captured status output is plain (palette must stay TTY-only)" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${STUB_LOG}" "fake-opencode-installer" "status runs no installers"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "status runs no installers"
  finish_case
}
