# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034
# shellcheck disable=SC1091
# Case 52 — opencode/bin/lint-secrets (issue #1166): the gitleaks wrapper
# resolves its scanner from GITLEAKS_BIN, a PATH gitleaks, or a
# sha256-verified pinned release download cached under
# ${GITLEAKS_CACHE_DIR}/factory/gitleaks, then folds gitleaks' own exit
# code into the lint contract: 0 clean, 1 findings, else hard error 2,
# with a failed download degrading to warn-and-skip exit 0 (issue #689).
# Every case drives the real script against a fake gitleaks/curl on the
# case PATH; no case needs a real gitleaks binary or network.

secrets_lint_fixture() {
  local root="$1" faults="$2"
  mkdir -p "${root}/scripts"
  printf '#!/usr/bin/env bash\necho hi\n' > "${root}/scripts/init.sh"
  printf '# plain config\nrate_limit=10\n' > "${root}/service.env"
  if [ "${faults}" -eq 1 ]; then
    printf 'api_key = "SECRET-FAULT-token"\n' > "${root}/service.env"
  fi
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

# fake_gitleaks_bin DIR — gitleaks stand-in on the case PATH: it parses the
# --source argument, one `path:1 SECRET-LEAK` finding per tracked file
# carrying the SECRET-FAULT marker, clean otherwise; findings exit 1, like
# the real binary. It also honours --redact the way the real binary does:
# with it, findings never carry the raw marker, so a lint-secrets regression
# dropping --redact fails the report assertion.
fake_gitleaks_bin() {
  local bin="$1"
  cat > "${bin}/gitleaks" <<'FAKE'
#!/usr/bin/env bash
src="."
redact=0
prev=""
for a in "$@"; do
  if [ "${prev}" = "--source" ]; then
    src="${a}"
  fi
  if [ "${a}" = "--redact" ]; then
    redact=1
  fi
  prev="${a}"
done
rc=0
while IFS= read -r f; do
  if [ "${redact}" -eq 1 ]; then
    printf '%s:1 SECRET-LEAK: fake finding\n' "${f}"
  else
    printf '%s:1: api_key = "SECRET-FAULT-token"\n' "${f}"
  fi
  rc=1
done < <(grep -rl --exclude-dir=.git 'SECRET-FAULT' "${src}" 2>/dev/null)
exit "${rc}"
FAKE
  chmod 0755 "${bin}/gitleaks"
}

# gitleaks_release_pin ASSET — the sha256 pin the live script embeds for
# the release asset, so the download cases stay robust to a pin bump.
gitleaks_release_pin() {
  local asset="$1"
  # shellcheck disable=SC2153
  grep -F "${asset}) echo" "${ROOT}/opencode/bin/lint-secrets" |
    sed 's/.*echo "\([0-9a-f]\{64\}\)".*/\1/'
}

case_secrets_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  secrets_lint_fixture "${root}" 0
  fake_gitleaks_bin "${CASE_BIN}"
  unset GITLEAKS_BIN GITLEAKS_VERSION XDG_CACHE_HOME
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean tree exits 0"
  check_empty "${CASE_HOME}/out.log" "clean tree prints no findings"
  check_empty "${CASE_HOME}/err.log" "clean tree prints no summary"
  finish_case
}

case_secrets_lint_findings() {
  new_case
  local root="${CASE_HOME}/repo"
  secrets_lint_fixture "${root}" 1
  fake_gitleaks_bin "${CASE_BIN}"
  unset GITLEAKS_BIN GITLEAKS_VERSION XDG_CACHE_HOME
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "findings fail the lint (exit 1)"
  check_contains "${CASE_HOME}/out.log" "SECRET-LEAK" \
    "the finding is reported verbatim"
  check_not_contains "${CASE_HOME}/out.log" "SECRET-FAULT" \
    "the raw secret marker is redacted out of the report"
  check_contains "${CASE_HOME}/err.log" "gitleaks reported secrets" \
    "the findings summary names the remediation doc"
  check_contains "${CASE_HOME}/err.log" "allowlist entry" \
    "the summary points at the allowlist escape hatch"
  finish_case
}

case_secrets_lint_bin_not_executable() {
  new_case
  local root="${CASE_HOME}/repo"
  secrets_lint_fixture "${root}" 0
  fake_gitleaks_bin "${CASE_BIN}"
  : > "${CASE_BIN}/not-executable"
  export GITLEAKS_BIN="${CASE_BIN}/not-executable"
  export GITLEAKS_CACHE_DIR="${CASE_HOME}/cache"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "non-executable GITLEAKS_BIN is a hard error"
  check_contains "${CASE_HOME}/err.log" "GITLEAKS_BIN is not executable" \
    "failure names the unusable GITLEAKS_BIN"
  check_empty "${CASE_HOME}/out.log" "hard error prints no findings"
  if [ -e "${CASE_HOME}/cache" ]; then
    echo "  FAIL: unusable GITLEAKS_BIN must not reach the download path" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_secrets_lint_gitleaks_error() {
  new_case
  local root="${CASE_HOME}/repo"
  secrets_lint_fixture "${root}" 0
  cat > "${CASE_BIN}/gitleaks-boom" <<'FAKE'
#!/usr/bin/env bash
echo "gitleaks: boom" >&2
exit 2
FAKE
  chmod 0755 "${CASE_BIN}/gitleaks-boom"
  export GITLEAKS_BIN="${CASE_BIN}/gitleaks-boom"
  export GITLEAKS_CACHE_DIR="${CASE_HOME}/cache"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "gitleaks exiting 2 aborts the lint"
  check_contains "${CASE_HOME}/err.log" "gitleaks: boom" \
    "gitleaks' own failure output is relayed"
  check_contains "${CASE_HOME}/err.log" "scan failed (exit 2)" \
    "the failure is not folded into findings"
  check_empty "${CASE_HOME}/out.log" "scan errors stay off stdout"
  finish_case
}

case_secrets_lint_download_cache() {
  new_case
  local root="${CASE_HOME}/repo"
  secrets_lint_fixture "${root}" 1
  local os arch asset pin cache_file
  export GITLEAKS_CACHE_DIR="${CASE_HOME}/cache"
  unset GITLEAKS_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  case "$(uname -s)" in
    Darwin) os=darwin ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x64 ;;
    *) arch=arm64 ;;
  esac
  asset="gitleaks_${GITLEAKS_VERSION}_${os}_${arch}.tar.gz"
  pin="$(gitleaks_release_pin "${asset}")"
  if [ -z "${pin}" ]; then
    echo "  FAIL: no embedded sha256 pin found for ${asset}" >&2
    CASE_FAILED=1
    finish_case
  fi
  # The fake download payload IS a gitleaks stand-in tarball: run 1
  # verifies the checksum, caches the tarball, unpacks and execs the
  # binary (which reports the planted finding); run 2 must reuse the
  # cached tarball without curling again.
  mkdir -p "${CASE_HOME}/staging"
  fake_gitleaks_bin "${CASE_HOME}/staging"
  sed -i 's/SECRET-LEAK/SECRET-DOWNLOAD-LEAK/' "${CASE_HOME}/staging/gitleaks"
  tar -czf "${CASE_HOME}/gitleaks.payload" -C "${CASE_HOME}/staging" gitleaks
  chmod 0644 "${CASE_HOME}/gitleaks.payload"
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
cat "${CASE_HOME}/gitleaks.payload"
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
echo "${pin}"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  # The script scopes the cache under factory/gitleaks inside the cache
  # dir; the tarball and its unpacked bin dir carry the version.
  cache_file="${GITLEAKS_CACHE_DIR}/factory/gitleaks/${GITLEAKS_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out1.log" 2> "${CASE_HOME}/err1.log"
  local rc1=$?
  check_rc 1 "${rc1}" "downloaded gitleaks runs and reports findings"
  check_contains "${CASE_HOME}/out1.log" "SECRET-DOWNLOAD-LEAK" \
    "downloaded stand-in ran the scan"
  check_contains "${CASE_HOME}/curl.log" \
    "releases/download/v${GITLEAKS_VERSION}/${asset}" \
    "curl fetched the pinned release asset"
  [ -f "${cache_file}" ] || {
    echo "  FAIL: verified tarball not cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  check_mode 755 \
    "${GITLEAKS_CACHE_DIR}/factory/gitleaks/${GITLEAKS_VERSION}-${asset}/gitleaks" \
    "unpacked gitleaks binary is executable"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  local rc2=$?
  check_rc 1 "${rc2}" "second run reuses the cache"
  check_contains "${CASE_HOME}/out2.log" "SECRET-DOWNLOAD-LEAK" \
    "cache-hit run still scans"
  if [ "$(wc -l < "${CASE_HOME}/curl.log")" -eq 1 ]; then
    :;
  else
    echo "  FAIL: second run must hit the cache, not re-download" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_secrets_lint_checksum_mismatch() {
  new_case
  local root="${CASE_HOME}/repo"
  secrets_lint_fixture "${root}" 0
  export GITLEAKS_CACHE_DIR="${CASE_HOME}/cache"
  unset GITLEAKS_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  local os arch asset cache_file
  case "$(uname -s)" in
    Darwin) os=darwin ;;
    *) os=linux ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x64 ;;
    *) arch=arm64 ;;
  esac
  asset="gitleaks_${GITLEAKS_VERSION}_${os}_${arch}.tar.gz"
  cat > "${CASE_BIN}/curl" <<'FAKE'
#!/usr/bin/env bash
printf 'downloaded-bytes\n'
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<'FAKE'
#!/usr/bin/env bash
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  cache_file="${GITLEAKS_CACHE_DIR}/factory/gitleaks/${GITLEAKS_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "checksum mismatch is a hard error"
  check_contains "${CASE_HOME}/err.log" "checksum mismatch for ${asset}" \
    "the failure names the asset and the expected pin"
  check_empty "${CASE_HOME}/out.log" "hard error prints no findings"
  [ ! -e "${cache_file}" ] || {
    echo "  FAIL: tampered bytes must not be cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_secrets_lint_download_unavailable() {
  new_case
  local root="${CASE_HOME}/repo"
  secrets_lint_fixture "${root}" 0
  cat > "${CASE_BIN}/curl" <<'FAKE'
#!/usr/bin/env bash
echo "curl: (56) CONNECT tunnel failed, response 403" >&2
exit 56
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/sha.log"
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export GITLEAKS_CACHE_DIR="${CASE_HOME}/cache"
  unset GITLEAKS_BIN XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  ( cd "${root}" && "${ROOT}/opencode/bin/lint-secrets" . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "failed download degrades to a skip with exit 0"
  check_contains "${CASE_HOME}/err.log" "download failed:" \
    "the failure names the release URL"
  check_contains "${CASE_HOME}/err.log" "releases/download" \
    "the warning carries the pinned URL"
  check_contains "${CASE_HOME}/err.log" "skipping the secrets lint" \
    "the skip warning names CI's gate"
  check_empty "${CASE_HOME}/out.log" "no findings output on the skip path"
  if [ -e "${CASE_HOME}/sha.log" ]; then
    echo "  FAIL: checksum verification must not run on a failed fetch" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "secrets-lint-clean" case_secrets_lint_clean
run_case "secrets-lint-findings" case_secrets_lint_findings
run_case "secrets-lint-bin-not-executable" \
  case_secrets_lint_bin_not_executable
run_case "secrets-lint-gitleaks-error" case_secrets_lint_gitleaks_error
run_case "secrets-lint-download-cache" case_secrets_lint_download_cache
run_case "secrets-lint-checksum-mismatch" case_secrets_lint_checksum_mismatch
run_case "secrets-lint-download-unavailable" \
  case_secrets_lint_download_unavailable
