# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- opencode/bin/lint-dockerfiles: Dockerfile hadolint (issue #594) ---------

# Scratch-repo recipe for the lint-dockerfiles cases: the script copied beside
# a minimal tracked tree of Dockerfiles so a case can never touch the live
# tree. fault=1 plants a DL-FAULT marker comment the fake hadolint reports as
# a finding (the real hadolint is never needed here); a clean exact-name
# Dockerfile (openhands/Dockerfile) sits in each tree too.
dockerfile_lint_fixture() {
  local root="$1" fault="$2"
  mkdir -p "${root}/docker/projects" "${root}/openhands"
  # shellcheck disable=SC2153
  cp "${ROOT}/opencode/bin/lint-dockerfiles" "${root}/"
  if [ "${fault}" -eq 1 ]; then
    printf 'FROM scratch\n# DL-FAULT trigger line\nRUN echo hi\n' \
      > "${root}/docker/base.Dockerfile"
    printf 'FROM factory-queue-base\n# DL-FAULT trigger line\nRUN echo hi\n' \
      > "${root}/docker/projects/factory.Dockerfile"
  else
    printf 'FROM scratch\nRUN echo hi\n' > "${root}/docker/base.Dockerfile"
    printf 'FROM factory-queue-base\nRUN echo hi\n' \
      > "${root}/docker/projects/factory.Dockerfile"
  fi
  printf 'FROM debian:13-slim\nRUN echo hi\n' > "${root}/openhands/Dockerfile"
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

# fake_hadolint DIR — hadolint stand-in on the case PATH: one
# `path:2 DL3070 warning` finding per file argument carrying the DL-FAULT
# marker, clean otherwise; findings exit 1, like the real binary.
fake_hadolint_bin() {
  local bin="$1"
  cat > "${bin}/hadolint" <<'FAKE'
#!/usr/bin/env bash
rc=0
for f in "$@"; do
  if grep -q 'DL-FAULT' "${f}" 2>/dev/null; then
    printf '%s:2 DL3070 warning: fake finding\n' "${f}"
    rc=1
  fi
done
exit "${rc}"
FAKE
  chmod 0755 "${bin}/hadolint"
}

# hadolint_release_pin ASSET — the sha256 pin the live script embeds for the
# release asset, so download cases stay robust to a pin/asset bump.
hadolint_release_pin() {
  local asset="$1"
  grep -F "${asset}) echo" "${ROOT}/opencode/bin/lint-dockerfiles" |
    sed 's/.*echo "\([0-9a-f]\{64\}\)".*/\1/'
}

case_dockerfile_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  fake_hadolint_bin "${CASE_BIN}"
  unset HADOLINT_BIN
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean Dockerfiles exit 0"
  check_empty "${CASE_HOME}/out.log" "clean tree prints no findings"
  check_empty "${CASE_HOME}/err.log" "clean tree prints no summary"
  finish_case
}

case_dockerfile_lint_findings() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 1
  fake_hadolint_bin "${CASE_BIN}"
  unset HADOLINT_BIN
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "findings fail the lint (exit 1)"
  check_contains "${CASE_HOME}/out.log" "docker/base.Dockerfile:2 DL3070" \
    "base.Dockerfile finding reported as path:line"
  check_contains "${CASE_HOME}/out.log" \
    "docker/projects/factory.Dockerfile:2 DL3070" \
    "nested Dockerfile finding reported as path:line"
  check_not_contains "${CASE_HOME}/out.log" "openhands/Dockerfile" \
    "clean Dockerfile is not reported"
  check_contains "${CASE_HOME}/err.log" "2 finding(s) across 3 Dockerfile(s)" \
    "summary counts findings and scanned files"
  finish_case
}

case_dockerfile_lint_bin_not_executable() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  fake_hadolint_bin "${CASE_BIN}"
  : > "${CASE_BIN}/not-executable"
  export HADOLINT_BIN="${CASE_BIN}/not-executable"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "non-executable HADOLINT_BIN is a hard error"
  check_contains "${CASE_HOME}/err.log" "HADOLINT_BIN is not executable" \
    "failure names the unusable HADOLINT_BIN"
  check_empty "${CASE_HOME}/out.log" "hard error prints no findings"
  if [ -e "${CASE_HOME}/cache" ]; then
    echo "  FAIL: unusable HADOLINT_BIN must not reach the download path" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_dockerfile_lint_hadolint_error() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  cat > "${CASE_BIN}/hadolint-boom" <<'FAKE'
#!/usr/bin/env bash
echo "hadolint: boom" >&2
exit 2
FAKE
  chmod 0755 "${CASE_BIN}/hadolint-boom"
  export HADOLINT_BIN="${CASE_BIN}/hadolint-boom"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "hadolint exiting 2 aborts the lint"
  check_contains "${CASE_HOME}/err.log" "hadolint error on" \
    "hadolint failure is reported with the file"
  check_contains "${CASE_HOME}/err.log" "hadolint: boom" \
    "hadolint's own stderr is relayed"
  check_empty "${CASE_HOME}/out.log" "hard error prints no findings"
  finish_case
}

case_dockerfile_lint_download_cache() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 1
  local os arch asset pin cache_file
  case "$(uname -s)" in
    Darwin) os=macos ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=arm64 ;;
  esac
  asset="hadolint-${os}-${arch}"
  pin="$(hadolint_release_pin "${asset}")"
  if [ -z "${pin}" ]; then
    echo "  FAIL: no embedded sha256 pin found for ${asset}" >&2
    CASE_FAILED=1
    finish_case
  fi
  # The fake download payload IS a hadolint stand-in: run 1 verifies its
  # checksum, caches and execs it (and reports the planted finding); run 2
  # must reuse the cached binary without curling again.
  cat > "${CASE_HOME}/hadolint.payload" <<'FAKE'
#!/usr/bin/env bash
rc=0
for f in "$@"; do
  if grep -q 'DL-FAULT' "${f}" 2>/dev/null; then
    printf '%s:2 DL3070 warning: fake download finding\n' "${f}"
    rc=1
  fi
done
exit "${rc}"
FAKE
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
cat "${CASE_HOME}/hadolint.payload"
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
echo "${pin}"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  unset HADOLINT_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  # The script scopes the cache under factory/hadolint inside the cache dir.
  cache_file="${HADOLINT_CACHE_DIR}/factory/hadolint/${HADOLINT_VERSION}-${asset}"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out1.log" 2> "${CASE_HOME}/err1.log"
  local rc1=$?
  check_rc 1 "${rc1}" "downloaded hadolint runs and reports findings"
  check_contains "${CASE_HOME}/out1.log" \
    "docker/base.Dockerfile:2 DL3070 warning: fake download finding" \
    "downloaded binary scanned the tree"
  check_contains "${CASE_HOME}/curl.log" \
    "releases/download/v${HADOLINT_VERSION}/${asset}" \
    "curl fetched the pinned release asset"
  check_mode 755 "${cache_file}" "cached binary is executable"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 1 "${rc2}" "second run reuses the cache"
  check_contains "${CASE_HOME}/out2.log" "DL3070" "cache-hit run still lints"
  if [ "$(wc -l < "${CASE_HOME}/curl.log")" -eq 1 ]; then
    :;
  else
    echo "  FAIL: second run must hit the cache, not re-download" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_dockerfile_lint_checksum_mismatch() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  local os arch asset cache_file
  case "$(uname -s)" in
    Darwin) os=macos ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=arm64 ;;
  esac
  asset="hadolint-${os}-${arch}"
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
printf 'downloaded-bytes\n'
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<'FAKE'
#!/usr/bin/env bash
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  unset HADOLINT_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  # The script scopes the cache under factory/hadolint inside the cache dir.
  cache_file="${HADOLINT_CACHE_DIR}/factory/hadolint/${HADOLINT_VERSION}-${asset}"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "checksum mismatch is a hard error"
  check_contains "${CASE_HOME}/err.log" "checksum mismatch for ${asset}" \
    "mismatch names the asset"
  check_empty "${CASE_HOME}/out.log" "no findings before the binary is trusted"
  if [ -e "${cache_file}" ]; then
    echo "  FAIL: unverified download must not be cached" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_dockerfile_lint_git_discovery() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 1
  fake_hadolint_bin "${CASE_BIN}"
  unset HADOLINT_BIN
  printf 'FROM scratch\n# DL-FAULT trigger line\nRUN echo hi\n' \
    > "${root}/docker/untracked.Dockerfile"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "tracked findings fail the lint"
  check_contains "${CASE_HOME}/out.log" "docker/base.Dockerfile:2 DL3070" \
    "tracked Dockerfile is scanned"
  check_contains "${CASE_HOME}/out.log" \
    "docker/projects/factory.Dockerfile:2 DL3070" \
    "nested tracked Dockerfile is matched by basename"
  check_not_contains "${CASE_HOME}/out.log" "untracked.Dockerfile" \
    "untracked file is skipped inside a git repo"
  check_contains "${CASE_HOME}/err.log" "2 finding(s) across 3 Dockerfile(s)" \
    "summary counts only tracked candidates"
  git -C "${root}" add -A
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 1 "${rc2}" "newly tracked file is picked up"
  check_contains "${CASE_HOME}/out2.log" "untracked.Dockerfile:2 DL3070" \
    "newly tracked Dockerfile is scanned"
  check_contains "${CASE_HOME}/err2.log" \
    "3 finding(s) across 4 Dockerfile(s)" \
    "summary follows the discovered set"
  # Outside a git repo every *Dockerfile* file is scanned instead.
  mkdir -p "${CASE_HOME}/nogit"
  printf 'FROM scratch\n# DL-FAULT trigger line\nRUN echo hi\n' \
    > "${CASE_HOME}/nogit/lone.Dockerfile"
  printf 'notes\n' > "${CASE_HOME}/nogit/notes.md"
  ( cd "${CASE_HOME}/nogit" && "${root}/lint-dockerfiles" . ) \
    > "${CASE_HOME}/out3.log" 2> "${CASE_HOME}/err3.log"
  local rc3=$?
  check_rc 1 "${rc3}" "non-git directory lints its Dockerfiles"
  check_contains "${CASE_HOME}/out3.log" "lone.Dockerfile:2 DL3070" \
    "non-git discovery finds lone.Dockerfile"
  check_not_contains "${CASE_HOME}/out3.log" "notes.md" \
    "non-Dockerfile files are never scanned"
  finish_case
}

# The download leg's egress failure (issue #689): the pinned release fetch
# fails, so the stage warns on stderr and exits 0 — no scan ran, so this is
# a skip, not a pass; CI's dockerfiles job gates the lint. Also pins that
# no verified binary ever reaches the cache and sha256sum is never reached.
case_dockerfile_lint_download_unavailable() {
  new_case
  local root="${CASE_HOME}/repo"
  dockerfile_lint_fixture "${root}" 0
  local os arch asset cache_file
  case "$(uname -s)" in
    Darwin) os=macos ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=arm64 ;;
  esac
  asset="hadolint-${os}-${arch}"
  cat > "${CASE_BIN}/curl" <<'FAKE'
#!/usr/bin/env bash
echo "curl: (56) CONNECT tunnel failed, response 403" >&2
exit 56
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/sha.log"
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export HADOLINT_CACHE_DIR="${CASE_HOME}/cache"
  unset HADOLINT_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  cache_file="${HADOLINT_CACHE_DIR}/factory/hadolint/${HADOLINT_VERSION}-${asset}"
  ( cd "${root}" && ./lint-dockerfiles . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "failed download degrades to a skip with exit 0"
  check_contains "${CASE_HOME}/err.log" "download failed:" \
    "the failure names the release URL"
  check_contains "${CASE_HOME}/err.log" "releases/download" \
    "the warning carries the pinned URL"
  check_contains "${CASE_HOME}/err.log" "skipping the Dockerfile lint" \
    "the skip warning names CI's gate"
  check_empty "${CASE_HOME}/out.log" "no findings output on the skip path"
  [ ! -e "${cache_file}" ] || {
    echo "  FAIL: failed download must not be cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  if [ -e "${CASE_HOME}/sha.log" ]; then
    echo "  FAIL: checksum verification must not run on a failed fetch" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "renames-lint-clean" case_renames_lint_clean
run_case "renames-lint-stale" case_renames_lint_stale
run_case "renames-lint-allowlist" case_renames_lint_allowlist
run_case "renames-lint-missing-list" case_renames_lint_missing_list
run_case "dockerfile-lint-clean" case_dockerfile_lint_clean
run_case "dockerfile-lint-findings" case_dockerfile_lint_findings
run_case "dockerfile-lint-bin-not-executable" \
  case_dockerfile_lint_bin_not_executable
run_case "dockerfile-lint-hadolint-error" case_dockerfile_lint_hadolint_error
run_case "dockerfile-lint-download-cache" case_dockerfile_lint_download_cache
run_case "dockerfile-lint-checksum-mismatch" \
  case_dockerfile_lint_checksum_mismatch
run_case "dockerfile-lint-download-unavailable" \
  case_dockerfile_lint_download_unavailable
run_case "dockerfile-lint-git-discovery" case_dockerfile_lint_git_discovery
run_case "exec-bits" case_exec_bits
run_case "suite-self-snapshot" case_suite_self_snapshot
run_case "suite-self-snapshot-guard" case_self_snapshot_guard_asserts
run_case "docker-session-run-dryrun-no-token" case_docker_session_run_dryrun_no_token
run_case "docker-session-run-real-mints-token" case_docker_session_run_real_mints_token
run_case "docker-session-run-drainer-knobs-dryrun" case_docker_session_run_drainer_knobs_dryrun
run_case "docker-session-run-prompt-file-real" case_docker_session_run_prompt_file_real
run_case "docker-session-run-fence-dryrun-args" case_docker_session_run_fence_dryrun_args
run_case "docker-session-run-egress-extras-dryrun" case_docker_session_run_egress_extras_dryrun
run_case "docker-session-run-egress-list-missing" case_docker_session_run_egress_list_missing
run_case "docker-session-run-egress-list-hostless" case_docker_session_run_egress_list_hostless
run_case "docker-session-run-fence-create-fails" case_docker_session_run_fence_create_fails
run_case "docker-session-run-fence-proxy-dead" case_docker_session_run_fence_proxy_dead
run_case "docker-session-run-fence-pidfile" case_docker_session_run_fence_pidfile
run_case "docker-session-run-bridge-override-unfenced" case_docker_session_run_bridge_override_unfenced
run_case "docker-session-run-runtime-passthrough" case_docker_session_run_runtime_passthrough
run_case "egress-proxy-deny-default" case_docker_egress_proxy_deny_default
run_case "egress-proxy-allow-tunnel" case_docker_egress_proxy_allow_tunnel
run_case "docker-build-defaults" case_docker_build_defaults
run_case "docker-build-repo-layer-select" case_docker_build_repo_layer_select
run_case "docker-build-unknown-repo-fails" case_docker_build_unknown_repo_fails
run_case "docker-build-env-override-wins" case_docker_build_env_override_wins
run_case "docker-build-make-help-lists" case_docker_build_make_help_lists
