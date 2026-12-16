# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- setup-ollama.sh on Darwin ----------------------------------------------
# The VM is Linux, so Darwin is simulated with a stub uname. The brew stub
# makes `ollama` appear on PATH only after `brew install ollama`, like the
# real formula does.

case_ollama_darwin_install() {
  new_case
  PATH="$(path_without ollama)"
  export PATH
  stub_curl
  stub_uname
  stub_brew
  write_ollama_config
  STUB_UNAME_S=Darwin bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin install exits 0"
  check_contains "${STUB_LOG}" "brew install ollama" "ollama installed via Homebrew"
  check_contains "${STUB_LOG}" "brew services start ollama" "gateway started as a brew service"
  check_contains "${STUB_LOG}" "ollama pull qwen3:4b" "local model pulled after install"
  check_contains "${STUB_LOG}" "ollama pull glm-5.3-flash:cloud" "cloud model registered after install"
  check_contains "${CASE_HOME}/out.log" "Ollama gateway ready" "ready message"
  finish_case
}

case_ollama_darwin_no_brew() {
  new_case
  PATH="$(path_without ollama brew)"
  export PATH
  stub_curl
  stub_uname
  write_ollama_config
  STUB_UNAME_S=Darwin bash "${ROOT}/opencode/setup-ollama.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin without brew exits 0 (manual hint)"
  check_contains "${CASE_HOME}/out.log" "install manually with: brew install ollama" "manual hint"
  check_not_contains "${STUB_LOG}" "ollama pull" "no pull attempted without ollama"
  finish_case
}
