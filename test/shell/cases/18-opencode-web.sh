# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- opencode/web.sh ----------------------------------------------------------
# The web UI server: `run` execs `opencode serve` bound to the Tailscale
# IPv4; `install` writes the systemd user unit + password file; `status`
# probes the unit and the HTTP endpoint; `uninstall` removes the unit.
# The harness never touches the real HOME or systemd: new_case gives a
# scratch HOME and the systemctl/tailscale stubs answer for the machine.

case_web_run_tailscale() {
  new_case
  stub_opencode
  stub_tailscale
  mkdir -p "${CASE_HOME}/.config/factory"
  printf 'OPENCODE_PASSWORD=test-password\n' > "${CASE_HOME}/.config/factory/opencode-web.env"
  export OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run exits 0 when the stub server starts"
  check_contains "${CASE_HOME}/out.log" "serving the web UI on http://100.64.0.1:4096" "run announces the Tailscale URL"
  check_contains "${STUB_LOG}" "opencode serve --hostname 100.64.0.1 --port 4096" "run serves on the Tailscale IP"
  check_not_contains "${CASE_HOME}/out.log" "no password configured" "a password file silences the warning"
  finish_case
}

case_web_run_host_override() {
  new_case
  stub_opencode
  stub_tailscale
  export OPENCODE_WEB_HOST=10.0.0.5 OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run exits 0 with a host override"
  check_contains "${STUB_LOG}" "opencode serve --hostname 10.0.0.5 --port 4096" "the override wins over tailscale"
  check_not_contains "${STUB_LOG}" "tailscale ip -4" "the override skips the tailscale lookup"
  finish_case
}

case_web_run_no_password() {
  new_case
  stub_opencode
  stub_tailscale
  export OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run still starts without a password (generated per start)"
  check_contains "${CASE_HOME}/out.log" "no password configured" "the missing password is warned about"
  check_contains "${CASE_HOME}/out.log" "opencode/web.sh install" "the warning points at the install"
  finish_case
}

case_web_run_no_ip() {
  new_case
  stub_opencode
  stub_tailscale
  export STUB_TAILSCALE_RC=1 STUB_TAILSCALE_IP="" OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "run fails when tailscale never yields an IP"
  check_contains "${CASE_HOME}/out.log" "no Tailscale IPv4" "the failure names the missing IP"
  check_not_contains "${STUB_LOG}" "opencode serve" "the server never starts without an address"
  finish_case
}

case_web_run_systemd_path() {
  new_case
  mkdir -p "${CASE_HOME}/.opencode/bin"
  cat > "${CASE_HOME}/.opencode/bin/opencode" <<'OPENCODE_EOF'
#!/bin/sh
echo "opencode $*" >> "$STUB_LOG"
exit 0
OPENCODE_EOF
  chmod +x "${CASE_HOME}/.opencode/bin/opencode"
  stub_tailscale
  PATH="$(path_without opencode)"
  export OPENCODE_WEB_WAIT_SECONDS=0
  bash "${ROOT}/opencode/web.sh" run > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "run finds opencode in ~/.opencode/bin without it on PATH"
  check_contains "${CASE_HOME}/out.log" "serving the web UI on http://100.64.0.1:4096" "systemd-like PATH still announces the URL"
  check_contains "${STUB_LOG}" "opencode serve --hostname 100.64.0.1 --port 4096" "systemd-like PATH still reaches the server"
  check_not_contains "${CASE_HOME}/out.log" "opencode not installed" "the unit failure signature never reappears"
  finish_case
}

case_web_install() {
  new_case
  stub_opencode
  stub_tailscale
  stub_systemctl
  bash "${ROOT}/opencode/web.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "install exits 0"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-web.service" "${ROOT}/opencode/web.sh run" "the unit execs web.sh from the repo root"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-web.service" "Restart=on-failure" "the unit restarts on failure"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "install reloads systemd"
  check_contains "${STUB_LOG}" "systemctl --user enable --now opencode-web.service" "install enables and starts the unit"
  check_contains "${CASE_HOME}/out.log" "open http://100.64.0.1:4096" "install prints the laptop URL"
  check_contains "${CASE_HOME}/out.log" "password (generated" "install prints the generated password once"
  local mode=""
  mode="$(stat -c '%a' "${CASE_HOME}/.config/factory/opencode-web.env")"
  if [ "${mode}" != "600" ]; then
    echo "  FAIL: password file mode is ${mode}, want 600" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.config/factory/opencode-web.env" "OPENCODE_PASSWORD=" "the password file holds the variable"
  finish_case
}

case_web_install_keeps_password() {
  new_case
  stub_opencode
  stub_tailscale
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/factory"
  printf 'OPENCODE_PASSWORD=keep-me\n' > "${CASE_HOME}/.config/factory/opencode-web.env"
  bash "${ROOT}/opencode/web.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "install exits 0 with an existing password"
  check_contains "${CASE_HOME}/out.log" "keeping the existing password" "install does not rotate an existing password"
  check_not_contains "${CASE_HOME}/out.log" "password (generated" "no new password is printed"
  check_contains "${CASE_HOME}/.config/factory/opencode-web.env" "OPENCODE_PASSWORD=keep-me" "the existing password is untouched"
  finish_case
}

case_web_status_running() {
  new_case
  stub_tailscale
  stub_systemctl
  stub_curl
  bash "${ROOT}/opencode/web.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "unit active, HTTP 200" "status reports the unit and the probe"
  check_contains "${CASE_HOME}/out.log" "web UI: running" "a live unit + HTTP is running"
  finish_case
}

case_web_status_down() {
  new_case
  stub_tailscale
  stub_systemctl
  stub_curl
  export STUB_SYSTEMCTL_ACTIVE=inactive STUB_WEB_CODE=000
  bash "${ROOT}/opencode/web.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when the server is down"
  check_contains "${CASE_HOME}/out.log" "web UI: not answering" "a dead server is reported, not hidden"
  finish_case
}

case_web_uninstall() {
  new_case
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user" "${CASE_HOME}/.config/factory"
  printf '[Unit]\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  printf 'OPENCODE_PASSWORD=keep-me\n' > "${CASE_HOME}/.config/factory/opencode-web.env"
  bash "${ROOT}/opencode/web.sh" uninstall > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "uninstall exits 0"
  check_contains "${STUB_LOG}" "systemctl --user disable --now opencode-web.service" "uninstall disables the unit"
  if [ -f "${CASE_HOME}/.config/systemd/user/opencode-web.service" ]; then
    echo "  FAIL: unit file still present after uninstall" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.config/factory/opencode-web.env" "OPENCODE_PASSWORD=keep-me" "uninstall keeps the password file"
  check_contains "${CASE_HOME}/out.log" "password file kept" "uninstall says the password file is kept"
  finish_case
}

case_web_help() {
  new_case
  bash "${ROOT}/opencode/web.sh" --help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/out.log" "run the opencode web UI" "help describes the command"
  check_contains "${CASE_HOME}/out.log" "never" "help states the tailnet-only rule"
  check_not_contains "${CASE_HOME}/out.log" "set -euo pipefail" "help prints only the comment header, no code"
  check_not_contains "${CASE_HOME}/out.log" "@help-" "help extraction markers never leak into the output"
  finish_case
}

case_web_invalid_args() {
  new_case
  bash "${ROOT}/opencode/web.sh" --oops > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 2 "${rc}" "an unknown subcommand is rejected with exit 2"
  check_contains "${CASE_HOME}/out.log" "usage:" "usage line is printed"
  finish_case
}

case_status_web_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=active STUB_WEB_CODE=000
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a dead web UI"
  check_contains "${CASE_HOME}/out.log" "❌" "an active unit that does not answer is down"
  check_contains "${CASE_HOME}/out.log" "does not answer" "the row names the failed probe"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the down row"
  finish_case
}

case_status_web_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=inactive STUB_WEB_CODE=000
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with no web UI installed"
  check_contains "${CASE_HOME}/out.log" "⚠️" "an uninstalled web UI is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "not running (unit inactive)" "the row names the unit state"
  check_contains "${CASE_HOME}/out.log" "opencode/web.sh install" "the row points at the install"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_web_manual() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=inactive STUB_WEB_CODE=401
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a web UI running outside systemd"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a manual server is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "answering http://100.64.0.1:4096 but the unit is inactive" "the row separates the probe from the unit"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}
