# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- setup.sh git hooks (prek provisioning + wiring) -------------------------
# The hooks step must be self-provisioning: a bootstrap on a fresh machine
# has neither prek nor (necessarily) ~/.local/bin on PATH, so uv installs
# prek and setup.sh re-exports its bin dir. Everything here is stubbed:
# real prek would wire hooks into the actual repo tree (DIR points at it)
# and a real uv would hit the network mid-test.

case_setup_hooks_uv_provisions_and_wires() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  mv "${CASE_BIN}/prek" "${CASE_BIN}/prek.hidden"
  PATH="$(path_without prek)"
  export PATH
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "uv provisioning path exits 0"
  check_contains "${CASE_HOME}/out.log" "installing via 'uv tool install prek==${PREK_PIN}'" "provisioning announced (pinned from versions.env)"
  check_contains "${CASE_HOME}/out.log" "prek installed via uv" "provisioning success reported"
  check_contains "${STUB_LOG}" "uv tool install prek==${PREK_PIN}" "uv invoked with the pinned prek tool install"
  check_contains "${STUB_LOG}" "prek install" "git hook wired after provisioning"
  check_contains "${CASE_HOME}/out.log" "done: commits in" "wiring success reported"
  finish_case
}

case_setup_hooks_prek_present_skips_uv() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "prek-present path exits 0"
  check_not_contains "${STUB_LOG}" "uv tool" "uv not touched when prek already on PATH"
  check_contains "${STUB_LOG}" "prek install" "git hook wired"
  finish_case
}

case_setup_hooks_uv_fail_degrades() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  mv "${CASE_BIN}/prek" "${CASE_BIN}/prek.hidden"
  PATH="$(path_without prek)"
  export PATH
  STUB_UV_FAIL=1 setup_env
  local rc=$?
  check_rc 0 "${rc}" "failed provisioning still exits 0"
  check_contains "${STUB_LOG}" "uv tool install prek==${PREK_PIN}" "uv was attempted (pinned)"
  check_contains "${CASE_HOME}/out.log" "WARN 'uv tool install prek' failed" "failure warns instead of aborting"
  check_contains "${CASE_HOME}/out.log" "SKIP prek not found on PATH" "gates degrade to CI-only"
  check_not_contains "${STUB_LOG}" "prek install" "no wiring when prek absent"
  finish_case
}

case_setup_hooks_no_uv_no_prek() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  mv "${CASE_BIN}/prek" "${CASE_BIN}/prek.hidden"
  mv "${CASE_BIN}/uv" "${CASE_BIN}/uv.hidden"
  PATH="$(path_without prek uv)"
  export PATH
  setup_env
  local rc=$?
  check_rc 0 "${rc}" "no prek and no uv exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP prek not found on PATH" "CI-only degradation message"
  check_not_contains "${STUB_LOG}" "uv tool" "no uv attempted when absent"
  check_not_contains "${STUB_LOG}" "prek install" "no wiring when prek absent"
  finish_case
}

case_setup_no_skip_calls_director() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  SKIP_PACKAGES=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "director marker failure aborts setup.sh"
  check_contains "${STUB_LOG}" "marker-director invoked" "director sub-script invoked without SKIP_DIRECTOR"
  check_not_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script not reached after director failure"
  finish_case
}

case_setup_skip_director_only() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  SKIP_GO=1 SKIP_DIRECTOR=1 SKIP_PACKAGES=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "ollama marker failure aborts setup.sh"
  check_contains "${CASE_HOME}/out.log" "[go] SKIP_GO=1" "go skip message"
  check_contains "${CASE_HOME}/out.log" "[director] SKIP_DIRECTOR=1" "director skip message"
  check_not_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap does not complete"
  check_not_contains "${STUB_LOG}" "marker-go invoked" "go sub-script not invoked"
  check_not_contains "${STUB_LOG}" "marker-director invoked" "director sub-script not invoked"
  check_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script invoked without SKIP_OLLAMA"
  finish_case
}

case_setup_no_skip_calls_go() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  setup_skip_repo
  # SKIP_GO is the only missing guard in this invocation: after the skipped
  # Director and packages steps, setup.sh must reach the go step itself.
  SKIP_DIRECTOR=1 SKIP_PACKAGES=1 bash "${CASE_HOME}/repo/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "go marker failure aborts setup.sh"
  check_contains "${STUB_LOG}" "marker-go invoked" "go sub-script invoked without SKIP_GO"
  check_not_contains "${STUB_LOG}" "marker-ollama invoked" "ollama sub-script not reached after go failure"
  check_not_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap does not complete"
  finish_case
}
