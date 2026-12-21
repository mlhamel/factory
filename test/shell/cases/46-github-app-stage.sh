# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- factory setup: the #880 GitHub App credentials stage --------------------
#
# The first shell cases to drive the real `factory setup` binary (built
# from ./cmd/factory like the Makefile does). Every shape here ends in
# the early minimal report — on a scratch home no App pair is on
# record, the stage stops the pass with its instructions and exit 2,
# before any other stage or prompt runs:
#   --check / scripted run, nothing on record: the create-App
#   instructions, read-only (no conf, no key, no writes beyond state).
#   scripted run, a recorded pair whose mint probe dies with an
#   unclassified error: "the recorded pair does not mint" and the
#   conf/key fix row.
# The gh-app-token helper resolution is pinned with QUEUE_GH_APP_TOKEN;
# the stub decides its fate off GITHUB_APP_ID exactly like the Go
# suite's stub does (no id: the classified "App is not installed for"
# die; an id: an unclassified jwt failure).
#
# Every case here stubs docker too (#936 prereq gate): setup's earliest
# stage probes `docker info --format version={{.ServerVersion}}`, and on
# a docker-less host that probe dies at LookPath — "docker: absent" and
# exit 2 before this file's stage is ever reached. stub_docker feeds the
# probe a healthy answer and nothing else: the fixture replaces the
# prerequisite only, every assertion below stays the stage's own.

app_require_gobuild() {
  # The cases build ./cmd/factory like the Makefile does (13-cmd-factory
  # mold): no toolchain at all means the cases skip instead of failing
  # spuriously; a present-but-broken toolchain still fails loudly.
  if [ -x /usr/local/go/bin/go ] || command -v go >/dev/null 2>&1; then
    return 0
  fi
  echo "SKIP: no go toolchain; github-app stage cases require building cmd/factory"
  return 125
}

app_build_factory() {
  # Builds ./cmd/factory like the Makefile's build rule; the subshell
  # is the last command, so the build's exit status is the function's —
  # callers must check_rc it immediately.
  local go out="$1"
  if [ -x /usr/local/go/bin/go ]; then
    go=/usr/local/go/bin/go
  else
    go="$(command -v go)"
  fi
  ( cd "${ROOT}" && CGO_ENABLED=0 "${go}" build -trimpath -o "${out}" ./cmd/factory )
}

# app_token_stub — the gh-app-token helper at QUEUE_GH_APP_TOKEN. The
# resolution always calls `token --repo <repo>`; the die text the stub
# prints decides the classification the stage and the preflight row
# read: id unset → "App is not installed for" (the not-installed
# action), id set → an unclassified jwt failure (a pair problem).
app_token_stub() {
  cat > "${CASE_BIN}/gh-app-token" <<'TOKEN_EOF'
#!/bin/sh
# The stage's mint probe runs the helper with a sanitized env — only
# the pair's credential vars, no STUB_LOG — so the append guards
# itself: an unguarded `>> "$STUB_LOG"` has dash die "cannot create :
# Directory nonexistent" into the text the stage surfaces.
[ -n "${STUB_LOG:-}" ] && echo "gh-app-token $*" >> "$STUB_LOG"
if [ -n "${GITHUB_APP_ID:-}" ]; then
  echo "gh-app-token: jwt: identity signed with the stub key failed verification" >&2
  exit 1
fi
echo "gh-app-token: App is not installed for octo-org/repo" >&2
exit 1
TOKEN_EOF
  chmod +x "${CASE_BIN}/gh-app-token"
}

check_file_absent() {
  local file="$1" desc="$2"
  if [ ! -e "${file}" ]; then
    return 0
  fi
  echo "  FAIL: ${desc} (exists: ${file})" >&2
  CASE_FAILED=1
}

# --check with nothing on record: the create-App instructions stop the
# pass read-only — exit 2, no conf, no key.
case_github_app_check_missing_report() {
  app_require_gobuild || return $?
  new_case
  # A drain-pass agent session exporting the live pair (GITHUB_APP_ID /
  # GITHUB_APP_KEY_FILE) leaks it past new_case's drainer unset list;
  # scrub it so every shape below is decided by what the case pins.
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  local rc count
  stub_gh
  stub_docker
  app_token_stub
  app_build_factory "${CASE_BIN}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  export QUEUE_GH_APP_TOKEN="${CASE_BIN}/gh-app-token"
  rc=0
  env QUEUE_REPO=octo-org/repo "${CASE_BIN}/factory" setup --check \
    > "${CASE_HOME}/check.out" 2> "${CASE_HOME}/check.err" || rc=$?
  check_rc 2 "${rc}" "the stopped action pass exits 2"
  check_contains "${CASE_HOME}/check.out" "queue: setup for octo-org/repo" "the report names the repo"
  check_contains "${CASE_HOME}/check.out" "app: not installed on octo-org/repo" "the preflight row classifies the classified die"
  check_contains "${CASE_HOME}/check.out" "key: absent at" "the preflight row reports the missing key"
  check_contains "${CASE_HOME}/check.out" "github-app: no credentials yet — create the App manually:" "the stage line carries the manual instructions"
  check_contains "${CASE_HOME}/check.out" "https://github.com/settings/apps/new" "the instructions name the App registration URL"
  check_contains "${CASE_HOME}/check.out" "install -m 600 /dev/null" "the instructions carry the triage-install key row"
  check_contains "${CASE_HOME}/check.out" "re-run factory setup, which verifies the pair by minting" "the instructions close with the verify-by-minting step"
  check_contains "${CASE_HOME}/check.out" "record the App id and private key where the token helper reads them" "the consolidated row carries the record-the-pair fix"
  check_not_contains "${CASE_HOME}/check.out" "press Enter" "a check never prompts"
  count="$(grep -c 'gh-app-token token --repo octo-org/repo' "${STUB_LOG}")"
  if [ "${count}" -ne 1 ]; then
    echo "  FAIL: exactly one mint probe ran (want 1, got ${count})" >&2
    CASE_FAILED=1
  fi
  check_file_absent "${CASE_HOME}/.config/openhands/github-app.conf" "the check wrote no conf"
  check_file_absent "${CASE_HOME}/.config/openhands/github-app.pem" "the check wrote no key"
  check_empty "${CASE_HOME}/check.err" "stderr stays clean"
  finish_case
}

# Scripted write pass with nothing on record: same instructions, same
# stop — FACTORY_SETUP_NO_PROMPTS never opens a prompt surface either.
case_github_app_no_prompts_instructions() {
  app_require_gobuild || return $?
  new_case
  # Same leak as in the check case: drop any live session pair before
  # this shape pins (or omits) its own.
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  local rc
  stub_gh
  stub_docker
  app_token_stub
  app_build_factory "${CASE_BIN}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  export QUEUE_GH_APP_TOKEN="${CASE_BIN}/gh-app-token"
  rc=0
  env QUEUE_REPO=octo-org/repo FACTORY_SETUP_NO_PROMPTS=1 "${CASE_BIN}/factory" setup \
    < /dev/null > "${CASE_HOME}/np.out" 2> "${CASE_HOME}/np.err" || rc=$?
  check_rc 2 "${rc}" "the non-interactive missing-cred pass exits 2"
  check_contains "${CASE_HOME}/np.out" "github-app: no credentials yet — create the App manually:" "the scripted run prints the manual instructions"
  check_contains "${CASE_HOME}/np.out" "https://github.com/settings/apps/new" "the instructions name the App registration URL"
  check_not_contains "${CASE_HOME}/np.out" "press Enter" "a scripted run never waits for an install"
  check_empty "${CASE_HOME}/np.err" "stderr stays clean"
  finish_case
}

# Scripted write pass with a recorded but broken pair: the mint probe's
# unclassified die surfaces as the pair problem — the conf/key fix row,
# never an install-wait prompt. The recorded pair names no bot user and
# the slug backfill cannot recover one from the fixture key, so the
# pass also prints the hand-fix hint on the prompt stream (stderr) —
# a hint, never a stop, per the pair problem ruling the shape.
case_github_app_pair_does_not_mint() {
  app_require_gobuild || return $?
  new_case
  # Same leak as in the check case: drop any live session pair before
  # this shape pins (or omits) its own.
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  local rc
  stub_gh
  stub_docker
  app_token_stub
  app_build_factory "${CASE_BIN}/factory"
  check_rc 0 "$?" "cmd/factory builds"
  export QUEUE_GH_APP_TOKEN="${CASE_BIN}/gh-app-token"
  printf 'app-fixture-pem\n' > "${CASE_HOME}/fixture.pem"
  chmod 600 "${CASE_HOME}/fixture.pem"
  rc=0
  env QUEUE_REPO=octo-org/repo FACTORY_SETUP_NO_PROMPTS=1 \
    GITHUB_APP_ID=999999 GITHUB_APP_KEY_FILE="${CASE_HOME}/fixture.pem" \
    "${CASE_BIN}/factory" setup \
    < /dev/null > "${CASE_HOME}/pair.out" 2> "${CASE_HOME}/pair.err" || rc=$?
  check_rc 2 "${rc}" "the broken-pair pass exits 2"
  check_contains "${CASE_HOME}/pair.out" "github-app: the recorded pair does not mint —" "the unclassified die surfaces as a pair problem"
  check_contains "${CASE_HOME}/pair.out" "gh-app-token: jwt: identity signed with the stub key failed verification" "the die surfaces the probe's unclassified error, without shell noise"
  check_contains "${CASE_HOME}/pair.out" "fix the App id in" "the fix row names the conf"
  check_contains "${CASE_HOME}/pair.out" "github-app.conf" "the fix row resolves the conf path"
  check_contains "${CASE_HOME}/pair.out" "and the private key at" "the fix row names the key"
  check_contains "${CASE_HOME}/pair.out" "and the private key at ${CASE_HOME}/fixture.pem" "the fix row resolves the key to the recorded path"
  check_contains "${CASE_HOME}/pair.out" "key: present at" "the preflight row reports the present key"
  check_contains "${CASE_HOME}/pair.out" "app: installation unknown for octo-org/repo" "the preflight row keeps the unclassified die report-only"
  check_not_contains "${CASE_HOME}/pair.out" "press Enter" "an unclassified pair failure never opens the install-wait"
  check_contains "${CASE_HOME}/pair.err" "github-app: could not recover the App slug" "the slug refusal surfaces the hand-fix hint"
  check_contains "${CASE_HOME}/pair.err" "set QUEUE_BOT_USER=<app slug>[bot] by hand" "the hint names the bot-user fix"
  count="$(wc -l < "${CASE_HOME}/pair.err")"
  if [ "${count}" -ne 1 ]; then
    echo "  FAIL: the hint is the only stderr line the pass may print (want 1, got ${count})" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "github-app-check-missing-report" case_github_app_check_missing_report
run_case "github-app-no-prompts-instructions" case_github_app_no_prompts_instructions
run_case "github-app-pair-does-not-mint" case_github_app_pair_does_not_mint
