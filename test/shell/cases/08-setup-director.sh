# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case

# --- setup-director.sh ------------------------------------------------------
director_fixture() {
  local repo="${CASE_HOME}/director-repo"
  mkdir -p "${repo}/opencode" "${CASE_HOME}/legacy"
  cp "${ROOT}/versions.env" "${ROOT}/sync.sh" "${ROOT}/setup.sh" "${repo}/"
  cp "${ROOT}/opencode/install.sh" "${ROOT}/opencode/opencode.json" "${repo}/opencode/"
  sed "s|/usr/local/bin/director|${CASE_HOME}/legacy/director|g" \
    "${ROOT}/opencode/setup-director.sh" > "${repo}/opencode/setup-director.sh"
  chmod +x "${repo}/opencode/setup-director.sh"
  DIRECTOR_SETUP_SCRIPT="${repo}/opencode/setup-director.sh"
}
director_legacy_fixture() {
  director_fixture
  stub_director
  stub_curl
  stub_sudo
  export STUB_DIRECTOR_LEGACY="${CASE_HOME}/legacy/director"
  cat > "${STUB_DIRECTOR_LEGACY}" <<'LEGACY_EOF'
#!/bin/sh
case "${1:-}" in
  version) printf '%s\n' "${STUB_LEGACY_VERSION:-director v1.14.0}" ;;
  *) exit 1 ;;
esac
LEGACY_EOF
  chmod +x "${STUB_DIRECTOR_LEGACY}"
}

case_director_legacy_refuse() {
  new_case
  director_legacy_fixture
  FORCE_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 1 "$?" "legacy deletion requires explicit opt-in"
  check_contains "${CASE_HOME}/out.log" "DIRECTOR_CLEANUP_LEGACY=1" "actionable opt-in hint"
  check_contains "${CASE_HOME}/out.log" "${STUB_DIRECTOR_LEGACY} (1.14.0" "legacy path and version reported"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "no reinstall loop"
  check_not_contains "${STUB_LOG}" "sudo" "no privilege escalation without opt-in"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "legacy binary remains"
  finish_case
}

case_director_legacy_cleanup() {
  new_case
  director_legacy_fixture
  PATH="${CASE_HOME}/legacy:${HOME}/.local/bin:${PATH}" \
    DIRECTOR_CLEANUP_LEGACY=1 FORCE_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "opt-in cleanup succeeds"
  check_contains "${CASE_HOME}/out.log" "Deleting stale Director binary:" "deletion is announced"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "pinned canonical avoids reinstall even when forced"
  check_not_contains "${STUB_LOG}" "sudo" "writable legacy directory needs no sudo"
  ls -A "${CASE_HOME}/legacy" > "${CASE_HOME}/legacy.list"
  check_empty "${CASE_HOME}/legacy.list" "legacy binary removed without a backup"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/again.log" 2>&1
  check_rc 0 "$?" "second setup is a no-op"
  check_not_contains "${CASE_HOME}/again.log" "Deleting" "second run does not repeat deletion"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "second run does not install"
  finish_case
}

case_director_legacy_permissions() {
  new_case
  if [ "$(id -u)" = "0" ]; then return 125; fi
  director_legacy_fixture
  chmod 555 "${CASE_HOME}/legacy"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  chmod 755 "${CASE_HOME}/legacy"
  check_rc 1 "${rc}" "sudo failure aborts cleanup"
  check_contains "${STUB_LOG}" "sudo rm -- ${STUB_DIRECTOR_LEGACY}" "sudo limited to authorized legacy path"
  check_contains "${CASE_HOME}/out.log" "sudo permission is required" "permission failure is actionable"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "failed cleanup preserves legacy"
  finish_case
}

case_director_legacy_sudo() {
  new_case
  if [ "$(id -u)" = "0" ]; then return 125; fi
  director_legacy_fixture
  cat > "${CASE_BIN}/sudo" <<'SUDO_EOF'
#!/bin/sh
echo "sudo $*" >> "$STUB_LOG"
[ "$*" = "rm -- ${STUB_DIRECTOR_LEGACY}" ] || exit 1
chmod 755 "$(dirname "${STUB_DIRECTOR_LEGACY}")" || exit 1
exec /bin/rm -- "${STUB_DIRECTOR_LEGACY}"
SUDO_EOF
  chmod 555 "${CASE_HOME}/legacy"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  chmod 755 "${CASE_HOME}/legacy"
  check_rc 0 "${rc}" "stubbed privilege escalation permits cleanup"
  check_contains "${STUB_LOG}" "sudo rm -- ${STUB_DIRECTOR_LEGACY}" "only legacy path passed to sudo"
  ls -A "${CASE_HOME}/legacy" > "${CASE_HOME}/legacy.list"
  check_empty "${CASE_HOME}/legacy.list" "sudo cleanup leaves no backup"
  finish_case
}

case_director_legacy_install_replacement() {
  new_case
  director_legacy_fixture
  mv "${HOME}/.local/bin/director" "${CASE_HOME}/original-director"
  PATH="${CASE_HOME}/legacy:${HOME}/.local/bin:${PATH}" \
    DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "missing canonical is installed before cleanup"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "replacement install uses pin"
  check_line_order "${CASE_HOME}/out.log" "Installing Director" "Deleting stale" "install precedes deletion"
  check_rc 0 "$([ -x "${HOME}/.local/bin/director" ]; printf '%s' "$?")" "canonical replacement remains"
  ls -A "${CASE_HOME}/legacy" > "${CASE_HOME}/legacy.list"
  check_empty "${CASE_HOME}/legacy.list" "legacy deleted only after replacement"
  finish_case
}

case_director_legacy_preserve() {
  new_case
  director_legacy_fixture
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo 'exit 0'
CURL_EOF
  local version
  for version in "director version ${DIRECTOR_PIN}" "director version v999.0.0" "unknown" "director version v1.14.0-dev" "v18446744073709551617.0.0"; do
    STUB_LEGACY_VERSION="${version}" DIRECTOR_CLEANUP_LEGACY=1 \
      bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
    check_rc_nonzero "$?" "unhealthy preserved duplicate still fails verification"
    check_not_contains "${CASE_HOME}/out.log" "Deleting stale" "equal/newer/unknown versions are never deleted"
    check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "unapproved version remains"
  done
  finish_case
}

case_director_legacy_bad_replacement() {
  new_case
  director_legacy_fixture
  export STUB_DIRECTOR_VERSION_OUTPUT="director version v1.0.0"
  cat > "${CASE_BIN}/curl" <<'CURL_EOF'
#!/bin/sh
echo 'exit 0'
CURL_EOF
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 1 "$?" "unpinned replacement blocks cleanup"
  check_contains "${CASE_HOME}/out.log" "refusing legacy cleanup" "explains replacement guard"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "legacy preserved without verified replacement"
  finish_case
}

case_director_shadowing() {
  new_case
  director_fixture
  stub_director
  mkdir -p "${CASE_HOME}/shadow"
  cp "${HOME}/.local/bin/director" "${CASE_HOME}/shadow/director"
  PATH="${CASE_HOME}/shadow:${PATH}" bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 1 "$?" "unrelated shadowing is not silently accepted"
  check_contains "${CASE_HOME}/out.log" "shadows ${HOME}/.local/bin/director" "diagnostic names canonical path"
  finish_case
}

case_director_legacy_same_file() {
  new_case
  director_fixture
  stub_director
  ln -s "${HOME}/.local/bin/director" "${CASE_HOME}/legacy/director"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "same-file alias remains safe"
  check_symlink_to "${CASE_HOME}/legacy/director" "${HOME}/.local/bin/director" "canonical alias is not deleted"
  finish_case
}

case_sync_director_legacy() {
  new_case
  director_legacy_fixture
  stub_opencode
  export SKIP_CANVAS=1 SKIP_WEB=1 SKIP_QUEUE=1 SKIP_IMAGES=1
  DIRECTOR_CLEANUP_LEGACY=1 bash "${CASE_HOME}/director-repo/sync.sh" --check > "${CASE_HOME}/check.log" 2>&1
  check_rc 1 "$?" "check-only reports failed health"
  check_contains "${CASE_HOME}/check.log" "incompatible legacy Director:" "doctor stderr survives sync"
  check_rc 0 "$([ -x "${STUB_DIRECTOR_LEGACY}" ]; printf '%s' "$?")" "check-only never deletes even with opt-in"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "check-only never installs"
  DIRECTOR_CLEANUP_LEGACY=1 bash "${CASE_HOME}/director-repo/sync.sh" > "${CASE_HOME}/out.log" 2>&1
  check_rc 0 "$?" "sync passes opt-in through setup"
  check_contains "${CASE_HOME}/out.log" "sync: all components at the pinned versions" "sync recheck succeeds"
  check_not_contains "${STUB_LOG}" "fake-director-installer" "sync avoids reinstalling pinned canonical"
  bash "${CASE_HOME}/director-repo/sync.sh" > "${CASE_HOME}/again.log" 2>&1
  check_rc 0 "$?" "second sync succeeds without opt-in"
  check_not_contains "${CASE_HOME}/again.log" "aligning" "second sync is a no-op"
  finish_case
}

case_director_skip_pinned() {
  new_case
  director_fixture
  stub_director
  bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "healthy pinned install exits 0"
  check_contains "${CASE_HOME}/out.log" "already installed and healthy" "healthy message"
  check_not_contains "${STUB_LOG}" "raw.githubusercontent.com" "no installer download when healthy"
  finish_case
}

case_director_drift() {
  new_case
  director_fixture
  stub_curl
  stub_director
  STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0" bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "drift path exits 0"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "drifted canonical binary is aligned"
  finish_case
}

case_director_force_reinstall() {
  new_case
  director_fixture
  stub_curl
  stub_director
  STUB_DIRECTOR_VERSION_OUTPUT="director version v1.20.0" FORCE_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "FORCE_DIRECTOR reinstall exits 0"
  check_contains "${CASE_HOME}/out.log" "FORCE_DIRECTOR=1" "force message"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_not_contains "${STUB_LOG}" "install --opencode" "no installer opencode wiring on reinstall"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup completes"
  finish_case
}

case_director_fresh() {
  new_case
  director_fixture
  PATH="$(path_without director)"
  export PATH
  stub_curl
  bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${STUB_LOG}" "fake-director-installer args: --version ${DIRECTOR_PIN}" "installer receives the pinned version"
  check_not_contains "${STUB_LOG}" "install --opencode" "leaves the opencode wiring to the repo"
  check_contains "${CASE_HOME}/out.log" "Director is set up" "setup message"
  finish_case
}

case_director_skip() {
  new_case
  director_fixture
  stub_director
  SKIP_DIRECTOR=1 bash "${DIRECTOR_SETUP_SCRIPT}" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "SKIP_DIRECTOR=1 exits 0"
  check_contains "${CASE_HOME}/out.log" "SKIP_DIRECTOR=1" "skip message"
  finish_case
}
