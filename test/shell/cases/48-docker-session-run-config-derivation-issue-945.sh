# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/session-run.sh: opencode config derivation, fail-closed (#945) --
#
# The derivation must accept both vendored layouts — opencode/opencode.json
# AND .opencode/opencode.json (dot-dir repos, e.g. mlhamel/second-velocity)
# — and must fail closed (exit 3, before any docker side effect) when
# neither exists: a configless session has no provider mapping and dies in
# provider.no-route within seconds. The abort names both probed paths; when
# both exist the non-dot dir wins. Fence/bridge derivation keeps sed-rewriting
# the ollama localhost base URL for whichever layout was picked.

# A per-case stamp keeps the derived session dir findable for assertions.
session_run_cfg_stamp="20261220192000"

session_run_cfg_session_dir() {
  printf '%s\n' "${CASE_HOME}/worktrees/docker-945-${session_run_cfg_stamp}"
}

# Case A: no config in either layout — refuse before any docker side effect.
case_docker_session_run_no_config_fails_closed() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  rm -f "${repo}/opencode/opencode.json"
  session_run_env "${repo}"
  export QUEUE_DOCKER_STAMP="${session_run_cfg_stamp}"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 945 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "missing config aborts with the fail-closed rc 3"
  check_contains "${CASE_HOME}/dry.err" \
    "no vendored opencode config in ${repo}" \
    "the abort names the repo it inspected"
  check_contains "${CASE_HOME}/dry.err" \
    "probed opencode/opencode.json, .opencode/opencode.json" \
    "the abort names both probed layout paths"
  # Fail-closed means before ANY docker side effect: no fence network, no
  # container, no session log.
  check_not_contains "${STUB_LOG}" "docker network create" \
    "the fence network is never provisioned on the abort"
  check_not_contains "${STUB_LOG}" "docker run" \
    "no container starts on the abort"
  finish_case
}

# Case B: dot-dir layout only — the fallback is picked and the fence
# derivation sed-rewrites its ollama base URL like the non-dot layout.
case_docker_session_run_dot_dir_config_fallback() {
  require_python3 || return 0
  new_case
  local repo rc derived
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  mkdir -p "${repo}/.opencode"
  mv "${repo}/opencode/opencode.json" "${repo}/.opencode/opencode.json"
  session_run_env "${repo}"
  export QUEUE_DOCKER_STAMP="${session_run_cfg_stamp}"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 945 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "dot-dir-only repo passes the derivation dry-run"
  derived="$(session_run_cfg_session_dir)/.oc-xdg/opencode/opencode.json"
  check_contains "${derived}" \
    '"baseURL": "http://host.docker.internal:11434/v1"' \
    "the derived dot-dir config is fence-rewritten to host.docker.internal"
  check_not_contains "${derived}" "localhost:11434" \
    "the derived dot-dir config keeps no localhost ollama URL"
  finish_case
}

# Case C: both layouts present — the non-dot dir wins.
case_docker_session_run_non_dot_config_wins() {
  require_python3 || return 0
  new_case
  local repo rc derived
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  mkdir -p "${repo}/.opencode"
  sed 's/glm-5.3-flash:cloud/dot-dir-model/' \
    "${repo}/opencode/opencode.json" > "${repo}/.opencode/opencode.json"
  session_run_env "${repo}"
  export QUEUE_DOCKER_STAMP="${session_run_cfg_stamp}"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 945 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "both-layout repo passes the derivation dry-run"
  derived="$(session_run_cfg_session_dir)/.oc-xdg/opencode/opencode.json"
  check_contains "${derived}" "glm-5.3-flash:cloud" \
    "the derived config carries the non-dot dir's model"
  check_not_contains "${derived}" "dot-dir-model" \
    "the dot-dir config loses the precedence race"
  check_contains "${derived}" \
    '"baseURL": "http://host.docker.internal:11434/v1"' \
    "the winning non-dot config is fence-rewritten regardless of layout"
  finish_case
}

# wiring: sourcing order = execution order; self-contained files wire their
# own cases (the convention in 44+) — the central block in case 37 is legacy.
run_case "docker-session-run-no-config-fails-closed-945" case_docker_session_run_no_config_fails_closed
run_case "docker-session-run-dot-dir-config-fallback-945" case_docker_session_run_dot_dir_config_fallback
run_case "docker-session-run-non-dot-config-wins-945" case_docker_session_run_non_dot_config_wins

