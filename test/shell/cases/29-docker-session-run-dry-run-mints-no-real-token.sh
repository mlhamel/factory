# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/session-run.sh: no session-side gh-app-token resolution (#891) ---

# session_run_fix_repo DIR — minimal repo checkout that satisfies
# session-run.sh's prerequisites: a .git with one commit, git identity, and
# an executable opencode/bin/gh-app-token stub that records invocations in
# STUB_LOG and prints a fake token. It is a canary since #891: the script
# must not resolve gh-app-token from the checkout, so this stub must stay
# uninvoked. Its `checkout-helper` log prefix keeps the records
# unambiguous — the baked helper's own command text rides the container's
# `bash -c` argv verbatim in the docker-stub log.
session_run_fix_repo() {
  local repo="$1"
  git init -q "${repo}"
  git -C "${repo}" config user.name "Session-run test"
  git -C "${repo}" config user.email "session-run@example.invalid"
  git -C "${repo}" commit -q --allow-empty -m "fixture"
  mkdir -p "${repo}/opencode/bin"
  cat > "${repo}/opencode/bin/gh-app-token" <<'TOKEN_EOF'
#!/bin/sh
echo "checkout-helper $*" >> "${STUB_LOG}"
printf '%s' "ghs_faketoken0000000000000000000000000000"
TOKEN_EOF
  chmod +x "${repo}/opencode/bin/gh-app-token"
  # The #891 canary only bites when the decoy really exists: a fixture
  # that failed to create it would make "the stub stays uninvoked" pass
  # vacuously in every consuming case.
  if [ ! -x "${repo}/opencode/bin/gh-app-token" ]; then
    echo "  FAIL: fixture decoy helper missing: ${repo}/opencode/bin/gh-app-token" >&2
    CASE_FAILED=1
    return 1
  fi
  # #945: session-run fails closed without a vendored opencode config, so
  # every fixture repo needs one at the non-dot path. The ollama baseURL
  # intentionally carries localhost:11434 — fence/bridge derivation sed
  # must rewrite it to host.docker.internal, which keeps the fixture real
  # for any case that inspects the derived container config.
  mkdir -p "${repo}/opencode"
  cat > "${repo}/opencode/opencode.json" <<'CFG_EOF'
{
  "$schema": "https://opencode.ai/config.json",
  "model": "ollama/glm-5.3-flash:cloud",
  "provider": {
    "ollama": {
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "baseURL": "http://localhost:11434/v1"
      }
    }
  }
}
CFG_EOF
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

case_docker_session_run_dryrun_no_token() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 246 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "dry-run exits 0"
  # #891: no session-side gh-app-token resolution and no host pre-mint —
  # the checkout helper is a canary that must stay uninvoked, and the
  # mint belongs to the container's baked helper.
  check_not_contains "${STUB_LOG}" "checkout-helper" \
    "dry-run never calls the checkout's gh-app-token"
  check_not_contains "${STUB_LOG}" "gh-app-token token" \
    "dry-run mints no host-side token"
  check_not_contains "${CASE_HOME}/dry.out" "/secrets/gh-token" \
    "no token file is mounted or staged"
  # the app id and prompt ride the docker env redacted on the echo, while
  # the key file and repo slug pin the baked-helper contract verbatim
  check_contains "${CASE_HOME}/dry.out" 'GITHUB_APP_ID=\<redacted\>' \
    "the app id is redacted on the dry-run echo"
  check_not_contains "${CASE_HOME}/dry.out" "999998" \
    "the raw app id never reaches the dry-run echo"
  check_not_contains "${CASE_HOME}/dry.out" "hello" \
    "the prompt is not echoed raw"
  check_contains "${CASE_HOME}/dry.out" 'PROMPT=\<redacted\ len=5\>' \
    "the prompt is redacted with its byte length"
  check_contains "${CASE_HOME}/dry.out" \
    "-e GITHUB_APP_KEY_FILE=/secrets/github-app.pem" \
    "the key file rides the container env"
  check_contains "${CASE_HOME}/dry.out" "/secrets/github-app.pem:ro" \
    "the key file mounts read-only into /secrets"
  check_contains "${CASE_HOME}/dry.out" "-e REPO_SLUG=mlhamel/factory" \
    "the container mints against the repo slug"
  # shellcheck disable=SC2016  # the needle matches the literal emitted mint snippet, ${...} must not expand here
  check_contains "${CASE_HOME}/dry.out" \
    'bash -c: $'"'"'if token="$(/usr/local/bin/gh-app-token token --repo "${REPO_SLUG}"' \
    "the container mints via the image's baked helper"
  # shellcheck disable=SC2016  # the needle matches the literal emitted mint snippet, ${...} must not expand here
  check_contains "${CASE_HOME}/dry.out" 'then\n  export GH_TOKEN="$token"' \
    "the mint exports GH_TOKEN inside the container shell"
  check_contains "${CASE_HOME}/dry.out" "WARN gh token mint failed" \
    "a failed mint degrades to an unauthenticated gh CLI"
  # shellcheck disable=SC2016  # the needle matches the literal emitted run command, ${...} must not expand here
  check_contains "${CASE_HOME}/dry.out" \
    'exec timeout "${SESSION_TIMEOUT}s" opencode run --standalone --auto --archived --format json' \
    "the container still runs the session under timeout"
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "no token file is staged in XDG_RUNTIME_DIR"
  finish_case
}

case_docker_session_run_real_mints_token() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 246 --prompt "hello" \
    > "${CASE_HOME}/real.out" 2> "${CASE_HOME}/real.err" || rc=$?
  check_rc 0 "${rc}" "real run exits 0 against the docker stub"
  # #891: the host never mints and never stages a token file — the mint
  # belongs to the container's baked helper, so the checkout's helper stub
  # must stay uninvoked even though it sits in the fixture repo.
  check_not_contains "${STUB_LOG}" "checkout-helper" \
    "the host never calls the checkout's gh-app-token"
  check_not_contains "${STUB_LOG}" "/secrets/gh-token" \
    "no token file is mounted for the container"
  check_contains "${STUB_LOG}" "--name factory-queue-246-" \
    "the container runs under the drainer stamp name"
  check_contains "${STUB_LOG}" "-e GITHUB_APP_ID=999998" \
    "the app id rides the container env raw on a real run"
  check_contains "${STUB_LOG}" \
    "-e GITHUB_APP_KEY_FILE=/secrets/github-app.pem" \
    "the key file rides the container env"
  check_contains "${STUB_LOG}" "/secrets/github-app.pem:ro" \
    "the key file mounts read-only into /secrets"
  check_contains "${STUB_LOG}" "-e REPO_SLUG=mlhamel/factory" \
    "the container mints against the repo slug"
  # shellcheck disable=SC2016  # the needle matches the literal emitted mint snippet, ${...} must not expand here
  check_contains "${STUB_LOG}" \
    '/usr/local/bin/gh-app-token token --repo "${REPO_SLUG}"' \
    "the container mints via the image's baked helper"
  # shellcheck disable=SC2016  # the needle matches the literal emitted run command, ${...} must not expand here
  check_contains "${STUB_LOG}" \
    'exec timeout "${SESSION_TIMEOUT}s" opencode run --standalone --auto --archived --format json' \
    "the container still runs the session under timeout"
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "no token file is staged in XDG_RUNTIME_DIR"
  finish_case
}
