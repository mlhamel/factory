# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- #613: the docker-mode drainer hands the script its own stamp and
# transcript name (QUEUE_DOCKER_STAMP / QUEUE_DOCKER_LOG_NAME) so the Go-side
# logFile and the script-side session identity stay in sync, and passes the
# prompt as --prompt-file instead of --prompt.

case_docker_session_run_drainer_knobs_dryrun() {
  require_python3 || return 0
  new_case
  local repo rc logf
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  printf '%s\n' "canary-613-prompt" > "${CASE_HOME}/prompt.txt"
  export QUEUE_DOCKER_STAMP="20261210-114905"
  export QUEUE_DOCKER_LOG_NAME="issue-42-20261210-114905.log"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 42 --prompt-file "${CASE_HOME}/prompt.txt" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "dry-run with drainer knobs exits 0"
  check_contains "${CASE_HOME}/dry.out" \
    "-v ${CASE_HOME}/logs/issue-42-20261210-114905.log:/logs/session.log" \
    "QUEUE_DOCKER_LOG_NAME is joined onto QUEUE_LOG_DIR"
  check_contains "${CASE_HOME}/dry.out" "docker-42-20261210-114905" \
    "the session dir carries the drainer stamp"
  check_contains "${CASE_HOME}/dry.out" \
    "--name factory-queue-42-20261210-114905" \
    "the container name carries the drainer stamp"
  check_contains "${CASE_HOME}/dry.out" 'PROMPT=\<redacted\ len=17\>' \
    "the redacted prompt length mirrors the --prompt-file content"
  check_not_contains "${CASE_HOME}/dry.out" "canary-613-prompt" \
    "the prompt text is redacted in the dry-run line"
  check_contains "${CASE_HOME}/dry.out" '--format\ json' \
    "the dry-run inner command carries --format json"
  check_not_contains "${STUB_LOG}" "docker run " \
    "dry-run never runs a container (fence bootstrap may touch docker)"
  logf="${CASE_HOME}/logs/issue-42-20261210-114905.log"
  if [ ! -f "${logf}" ]; then
    echo "  FAIL: the drainer-named transcript is not pre-created" >&2
    CASE_FAILED=1
  fi
  check_contains "${logf}" "BOUND 127.0.0.2:" \
    "the fence proxy bootstrap is visible in the pre-created transcript"
  check_not_contains "${logf}" "session exited" \
    "dry-run leaves no container output in the transcript"
  finish_case
}
