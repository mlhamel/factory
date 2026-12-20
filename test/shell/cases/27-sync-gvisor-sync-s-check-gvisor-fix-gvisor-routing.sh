# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- sync gVisor (sync.sh's check_gvisor/fix_gvisor routing) ------------------
#
# gVisor joins a sync only when it is in scope: provisioned binaries in
# GVISOR_BIN_DIR (new_case pins it at the sandbox), or a queue instance's
# env file opting in with QUEUE_SANDBOX=gvisor. Cases that let gvisor.sh
# install pass the fixture's pins inline — versions.env's `${VAR:-…}`
# assignment keeps them, and sync.sh passes them through to gvisor.sh — so
# the fake release is verified against its own hash, not versions.env's.

# sync_gvisor_seed_binaries — model a completed gvisor.sh install minus
# the daemon.json registration: the fixture runsc + shim at the pin plus
# the gvisor-bin/ companions and the install marker gvisor.sh writes
# only after landing all of them. sync_gvisor_seed_aligned writes the
# registered daemon.json on top — the exact on-disk state gvisor.sh's
# fast path accepts. sync_gvisor_seed_half_install keeps only the
# binaries and the registration: the state the pre-sidecar installer of
# 2026-12-10 left behind (pinned `runsc --version`, registered runtime,
# unusable sandbox). All need gvisor_fixture run first.
sync_gvisor_seed_binaries() {
  local gv_bin="${CASE_HOME}/bin"
  mkdir -p "${gv_bin}"
  install -m 0755 "${CASE_HOME}/fixture/payload/runsc" "${gv_bin}/runsc"
  install -m 0755 "${CASE_HOME}/fixture/payload/containerd-shim-runsc-v1" \
    "${gv_bin}/containerd-shim-runsc-v1"
  mkdir -p "${gv_bin}/gvisor-bin"
  install -m 0755 "${CASE_HOME}/fixture/payload/gvisor-bin/gvisor_sentry" \
    "${gv_bin}/gvisor-bin/gvisor_sentry"
  install -m 0755 "${CASE_HOME}/fixture/payload/gvisor-bin/runsc-netgofer" \
    "${gv_bin}/gvisor-bin/runsc-netgofer"
  printf 'release-%s\n' "${GV_TEST_VER}" \
    > "${gv_bin}/.factory-gvisor-installed"
}

sync_gvisor_seed_aligned() {
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  sync_gvisor_seed_binaries
  mkdir -p "$(dirname "${gv_json}")"
  printf '{\n  "runtimes": {\n    "runsc": {\n      "path": "%s"\n    }\n  }\n}\n' \
    "${gv_bin}/runsc" > "${gv_json}"
}

sync_gvisor_seed_half_install() {
  local gv_bin="${CASE_HOME}/bin" gv_json="${CASE_HOME}/etc/docker/daemon.json"
  mkdir -p "${gv_bin}"
  install -m 0755 "${CASE_HOME}/fixture/payload/runsc" "${gv_bin}/runsc"
  install -m 0755 "${CASE_HOME}/fixture/payload/containerd-shim-runsc-v1" \
    "${gv_bin}/containerd-shim-runsc-v1"
  mkdir -p "$(dirname "${gv_json}")"
  printf '{\n  "runtimes": {\n    "runsc": {\n      "path": "%s"\n    }\n  }\n}\n' \
    "${gv_bin}/runsc" > "${gv_json}"
}

case_sync_gvisor_drift_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  stub_gvisor_curl
  # Binaries at the pin but no registration yet: in scope by the
  # provisioned-binaries rule, drift at the daemon.json layer. The daemon
  # is up but blind to runsc before the fix's restart; the post-restart
  # payload comes from the systemctl stub's restart arm.
  sync_gvisor_seed_binaries
  export STUB_DOCKER_PS_A="openhands-canvas"
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync converges a drifted gvisor install"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: ${CASE_HOME}/etc/docker/daemon.json does not register the runsc runtime" \
    "the unregistered runtime is named as drift"
  check_not_contains "${CASE_HOME}/out.log" "no runsc binary" \
    "the binaries report the pin — no binary drift"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligning: running docker/gvisor.sh (FORCE_GVISOR_RESTART=1) to land release-${GV_TEST_VER}..." \
    "the fix route runs the gvisor installer"
  check_contains "${CASE_HOME}/out.log" \
    "installed runsc + containerd-shim-runsc-v1 (release-${GV_TEST_VER}) to ${CASE_HOME}/bin" \
    "the fix lands the pinned binaries"
  check_contains "${CASE_HOME}/out.log" \
    "creating ${CASE_HOME}/etc/docker/daemon.json with the runsc runtime" \
    "the fix registers the runtime"
  check_contains "${CASE_HOME}/out.log" \
    "restarted docker to activate the runsc runtime" "the forced restart happens"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the re-check verifies all four layers"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  check_mode 755 "${CASE_HOME}/bin/runsc" "runsc installed 0755"
  check_contains "${STUB_LOG}" "systemctl restart docker" "the restart ran under the harness"
  check_contains "${STUB_LOG}" "sudo -n true" \
    "the fix probed for passwordless sudo before delegating"
  check_contains "${STUB_LOG}" "sudo -n env FORCE_GVISOR_RESTART=1 bash" \
    "the fix delegated to gvisor.sh through sudo -n (not its interactive sudo)"
  finish_case
}

case_sync_gvisor_no_sudo_warns() {
  # AC1 of the sudo-gate contract: on a host where passwordless sudo is
  # unavailable (locked sudoers), the drifted gVisor is NOT auto-repaired
  # and does NOT abort the sync. The gate probe runs, the delegation
  # never happens, the human gets `make gvisor-install`, and sync still
  # exits 0 with the classic three-pin final line.
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_locked
  # Binaries at the pin but no registration: in scope, drift at the
  # daemon.json layer, exactly like the drift-heals case — the only
  # difference is the sudo stub. The fixture exists (pins GV_TEST_VER
  # / GV_TEST_SHA for the invocation) even though nothing downloads it.
  gvisor_fixture || return 125
  sync_gvisor_seed_binaries
  export STUB_DOCKER_PS_A="openhands-canvas"
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a locked sudo never fails make sync"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: ${CASE_HOME}/etc/docker/daemon.json does not register the runsc runtime" \
    "the drift is still named"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: no passwordless sudo — gVisor not repaired; run 'make gvisor-install' once by hand and re-run make sync" \
    "the locked-sudo warning names the human command"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: gVisor is still drifting — run 'make gvisor-install' when convenient; never enough to fail a sync" \
    "the residual gvisor-only drift is a warning, not a failure"
  check_not_contains "${CASE_HOME}/out.log" "components are still drifting after the fixes" \
    "the gvisor-only drift takes no exit-1 branch"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" \
    "the classic final line prints, without the gvisor segment"
  check_not_contains "${STUB_LOG}" "env FORCE_GVISOR_RESTART=1 bash" \
    "locked sudo: no delegation to gvisor.sh happened"
  check_not_contains "${STUB_LOG}" "systemctl restart docker" \
    "locked sudo: nothing restarted the daemon"
  check_contains "${STUB_LOG}" "sudo -n true" \
    "the locked-sudo branch came from the gate probe itself"
  finish_case
}

case_sync_gvisor_delegate_fails_warns() {
  # The delegation runs (passwordless sudo) but gvisor.sh itself fails —
  # here at its download step, before any escalation — and sync still
  # exits 0 with the warning that names the human command, instead of
  # letting `set -euo pipefail` kill the whole run.
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  gvisor_fixture || return 125
  sync_gvisor_seed_binaries
  export STUB_DOCKER_PS_A="openhands-canvas"
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc"
  # a curl that refuses: gvisor.sh dies at its download, before its
  # first sudo escalation, so the STUB_LOG shows the delegation attempt
  # and no restart.
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo "curl $*" >> "$STUB_LOG"
exit 1
CURL_EOF
  chmod +x "${CASE_BIN}/curl"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a failed gvisor.sh delegation never fails make sync"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligning: running docker/gvisor.sh (FORCE_GVISOR_RESTART=1) to land release-${GV_TEST_VER}..." \
    "the fix route still tries the delegation"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: docker/gvisor.sh did not align gVisor (see its output above); run 'make gvisor-install' by hand and re-run make sync" \
    "the delegation-failure warning names the human command"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] warning: gVisor is still drifting — run 'make gvisor-install' when convenient; never enough to fail a sync" \
    "the residual gvisor-only drift is a warning, not a failure"
  check_not_contains "${CASE_HOME}/out.log" "components are still drifting after the fixes" \
    "the gvisor-only drift takes no exit-1 branch"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" \
    "the classic final line prints, without the gvisor segment"
  check_contains "${STUB_LOG}" "sudo -n env FORCE_GVISOR_RESTART=1 bash" \
    "the delegation was attempted through sudo -n"
  check_not_contains "${STUB_LOG}" "systemctl restart docker" \
    "the failed installer never reached the restart"
  finish_case
}

case_sync_gvisor_aligned_noop() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  gvisor_fixture || return 125
  sync_gvisor_seed_aligned
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an aligned gvisor keeps sync green"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "all four gvisor layers verify without a fix"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "no fix route runs"
  check_not_contains "${STUB_LOG}" "curl" "nothing is fetched"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  finish_case
}

case_sync_gvisor_half_install_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  require_jq || return 125
  gvisor_fixture || return 125
  stub_gvisor_curl
  sync_gvisor_seed_half_install
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runsc runc"
  # The 2026-12-10 incident state: binaries at the pin, runtime
  # registered, daemon live — but the install marker and the gvisor-bin/
  # companions missing, so `runsc --version` keeps reporting healthy while
  # every `--runtime runsc` container 127s. The marker layer must flag
  # the drift and the fix must land the companions without touching the
  # registered, live daemon.
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync converges a half-installed gvisor"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: ${CASE_HOME}/bin/.factory-gvisor-installed missing or stale — the release-${GV_TEST_VER} install never completed (gvisor-bin/ companions absent)" \
    "the incomplete install is named as drift"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligning: running docker/gvisor.sh (FORCE_GVISOR_RESTART=1) to land release-${GV_TEST_VER}..." \
    "the fix route runs the gvisor installer"
  check_contains "${CASE_HOME}/out.log" \
    "installed gvisor-bin/ companions to ${CASE_HOME}/bin/gvisor-bin" \
    "the fix lands the companion sidecar"
  check_contains "${CASE_HOME}/out.log" \
    "runsc runtime already registered in ${CASE_HOME}/etc/docker/daemon.json" \
    "the fix leaves the registration alone"
  check_contains "${CASE_HOME}/out.log" \
    "docker daemon already offers runsc" "the daemon needs no restart to heal"
  check_not_contains "${STUB_LOG}" "systemctl restart" "the fix never restarts the daemon"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the re-check verifies all four layers"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  finish_case
}

case_sync_gvisor_restart_pending_heals() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  stub_sudo_passthrough
  require_jq || return 125
  gvisor_fixture || return 125
  stub_gvisor_curl
  sync_gvisor_seed_aligned
  export STUB_DOCKER_PS_A="openhands-canvas"
  # Binary and daemon.json are at the pin, but the live daemon has not
  # been told yet — the state `make gvisor-install` leaves on a box with
  # running containers. The fix's forced restart flips the probe even
  # though `docker ps -q` is non-empty.
  printf 'Runtimes: runc\n' > "${CASE_HOME}/docker-info"
  export STUB_DOCKER_INFO_FILE="${CASE_HOME}/docker-info" \
    STUB_DOCKER_INFO_POST_RESTART=" Runtimes: runsc runc" \
    STUB_DOCKER_PS_Q="prod-container-id"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync converges the restart-pending state"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: the live docker daemon does not offer runsc (restart pending)" \
    "the pending restart is the drift"
  check_not_contains "${CASE_HOME}/out.log" "no runsc binary" "the binaries are at the pin"
  check_contains "${CASE_HOME}/out.log" \
    "restarted docker to activate the runsc runtime" \
    "the forced restart happens despite the containers"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the re-check sees a daemon that now offers runsc"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  check_contains "${STUB_LOG}" "systemctl restart docker" "the restart ran under the harness"
  finish_case
}

case_sync_gvisor_skipped() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  gvisor_fixture || return 125
  sync_gvisor_seed_aligned
  export STUB_DOCKER_PS_A="openhands-canvas" \
    STUB_DOCKER_INFO=" Runtimes: runsc runc" \
    SKIP_GVISOR=1
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_GVISOR=1 keeps sync green"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] SKIP_GVISOR=1 — skipping" "the skip line names the off switch"
  check_not_contains "${CASE_HOME}/out.log" "[gvisor] aligned" \
    "a skipped gvisor is not verified"
  check_not_contains "${CASE_HOME}/out.log" "/ gvisor" \
    "final line keeps the three-pin form"
  finish_case
}

case_sync_gvisor_out_of_scope() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "an unprovisioned, unopted-in machine stays green"
  check_not_contains "${CASE_HOME}/out.log" "[gvisor]" \
    "gVisor is silent when out of scope"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" \
    "the three-pin final line is unchanged"
  check_not_contains "${CASE_HOME}/out.log" "/ gvisor" \
    "final line does not claim a gvisor segment"
  finish_case
}

case_sync_gvisor_env_opt_in() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  gvisor_fixture || return 125
  sync_gvisor_seed_aligned
  install_queue_units
  printf 'QUEUE_SANDBOX=gvisor\n' \
    >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runsc runc"
  RUNSC_VERSION="${GV_TEST_VER}" RUNSC_SHA512="${GV_TEST_SHA}" \
    bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a queue instance's opt-in puts gVisor in scope"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] aligned: runsc release-${GV_TEST_VER} installed, registered and live" \
    "the opt-in scope verifies gvisor even on a machine without a prior install"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "gvisor already aligned — nothing to fix"
  check_contains "${CASE_HOME}/out.log" \
    "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN}) / gvisor ${GV_TEST_VER}" \
    "final line appends the gvisor segment"
  finish_case
}

case_sync_gvisor_check_report_only() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  stub_systemctl
  # A queue instance's QUEUE_SANDBOX=gvisor puts gVisor in scope on a
  # machine with no binaries: --check reports the binary drift and exits
  # 1 without applying any fix (also covers the binary-layer drift line,
  # which the short-circuit hides from the other fix cases).
  install_queue_units
  printf 'QUEUE_SANDBOX=gvisor\n' \
    >> "${CASE_HOME}/.config/systemd/user/opencode-queue@${QUEUE_SLUG}.env"
  export STUB_DOCKER_PS_A="openhands-canvas" STUB_DOCKER_INFO=" Runtimes: runc"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "--check exits 1 with gvisor drifted"
  check_contains "${CASE_HOME}/out.log" \
    "[gvisor] drift: no runsc binary in ${CASE_HOME}/bin" "the missing runsc binary is named"
  check_not_contains "${CASE_HOME}/out.log" "does not register the runsc runtime" \
    "a binary drift short-circuits the deeper layers"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${CASE_HOME}/out.log" "/ gvisor" \
    "final line keeps the three-pin form"
  check_not_contains "${STUB_LOG}" "sudo install" "--check runs no installer"
  finish_case
}

case_status_queue_active() {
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
  check_rc 0 "${rc}" "status exits 0 with an active drainer timer"
  check_contains "${CASE_HOME}/out.log" "opencode-queue@${QUEUE_SLUG}.timer active" "the board has an ok drainer row"
  check_contains "${CASE_HOME}/out.log" "timer active" "an active timer is ok"
  check_contains "${CASE_HOME}/out.log" "status: 7 ok, 0 degraded, 0 down" "summary counts all seven rows ok"
  finish_case
}

case_status_queue_absent() {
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
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with the drainer not installed"
  check_contains "${CASE_HOME}/out.log" "not installed" "the missing install is a warning, not an error"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts the degraded drainer row"
  finish_case
}

case_status_queue_skips() {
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
  export STUB_DOCKER_PS="openhands-canvas"
  SKIP_QUEUE=1 bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with the drainer skipped"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_QUEUE=1)" "the skipped row says so"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts the skipped row"
  finish_case
}
