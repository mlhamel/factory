#!/usr/bin/env bash
# lib.sh — shared plumbing for the factory setup e2e harness (#771).
#
# Sourced by run.sh, reset.sh and offline.sh. The only user-facing
# interface is the FACTORY_E2E_* environment (see README.md). This
# file scrubs ambient GITHUB_*/GH_TOKEN/QUEUE_* on every script start:
# the harness mints its own test-App tokens and the production key
# (gh-app-token's ~/.config/openhands host fallback) is never read,
# copied, logged or referenced.

factory_e2e_lib_dir() {
  printf '%s\n' "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
}
FACTORY_E2E_LIB_DIR="$(factory_e2e_lib_dir)"
FACTORY_E2E_REPO_ROOT="$(cd "$FACTORY_E2E_LIB_DIR/../.." && pwd)"

# The disposable repo is FIXED (#771 scope): the name guard compares
# this literal, and no override flag exists — by design.
FACTORY_E2E_REPO="mlhamel/factory-e2e"
FACTORY_E2E_API_BASE="${FACTORY_E2E_API:-https://api.github.com}"

# GitHub's own default label set — reset.sh deletes every label outside
# it. One per line (multi-word names like "good first issue" must stay
# whole — a whitespace-split loop would misclassify and delete them).
# Keep in sync with the parent issue's reset semantics.
factory_e2e_default_labels() {
  printf 'bug\ndocumentation\nduplicate\nenhancement\ngood first issue\nhelp wanted\ninvalid\nquestion\nwontfix\n'
}

# The three files `factory setup` seeds in a repo checkout — mirror of
# the source constants (internal/queue/setup.go: AGENTS.md, the
# agent-task issue template; internal/queue/config.go: factory.toml;
# #908: the label-state pair is no longer seeded — the label-state
# machine is the drainer's Go reconciler). reset.sh removes exactly
# these; setup writes them into the clone and never commits or pushes
# (nothing needs pushing any more — no label-state files exist to
# push). Both consume the variable after sourcing lib.sh; the hooks
# also analyze lib.sh standalone, where those uses are invisible:
# shellcheck disable=SC2034
FACTORY_E2E_SEEDED_FILES="AGENTS.md factory.toml .github/ISSUE_TEMPLATE/agent-task.md"

e2e_die() {
  printf 'e2e: ERROR: %s\n' "$*" >&2
  exit 1
}
e2e_info() {
  printf 'e2e: %s\n' "$*"
}
e2e_warn() {
  printf 'e2e: WARNING: %s\n' "$*" >&2
}

# Never inherit ambient identity or drainer env: the harness speaks
# only FACTORY_E2E_*, mints its own tokens, and unsets everything that
# could route a call at the production App identity.
e2e_scrub_env() {
  local var
  for var in GITHUB_APP_ID GITHUB_APP_KEY_FILE GITHUB_API GH_API GH_TOKEN GITHUB_TOKEN GH_ENTERPRISE_TOKEN; do
    unset "$var" || true
  done
  # QUEUE_* ambient vars: process substitution keeps the unset in this
  # shell (a pipe would scrub in a subshell) and — unlike a heredoc
  # body — can never feed the loop a phantom empty line when the list
  # is empty. if-form body: a while whose last executed body command
  # fails hands that status to the loop, and errexit would kill any
  # caller under `set -e` (e.g. an empty var on a collapsed heredoc
  # line used to abort this function).
  while IFS= read -r var; do
    if [ -n "$var" ]; then unset "$var"; fi
  done < <(env | sed -n 's/^\(QUEUE_[A-Za-z0-9_]*\)=.*/\1/p')
}

# stage the test-App private key: both accepted inputs (PEM text via
#   FACTORY_E2E_APP_PRIVATE_KEY, or an existing file via
#   FACTORY_E2E_APP_KEY_FILE) are copied to a 0600 file under the
#   run's workdir — factory refuses to use a key file whose mode is
#   not 600, so referencing in place would fail whenever the source
#   mode is looser. The original file is never modified. The copy is
#   of the TEST App key; the production key is never read or copied.
# Sets E2E_KEY_FILE and exports FACTORY_E2E_APP_KEY_FILE for the
# token wrapper. Requires E2E_WORK to be set.
e2e_stage_key() {
  [ -n "${E2E_WORK:-}" ] || e2e_die "e2e_stage_key: E2E_WORK is not set"
  if [ -n "${FACTORY_E2E_APP_KEY_FILE:-}" ]; then
    [ -f "$FACTORY_E2E_APP_KEY_FILE" ] || e2e_die "FACTORY_E2E_APP_KEY_FILE=$FACTORY_E2E_APP_KEY_FILE is not a regular file"
    local perm
    perm=$(stat -c %a "$FACTORY_E2E_APP_KEY_FILE")
    [ "$perm" = "600" ] || e2e_warn "test-App key at $FACTORY_E2E_APP_KEY_FILE has mode $perm — staging a 0600 copy for the run"
    E2E_KEY_SOURCE=$FACTORY_E2E_APP_KEY_FILE
  elif [ -n "${FACTORY_E2E_APP_PRIVATE_KEY:-}" ]; then
    E2E_KEY_SOURCE=env:FACTORY_E2E_APP_PRIVATE_KEY
  else
    e2e_die "no test-App key — export FACTORY_E2E_APP_PRIVATE_KEY (PEM text) or FACTORY_E2E_APP_KEY_FILE (path)"
  fi
  umask 077
  E2E_KEY_FILE=$E2E_WORK/key.pem
  if [ "$E2E_KEY_SOURCE" = "env:FACTORY_E2E_APP_PRIVATE_KEY" ]; then
    printf '%s\n' "$FACTORY_E2E_APP_PRIVATE_KEY" >"$E2E_KEY_FILE"
  elif [ "$E2E_KEY_SOURCE" != "$E2E_KEY_FILE" ]; then
    cat "$E2E_KEY_SOURCE" >"$E2E_KEY_FILE"
  fi
  # Staging can run twice: the export above makes every later stage
  # (reset.sh re-stages as its own process) see the staged file itself
  # as $E2E_KEY_SOURCE, and a blind cat file>file truncates at open —
  # a 0-byte key.pem the wrapper's dgst cannot sign. Re-staging the
  # already-staged file is a no-op; an empty result dies here instead
  # of failing the fac-fresh leg six legs later.
  [ -s "$E2E_KEY_FILE" ] || e2e_die "staged test-App key $E2E_KEY_FILE is empty — no PEM bytes landed"
  chmod 600 "$E2E_KEY_FILE"
  export FACTORY_E2E_APP_KEY_FILE="$E2E_KEY_FILE"
  unset FACTORY_E2E_APP_PRIVATE_KEY || true
}

# Write the token wrapper factory will use as QUEUE_GH_APP_TOKEN.
# Implements the gh-app-token command surface the queue expects:
#   <bin> token         print an installation access token (cached)
#   <bin> gh <args…>    run gh with that token exported as GH_TOKEN
# Credential material comes from FACTORY_E2E_* env and, in alias
# mode, from the bare gh-app-token pair (GITHUB_APP_ID +
# GITHUB_APP_KEY_FILE) — factory's scrubbed setup probes pass only
# that pair, so the alias wins when the spellings disagree. Fallback
# mint: openssl RS256 JWT + curl. The cache is optional in alias
# mode: with FACTORY_E2E_TOKEN_CACHE unset it mints fresh per call
# and touches no cache file.
e2e_write_wrapper() { # $1 = wrapper path
  cat >"$1" <<'E2E_WRAPPER'
#!/usr/bin/env bash
# factory e2e token wrapper (#771) — implements the gh-app-token
# command surface the factory queue expects from QUEUE_GH_APP_TOKEN:
#   <bin> token            print an installation access token
#   <bin> gh <args…>       run gh with that token exported as GH_TOKEN
# The token is minted from the test credentials — the bare
# gh-app-token pair when present, the FACTORY_E2E_* harness identity
# otherwise — and cached (0600, ≤30 min) while a cache path is
# configured, so factory and harness traffic carries one identity.
# Ambient GITHUB_* beyond the bare pair is ignored: mint-time values
# are set explicitly, so gh-app-token's ~/.config/openhands host
# fallback can never fire and no production key is ever read.
set -euo pipefail

E2E_REPO="mlhamel/factory-e2e"
E2E_API="${FACTORY_E2E_API:-https://api.github.com}"
# gh-app-token env contract: the bare pair wins, the FACTORY_E2E_*
# harness identity is the fallback — the same precedence gh-app-token
# itself applies (an explicit env id beats its conf fallback), and
# required for factory's scrubbed setup probes, which pass only
# PATH/HOME plus GITHUB_APP_ID and GITHUB_APP_KEY_FILE.
E2E_APP_ID="${GITHUB_APP_ID:-${FACTORY_E2E_APP_ID:-}}"
E2E_KEY_FILE="${GITHUB_APP_KEY_FILE:-${FACTORY_E2E_APP_KEY_FILE:-}}"
E2E_INSTALLATION_ID="${FACTORY_E2E_APP_INSTALLATION_ID:-}"
E2E_TOKEN_CACHE="${FACTORY_E2E_TOKEN_CACHE:-}"
E2E_GH_APP_TOKEN_HELPER="${FACTORY_E2E_GH_APP_TOKEN_HELPER:-}"

e2e_wrap_die() {
  printf 'factory-e2e-wrapper: ERROR: %s\n' "$*" >&2
  exit 1
}

[ -n "$E2E_APP_ID" ] || e2e_wrap_die "no App id (GITHUB_APP_ID or FACTORY_E2E_APP_ID is required)"
[ -n "$E2E_KEY_FILE" ] || e2e_wrap_die "no App key file (GITHUB_APP_KEY_FILE or FACTORY_E2E_APP_KEY_FILE is required)"

e2e_wrap_cached() {
  [ -n "$E2E_TOKEN_CACHE" ] || return 1
  [ -s "$E2E_TOKEN_CACHE" ] || return 1
  local age now
  now=$(date +%s)
  age=$((now - $(stat -c %Y "$E2E_TOKEN_CACHE")))
  [ "$age" -ge 0 ] && [ "$age" -lt 1800 ]
}

e2e_wrap_b64url() {
  openssl base64 -A | tr '+/' '-_' | tr -d '='
}

# Same JWT shape gh-app-token mints: RS256, iat = now-60, exp = now+540.
e2e_wrap_jwt() {
  [ -r "$E2E_KEY_FILE" ] || e2e_wrap_die "test-App key not readable: $E2E_KEY_FILE"
  local now header payload signature
  now=$(date +%s)
  header=$(printf '{"alg":"RS256","typ":"JWT"}' | e2e_wrap_b64url)
  payload=$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' $((now - 60)) $((now + 540)) "$E2E_APP_ID" | e2e_wrap_b64url)
  signature=$(printf '%s.%s' "$header" "$payload" | openssl dgst -sha256 -sign "$E2E_KEY_FILE" -binary | e2e_wrap_b64url)
  printf '%s.%s.%s' "$header" "$payload" "$signature"
}

e2e_wrap_json_string() { # $1 = json, $2 = key
  sed -nE "s/.*\"$2\": ?\"([^\"]+)\".*/\1/p" <<<"$1" | head -n1
}

e2e_wrap_mint_fresh() {
  local jwt response token installations
  if [ -n "$E2E_GH_APP_TOKEN_HELPER" ]; then
    # Preferred minter: the repo-pinned gh-app-token, with explicit
    # env so its host-config fallback can never trigger.
    local -a args=(token --repo "$E2E_REPO" --app-id "$E2E_APP_ID")
    [ -n "$E2E_INSTALLATION_ID" ] && args+=(--installation-id "$E2E_INSTALLATION_ID")
    GITHUB_APP_ID="$E2E_APP_ID" \
      GITHUB_APP_KEY_FILE="$E2E_KEY_FILE" \
      GITHUB_API="$E2E_API" \
      "$E2E_GH_APP_TOKEN_HELPER" "${args[@]}"
    return
  fi
  # Fallback mint: openssl + curl (gh-app-token not found on PATH).
  command -v openssl >/dev/null 2>&1 || e2e_wrap_die "openssl not found (fallback mint needs openssl + curl)"
  command -v curl >/dev/null 2>&1 || e2e_wrap_die "curl not found (fallback mint needs openssl + curl)"
  jwt=$(e2e_wrap_jwt)
  if [ -z "$E2E_INSTALLATION_ID" ]; then
    response=$(curl -fsS -H "Authorization: Bearer $jwt" -H 'Accept: application/vnd.github+json' "$E2E_API/app/installations") ||
      e2e_wrap_die "GET /app/installations failed — is the test App installed on the owner of $E2E_REPO?"
    installations=$(grep -oE '"app_id": ?[0-9]+' <<<"$response")
    case $(printf '%s\n' "$installations" | grep -c .) in
      0) e2e_wrap_die "the test App has no visible installation — install it on the owner of $E2E_REPO" ;;
      1) E2E_INSTALLATION_ID=$(grep -m1 -oE '"id": ?[0-9]+' <<<"$response" | grep -oE '[0-9]+' | head -n1) ;;
      *) e2e_wrap_die "multiple installations — set FACTORY_E2E_APP_INSTALLATION_ID" ;;
    esac
    [ -n "$E2E_INSTALLATION_ID" ] || e2e_wrap_die "installation id not found — set FACTORY_E2E_APP_INSTALLATION_ID"
  fi
  jwt=$(e2e_wrap_jwt)
  response=$(curl -fsS -X POST \
    -H "Authorization: Bearer $jwt" -H 'Accept: application/vnd.github+json' \
    "$E2E_API/app/installations/$E2E_INSTALLATION_ID/access_tokens") ||
    e2e_wrap_die "POST /app/installations/$E2E_INSTALLATION_ID/access_tokens failed"
  token=$(e2e_wrap_json_string "$response" token)
  [ -n "$token" ] || e2e_wrap_die "no token in access_tokens response"
  printf '%s\n' "$token"
}

e2e_wrap_token() {
  if e2e_wrap_cached; then
    cat "$E2E_TOKEN_CACHE"
    return
  fi
  local token
  if ! token=$(e2e_wrap_mint_fresh); then
    e2e_wrap_die "token mint failed (see stderr above)"
  fi
  if [ -n "$E2E_TOKEN_CACHE" ]; then
    umask 077
    printf '%s' "$token" >"$E2E_TOKEN_CACHE.tmp.$$"
    mv -f "$E2E_TOKEN_CACHE.tmp.$$" "$E2E_TOKEN_CACHE"
  fi
  printf '%s\n' "$token"
}

e2e_wrap_gh() {
  local token
  if ! token=$(e2e_wrap_token); then
    e2e_wrap_die "token mint failed (see stderr above)"
  fi
  command -v gh >/dev/null 2>&1 || e2e_wrap_die "gh not found on PATH — the GitHub CLI (≥ 2.103.0) is a factory prerequisite"
  # Forward a non-default API endpoint to gh too, so gh and the mint
  # agree when FACTORY_E2E_API points away from api.github.com.
  if [ -n "${FACTORY_E2E_API:-}" ]; then
    GH_API="$E2E_API" GH_TOKEN="$token" gh "$@"
  else
    GH_TOKEN="$token" gh "$@"
  fi
}

case "${1:-}" in
  token)
    e2e_wrap_token
    ;;
  gh)
    shift
    e2e_wrap_gh "$@"
    ;;
  *)
    e2e_wrap_die "usage: wrapper token | wrapper gh <args…>"
    ;;
esac
E2E_WRAPPER
  chmod 700 "$1"
}

# Write the git credential helper: answers git's get() with the
# pre-minted installation token. No minting, no network; the token
# never appears in a URL, argv, or git config.
e2e_write_credhelper() { # $1 = helper path, $2 = token file
  cat >"$1" <<'E2E_CRED'
#!/usr/bin/env bash
# factory e2e git credential helper (#771): serves git's get() with the
# pre-minted installation token from a 0600 token file. store/erase are
# no-ops; nothing is persisted beyond the token file itself.
set -euo pipefail
[ "${1:-}" = get ] || exit 0
while IFS= read -r _e2e_line; do
  [ -n "$_e2e_line" ] || break
done
_e2e_token=$(cat '__E2E_TOKEN_FILE__')
[ -n "$_e2e_token" ] || {
  printf 'factory-e2e-cred: token file empty\n' >&2
  exit 1
}
printf 'protocol=https\nhost=github.com\nusername=x-access-token\npassword=%s\n' "$_e2e_token"
E2E_CRED
  sed -i "s|__E2E_TOKEN_FILE__|$2|" "$1"
  chmod 700 "$1"
}

# Harness's own GitHub API traffic — same pre-minted identity as
# factory (never a second mint). E2E_TOKEN_FILE must be set.
e2e_gh() {
  [ -n "${E2E_TOKEN_FILE:-}" ] || e2e_die "e2e_gh called before the token was minted"
  if [ -n "${FACTORY_E2E_API:-}" ]; then
    GH_API="$FACTORY_E2E_API_BASE" GH_TOKEN="$(cat "$E2E_TOKEN_FILE")" gh "$@"
  else
    GH_TOKEN="$(cat "$E2E_TOKEN_FILE")" gh "$@"
  fi
}

e2e_require_gh() {
  command -v gh >/dev/null 2>&1
}

e2e_label_names() {
  e2e_gh api "repos/$FACTORY_E2E_REPO/labels" --jq '.[].name'
}

e2e_label_count() {
  local names
  names=$(e2e_label_names) || e2e_die "label list call failed"
  if [ -z "$names" ]; then
    printf '0\n'
  else
    printf '%s\n' "$names" | grep -c .
  fi
}

e2e_default_branch() {
  e2e_gh api "repos/$FACTORY_E2E_REPO" --jq .default_branch
}

e2e_branch_sha() { # $1 = branch
  e2e_gh api "repos/$FACTORY_E2E_REPO/commits/$1" --jq .sha
}

# URL-safe label names only (RFC 3986 unreserved): reset.sh deletes
# labels by path segment without encoding guesses.
e2e_label_is_url_safe() {
  [ -n "$1" ] && ! [[ "$1" =~ [^A-Za-z0-9._~-] ]]
}

# Exact match against GitHub's default label set. Whole-line compare —
# substring matching would misclassify names like "first issue" (part
# of the default "good first issue").
e2e_label_is_default() {
  grep -Fxq -- "$1" <(factory_e2e_default_labels)
}

# Mint a unique e2e workdir under the harness scratch root, ensuring
# the root exists first (#790): /tmp/opencode is sanctioned scratch,
# but it exists only where opencode or the queue ran before — a virgin
# CI runner starts without it, and `mktemp -d` refuses a missing
# parent. FACTORY_E2E_TMP_ROOT is a tests-only override (the shell
# suite reproduces #790 by aiming it at a missing dir); the harness
# speaks no other path outside the root.
e2e_mktemp_workdir() {
  local root="${FACTORY_E2E_TMP_ROOT:-/tmp/opencode}"
  mkdir -p "$root"
  mktemp -d "$root/$1"
}

# The per-run workdir (0700, under the #790 scratch root):
# holds the staged key, the token cache and the clone.
e2e_ensure_work() {
  if [ -z "${E2E_WORK:-}" ]; then
    E2E_WORK=$(e2e_mktemp_workdir factory-e2e-XXXXXX)
  fi
  mkdir -p "$E2E_WORK"
  chmod 700 "$E2E_WORK"
}

# Mint (or reuse, ≤30 min old) the test-App installation token into a
# 0600 cache file: writes the wrapper, runs its token mode once, and
# leaves E2E_TOKEN_FILE + FACTORY_E2E_TOKEN_CACHE pointing at it. In
# offline mode (FACTORY_E2E_RESET_OFFLINE=1) nothing is minted.
e2e_ensure_token() {
  if [ "${FACTORY_E2E_RESET_OFFLINE:-}" = "1" ]; then
    [ -n "${E2E_WORK:-}" ] || e2e_ensure_work
    E2E_TOKEN_FILE=$E2E_WORK/offline-dummy-token
    printf 'offline-dummy\n' >"$E2E_TOKEN_FILE"
    return
  fi
  e2e_ensure_work
  e2e_stage_key
  E2E_TOKEN_FILE=$E2E_WORK/token
  e2e_write_wrapper "$E2E_WORK/token-wrapper"
  E2E_WRAPPER=$E2E_WORK/token-wrapper
  E2E_GH_APP_TOKEN_HELPER=$(e2e_find_gh_app_token_helper)
  export FACTORY_E2E_TOKEN_CACHE="$E2E_TOKEN_FILE"
  export FACTORY_E2E_GH_APP_TOKEN_HELPER="$E2E_GH_APP_TOKEN_HELPER"
  local token
  if ! token=$("$E2E_WRAPPER" token); then
    e2e_die "test-App token mint failed — export FACTORY_E2E_APP_ID and FACTORY_E2E_APP_PRIVATE_KEY (or FACTORY_E2E_APP_KEY_FILE); see the wrapper's error above"
  fi
  [ -n "$token" ] || e2e_die "token mint returned an empty token"
  e2e_info "test-App installation token cached at $E2E_TOKEN_FILE"
}

# Resolve the factory binary: FACTORY_E2E_FACTORY_BIN wins, otherwise
# `make build` produces build/factory.
e2e_build_factory() {
  if [ -n "${FACTORY_E2E_FACTORY_BIN:-}" ]; then
    [ -x "$FACTORY_E2E_FACTORY_BIN" ] || e2e_die "FACTORY_E2E_FACTORY_BIN=$FACTORY_E2E_FACTORY_BIN is not executable"
    printf '%s\n' "$FACTORY_E2E_FACTORY_BIN"
    return
  fi
  (cd "$FACTORY_E2E_REPO_ROOT" && make build 1>&2) || e2e_die "make build failed"
  printf '%s\n' "$FACTORY_E2E_REPO_ROOT/build/factory"
}

# Locate the repo's gh-app-token minter (preferred mint path for the
# wrapper); empty when absent — the wrapper then falls back to
# openssl+curl. PATH search plus the conventional ~/.local/bin spot,
# mirroring where gh-app-token installs itself.
e2e_find_gh_app_token_helper() {
  local -a candidates=("$HOME/.local/bin/gh-app-token")
  if command -v gh-app-token >/dev/null 2>&1; then
    command -v gh-app-token
    return
  fi
  local c
  for c in "${candidates[@]}"; do
    if [ -x "$c" ]; then
      printf '%s\n' "$c"
      return
    fi
  done
  printf '\n'
}

# Assertion helpers — a failed assert fails the current leg (E2E_LEG
# is set by run.sh's leg runner).
e2e_fail() {
  printf 'e2e: FAIL (%s): %s\n' "${E2E_LEG:-?}" "$*" >&2
  exit 1
}
e2e_assert_eq() { # $1 label, $2 got, $3 want
  [ "$2" = "$3" ] || e2e_fail "assert $1: got '$2', want '$3'"
}
e2e_assert_rc() { # $1 label, $2 got rc, $3 want rc
  [ "$2" = "$3" ] || e2e_fail "assert $1: exit code $2, want $3"
}
e2e_assert_contains() { # $1 label, $2 haystack (string), $3 needle
  grep -qF -- "$3" <<<"$2" || e2e_fail "assert $1: output does not contain '$3'"
}
e2e_assert_not_contains() { # $1 label, $2 haystack (string), $3 needle
  ! grep -qF -- "$3" <<<"$2" || e2e_fail "assert $1: output unexpectedly contains '$3'"
}
e2e_assert_string_nonempty() { # $1 label, $2 string
  [ -n "$2" ] || e2e_fail "assert $1: string is empty"
}
e2e_assert_file_contains() { # $1 label, $2 file, $3 needle
  if grep -qF -- "$3" "$2"; then
    return 0
  fi
  if [ -f "$2" ]; then
    printf -- '--- leg log: %s (assert failure dump) ---\n' "$2" >&2
    cat "$2" >&2
    printf -- '--- end leg log ---\n' >&2
  else
    printf -- '--- leg log missing on assert failure: %s ---\n' "$2" >&2
  fi
  e2e_fail "assert $1: $2 does not contain '$3'"
}
e2e_assert_no_file_contains() { # $1 label, $2 file, $3 needle
  ! grep -qF -- "$3" "$2" || e2e_fail "assert $1: $2 unexpectedly contains '$3'"
}

# --- #823: WSL2-leg pipeline checkpoints -------------------------------------

# e2e_wsl2_check_setup <setup_log> — the content for the wsl2 leg's factory
# setup pass. Asserts, on the leg's own captured setup log ONLY:
#
#   #803 — every WSL2 setup checkpoint renders loud: the wsl2/paths/clock
#          report rows (their states are host-dependent, so the row prefix
#          is the assertion surface, not the state).
#   lying-output guard — the remaining-manual-actions block carries exactly
#          one tail verdict ("setup ready" behind "none", or "setup action
#          required (N)" behind named item rows), and an owned row in
#          "action required"/"absent" state carries its matching named item.
#   #804 — the block names the Windows-side drain keepalive
#          (case-insensitive: the issue is still open and owns the exact
#          row name). The check reads only the block's slice — never the
#          whole log — so keepalive text printed by the bootstrap's own
#          sketch (setup-wsl2.sh, behind a successful stage 10) or by a
#          ready-state row's fix can never green it.
#
# Unconditional by design: on a host where every setup check passes,
# today's setup prints "queue: remaining manual actions: none" — the
# keepalive assert then fails and the leg reads honestly red until #804
# produces the named action. Keep in sync with
# internal/queue/setup.go's renderSetupReport.
e2e_wsl2_check_setup() { # $1 = setup log file
  local log="$1" block
  [ -f "$log" ] || e2e_fail "wsl2 setup checkpoints (#823): log missing: $log"
  # #803: the three WSL2 checkpoint rows must all be rendered.
  e2e_assert_file_contains "wsl2 checkpoint row" "$log" '  wsl2: '
  e2e_assert_file_contains "paths checkpoint row" "$log" '  paths: '
  e2e_assert_file_contains "clock checkpoint row" "$log" '  clock: '
  # The manual-actions block is the report's tail slice: from the first
  # remaining-actions line (the "none" variant carries the same prefix) to
  # end of log. Both verdict checks below run on the slice; a log that
  # drops the header entirely yields an empty slice and fails on the
  # header assert itself, with the missing header named.
  block="$(sed -n '/queue: remaining manual actions/,$p' "$log")"
  e2e_assert_contains "remaining actions header present" "$block" \
    'queue: remaining manual actions'
  if grep -qF -- 'queue: setup ready' <<<"$block"; then
    e2e_assert_contains "remaining actions verdict: none behind ready" \
      "$block" 'queue: remaining manual actions: none'
    e2e_assert_not_contains "remaining actions verdict: no count behind ready" \
      "$block" 'queue: setup action required ('
    e2e_assert_not_contains "remaining actions verdict: no item rows behind ready" \
      "$block" '  - '
  else
    e2e_assert_contains "remaining actions verdict: a count" \
      "$block" 'queue: setup action required ('
    e2e_assert_contains "remaining actions verdict: item rows" "$block" '  - '
    e2e_assert_not_contains "remaining actions verdict: no none behind a count" \
      "$block" 'queue: remaining manual actions: none'
  fi
  # An owned row that says "action required"/"absent" must have its fix
  # named in the remaining-actions list: the renderer derives both from
  # the same step, so a row without its item is lying output.
  if grep -qE -- '^  wsl2: (action required|absent)' "$log"; then
    e2e_assert_contains "wsl2 fix named in remaining actions" "$block" '  - wsl2: '
  fi
  if grep -qE -- '^  paths: (action required|absent)' "$log"; then
    e2e_assert_contains "paths fix named in remaining actions" "$block" '  - paths: '
  fi
  if grep -qE -- '^  clock: (action required|absent)' "$log"; then
    e2e_assert_contains "clock fix named in remaining actions" "$block" '  - clock: '
  fi
  # #804 boundary: the block — and only the block — must name the
  # Windows-side drain keepalive. The leg asserts the naming; it never
  # performs the keepalive (no host reboot, no wsl shutdown, no scheduled
  # tasks from here).
  grep -qi 'keepalive' <<<"$block" ||
    e2e_fail "assert drain keepalive named (#804): setup's remaining manual actions do not name the Windows-side drain keepalive — setup prints 'none' on a green host today, so this line is the designed honest red until #804 lands"
}

# e2e_wsl2_check_drain <drain_log> — the #805 posture checkpoint for the
# wsl2 leg's drain pass: drain.sh (#773) runs factory run with
# QUEUE_SANDBOX=gvisor exported and run.go's pre-claim sandbox report is
# said on both outcomes, so the drain log must carry the loud WSL2 posture
# line. All four WSL2 variants are loud (host-mode warn, docker route ok,
# unproven warn, gvisor-proven ok) — this asserts the posture is stated,
# never which verdict won, and never the gVisor proof itself (#824 owns
# the recorded run). A posture that lost its WSL2 framing — the Linux
# path's line reads without "on WSL2" — fails as the silent downgrade
# #805 forbids. Keep in sync with internal/queue/sandbox.go's
# sandboxPostureWSL2.
e2e_wsl2_check_drain() { # $1 = drain log file
  local log="$1"
  [ -f "$log" ] || e2e_fail "wsl2 drain checkpoints (#823): log missing: $log"
  e2e_assert_file_contains "sandbox posture printed on WSL2 (#805)" \
    "$log" 'sandbox posture on WSL2: '
}
