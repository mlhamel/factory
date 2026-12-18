# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- status.sh WSL2 posture row (#805) ----------------------------------------
# The row exists only on a WSL2 kernel, staged here through the
# WSL_OSRELEASE / WSL_VERSION seam because a test box is native. The row
# mirrors resolveSandboxKnobs' resolution: a QUEUE_SANDBOX that trims
# non-empty wins in the environment, else the first opencode-queue@*.env
# value backfills it, else the knob is empty (the loud host mode).

stage_wsl2_host() {
  # The same strings a real WSL2 kernel carries in both files.
  printf '5.15.167.4-microsoft-standard-WSL2\n' > "${CASE_HOME}/osrelease"
  printf 'Linux version 5.15.167.4-microsoft-standard-WSL2 (Microsoft@WSL2)\n' > "${CASE_HOME}/version"
  export WSL_OSRELEASE="${CASE_HOME}/osrelease" WSL_VERSION="${CASE_HOME}/version"
}

case_status_wsl2_docker_sandbox() {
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
  stage_wsl2_host
  export QUEUE_SANDBOX=docker
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "docker sandbox (supported route: docker-ce inside the distro" "docker knob states the supported WSL2 route"
  check_contains "${CASE_HOME}/out.log" "docs/queue-docker.md#wsl2" "the posture row points at the WSL2 doc"
  check_contains "${CASE_HOME}/out.log" "status: 8 ok, 0 degraded, 0 down" "docker sandbox raises the aligned tally to 8"
  check_not_contains "${CASE_HOME}/out.log" "unproven" "the docker knob carries no gVisor verdict"
  finish_case
}

case_status_wsl2_docker_daemon_down() {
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
  stage_wsl2_host
  export QUEUE_SANDBOX=docker STUB_DOCKER_INFO_RC=1
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "QUEUE_SANDBOX=docker but the docker daemon is unreachable" "a configured sandbox the host cannot serve is loud, not silent"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 1 down" "the unreachable daemon is a down row"
  finish_case
}

case_status_wsl2_gvisor_unproven() {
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
  stage_wsl2_host
  export QUEUE_SANDBOX=gvisor
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "QUEUE_SANDBOX=gvisor — unproven on this WSL2 kernel" "the gvisor knob is stated unproven, not gvisor"
  check_contains "${CASE_HOME}/out.log" "docker run --runtime=runsc --rm hello-world" "the row carries the #805 proof command"
  check_not_contains "${CASE_HOME}/out.log" "proven — the" "a read-only board never claims the proof"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 1 degraded, 0 down" "the unproven posture is a degraded row"
  finish_case
}

case_status_wsl2_host_mode() {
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
  stage_wsl2_host
  # No QUEUE_SANDBOX anywhere: install_queue_units' env file names no
  # QUEUE_SANDBOX and the environment stays unset, so the knob is empty —
  # the host-mode warning, never a silent claim.
  unset QUEUE_SANDBOX
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "host mode — sessions run straight on the WSL2 VM" "an empty knob warns host mode loudly"
  check_contains "${CASE_HOME}/out.log" "set QUEUE_SANDBOX=docker" "the warning names the supported knob"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 1 degraded, 0 down" "host mode is a degraded row"
  finish_case
}

case_status_wsl2_envfile_knob_backfills() {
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
  stage_wsl2_host
  # resolveSandboxKnobs' mirror: a set-but-empty QUEUE_SANDBOX backfills
  # from the installed env file — the docker knob there wins.
  export QUEUE_SANDBOX=
  printf 'QUEUE_SANDBOX=docker\n' >> "${HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 (it is a report, not a gate)"
  check_contains "${CASE_HOME}/out.log" "docker sandbox (supported route: docker-ce inside the distro" "the env-file knob backfills the empty environment value"
  check_contains "${CASE_HOME}/out.log" "status: 8 ok, 0 degraded, 0 down" "the backfilled docker knob tallies 8"
  check_not_contains "${CASE_HOME}/out.log" "host mode" "the env-file value must not collapse into host mode"
  # A systemd-shaped line — leading whitespace, spaces around =, quotes —
  # still resolves: the board endpoint-trims the line and strips the
  # surrounding quoting like the EnvironmentFile parse the drain runs
  # under. The line-endpoint trim must not eat the value's insides.
  sed -i 's|^QUEUE_SANDBOX=docker$|  QUEUE_SANDBOX = "docker"  |' "${HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  check_contains "${HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env" 'QUEUE_SANDBOX = "docker"' "the staged systemd-shaped line replaced the plain one"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out-shaped.log" 2>&1
  local rc_shaped=$?
  check_rc 0 "${rc_shaped}" "status exits 0 on the shaped env-file knob"
  check_contains "${CASE_HOME}/out-shaped.log" "docker sandbox (supported route: docker-ce inside the distro" "a whitespace-padded quoted env-file value still resolves docker"
  check_contains "${CASE_HOME}/out-shaped.log" "status: 8 ok, 0 degraded, 0 down" "the shaped knob tallies 8"
  check_not_contains "${CASE_HOME}/out-shaped.log" "host mode" "the shaped value must not collapse into host mode"
  # Value-internal whitespace stays invalid, mirror of the drain: the
  # endpoint-trimmed environment wins, the knob is "dock er", and the
  # board must show the invalid-knob row — not docker — for it.
  export QUEUE_SANDBOX='dock er'
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out-invalid.log" 2>&1
  local rc_invalid=$?
  check_rc 0 "${rc_invalid}" "status exits 0 on an invalid knob too"
  check_contains "${CASE_HOME}/out-invalid.log" "QUEUE_SANDBOX=dock er is not a supported knob value" "an internal-space knob stays invalid, raw value shown"
  check_not_contains "${CASE_HOME}/out-invalid.log" "docker sandbox" "the invalid knob must not be sanitized into a docker row"
  check_contains "${CASE_HOME}/out-invalid.log" "status: 7 ok, 1 degraded, 0 down" "the invalid knob tallies as one degraded row"
  finish_case
}

case_status_opencode_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 on drift (make sync --check is the gate)"
  check_contains "${CASE_HOME}/out.log" "❌" "opencode drift is a down row"
  check_contains "${CASE_HOME}/out.log" "differs from pinned" "drift row names the pin"
  check_contains "${CASE_HOME}/out.log" "re-run: make sync" "drift row points at make sync"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the drift"
  finish_case
}

case_status_director_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DIRECTOR_VERSION_OUTPUT="director version v1.0.0"
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 on director drift"
  check_contains "${CASE_HOME}/out.log" "❌" "director drift is a down row"
  check_contains "${CASE_HOME}/out.log" "differs from pinned" "drift row names the pin"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the drift"
  finish_case
}

case_status_director_doctor() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DIRECTOR_DOCTOR_RC=1
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when doctor fails"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a broken director is degraded, not down"
  check_contains "${CASE_HOME}/out.log" "doctor failed" "row names the failed health gate"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_canvas_stopped() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a stopped canvas"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a stopped canvas is degraded"
  check_contains "${CASE_HOME}/out.log" "stopped · image matches pin" "row separates running state from pin state"
  check_contains "${CASE_HOME}/out.log" "openhands/openhands.sh up" "row points at the canvas script"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_canvas_stale() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_DOCKER_IDENTITY="factory/agent-canvas:0.0.1-uid1234-gid1234 1234:1234"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a stale canvas image"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a running but stale canvas is degraded"
  check_contains "${CASE_HOME}/out.log" "agent-canvas:0.0.1" "row names the deployed image tag"
  check_contains "${CASE_HOME}/out.log" "differs from pinned" "row names the pin"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_canvas_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with no canvas container"
  check_contains "${CASE_HOME}/out.log" "❌" "an absent canvas is down"
  check_contains "${CASE_HOME}/out.log" "absent (pinned" "row names the absent component"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 2 degraded, 1 down" "summary counts the down row"
  finish_case
}

case_status_ollama_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_ollama
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_GATEWAY_RC=7
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a dead gateway (optional component)"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a dead gateway is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "not answering (localhost:11434)" "row names the probe"
  check_contains "${CASE_HOME}/out.log" "ollama serve" "row names the restart command"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_ollama_missing() {
  new_case
  PATH="$(path_without ollama)"
  export PATH
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export STUB_GATEWAY_RC=7
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 without ollama installed"
  check_contains "${CASE_HOME}/out.log" "⚠️" "a missing gateway is degraded, never down"
  check_contains "${CASE_HOME}/out.log" "not installed (optional)" "row says the gateway is optional"
  check_contains "${CASE_HOME}/out.log" "opencode/setup-ollama.sh" "row points at the ollama script"
  check_contains "${CASE_HOME}/out.log" "status: 4 ok, 3 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export SKIP_OPENCODE=1 SKIP_DIRECTOR=1 SKIP_CANVAS=1 SKIP_WEB=1
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with all SKIP_* set"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_OPENCODE=1)" "opencode row honors SKIP_OPENCODE"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_DIRECTOR=1)" "director row honors SKIP_DIRECTOR"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_CANVAS=1)" "canvas row honors SKIP_CANVAS"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_WEB=1)" "web row honors SKIP_WEB"
  check_not_contains "${CASE_HOME}/out.log" "❌" "skipped rows are never down rows"
  check_contains "${CASE_HOME}/out.log" "status: 1 ok, 6 degraded, 0 down" "summary counts only the still-probed component"
  finish_case
}

case_status_help() {
  new_case
  bash "${ROOT}/status.sh" --help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/out.log" "read-only status board" "help describes the board"
  check_contains "${CASE_HOME}/out.log" "never mutates" "help states the report-only contract"
  check_not_contains "${CASE_HOME}/out.log" "set -euo pipefail" "help prints only the comment header, no code"
  check_not_contains "${CASE_HOME}/out.log" "@help-" "help extraction markers never leak into the output"
  finish_case
}

case_status_invalid_args() {
  new_case
  bash "${ROOT}/status.sh" --oops > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 2 "${rc}" "an unknown flag is rejected with exit 2"
  check_contains "${CASE_HOME}/out.log" "usage:" "usage line is printed"
  finish_case
}
