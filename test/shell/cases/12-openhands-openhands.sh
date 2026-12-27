# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- openhands/openhands.sh -------------------------------------------------
# One-command Canvas setup. Cases run it via `bash` with a stub `docker`
# (plus stub setfacl/getfacl/curl), so no container ever starts: the stub
# logs every docker invocation and pretends the UI answers.

case_openhands_help() {
  new_case
  bash "${ROOT}/openhands/openhands.sh" help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "help exits 0"
  check_contains "${CASE_HOME}/out.log" "openhands.sh" "help names the script"
  check_contains "${CASE_HOME}/out.log" "Canvas" "help mentions Canvas"
  check_contains "${CASE_HOME}/out.log" "ollama/glm-5.3-flash:cloud" "help shows the ACP model"
  finish_case
}

case_openhands_up() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up exits 0"
  check_contains "${CASE_HOME}/out.log" "http://localhost:8000/canvas" "summary prints the Canvas URL"
  check_contains "${CASE_HOME}/out.log" "${OPENCODE_PIN}" "summary reports the opencode version"
  check_not_contains "${STUB_LOG}" "opencode.ai/v2/install" "pinned binary is kept without a reinstall"
  local cfg="${CASE_HOME}/.local/share/openhands/opencode-container.jsonc"
  check_contains "${cfg}" "host.docker.internal:11434" "config points Ollama at the host gateway"
  check_contains "${cfg}" "glm-5.3-flash:cloud" "config pins the GLM model"
  check_contains "${cfg}" "http://host.docker.internal:11434/v1" "config uses the OpenAI-compatible base URL"
  check_contains "${cfg}" "\"context\": 65536" "config pins a 64k context limit"
  check_contains "${cfg}" "\"output\": 65536" "config pins a 64k output limit"
  if ! python3 -m json.tool "${cfg}" > "${CASE_HOME}/cfg.json" 2> "${CASE_HOME}/cfg.err"; then
    echo "  FAIL: config is not valid JSON" >&2
    CASE_FAILED=1
  fi
  check_contains "${STUB_LOG}" "ghcr.io/openhands/agent-canvas:${CANVAS_PIN}" "docker run uses the pinned image"
  check_contains "${STUB_LOG}" "mkdir -p /home/openhands/.config/opencode" "config dir is created in the container"
  check_contains "${STUB_LOG}" "/home/openhands/.config/opencode/opencode.jsonc" "config is copied to the container path"
  check_contains "${STUB_LOG}" "chown $(id -u):$(id -g)" "config is chowned to the host identity"
  check_contains "${STUB_LOG}" "--user $(id -u):$(id -g)" "container uses the host identity"
  check_not_contains "${STUB_LOG}" "setfacl -R" "no recursive workspace ACL grants"
  check_contains "${STUB_LOG}" "/home/openhands/.config/opencode/AGENTS.md" "global rules are copied to the container"
  check_contains "${STUB_LOG}" "/home/openhands/.config/opencode/skills" "skills are copied to the container"
  check_not_contains "${STUB_LOG}" "opencode.jsonc:ro" "no read-only file mount for the config"
  check_line_order "${STUB_LOG}" "inspect -f {{.State.Running}}" "docker cp" "container health is checked before installing config"
  check_contains "${STUB_LOG}" "mkdir -p /home/openhands/.openhands/agent-profiles" "profile dir is created in the container"
  check_contains "${STUB_LOG}" "rm -f /home/openhands/.openhands/agent-profiles/opencode-acp.json" "legacy opencode-acp preset is removed"
  check_contains "${CASE_HOME}/out.log" "opencode-build/ask/plan/review" "summary lists the four profile names"
  local stage="${CASE_HOME}/.local/share/openhands/agent-profiles"
  local mode
  for mode in build ask plan review; do
    check_contains "${STUB_LOG}" "agent-profiles/opencode-${mode}.json" "${mode} profile is staged and copied"
    check_contains "${stage}/opencode-${mode}.json" "\"acp_session_mode\": \"${mode}\"" "${mode} profile pins its session mode"
    check_contains "${stage}/opencode-${mode}.json" "\"name\": \"opencode-${mode}\"" "${mode} profile is named opencode-<mode>"
    check_contains "${stage}/opencode-${mode}.json" "\"revision\": 1" "${mode} profile starts at revision 1"
    check_contains "${stage}/opencode-${mode}.json" "ollama/glm-5.3-flash:cloud" "${mode} profile pins the GLM model"
    if ! python3 -m json.tool "${stage}/opencode-${mode}.json" > /dev/null 2> "${CASE_HOME}/${mode}.err"; then
      echo "  FAIL: ${mode} profile is not valid JSON" >&2
      CASE_FAILED=1
    fi
  done
  finish_case
}

case_openhands_up_stale_opencode() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_STALE=1 STUB_DOCKER_PRE_VERSION="1.99.9" bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up with a stale 1.x binary reinstalls and passes"
  check_contains "${CASE_HOME}/out.log" "!= pinned version ${OPENCODE_PIN}" "stale version triggers a reinstall"
  check_contains "${STUB_LOG}" "https://opencode.ai/v2/install" "reinstall uses the official v2 installer"
  check_contains "${STUB_LOG}" "--version '${OPENCODE_PIN}'" "installer receives the pinned version"
  check_contains "${CASE_HOME}/out.log" "opencode installed" "post-install summary reports the fresh binary"
  check_not_contains "${CASE_HOME}/out.log" "still present" "leftover 1.x after install would be fatal"
  finish_case
}

case_openhands_up_standalone() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  # Standalone copy: the script lives alone in a bin dir, with no repo
  # tree adjacent. The AGENTS.md + skills sync must be skipped with a
  # warning, not break the setup.
  local solo="${CASE_HOME}/bin/openhands.sh"
  mkdir -p "${CASE_HOME}/bin"
  # The script requires the projects dir to exist (dies otherwise); the up
  # case pre-creates it too.
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  cp "${ROOT}/openhands/openhands.sh" "${solo}"
  cp "${ROOT}/versions.env" "$(dirname "${solo}")/versions.env"
  cp "${ROOT}/openhands/Dockerfile" "${ROOT}/openhands/migrate-ownership.sh" "$(dirname "${solo}")/"
  bash "${solo}" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "standalone copy exits 0 without the repo tree"
  check_contains "${CASE_HOME}/out.log" "standalone copy of the script" "standalone copy warns that rules are skipped"
  check_not_contains "${STUB_LOG}" "/home/openhands/.config/opencode/AGENTS.md" "standalone copy does not sync AGENTS.md"
  check_not_contains "${STUB_LOG}" "/home/openhands/.config/opencode/skills" "standalone copy does not sync skills"
  finish_case
}

# Second `up`: when all four profiles are already in the container volume
# (STUB_DOCKER_PROFILES_RC=0), nothing is rewritten — the "kept" branch
# runs, no profile is staged or copied, so UI edits survive. The legacy
# opencode-acp preset removal still runs unconditionally.
case_openhands_up_profiles_keep() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_PROFILES_RC=0 bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  local mode
  check_rc 0 "${rc}" "up with profiles present exits 0"
  for mode in build ask plan review; do
    check_contains "${CASE_HOME}/out.log" "opencode-${mode} already present — kept" "${mode} profile is kept, not rewritten"
  done
  check_not_contains "${CASE_HOME}/out.log" "written into the container" "no profile was rewritten"
  check_not_contains "${STUB_LOG}" ".local/share/openhands/agent-profiles/opencode-build.json" "no profile was staged for docker cp"
  check_not_contains "${STUB_LOG}" ".local/share/openhands/agent-profiles/opencode-plan.json" "no plan profile was staged"
  check_contains "${STUB_LOG}" "rm -f /home/openhands/.openhands/agent-profiles/opencode-acp.json" "legacy opencode-acp preset is still removed"
  finish_case
}

case_openhands_status() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  STUB_DOCKER_PS="openhands-canvas" STUB_DOCKER_PS_A="openhands-canvas" bash "${ROOT}/openhands/openhands.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0"
  check_contains "${CASE_HOME}/out.log" "Container: " "status reports the container state"
  check_contains "${CASE_HOME}/out.log" "running" "status reports the container running"
  check_contains "${CASE_HOME}/out.log" "reachable" "status reports the UI reachable"
  check_contains "${CASE_HOME}/out.log" "${OPENCODE_PIN}" "status reports the opencode version"
  check_contains "${CASE_HOME}/out.log" "Agent profiles: opencode absent" "status reports the profiles missing"
  STUB_DOCKER_PROFILES_RC=0 STUB_DOCKER_PS="openhands-canvas" STUB_DOCKER_PS_A="openhands-canvas" bash "${ROOT}/openhands/openhands.sh" status > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc 0 "${rc2}" "status with profiles exits 0"
  check_contains "${CASE_HOME}/out2.log" "Agent profiles: opencode (4 modes) present" "status reports the profiles present"
  finish_case
}

case_openhands_gh_app_up() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  # #891: the helper is resolved from the standard host locations, not the
  # repo checkout — stage it at the `make gh-app-install` target first.
  mkdir -p "${CASE_HOME}/.local/bin"
  cp "${ROOT}/openhands/bin/gh-app-token" "${CASE_HOME}/.local/bin/gh-app-token"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up with a GitHub App key exits 0"
  check_contains "${STUB_LOG}" "GITHUB_APP_ID=123456" "docker run exports the App ID"
  check_contains "${STUB_LOG}" "${CASE_HOME}/.config/openhands/github-app.pem:/run/openhands-github-app.pem:ro" "the key is bind-mounted read-only outside .config"
  check_not_contains "${STUB_LOG}" ":/home/openhands/.config/github-app.pem" "the key does not create a root-owned .config directory"
  check_contains "${STUB_LOG}" "credential.helper" "git credential helper is configured in the container"
  check_contains "${STUB_LOG}" "gh-app-token credential" "credential helper targets the gh-app-token helper"
  check_contains "${CASE_HOME}/out.log" "GitHub App: wired" "up reports the GitHub App wired"
  check_mode 755 "${CASE_HOME}/.local/share/openhands/opencode/bin/gh-app-token" "the helper is staged executable"
  check_not_contains "${STUB_LOG}" "setfacl -m" "host identity needs no additional key read ACL"
  finish_case
}

case_openhands_gh_app_no_key() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "up without a GitHub App key exits 0"
  check_contains "${CASE_HOME}/out.log" "GitHub App: not wired" "up reports the GitHub App skipped"
  check_contains "${CASE_HOME}/out.log" "key missing" "the notice names the missing key"
  check_not_contains "${STUB_LOG}" "GITHUB_APP_ID=" "no App ID is exported"
  check_not_contains "${STUB_LOG}" "credential.helper" "no credential helper is configured"
  check_not_contains "${STUB_LOG}" "github-app.pem:ro" "no key is bind-mounted"
  finish_case
}

case_openhands_gh_app_bad_mode() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  # #891: the helper is resolved from the standard host locations, not the
  # repo checkout — stage it at the `make gh-app-install` target first, or
  # ensure_github_app short-circuits before the key-mode check fires.
  mkdir -p "${CASE_HOME}/.local/bin"
  cp "${ROOT}/openhands/bin/gh-app-token" "${CASE_HOME}/.local/bin/gh-app-token"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "up with a key wider than 600 exits non-zero"
  check_contains "${CASE_HOME}/out.log" "chmod 600" "the error names the chmod fix"
  check_not_contains "${STUB_LOG}" "GITHUB_APP_ID=" "the container never starts with a loose key"
  check_not_contains "${STUB_LOG}" "credential.helper" "no credential helper is configured"
  finish_case
}

case_openhands_gh_app_missing_id() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=pasunid\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  # #891: stage the helper or ensure_github_app short-circuits before the
  # App ID validation fires.
  mkdir -p "${CASE_HOME}/.local/bin"
  cp "${ROOT}/openhands/bin/gh-app-token" "${CASE_HOME}/.local/bin/gh-app-token"
  bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "up with a non-integer App ID exits non-zero"
  check_contains "${CASE_HOME}/out.log" "GITHUB_APP_ID" "the error names the App ID conf"
  check_not_contains "${STUB_LOG}" "credential.helper" "no credential helper is configured"
  finish_case
}

case_openhands_gh_app_real_acl() {
  command -v setfacl >/dev/null && command -v getfacl >/dev/null || return 125
  new_case
  local key="${CASE_HOME}/.config/openhands/github-app.pem"
  mkdir -p "$(dirname "$key")"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "$key"
  chmod 600 "$key"
  setfacl -m u:10001:r-- "$key"
  printf 'GITHUB_APP_ID=123456\n' > "${key%.pem}.conf"
  # #891: the helper is resolved from the standard host locations, not the
  # repo checkout — stage it at the `make gh-app-install` target first, or
  # ensure_github_app short-circuits and never repairs the key's ACL.
  mkdir -p "${CASE_HOME}/.local/bin"
  cp "${ROOT}/openhands/bin/gh-app-token" "${CASE_HOME}/.local/bin/gh-app-token"
  bash -c 'source "$1"; ensure_github_app; ensure_github_app' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "GitHub App setup succeeds twice with real ACL changes"
  check_mode 600 "$key" "legacy read ACL is removed and the key is private"
  getfacl -cpn "$key" > "${CASE_HOME}/acl"
  check_contains "${CASE_HOME}/acl" "group::---" "owning group has no key access"
  check_not_contains "${CASE_HOME}/acl" "user:10001:" "legacy container user no longer has key access"
  setfacl -m u:10001:r-- "$key"
  chmod 600 "$key"
  bash -c 'source "$1"; ensure_github_app' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/masked.log" 2>&1
  check_rc 0 "$?" "a chmod-masked container ACL is repaired"
  finish_case
}

case_openhands_gh_app_reject_acl() {
  command -v setfacl >/dev/null && command -v getfacl >/dev/null || return 125
  new_case
  local key="${CASE_HOME}/.config/openhands/github-app.pem" acl
  mkdir -p "$(dirname "$key")"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "$key"
  for acl in 'g::r--' 'u:10002:r--' 'u:10001:rw-' 'u:10001:r-x' 'o::r--'; do
    setfacl -b "$key"
    chmod 600 "$key"
    setfacl -m "$acl" "$key"
    bash -c 'source "$1"; validate_github_app_key' _ \
      "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
    check_rc_nonzero "$?" "unsafe ACL $acl is rejected"
    check_contains "${CASE_HOME}/out.log" "must be private" "unsafe ACL has actionable diagnostics"
  done
  setfacl -b "$key"
  chmod 600 "$key"
  setfacl -m u:10002:r-- "$key"
  chmod 600 "$key"
  bash -c 'source "$1"; validate_github_app_key' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "masked unrelated ACL is rejected before setfacl can reactivate it"
  finish_case
}

# gh-app-token credential get: accept both credential-protocol dialects.
# Runs the real helper with a throwaway RSA key and an API stub on PATH —
# no network, no real key, the minted "token" is a stub value.
case_gh_app_token_credential_dialects() {
  new_case
  local out rc lines
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo "curl $*" >> "$STUB_LOG"
# Flag-aware: the repo reach-check passes -D/-o/-w (headers/body to files,
# status on stdout); the mint calls pass none and read the body on stdout.
case "$*" in
  *access_tokens*)
    resp='{"token":"ghs_stubtoken","expires_at":"2026-11-29T23:59:59Z"}'
    ;;
  *installations?per_page*)
    resp='[{"account":{"login":"mlhamel"},"id":186818739}]'
    ;;
  *repos/*)
    resp='{"full_name":"mlhamel/factory"}'
    ;;
esac
if [ -z "${resp:-}" ]; then
  exit 0
fi
out_body="" hdr_file="" want_code=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out_body="${2:-}"; shift 2 ;;
    -D) hdr_file="${2:-}"; shift 2 ;;
    -w) want_code=1; shift ;;
    *) shift ;;
  esac
done
if [ -n "$out_body" ]; then
  if [ -n "$hdr_file" ]; then
    printf 'HTTP/2 200\nx-ratelimit-reset: 1767225600\n' > "$hdr_file"
  fi
  printf '%s\n' "$resp" > "$out_body"
  if [ -n "$want_code" ]; then
    printf '200\n'
  fi
else
  printf '%s\n' "$resp"
fi
exit 0
CURL_EOF
  chmod 755 "${CASE_BIN}/curl"
  openssl genrsa -out "${CASE_HOME}/key.pem" 2048 2>/dev/null
  export GITHUB_APP_ID=123456
  export GITHUB_APP_KEY_FILE="${CASE_HOME}/key.pem"
  export GITHUB_API="https://api.github.com"
  out="${CASE_HOME}/cred.out"

  printf 'url=https://github.com/mlhamel/factory.git\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  check_contains "${out}" "username=x-access-token" "url= dialect answers with username=x-access-token"
  check_contains "${out}" "password=ghs_stubtoken" "url= dialect mints a token"
  check_contains "${STUB_LOG}" "repos/mlhamel/factory" "url= dialect verifies repo access"

  : > "${STUB_LOG}"
  printf 'protocol=https\nhost=github.com\nwwwauth[]=Basic realm="GitHub"\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  check_contains "${out}" "username=x-access-token" "parsed-field dialect answers with username=x-access-token"
  check_contains "${out}" "password=ghs_stubtoken" "no path= (initial 401 query) still mints a token"
  check_not_contains "${STUB_LOG}" "repos/" "no repo derivable -> no repo verification"
  lines="$(grep -c '^curl' "${STUB_LOG}" || true)"
  if [ "${lines}" != "2" ]; then
    echo "  FAIL: exactly 2 API calls for an installation-wide mint (got ${lines})" >&2
    CASE_FAILED=1
  fi

  : > "${STUB_LOG}"
  printf 'protocol=https\nhost=github.com\npath=mlhamel/factory.git\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  check_contains "${out}" "password=ghs_stubtoken" "path= dialect mints a token"
  check_contains "${STUB_LOG}" "repos/mlhamel/factory" "path= dialect verifies repo access"

  printf 'protocol=https\nhost=gitlab.com\n' \
    | bash "${ROOT}/openhands/bin/gh-app-token" credential get > "${out}" 2>&1
  rc=$?
  check_rc_nonzero "${rc}" "foreign host is rejected"
  check_contains "${out}" "unsupported host" "foreign host error names the host"
  finish_case
}

case_openhands_early_crash() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_RUNNING=false bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "early container crash aborts startup"
  check_contains "${CASE_HOME}/out.log" "Browser config directory is not writable" "crash logs are surfaced"
  check_contains "${STUB_LOG}" "docker logs --tail 30" "diagnostics include bounded container logs"
  check_not_contains "${STUB_LOG}" "docker exec" "no installation is attempted in a dead container"
  check_not_contains "${STUB_LOG}" "docker cp" "no config is copied into a dead container"
  finish_case
}

case_openhands_status_stopped() {
  new_case
  stub_docker
  STUB_DOCKER_PS_A=openhands-canvas bash "${ROOT}/openhands/openhands.sh" status > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "status of stopped container succeeds"
  check_contains "${CASE_HOME}/out.log" "Internal checks unavailable" "stopped checks are reported as unavailable"
  check_not_contains "${STUB_LOG}" "docker exec" "stopped status never executes internal checks"
  check_not_contains "${CASE_HOME}/out.log" "missing in the container" "stopped status does not falsely report missing files"
  finish_case
}

case_openhands_gh_app_existing_mount() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel" "${CASE_HOME}/.config/openhands"
  local key="${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "$key"
  chmod 600 "$key"
  printf 'GITHUB_APP_ID=123456\n' > "${key%.pem}.conf"
  # #891: stage the helper or ensure_github_app short-circuits and the
  # mount-mismatch guard is never reached.
  mkdir -p "${CASE_HOME}/.local/bin"
  cp "${ROOT}/openhands/bin/gh-app-token" "${CASE_HOME}/.local/bin/gh-app-token"
  STUB_DOCKER_PS_A=openhands-canvas bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "existing container with old or missing key mount is rejected"
  check_contains "${CASE_HOME}/out.log" "restart" "mount migration explains how to recreate safely"
  check_not_contains "${STUB_LOG}" "docker start" "incompatible container is not started"
  STUB_DOCKER_PS=openhands-canvas STUB_DOCKER_PS_A=openhands-canvas \
    STUB_DOCKER_KEY_SOURCE="$key" bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/again.log" 2>&1
  check_rc 0 "$?" "existing container with compatible read-only mount is reused"
  check_contains "${CASE_HOME}/again.log" "Container already running" "compatible running container is kept"
  finish_case
}

case_openhands_host_identity() {
  new_case
  stub_docker
  bash -c 'source "$1"; CANVAS_USER=23456; CANVAS_GROUP=23457; ensure_host_image' _ \
    "${ROOT}/openhands/openhands.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "custom host UID/GID are accepted"
  check_contains "$STUB_LOG" "HOST_UID=23456" "image build receives host UID"
  check_contains "$STUB_LOG" "HOST_GID=23457" "image build receives distinct host GID"
  check_contains "$STUB_LOG" "uid23456-gid23457" "local tag includes both IDs"
  local pair test_uid test_gid
  for pair in '0 1000' '1000 0' 'oops 1000'; do
    read -r test_uid test_gid <<< "$pair"
    bash -c 'source "$1"; CANVAS_USER="$2"; CANVAS_GROUP="$3"; require_host_identity' _ \
      "${ROOT}/openhands/openhands.sh" "$test_uid" "$test_gid" > "${CASE_HOME}/bad.log" 2>&1
    check_rc_nonzero "$?" "invalid or root identity $pair is rejected"
  done
  finish_case
}

case_openhands_legacy_identity() {
  new_case
  stub_curl
  stub_docker
  stub_setfacl
  stub_getfacl
  mkdir -p "${CASE_HOME}/src/github.com/mlhamel"
  STUB_DOCKER_PS_A=openhands-canvas STUB_DOCKER_IDENTITY="old-image openhands" \
    bash "${ROOT}/openhands/openhands.sh" up > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "legacy container cannot be reused"
  check_contains "${CASE_HOME}/out.log" "migrate-state" "legacy identity needs explicit backed-up migration"
  check_not_contains "$STUB_LOG" "docker start" "legacy container is not started"
  finish_case
}

case_openhands_workspace_migration() {
  new_case
  stub_sudo
  local repo="${CASE_HOME}/src/github.com/mlhamel/example"
  mkdir -p "$repo/.git" "${CASE_HOME}/outside/.git"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace --dry-run "$repo" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "stub sudo deliberately blocks execution"
  check_contains "$STUB_LOG" "--dry-run $(id -u) $(id -g) $repo" "explicit selected repo is passed with dry-run and host identity"
  : > "$STUB_LOG"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace "${CASE_HOME}/outside" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "outside repo is refused"
  check_not_contains "$STUB_LOG" "sudo" "outside refusal precedes privilege escalation"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace "${CASE_HOME}/src/github.com/mlhamel" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "whole projects tree is refused"
  ln -s "${CASE_HOME}/outside" "${repo}/escape"
  bash "${ROOT}/openhands/openhands.sh" migrate-workspace "${repo}/escape" > "${CASE_HOME}/out.log" 2>&1
  check_rc_nonzero "$?" "symlink escaping projects root is refused"
  finish_case
}

case_openhands_state_backup() {
  new_case
  stub_docker
  STUB_DOCKER_PS_A=openhands-canvas bash "${ROOT}/openhands/openhands.sh" migrate-state > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "state migration succeeds with stub Docker"
  check_line_order "$STUB_LOG" "docker stop" "--entrypoint tar" "container stops before consistent backup"
  check_line_order "$STUB_LOG" "--entrypoint tar" "/migrate-ownership.sh" "backup precedes ownership migration"
  check_not_contains "$STUB_LOG" ":/projects" "privileged state migration never mounts projects"
  check_not_contains "$STUB_LOG" "github-app.pem" "private key is never mounted into migration helpers"
  local backup
  for backup in "${CASE_HOME}"/.local/share/openhands/backups/identity-*; do
    check_mode 700 "$backup" "backup directory is private"
    check_mode 600 "$backup/state.tar" "state backup is private"
    check_mode 600 "$backup/opencode.tar" "OpenCode backup is private"
  done
  finish_case
}
