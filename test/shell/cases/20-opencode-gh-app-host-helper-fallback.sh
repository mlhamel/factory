# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- opencode/gh-app.sh + host helper fallback -------------------------------

# Fake GitHub App API on PATH: installations (one owner), access_tokens,
# repo verification — the minted "token" is a stub value, no network.
stub_github_api() {
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo "curl $*" >> "$STUB_LOG"
case "$*" in
  *access_tokens*)
    printf '%s\n' '{"token":"ghs_stubtoken","expires_at":"2026-11-29T23:59:59Z"}'
    ;;
  *installations?per_page*)
    printf '%s\n' '[{"account":{"login":"mlhamel"},"id":186818739}]'
    ;;
  *repos/*)
    printf '%s\n' '{"full_name":"mlhamel/factory"}'
    ;;
esac
CURL_EOF
  chmod +x "${CASE_BIN}/curl"
}

case_gh_app_install() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "gh-app install exits 0 with a key + conf + gh"
  check_contains "${CASE_HOME}/out.log" "GitHub App: wired (App ID 123456)" "install reports the App ID"
  check_contains "${CASE_HOME}/out.log" "helper: ${CASE_HOME}/.local/bin/gh-app-token" "install reports the helper link"
  if [ "$(readlink "${CASE_HOME}/.local/bin/gh-app-token")" != "${ROOT}/openhands/bin/gh-app-token" ]; then
    echo "  FAIL: helper link points elsewhere" >&2; CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.gitconfig" "${CASE_HOME}/.local/bin/gh-app-token credential" "the helper is the git credential helper"
  check_not_contains "${CASE_HOME}/out.log" "FAKE-PEM" "no key material in the output"
  finish_case
}

case_gh_app_install_keeps_prev_helper() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  git config --global credential.helper "!gh auth git-credential"
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "install exits 0 with a previous helper configured"
  check_contains "${CASE_HOME}/.config/factory/gh-app.prev-helper" "!gh auth git-credential" "the previous helper is recorded"
  check_contains "${CASE_HOME}/.gitconfig" "${CASE_HOME}/.local/bin/gh-app-token credential" "the helper takes over"
  finish_case
}

case_gh_app_install_no_key() {
  new_case
  stub_gh
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install without a key exits non-zero"
  check_contains "${CASE_HOME}/out.log" "key missing" "the error names the missing key"
  if [ -e "${CASE_HOME}/.local/bin/gh-app-token" ]; then
    echo "  FAIL: helper link created without a key" >&2; CASE_FAILED=1
  fi
  if [ -f "${CASE_HOME}/.gitconfig" ]; then
    check_not_contains "${CASE_HOME}/.gitconfig" "gh-app-token" "git is untouched"
  fi
  finish_case
}

case_gh_app_install_bad_mode() {
  new_case
  stub_gh
  mkdir -p "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 644 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install with a key wider than 600 exits non-zero"
  check_contains "${CASE_HOME}/out.log" "chmod 600" "the error names the chmod fix"
  finish_case
}

case_gh_app_install_missing_id() {
  new_case
  stub_gh
  mkdir -p "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 600 "${CASE_HOME}/.config/openhands/github-app.pem"
  bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install with a key but no conf exits non-zero"
  check_contains "${CASE_HOME}/out.log" "github-app.conf missing" "the error names the missing conf"
  finish_case
}

case_gh_app_install_no_gh() {
  new_case
  install_host_app_files
  # gh must be genuinely unresolvable: mirror /usr/bin (minus gh) into an
  # overlay dir ahead of the pruned search path (same pattern as the
  # docker-missing sync case).
  local no_gh_bin="${CASE_HOME}/bin-no-gh"
  mkdir -p "${no_gh_bin}"
  for entry in /usr/bin/*; do
    case "${entry##*/}" in gh) continue ;; esac
    ln -s "${entry}" "${no_gh_bin}/"
  done
  PATH="${no_gh_bin}:$(path_without gh)" bash "${ROOT}/opencode/gh-app.sh" install > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "install without gh exits non-zero"
  check_contains "${CASE_HOME}/out.log" "gh is not installed" "the error names gh"
  check_contains "${CASE_HOME}/out.log" "sudo apt install gh" "the error gives the install command"
  finish_case
}

case_gh_app_status_wired() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  bash "${ROOT}/opencode/gh-app.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when wired"
  check_contains "${CASE_HOME}/out.log" "GitHub App: wired (App ID 123456, helper ${CASE_HOME}/.local/bin/gh-app-token, git credential helper configured)" "status reports the wiring"
  finish_case
}

case_gh_app_status_not_wired() {
  new_case
  stub_gh
  bash "${ROOT}/opencode/gh-app.sh" status > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 when not wired"
  check_contains "${CASE_HOME}/out.log" "GitHub App: not wired (key missing" "status reports the missing key"
  finish_case
}

case_gh_app_uninstall() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_gh
  install_host_app_files
  git config --global credential.helper "!gh auth git-credential"
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  bash "${ROOT}/opencode/gh-app.sh" uninstall > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "uninstall exits 0"
  check_contains "${CASE_HOME}/out.log" "helper link removed" "uninstall removes the link"
  check_contains "${CASE_HOME}/out.log" "previous git credential helper restored" "uninstall restores the previous helper"
  if [ -e "${CASE_HOME}/.local/bin/gh-app-token" ]; then
    echo "  FAIL: helper link still present after uninstall" >&2; CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/.gitconfig" "!gh auth git-credential" "the previous helper is back in git config"
  check_not_contains "${CASE_HOME}/.gitconfig" "gh-app-token credential" "our helper is gone from git config"
  check_contains "${CASE_HOME}/out.log" "key and conf kept" "uninstall keeps the key and the conf"
  finish_case
}

case_gh_app_help() {
  new_case
  bash "${ROOT}/opencode/gh-app.sh" --help > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "--help exits 0"
  check_contains "${CASE_HOME}/out.log" "opencode/gh-app.sh install" "help lists install"
  bash "${ROOT}/opencode/gh-app.sh" bogus > "${CASE_HOME}/out2.log" 2>&1
  check_rc_nonzero "$?" "an unknown subcommand exits non-zero"
  finish_case
}

case_gh_app_token_host_fallback() {
  new_case
  stub_github_api
  install_host_app_files
  # No GITHUB_APP_ID / GITHUB_APP_KEY_FILE in the environment: the helper
  # must resolve both from the host files.
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  bash "${ROOT}/openhands/bin/gh-app-token" token --repo mlhamel/factory > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "token mints from the host files with no env vars"
  check_contains "${CASE_HOME}/out.log" "ghs_stubtoken" "the stub token is printed"
  check_contains "${STUB_LOG}" "repos/mlhamel/factory" "repo access is verified"
  finish_case
}

case_gh_app_token_host_fallback_no_files() {
  new_case
  stub_github_api
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  bash "${ROOT}/openhands/bin/gh-app-token" token --repo mlhamel/factory > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "token without env vars or host files exits non-zero"
  check_contains "${CASE_HOME}/out.log" "GITHUB_APP_ID is not set" "the error names the missing App ID"
  finish_case
}

case_gh_app_token_gh_mode_host() {
  new_case
  stub_github_api
  stub_gh
  install_host_app_files
  unset GITHUB_APP_ID GITHUB_APP_KEY_FILE
  bash "${ROOT}/openhands/bin/gh-app-token" gh pr create --base master --head feat/x-2026-11-30 --title 'test' > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "gh mode works from the host files with no env vars"
  check_contains "${STUB_LOG}" "gh pr create" "gh runs with the minted token"
  check_contains "${STUB_LOG}" "access_tokens" "a token is minted for the gh call"
  finish_case
}

case_status_gh_app_wired() {
  new_case
  export GIT_CONFIG_GLOBAL="${CASE_HOME}/.gitconfig"
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  stub_gh
  install_host_app_files
  bash "${ROOT}/opencode/gh-app.sh" install > /dev/null 2>&1
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with the GitHub App wired"
  check_contains "${CASE_HOME}/out.log" "github app" "the wired row is present"
  check_contains "${CASE_HOME}/out.log" "wired (App ID 123456)" "the row shows the App ID"
  check_contains "${CASE_HOME}/out.log" "status: 6 ok, 1 degraded, 0 down" "summary counts six rows ok and the drainer row not installed"
  finish_case
}

case_status_gh_app_absent() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with no GitHub App key"
  check_contains "${CASE_HOME}/out.log" "github app" "the unwired row is present"
  check_contains "${CASE_HOME}/out.log" "not wired (no key)" "the row names the missing key"
  check_contains "${CASE_HOME}/out.log" "status: 5 ok, 2 degraded, 0 down" "summary counts the degraded row"
  finish_case
}

case_status_gh_app_bad_mode() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  mkdir -p "${CASE_HOME}/.config/openhands"
  printf 'FAKE-PEM-KEY-NOT-REAL\n' > "${CASE_HOME}/.config/openhands/github-app.pem"
  chmod 644 "${CASE_HOME}/.config/openhands/github-app.pem"
  printf 'GITHUB_APP_ID=123456\n' > "${CASE_HOME}/.config/openhands/github-app.conf"
  export STUB_DOCKER_PS="openhands-canvas"
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "status exits 0 with a loose GitHub App key"
  check_contains "${CASE_HOME}/out.log" "github app" "the loose key row is present"
  check_contains "${CASE_HOME}/out.log" "key mode 644 (must be 600)" "the row names the mode fix"
  check_contains "${CASE_HOME}/out.log" "status: 5 ok, 1 degraded, 1 down" "summary counts the down row"
  finish_case
}

case_status_gh_app_skips() {
  new_case
  stub_opencode
  stub_director
  stub_docker
  stub_curl
  stub_tailscale
  stub_systemctl
  export STUB_DOCKER_PS="openhands-canvas"
  export SKIP_GH_APP=1
  bash "${ROOT}/status.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_GH_APP=1 skips the GitHub App row"
  check_contains "${CASE_HOME}/out.log" "github app" "the skipped row is present"
  check_contains "${CASE_HOME}/out.log" "skipped (SKIP_GH_APP=1)" "the skip is reported"
  check_contains "${CASE_HOME}/out.log" "status: 5 ok, 2 degraded, 0 down" "summary counts the skipped row"
  finish_case
}
