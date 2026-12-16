# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/session-run.sh: dry-run mints no real token (#246) ---------------

# session_run_fix_repo DIR — minimal repo checkout that satisfies
# session-run.sh's prerequisites: a .git with one commit, git identity, and
# an executable openhands/bin/gh-app-token stub that records invocations in
# STUB_LOG and prints a fake token.
session_run_fix_repo() {
  local repo="$1"
  git init -q "${repo}"
  git -C "${repo}" config user.name "Session-run test"
  git -C "${repo}" config user.email "session-run@example.invalid"
  git -C "${repo}" commit -q --allow-empty -m "fixture"
  mkdir -p "${repo}/openhands/bin"
  cat > "${repo}/openhands/bin/gh-app-token" <<'TOKEN_EOF'
#!/bin/sh
echo "gh-app-token $*" >> "${STUB_LOG}"
printf '%s' "ghs_faketoken0000000000000000000000000000"
TOKEN_EOF
  chmod +x "${repo}/openhands/bin/gh-app-token"
}

# session_run_env REPO — export the env a sandboxed session-run.sh call needs.
session_run_env() {
  local repo="$1"
  export QUEUE_REPO_DIR="${repo}"
  export QUEUE_WORKTREE_DIR="${CASE_HOME}/worktrees"
  export QUEUE_LOG_DIR="${CASE_HOME}/logs"
  export XDG_RUNTIME_DIR="${CASE_HOME}/xdgrt"
  export QUEUE_GH_APP_ID="999998"
  export GITHUB_APP_KEY_FILE="${CASE_HOME}/app.pem"
  mkdir -p "${CASE_HOME}/worktrees" "${CASE_HOME}/logs" "${CASE_HOME}/xdgrt"
  : > "${GITHUB_APP_KEY_FILE}"
}

# session_run_mount_path FILE — the /secrets/gh-token ro-mount's host source
# as printed in the docker run line, or empty when the mount is absent.
session_run_mount_path() {
  local file="$1"
  grep -o -- '-v [^ ]*:/secrets/gh-token:ro' "${file}" | head -n 1 \
    | sed -e 's/^-v //' -e 's#:/secrets/gh-token:ro$##'
}

case_docker_session_run_dryrun_no_token() {
  require_python3 || return 0
  new_case
  local repo rc mnt
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 246 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "dry-run exits 0"
  check_not_contains "${STUB_LOG}" "gh-app-token token" \
    "dry-run never calls gh-app-token"
  mnt="$(session_run_mount_path "${CASE_HOME}/dry.out")"
  case "${mnt}" in
    */factory-gh-token-dryrun.[A-Za-z0-9]*) : ;;
    *) echo "  FAIL: printed mount source is not a dry-run placeholder (got '${mnt:-none}')" >&2
       CASE_FAILED=1 ;;
  esac
  case "${mnt}" in
    "${CASE_HOME}/xdgrt"/*) : ;;
    *) echo "  FAIL: placeholder is not in XDG_RUNTIME_DIR (got '${mnt:-none}')" >&2
       CASE_FAILED=1 ;;
  esac
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "EXIT trap cleared the dry-run placeholder file"
  check_contains "${CASE_HOME}/dry.err" \
    "<dry-run placeholder: not a real GitHub App token>" \
    "placeholder file carries the canary content"
  check_contains "${CASE_HOME}/dry.err" "chmod 600 " \
    "placeholder file is chmod 600"
  finish_case
}

case_docker_session_run_real_mints_token() {
  require_python3 || return 0
  new_case
  local repo rc mnt
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 246 --prompt "hello" \
    > "${CASE_HOME}/real.out" 2> "${CASE_HOME}/real.err" || rc=$?
  check_rc 0 "${rc}" "real run exits 0 against the docker stub"
  check_contains "${STUB_LOG}" "gh-app-token token --repo mlhamel/factory" \
    "real run still mints the token"
  mnt="$(session_run_mount_path "${STUB_LOG}")"
  case "${mnt}" in
    "${CASE_HOME}/xdgrt"/factory-gh-token.[A-Za-z0-9]*) : ;;
    *) echo "  FAIL: docker run did not mount a real token file (got '${mnt:-none}')" >&2
       CASE_FAILED=1 ;;
  esac
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "EXIT trap cleared the real token file"
  finish_case
}
