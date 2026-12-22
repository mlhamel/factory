# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/build.sh: make docker-build builds the session images (#639) ------
#
# docker itself is stubbed (stub_docker): these cases pin the argv that
# docker/build.sh runs — build order (base before layer), the versions.env
# opencode pin as tag (pre-set env override wins), REPO selection and
# validation — never a real image build.

case_docker_build_defaults() {
  new_case
  local pin sha build_date rc builds
  stub_docker
  unset OPENCODE_VERSION
  . "${ROOT}/versions.env"
  pin="${OPENCODE_VERSION}"
  sha="$(git -C "${ROOT}" rev-parse HEAD)"
  build_date="$(date -u +%F)"
  rc=0
  ( cd "${ROOT}" && make docker-build ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc 0 "${rc}" "make docker-build exits 0"
  check_contains "${STUB_LOG}" \
    "docker build --build-arg GIT_SHA=${sha} --build-arg BUILD_DATE=${build_date} -f docker/base.Dockerfile -t factory-queue-base:${pin} ." \
    "base builds with the versions.env pin as tag and the #1051 marker args"
  check_contains "${STUB_LOG}" \
    "--build-arg GIT_SHA=${sha} --build-arg BUILD_DATE=${build_date} -f docker/projects/factory.Dockerfile -t factory-queue-factory:${pin} ." \
    "REPO defaults to the factory layer, stamped with the #1051 marker args"
  check_contains "${STUB_LOG}" "--build-arg BASE_IMAGE_TAG=${pin}" \
    "the layer FROM follows the base tag"
  check_line_order "${STUB_LOG}" \
    "-f docker/base.Dockerfile" "-f docker/projects/factory.Dockerfile" \
    "base image builds before the repo layer"
  builds="$(grep -c '^docker build ' "${STUB_LOG}")"
  [ "${builds}" -eq 2 ] || {
    echo "  FAIL: exactly two docker builds run (got ${builds})" >&2
    CASE_FAILED=1
  }
  local stamp_dir
  stamp_dir="${HOME}/.local/share/factory/docker"
  check_contains "${stamp_dir}/base.stamp" "$(image_stamp_line docker/base.Dockerfile)" \
    "the base stamp carries pin + base content hash (#1023)"
  check_contains "${stamp_dir}/factory.stamp" "$(image_stamp_line docker/projects/factory.Dockerfile)" \
    "the factory stamp carries pin + factory content hash (#1023)"
  unset OPENCODE_VERSION
  finish_case
}

case_docker_build_repo_layer_select() {
  new_case
  local pin sha build_date rc
  stub_docker
  unset OPENCODE_VERSION
  . "${ROOT}/versions.env"
  pin="${OPENCODE_VERSION}"
  sha="$(git -C "${ROOT}" rev-parse HEAD)"
  build_date="$(date -u +%F)"
  rc=0
  ( cd "${ROOT}" && make docker-build REPO=second-velocity ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc 0 "${rc}" "REPO=second-velocity exits 0"
  check_contains "${STUB_LOG}" \
    "--build-arg GIT_SHA=${sha} --build-arg BUILD_DATE=${build_date} -f docker/projects/second-velocity.Dockerfile -t factory-queue-second-velocity:${pin} ." \
    "REPO=second-velocity builds the second-velocity layer, stamped with the #1051 marker args"
  check_not_contains "${STUB_LOG}" "factory.Dockerfile" \
    "only the requested layer builds"
  unset OPENCODE_VERSION
  finish_case
}

case_docker_build_unknown_repo_fails() {
  new_case
  local rc
  stub_docker
  rc=0
  ( cd "${ROOT}" && make docker-build REPO=nope ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc_nonzero "${rc}" "an unknown REPO fails the build"
  check_contains "${CASE_HOME}/err.log" "unknown REPO 'nope'" \
    "the error names the rejected REPO"
  check_contains "${CASE_HOME}/err.log" \
    "available layers: factory second-velocity" \
    "the error names the available layers"
  check_empty "${STUB_LOG}" "no docker command runs for an unknown REPO"
  finish_case
}

case_docker_build_env_override_wins() {
  new_case
  local sha build_date rc
  stub_docker
  unset OPENCODE_VERSION
  export OPENCODE_VERSION=9.9.9
  sha="$(git -C "${ROOT}" rev-parse HEAD)"
  build_date="$(date -u +%F)"
  rc=0
  ( cd "${ROOT}" && make docker-build ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log" || rc=$?
  check_rc 0 "${rc}" "a build with a pre-set pin override exits 0"
  check_contains "${STUB_LOG}" \
    "--build-arg GIT_SHA=${sha} --build-arg BUILD_DATE=${build_date} -f docker/base.Dockerfile -t factory-queue-base:9.9.9 ." \
    "the override drives the base tag, marker args track the checkout"
  check_contains "${STUB_LOG}" "--build-arg BASE_IMAGE_TAG=9.9.9" \
    "the override feeds the layer FROM"
  unset OPENCODE_VERSION
  finish_case
}
