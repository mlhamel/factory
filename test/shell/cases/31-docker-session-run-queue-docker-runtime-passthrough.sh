# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/session-run.sh: QUEUE_DOCKER_RUNTIME passthrough (#597) -------
# gVisor mode (#597) names this runsc; the knob itself is generic — unset
# keeps the docker daemon default with no --runtime flag on the run line.

case_docker_session_run_runtime_passthrough() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_RUNTIME="runsc"
  export QUEUE_DOCKER_STAMP="20261210-114905"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 597 --prompt "hello" --dry-run \
    > "${CASE_HOME}/gvisor.out" 2> "${CASE_HOME}/gvisor.err" || rc=$?
  check_rc 0 "${rc}" "dry-run with QUEUE_DOCKER_RUNTIME=runsc exits 0"
  check_contains "${CASE_HOME}/gvisor.out" '--runtime runsc' \
    "the runtime knob rides the run line as --runtime runsc"
  unset QUEUE_DOCKER_RUNTIME
  export QUEUE_DOCKER_STAMP="20261210-114906"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 597 --prompt "hello" --dry-run \
    > "${CASE_HOME}/default.out" 2> "${CASE_HOME}/default.err" || rc=$?
  check_rc 0 "${rc}" "dry-run without the runtime knob exits 0"
  check_not_contains "${CASE_HOME}/default.out" '--runtime' \
    "an unset QUEUE_DOCKER_RUNTIME stays flag-free (daemon default)"
  finish_case
}

case_docker_session_run_prompt_file_real() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  printf '%s\n' "canary-613-prompt" > "${CASE_HOME}/prompt.txt"
  export QUEUE_DOCKER_STAMP="20261210-114905"
  export QUEUE_DOCKER_LOG_NAME="issue-42-20261210-114905.log"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 42 --prompt-file "${CASE_HOME}/prompt.txt" \
    > "${CASE_HOME}/real.out" 2> "${CASE_HOME}/real.err" || rc=$?
  check_rc 0 "${rc}" "a --prompt-file real run exits 0 against the docker stub"
  check_contains "${CASE_HOME}/real.out" "session exited rc=0" \
    "the script relays the container exit code"
  check_not_contains "${STUB_LOG}" "checkout-helper" \
    "the host never calls the checkout's gh-app-token (baked helper mints)"
  # shellcheck disable=SC2016  # the needle matches the literal emitted mint snippet, ${...} must not expand here
  check_contains "${STUB_LOG}" \
    '/usr/local/bin/gh-app-token token --repo "${REPO_SLUG}"' \
    "the container's baked helper mints the token"
  check_contains "${STUB_LOG}" "-e PROMPT=canary-613-prompt" \
    "--prompt-file content arrives as the container's PROMPT env"
  check_not_contains "${STUB_LOG}" "canary-613-promptcanary" \
    "the prompt file content must reach the container exactly once"
  check_contains "${STUB_LOG}" "--format json" \
    "the container command keeps --format json"
  check_contains "${STUB_LOG}" \
    "-v ${CASE_HOME}/logs/issue-42-20261210-114905.log:/logs/session.log" \
    "the drainer-named transcript is mounted at /logs/session.log"
  check_contains "${STUB_LOG}" "--name factory-queue-42-20261210-114905" \
    "the container name carries the drainer stamp"
  if [ -d "${CASE_HOME}/worktrees/docker-42-20261210-114905/.git" ]; then
    : ;
  else
    echo "  FAIL: the session clone is kept under the drainer-stamped worktree name" >&2
    CASE_FAILED=1
  fi
  finish_case
}
