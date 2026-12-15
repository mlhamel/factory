# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- setup-ollama.sh --------------------------------------------------------

case_ollama_happy() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "happy path exits 0"
  check_contains "${CASE_HOME}/out.log" "pulling local model qwen3:4b" "pulls the local model"
  check_contains "${CASE_HOME}/out.log" "registering cloud model glm-5.3-flash:cloud" "registers the cloud model"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "ollama pull called for local"
  check_contains "${STUB_LOG}" "ollama pull glm-5.3-flash:cloud" "ollama pull called for cloud"
  check_contains "${CASE_HOME}/out.log" "Ollama gateway ready" "ready message"
  finish_case
}

case_openhands_state_failures() {
  new_case
  stub_docker
  STUB_DOCKER_PS_A=openhands-canvas STUB_DOCKER_STOP_RC=1 \
    bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/stop.log" 2>&1
  check_rc_nonzero "$?" "failed stop aborts state migration"
  check_not_contains "$STUB_LOG" "--entrypoint tar" "backup does not race a failed stop"
  : > "$STUB_LOG"
  STUB_DOCKER_TAR_RC=1 bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/tar.log" 2>&1
  check_rc_nonzero "$?" "failed backup aborts state migration"
  check_not_contains "$STUB_LOG" "dst=/migrate-ownership.sh" "failed backup never changes ownership"
  : > "$STUB_LOG"
  STUB_DOCKER_MIGRATE_RC=1 bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/migrate.log" 2>&1
  check_rc_nonzero "$?" "failed ownership migration stays failed"
  check_not_contains "${CASE_HOME}/migrate.log" "Migration done" "no false success after migration error"
  finish_case
}
case_ollama_local_fail() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  STUB_OLLAMA_FAIL="qwen3:4b" bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "failed local pull aborts the script"
  check_contains "${CASE_HOME}/out.log" "pulling local model qwen3:4b" "local pull was attempted"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "ollama pull called for local"
  check_not_contains "${STUB_LOG}" "glm-5.3-flash:cloud" "cloud model not attempted after local failure"
  finish_case
}

case_ollama_cloud_fail() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  STUB_OLLAMA_FAIL="glm-5.3-flash:cloud" bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "failed cloud registration is a warning, not fatal"
  check_contains "${CASE_HOME}/out.log" "WARN could not register glm-5.3-flash:cloud" "warns about the cloud model"
  check_contains "${CASE_HOME}/out.log" "ollama signin" "points at ollama signin"
  check_contains "${CASE_HOME}/out.log" "gateway ready, but some cloud models are not registered" "reports partial readiness"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "local model still pulled"
  finish_case
}

case_ollama_skip() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  SKIP_OLLAMA=1 bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_OLLAMA=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP_OLLAMA=1" "skip message"
  check_not_contains "${STUB_LOG}" "ollama pull" "no pull attempted when skipped"
  finish_case
}

case_ollama_gateway_down() {
  new_case
  stub_curl
  stub_ollama
  write_ollama_config
  STUB_GATEWAY_RC=1 bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "dead gateway aborts the script"
  check_contains "${CASE_HOME}/out.log" "not answering on localhost:11434" "gateway error message"
  check_not_contains "${STUB_LOG}" "ollama pull" "no pull attempted without a gateway"
  finish_case
}
