# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- sync.sh web UI ---------------------------------------------------------

# Install the web unit the way web.sh install does (template with
# @FACTORY_ROOT@ replaced by this repo), so sync sees an aligned unit.
install_web_unit() {
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${ROOT}/opencode/opencode-web.service" > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
}

case_sync_web_restart_after_opencode() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_web_unit
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_LAND_OPENCODE=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync restarts the web UI after realigning opencode"
  check_contains "${CASE_HOME}/out.log" "[web] drift: opencode drifted — the service runs the old binary until restarted" "the stale binary is reported as web drift"
  check_contains "${CASE_HOME}/out.log" "[web] aligning: restarting the service..." "the web fix route is used"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-web.service" "the service is restarted after the new binary lands"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_web_unit_outdated() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf '[Unit]\nDescription=stale unit\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync refreshes an outdated web unit"
  check_contains "${CASE_HOME}/out.log" "[web] drift: unit differs from the repo template" "the stale unit is reported"
  check_contains "${CASE_HOME}/out.log" "[web] aligning: refreshing the unit from the repo template..." "the unit refresh route is used"
  check_contains "${STUB_LOG}" "systemctl --user daemon-reload" "systemd is reloaded after the refresh"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-web.service" "the service is restarted"
  check_contains "${CASE_HOME}/.config/systemd/user/opencode-web.service" "Restart=on-failure" "the unit now matches the template"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_web_down() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  install_web_unit
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_SYSTEMCTL_ACTIVE=inactive
  export STUB_SYSTEMCTL_STATE_FILE="${CASE_HOME}/web-active"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync starts a web service that is down"
  check_contains "${CASE_HOME}/out.log" "[web] drift: service not running" "the down service is reported"
  check_contains "${STUB_LOG}" "systemctl --user restart opencode-web.service" "the service is restarted"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_web_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync succeeds when the web UI is not installed"
  check_contains "${CASE_HOME}/out.log" "[web] SKIP not installed — skipping (run: opencode/web.sh install)" "an uninstalled web UI is skipped, not drift"
  check_not_contains "${STUB_LOG}" "restart opencode-web" "no service is touched"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "the final line still reports the pins"
  finish_case
}

case_sync_web_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf '[Unit]\nDescription=stale unit\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "sync --check exits 1 on web drift"
  check_contains "${CASE_HOME}/out.log" "[web] drift: unit differs from the repo template" "the drift is reported"
  check_contains "${CASE_HOME}/out.log" "sync --check: drift detected (no fixes applied; re-run make sync to align)" "check mode reports the drift"
  check_not_contains "${STUB_LOG}" "restart opencode-web" "check mode applies no fix"
  finish_case
}

case_sync_web_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/systemd/user"
  printf '[Unit]\nDescription=stale unit\n' > "${CASE_HOME}/.config/systemd/user/opencode-web.service"
  export SKIP_WEB=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_WEB=1 skips the web UI"
  check_contains "${CASE_HOME}/out.log" "[web] SKIP_WEB=1 — skipping" "the skip is reported"
  check_not_contains "${STUB_LOG}" "restart opencode-web" "no service is touched"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "the final line still reports the pins"
  finish_case
}
