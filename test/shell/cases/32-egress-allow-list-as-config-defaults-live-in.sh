# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- egress allow-list as config (#649): defaults live in
# docker/egress-allow-hosts.txt, per-repo extras ride
# QUEUE_EGRESS_ALLOW_HOSTS (factory.toml egress_allow_hosts); the
# loader is fail-closed on a missing or host-less data file.

case_docker_session_run_egress_extras_dryrun() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_EGRESS_ALLOW_HOSTS=" host.docker.internal , reg.example , reg.example "
  rc=0
  bash "${ROOT}/docker/session-run.sh" 649 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "fence dry-run with extras exits 0"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,static.rust-lang.org,registry.npmjs.org,models.opencode.ai,host.docker.internal,reg.example,reg.example" \
    "extras append trimmed to the full default allow-list"
  finish_case
}

case_docker_session_run_egress_list_missing() {
  new_case
  local fixture rc
  fixture="${CASE_HOME}/fake"
  mkdir -p "${fixture}/docker"
  cp "${ROOT}/docker/session-run.sh" "${fixture}/docker/session-run.sh"
  printf 'OPENCODE_VERSION=0.0.0-egress-fixture\nMODEL_DEFAULT=ollama/glm-5.3-flash:cloud\n' > "${fixture}/versions.env"
  rc=0
  bash "${fixture}/docker/session-run.sh" 649 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "a missing egress data file aborts fail-closed (exit 3)"
  check_contains "${CASE_HOME}/dry.err" \
    "egress-allow-hosts.txt missing" \
    "the missing data file is named on stderr"
  finish_case
}

case_docker_session_run_egress_list_hostless() {
  new_case
  local fixture rc
  fixture="${CASE_HOME}/fake"
  mkdir -p "${fixture}/docker"
  cp "${ROOT}/docker/session-run.sh" "${fixture}/docker/session-run.sh"
  printf 'OPENCODE_VERSION=0.0.0-egress-fixture\nMODEL_DEFAULT=ollama/glm-5.3-flash:cloud\n' > "${fixture}/versions.env"
  printf '# comment-only file, no host anywhere\n#\n' \
    > "${fixture}/docker/egress-allow-hosts.txt"
  rc=0
  bash "${fixture}/docker/session-run.sh" 649 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "a host-less egress data file aborts fail-closed (exit 3)"
  check_contains "${CASE_HOME}/dry.err" \
    "has no allow-listed host" \
    "the host-less data file is named on stderr"
  finish_case
}
