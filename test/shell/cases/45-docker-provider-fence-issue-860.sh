# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/session-run.sh: provider-scoped sandbox fencing (#860) -----------
#
# A selected provider (QUEUE_PROVIDER) routes its API key into the
# container name-only (`-e VAR` — docker pulls the value from the
# launcher's env; the value never lands in argv or the dry-run echo)
# and, fence mode only, appends exactly that provider's API host to the
# egress allow-list. Ollama carves nothing on a local model and adds no
# host; a missing key fails closed; an unset provider keeps the
# pre-#860 command line byte-for-byte. The key values below are
# fixtures — every case also asserts they never reach any output.

# Fence dry-run for anthropic: the allow-list grows exactly
# api.anthropic.com (last, after the defaults) and the carve is
# name-only.
case_docker_session_run_provider_fence_anthropic() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  QUEUE_PROVIDER=anthropic ANTHROPIC_API_KEY="sk-ant-e2e-fence" \
    bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "anthropic fence dry-run exits 0"
  check_contains "${STUB_LOG}" \
    "docker network create --internal factory-fence-860-" \
    "dry-run provisions the fence network for real"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,static.rust-lang.org,registry.npmjs.org,models.opencode.ai,api.anthropic.com" \
    "the fence echo grows exactly the selected provider host, last"
  check_not_contains "${CASE_HOME}/dry.err" \
    "api.openai.com" \
    "no other provider's host joins the list"
  check_contains "${CASE_HOME}/dry.out" \
    "-e ANTHROPIC_API_KEY" \
    "the provider key rides the container env, name-only"
  for f in "${CASE_HOME}/dry.out" "${CASE_HOME}/dry.err"; do
    check_not_contains "${f}" \
      "sk-ant-e2e-fence" \
      "the key value never reaches the argv echo or the fence chat ($(basename "${f}"))"
  done
  finish_case
}

# Fence dry-run for openai: the same shape under the other supported
# host — exactly one provider's host on the list, one key env carved.
case_docker_session_run_provider_fence_openai() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  QUEUE_PROVIDER=openai OPENAI_API_KEY="sk-oai-e2e-fence" \
    bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "openai fence dry-run exits 0"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,static.rust-lang.org,registry.npmjs.org,models.opencode.ai,api.openai.com" \
    "the fence echo grows exactly the selected provider host, last"
  check_not_contains "${CASE_HOME}/dry.err" \
    "api.anthropic.com" \
    "no other provider's host joins the list"
  check_contains "${CASE_HOME}/dry.out" \
    "-e OPENAI_API_KEY" \
    "the provider key rides the container env, name-only"
  check_not_contains "${CASE_HOME}/dry.out" \
    "ANTHROPIC_API_KEY" \
    "the container env stays provider-scoped — no other provider's key var"
  check_not_contains "${CASE_HOME}/dry.out" \
    "sk-oai-e2e-fence" \
    "the key value never reaches the argv echo"
  finish_case
}

# Ollama on a local model: no key to carve, no fence host — the
# effective allow-list stays exactly the shipped defaults.
case_docker_session_run_provider_ollama_local() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  QUEUE_PROVIDER=ollama QUEUE_MODEL=ollama/qwen3:8b \
    bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "a keyless local ollama model exits 0"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,static.rust-lang.org,registry.npmjs.org,models.opencode.ai" \
    "ollama adds no fence host — the list stays exactly the defaults"
  check_not_contains "${CASE_HOME}/dry.out" \
    "OLLAMA_API_KEY" \
    "a local ollama model carves no key"
  finish_case
}

# An unset provider keeps the pre-#860 behavior: no host, no carve.
case_docker_session_run_provider_unset_unchanged() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "unset provider dry-run exits 0"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,static.rust-lang.org,registry.npmjs.org,models.opencode.ai" \
    "the fence echo is exactly the pre-#860 list"
  check_not_contains "${CASE_HOME}/dry.out" \
    "-e ANTHROPIC_API_KEY" \
    "no provider key var is carved without QUEUE_PROVIDER"
  check_not_contains "${CASE_HOME}/dry.out" \
    "-e OPENAI_API_KEY" \
    "no provider key var is carved without QUEUE_PROVIDER"
  finish_case
}

# Missing key fails closed (bridge mode keeps the case python3-free:
# the carve block runs after the fence block, so a bridge dry-run still
# reaches it without provisioning the proxy).
case_docker_session_run_provider_missing_key_fails_closed() {
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  # The runner scrubs QUEUE_PROVIDER but a case may opt back in.
  export QUEUE_PROVIDER="anthropic"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run --network bridge \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "a missing anthropic key aborts with rc 3"
  check_contains "${CASE_HOME}/dry.err" \
    "queue-docker: provider 'anthropic' has no ANTHROPIC_API_KEY in the environment; aborting (fail-closed)" \
    "the failure names the provider and its missing env var"
  check_not_contains "${CASE_HOME}/dry.out" \
    "docker run" \
    "a failed carve runs no docker session"
  finish_case
}

# Ollama mirrors resolveProviderKey: :cloud models need the key, local
# models are keyless-optional. Own case on purpose: the session dir
# stamp is second-resolution, so a second run inside the same case home
# would collide with the first run's worktree clone.
case_docker_session_run_provider_missing_ollama_cloud_key_fails_closed() {
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_PROVIDER="ollama"
  unset QUEUE_MODEL
  rc=0
  bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run --network bridge \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "a :cloud ollama model without OLLAMA_API_KEY aborts with rc 3"
  check_contains "${CASE_HOME}/dry.err" \
    "queue-docker: ollama model 'ollama/glm-5.3-flash:cloud' needs OLLAMA_API_KEY in the environment; aborting (fail-closed)" \
    "the failure names the :cloud shaping rule"
  check_not_contains "${CASE_HOME}/dry.out" \
    "docker run" \
    "a failed key resolution runs no docker session"
  finish_case
}

# Unknown provider fails closed at the switch — before any fence work.
case_docker_session_run_provider_unknown_fails_closed() {
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_PROVIDER="mistral"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 3 "${rc}" "an unknown provider aborts with rc 3"
  check_contains "${CASE_HOME}/dry.err" \
    "queue-docker: unknown provider 'mistral'; aborting (fail-closed)" \
    "the failure names the unsupported provider"
  check_empty "${CASE_HOME}/dry.out" \
    "an unknown provider runs no docker session"
  check_not_contains "${STUB_LOG}" \
    "network create" \
    "the abort happens before any fence provisioning"
  finish_case
}

# The carve is not fence-bound: a bridge override still routes the
# provider key in, while the fence list stays out entirely.
case_docker_session_run_provider_bridge_carve() {
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  QUEUE_PROVIDER=anthropic ANTHROPIC_API_KEY="sk-ant-e2e-fence" \
    bash "${ROOT}/docker/session-run.sh" 860 --prompt "hello" --dry-run --network bridge \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "bridge dry-run with a provider key exits 0"
  check_contains "${CASE_HOME}/dry.err" \
    "UNFENCED" \
    "the bridge override still warns the session is unfenced"
  check_contains "${CASE_HOME}/dry.out" \
    "-e ANTHROPIC_API_KEY" \
    "the carve does not depend on fence mode"
  check_not_contains "${CASE_HOME}/dry.out" \
    "sk-ant-e2e-fence" \
    "the key value never reaches the argv echo"
  finish_case
}

run_case "docker-session-run-provider-fence-anthropic" case_docker_session_run_provider_fence_anthropic
run_case "docker-session-run-provider-fence-openai" case_docker_session_run_provider_fence_openai
run_case "docker-session-run-provider-ollama-local" case_docker_session_run_provider_ollama_local
run_case "docker-session-run-provider-unset-unchanged" case_docker_session_run_provider_unset_unchanged
run_case "docker-session-run-provider-missing-key-fails-closed" case_docker_session_run_provider_missing_key_fails_closed
run_case "docker-session-run-provider-missing-ollama-cloud-key-fails-closed" case_docker_session_run_provider_missing_ollama_cloud_key_fails_closed
run_case "docker-session-run-provider-unknown-fails-closed" case_docker_session_run_provider_unknown_fails_closed
run_case "docker-session-run-provider-bridge-carve" case_docker_session_run_provider_bridge_carve
