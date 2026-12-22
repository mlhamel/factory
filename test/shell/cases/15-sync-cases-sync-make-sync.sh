# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- sync cases (sync.sh / make sync) ---------------------------------------

case_sync_all_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync exits 0 when every component matches the pins"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions (open ${OPENCODE_PIN} / director ${DIRECTOR_PIN} / canvas ${CANVAS_PIN})" "final line names all three pins"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "no fix routes run when already aligned"
  finish_case
}

case_sync_opencode_drift() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_LAND_OPENCODE=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync aligns a drifted opencode"
  check_contains "${CASE_HOME}/out.log" "[opencode] drift: 1.2.3 differs from pinned ${OPENCODE_PIN}" "opencode drift is reported"
  check_contains "${CASE_HOME}/out.log" "[opencode] aligning to ${OPENCODE_PIN} (FORCE_OPENCODE=1; isolated from the other components)..." "opencode fix route is used"
  check_not_contains "${CASE_HOME}/out.log" "aligning to ${DIRECTOR_PIN}" "director is not reinstalled"
  check_contains "${STUB_LOG}" "fake-opencode-installer landed" "fake installer lands the pinned binary"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_director_drift() {
  new_case
  director_fixture
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0"
  export STUB_LAND_DIRECTOR=1
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${CASE_HOME}/director-repo/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync aligns a drifted director"
  check_contains "${CASE_HOME}/out.log" "[director] drift: director version v1.20.0 differs from pinned ${DIRECTOR_PIN}" "director drift is reported"
  check_contains "${CASE_HOME}/out.log" "[director] aligning to ${DIRECTOR_PIN} (FORCE_DIRECTOR=1)..." "director fix route is used"
  check_not_contains "${CASE_HOME}/out.log" "aligning to ${OPENCODE_PIN}" "opencode is not reinstalled"
  check_contains "${STUB_LOG}" "fake-director-installer landed" "fake installer lands the pinned director"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_canvas_up() {
  new_case
  stub_curl
  stub_docker
  seed_image_stamps
  stub_setfacl
  stub_getfacl
  stub_opencode
  stub_director
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  export STUB_DOCKER_LAND_MARK="${CASE_HOME}/canvas-land-mark"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync brings the Canvas up when no container exists"
  check_contains "${CASE_HOME}/out.log" "[canvas] drift: no openhands-canvas container" "canvas absence is reported"
  check_contains "${CASE_HOME}/out.log" "[canvas] aligning: no container, bringing the Canvas up..." "canvas up route is used"
  check_contains "${STUB_LOG}" "docker build" "pinned canvas image is built"
  check_contains "${STUB_LOG}" "docker start openhands-canvas" "the landed container is started"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_canvas_restart() {
  new_case
  stub_curl
  stub_docker
  seed_image_stamps
  stub_setfacl
  stub_getfacl
  stub_opencode
  stub_director
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_DOCKER_IDENTITY="old-image openhands"
  export STUB_DOCKER_LAND_MARK="${CASE_HOME}/canvas-land-mark"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync recreates a drifted canvas container"
  check_contains "${CASE_HOME}/out.log" "[canvas] drift: container is 'old-image openhands'" "identity drift is reported"
  check_contains "${CASE_HOME}/out.log" "[canvas] aligning: recreating the container from the pinned image (restart)..." "restart route is used"
  check_contains "${STUB_LOG}" "docker stop openhands-canvas" "old container is stopped"
  check_contains "${STUB_LOG}" "docker rm openhands-canvas" "old container is removed"
  check_contains "${STUB_LOG}" "docker build" "pinned image is rebuilt"
  check_contains "${STUB_LOG}" "docker start openhands-canvas" "the container comes back on the pinned image"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "re-check confirms the alignment"
  finish_case
}

case_sync_check_aligned() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--check exits 0 when aligned"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line still summarizes the pins"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "--check runs no installers"
  finish_case
}

case_sync_check_drift() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "--check exits 1 on drift"
  check_contains "${CASE_HOME}/out.log" "sync --check: drift detected (no fixes applied; re-run make sync to align)" "report-only verdict names the no-fixes behavior"
  check_contains "${CASE_HOME}/out.log" "[opencode] drift: 1.2.3 differs from pinned ${OPENCODE_PIN}" "the drift itself is named"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${STUB_LOG}" "fake-opencode-installer" "--check runs no installers"
  finish_case
}

case_sync_docker_missing() {
  new_case
  stub_opencode
  stub_director
  # docker must be genuinely unresolvable for sync.sh's `command -v docker`
  # gate, but path_without docker drops /usr/bin wholesale — including the
  # id/grep/head sync.sh itself needs. Mirror /usr/bin (minus docker) into an
  # overlay dir and keep it ahead of the pruned search path.
  local no_docker_bin="${CASE_HOME}/bin-no-docker"
  mkdir -p "${no_docker_bin}"
  for entry in /usr/bin/*; do
    case "${entry##*/}" in docker) continue ;; esac
    ln -s "${entry}" "${no_docker_bin}/"
  done
  PATH="${no_docker_bin}:$(path_without docker)" bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a missing docker never fails a sync"
  check_contains "${CASE_HOME}/out.log" "[canvas] SKIP docker not available — skipping (a broken sync never breaks a session)" "canvas skip is announced"
  check_contains "${CASE_HOME}/out.log" "[images] SKIP docker not available — skipping (a broken sync never breaks a session)" "images skip is announced with the canvas one"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "nothing is fixed for a missing docker"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "sync still succeeds"
  finish_case
}

case_sync_still_drifting() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_OPENCODE_VERSION="1.2.3"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "a fix that does not land is a failure"
  check_contains "${STUB_LOG}" "fake-opencode-installer args" "the fix attempted a reinstall"
  check_not_contains "${STUB_LOG}" "fake-opencode-installer landed" "the installer did not land a binary"
  check_contains "${CASE_HOME}/out.log" "sync: components are still drifting after the fixes" "the honest verdict is reported"
  check_not_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "no success line on failure"
  finish_case
}

case_sync_images_noop_when_pin_unchanged() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "sync exits 0 when images already match the pin"
  check_contains "${CASE_HOME}/out.log" "[images] aligned: factory-queue-base:${OPENCODE_PIN}" "the base layer probes aligned"
  check_contains "${CASE_HOME}/out.log" "[images] aligned: factory-queue-factory:${OPENCODE_PIN}" "the repo layer probes aligned"
  check_not_contains "${STUB_LOG}" "docker build" "unchanged pin + present images rebuild nothing"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_rebuild_when_pin_moves() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  printf '%s\n' "1.2.3" > "${HOME}/.local/share/factory/docker/base.stamp"
  printf '%s\n' "1.2.3" > "${HOME}/.local/share/factory/docker/factory.stamp"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a moved pin rebuilds and re-lands"
  check_contains "${CASE_HOME}/out.log" "[images] drift: factory-queue-base:${OPENCODE_PIN} was stamped 1.2.3 — the pinned tag is ${OPENCODE_PIN}" "the stale stamp is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligning: building the session images at factory (docker/build.sh)..." "the rebuild is dispatched"
  check_contains "${STUB_LOG}" "docker build" "docker/build.sh ran"
  check_contains "${HOME}/.local/share/factory/docker/base.stamp" "$(image_stamp_line docker/base.Dockerfile)" "base stamp refreshed to pin + content (#1023)"
  check_contains "${HOME}/.local/share/factory/docker/factory.stamp" "$(image_stamp_line docker/projects/factory.Dockerfile)" "repo stamp refreshed to pin + content (#1023)"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_dockerfile_change_rebuilds_at_pin() {
  # #1023: a merged Dockerfile change marks exactly its layer drifted
  # even though the versions.env pin never moved — the seed writes the
  # stamp the pre-change content produced, so the layer reads as
  # pin-matched, hash-mismatched.
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  printf '%s\n' "${OPENCODE_PIN} 0000000000000000000000000000000000000000000000000000000000000000" \
    > "${HOME}/.local/share/factory/docker/factory.stamp"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a content change at an unchanged pin rebuilds and re-lands"
  check_contains "${CASE_HOME}/out.log" "[images] drift: factory-queue-factory:${OPENCODE_PIN} inputs changed since its build" "the content drift is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligned: factory-queue-base:${OPENCODE_PIN}" "the base layer stays fast: its Dockerfile did not move"
  check_contains "${CASE_HOME}/out.log" "[images] aligning: building the session images at factory (docker/build.sh)..." "the rebuild is dispatched"
  check_contains "${STUB_LOG}" "docker build" "docker/build.sh ran"
  check_contains "${HOME}/.local/share/factory/docker/factory.stamp" "$(image_stamp_line docker/projects/factory.Dockerfile)" "repo stamp refreshed to the new content hash"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_base_dockerfile_change_rebuilds_at_pin() {
  # #1023: the base layer is keyed on docker/base.Dockerfile content the
  # same way — a base-image change drifts only the base stamp, and the
  # repo layer stays a fast no-op.
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  printf '%s\n' "${OPENCODE_PIN} 0000000000000000000000000000000000000000000000000000000000000000" \
    > "${HOME}/.local/share/factory/docker/base.stamp"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a base content change at an unchanged pin rebuilds and re-lands"
  check_contains "${CASE_HOME}/out.log" "[images] drift: factory-queue-base:${OPENCODE_PIN} inputs changed since its build" "the base content drift is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligned: factory-queue-factory:${OPENCODE_PIN}" "the repo layer stays fast: its Dockerfile did not move"
  check_contains "${STUB_LOG}" "docker build" "docker/build.sh ran"
  check_contains "${HOME}/.local/share/factory/docker/base.stamp" "$(image_stamp_line docker/base.Dockerfile)" "base stamp refreshed to the new base content hash"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_legacy_stamp_drifts() {
  # #1023 migration: stamps written by pre-#1023 build.sh carry the pin
  # alone, no hash. The reader parses that as hash-less at a matching
  # pin and drifts the layer, so a host converges through exactly one
  # rebuild per layer after upgrading — then carries a "<pin> <hash>"
  # stamp like any other.
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  mkdir -p "${HOME}/.local/share/factory/docker"
  printf '%s\n' "${OPENCODE_PIN}" > "${HOME}/.local/share/factory/docker/base.stamp"
  printf '%s\n' "${OPENCODE_PIN}" > "${HOME}/.local/share/factory/docker/factory.stamp"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a pin-only legacy stamp rebuilds and re-lands"
  check_contains "${CASE_HOME}/out.log" "[images] drift: factory-queue-base:${OPENCODE_PIN} inputs changed since its build" "the legacy stamp reads as content-drifted"
  check_contains "${STUB_LOG}" "docker build" "docker/build.sh ran"
  check_contains "${HOME}/.local/share/factory/docker/base.stamp" "$(image_stamp_line docker/base.Dockerfile)" "legacy base stamp refreshed to pin + content"
  check_contains "${HOME}/.local/share/factory/docker/factory.stamp" "$(image_stamp_line docker/projects/factory.Dockerfile)" "legacy repo stamp refreshed to pin + content"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_helper_missing_falls_back() {
  # sync.sh also runs from copies staged without the docker/ tree (the
  # director fixtures in the suite ship sync.sh alone): the guard skips
  # the image-hash source, the hash falls back to unverifiable, and the
  # pin-only ladder still converges — a partial copy degrades with a
  # visible note, it does not abort sync under set -e.
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  mkdir -p "${CASE_HOME}/partial-repo"
  cp "${ROOT}/versions.env" "${ROOT}/sync.sh" "${CASE_HOME}/partial-repo/"
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${CASE_HOME}/partial-repo/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a sync.sh copy without the docker/ tree still exits 0"
  check_contains "${CASE_HOME}/out.log" "[images] aligned: factory-queue-base:${OPENCODE_PIN}" "the base layer still converges"
  check_contains "${CASE_HOME}/out.log" "the content check is unverifiable here (no image-hash helper or no sha256sum/shasum)" "the missing-helper fallback is noted, never silent"
  check_not_contains "${STUB_LOG}" "docker build" "the fallback path rebuilds nothing"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_never_built_converges() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "a machine that never built the images converges"
  check_contains "${CASE_HOME}/out.log" "[images] drift: no stamp for factory-queue-base:${OPENCODE_PIN} — never built for this machine" "the absence is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligning: building the session images at factory (docker/build.sh)..." "the build is dispatched"
  check_contains "${STUB_LOG}" "docker build" "docker/build.sh ran"
  check_contains "${HOME}/.local/share/factory/docker/base.stamp" "$(image_stamp_line docker/base.Dockerfile)" "base stamp lands in the pin + content format"
  check_contains "${HOME}/.local/share/factory/docker/factory.stamp" "$(image_stamp_line docker/projects/factory.Dockerfile)" "repo stamp lands in the pin + content format"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_gc_heals() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  seed_image_stamps
  export STUB_DOCKER_PS_A="openhands-canvas"
  export STUB_DOCKER_MISSING_IMAGES="factory-queue-factory:${OPENCODE_PIN}"
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "an image the rebuild does not restore is still drift"
  check_contains "${CASE_HOME}/out.log" "[images] drift: image factory-queue-factory:${OPENCODE_PIN} is gone — its stamp still reads $(image_stamp_line docker/projects/factory.Dockerfile) (docker rmi or daemon GC?)" "the vanishing is named"
  check_contains "${CASE_HOME}/out.log" "[images] aligning: building the session images at factory (docker/build.sh)..." "the rebuild is attempted"
  check_contains "${CASE_HOME}/out.log" "sync: components are still drifting after the fixes" "the honest verdict is reported"
  export STUB_DOCKER_MISSING_IMAGES=""
  bash "${ROOT}/sync.sh" > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "once the image exists again, sync heals"
  check_contains "${CASE_HOME}/out2.log" "[images] aligned: factory-queue-factory:${OPENCODE_PIN}" "the repo layer is aligned again"
  check_contains "${CASE_HOME}/out2.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_images_check_reports_drift() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  bash "${ROOT}/sync.sh" --check > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 1 "${rc}" "--check exits 1 when the images drifted"
  check_contains "${CASE_HOME}/out.log" "[images] drift: no stamp for factory-queue-base:${OPENCODE_PIN} — never built for this machine" "the absence is named"
  check_contains "${CASE_HOME}/out.log" "sync --check: drift detected (no fixes applied; re-run make sync to align)" "report-only verdict names the no-fixes behavior"
  check_not_contains "${CASE_HOME}/out.log" "aligning" "--check applies no fixes"
  check_not_contains "${STUB_LOG}" "docker build" "--check never rebuilds"
  finish_case
}

case_sync_images_skipped_when_disabled() {
  new_case
  stub_curl
  stub_dpkg
  stub_sudo
  stub_opencode
  stub_director
  stub_docker
  export STUB_DOCKER_PS_A="openhands-canvas"
  SKIP_IMAGES=1 bash "${ROOT}/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_IMAGES opts every image step out"
  check_contains "${CASE_HOME}/out.log" "[images] SKIP_IMAGES=1 — skipping" "the opt-out is announced"
  check_not_contains "${STUB_LOG}" "image inspect" "the probes are skipped too"
  check_not_contains "${STUB_LOG}" "docker build" "no builds either"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "final line unchanged"
  finish_case
}

case_sync_invalid_args() {
  new_case
  bash "${ROOT}/sync.sh" --oops > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 2 "${rc}" "an unknown flag is rejected with exit 2"
  check_contains "${CASE_HOME}/out.log" "usage:" "usage line is printed"
  check_contains "${CASE_HOME}/out.log" "[--check]" "usage documents --check"
  finish_case
}
