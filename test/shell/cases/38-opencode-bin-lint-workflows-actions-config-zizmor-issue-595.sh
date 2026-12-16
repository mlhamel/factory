# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- opencode/bin/lint-workflows: Actions-config zizmor (issue #595) ---------

# Scratch-repo recipe for the lint-workflows cases: the script copied beside
# a minimal tracked tree of Actions configs so a case can never touch the
# live tree. fault=1 plants a WF-FAULT marker comment the fake zizmor
# reports as a finding (the real zizmor is never needed here); a clean
# workflow (main.yml) sits in every tree too.
workflows_lint_fixture() {
  local root="$1" fault="$2"
  mkdir -p "${root}/.github/workflows"
  # shellcheck disable=SC2153
  cp "${ROOT}/opencode/bin/lint-workflows" "${root}/"
  if [ "${fault}" -eq 1 ]; then
    printf 'name: ci\non: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo "WF-FAULT"\n' \
      > "${root}/.github/workflows/ci.yml"
  else
    printf 'name: ci\non: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo hi\n' \
      > "${root}/.github/workflows/ci.yml"
  fi
  printf 'name: main\non: pull_request\njobs:\n  b:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo ok\n' \
    > "${root}/.github/workflows/main.yml"
  git -C "${root}" init -q -b main
  git -C "${root}" add -A
}

# make_fake_zizmor DEST — a zizmor stand-in whose behavior the cases steer
# through two knobs: FAKE_ZIZMOR_LOG collects the argv (one `$*` line per
# run) so the --config auto-pass can be asserted, and FAKE_ZIZMOR_RC forces
# an exit code with a printed diagnostic. Left unset, it scans
# .github/workflows/ci.yml relative to the cwd (the wrapper never cd's, so
# the cwd is the scanned dir): a WF-FAULT hit prints an error finding and
# exits 14, the highest-severity zizmor code.
make_fake_zizmor() {
  mkdir -p -- "$(dirname -- "$1")"
  cat > "$1" <<'FAKE'
#!/usr/bin/env bash
if [ -n "${FAKE_ZIZMOR_LOG:-}" ]; then
  printf '%s\n' "$*" >> "${FAKE_ZIZMOR_LOG}"
fi
rc="${FAKE_ZIZMOR_RC:-}"
if [ -n "${rc}" ]; then
  printf 'fake zizmor diagnostic (rc=%s)\n' "${rc}"
else
  rc=0
  if grep -q 'WF-FAULT' .github/workflows/ci.yml 2>/dev/null; then
    printf '%s\n' \
      '.github/workflows/ci.yml:7:25 error[template-injection]: fake workflow finding (WF-FAULT)'
    rc=14
  fi
fi
exit "${rc}"
FAKE
  chmod 0755 "$1"
}

fake_zizmor_bin() {
  make_fake_zizmor "${1}/zizmor"
}

# zizmor_release_pin ASSET — the embedded sha256 pin for a release asset,
# extracted from the live script the way hadolint_release_pin does.
zizmor_release_pin() {
  local asset="$1"
  grep -F "${asset}) echo" "${ROOT}/opencode/bin/lint-workflows" |
    sed 's/.*echo "\([0-9a-f]\{64\}\)".*/\1/'
}

case_workflows_lint_clean() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "clean Actions tree exits 0"
  check_empty "${CASE_HOME}/out.log" "clean tree prints no findings"
  check_empty "${CASE_HOME}/err.log" "clean tree prints no summary"
  finish_case
}

case_workflows_lint_findings() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 1
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "findings fail the lint (exit 1)"
  check_contains "${CASE_HOME}/out.log" \
    "ci.yml:7:25 error[template-injection]: fake workflow finding" \
    "finding relayed to stdout as zizmor prints it"
  check_not_contains "${CASE_HOME}/out.log" "main.yml" \
    "clean workflow is not reported"
  check_contains "${CASE_HOME}/err.log" \
    "zizmor reported findings under ." \
    "summary names the scanned dir"
  check_contains "${CASE_HOME}/err.log" "zizmor.yml" \
    "summary points at the scoped-suppression config"
  finish_case
}

case_workflows_lint_vacuous() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN
  ( cd "${root}" && FAKE_ZIZMOR_RC=3 ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "zizmor exit 3 (no inputs) passes vacuously"
  check_empty "${CASE_HOME}/out.log" "vacuous pass prints nothing"
  check_empty "${CASE_HOME}/err.log" "vacuous pass prints nothing"
  finish_case
}

case_workflows_lint_zizmor_error() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN
  ( cd "${root}" && FAKE_ZIZMOR_RC=1 ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "unmapped zizmor exit code is a hard error"
  check_contains "${CASE_HOME}/err.log" "fake zizmor diagnostic (rc=1)" \
    "zizmor output relayed to stderr"
  check_contains "${CASE_HOME}/err.log" "zizmor error under ." \
    "summary names the scanned dir"
  check_empty "${CASE_HOME}/out.log" "hard error prints nothing on stdout"
  finish_case
}

case_workflows_lint_bin_not_executable() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  chmod 0644 "${CASE_BIN}/zizmor"
  export ZIZMOR_BIN="${CASE_BIN}/zizmor"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "non-executable ZIZMOR_BIN is a hard error"
  check_contains "${CASE_HOME}/err.log" "ZIZMOR_BIN is not executable" \
    "error names the override bin"
  check_empty "${CASE_HOME}/out.log" "no findings before the binary runs"
  finish_case
}

case_workflows_lint_usage_and_flag() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  ( cd "${root}" && ./lint-workflows -h ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "-h prints usage and exits 0"
  check_contains "${CASE_HOME}/err.log" "usage: lint-workflows [dir]" \
    "usage text on stderr"
  ( cd "${root}" && ./lint-workflows --bogus ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  check_rc 2 "$?" "unknown flag exits 2"
  ( cd "${root}" && ./lint-workflows "${root}/does-not-exist" ) \
    > "${CASE_HOME}/out3.log" 2> "${CASE_HOME}/err3.log"
  check_rc 2 "$?" "missing directory exits 2"
  check_contains "${CASE_HOME}/err3.log" "not a directory" \
    "missing directory is named"
  finish_case
}

case_workflows_lint_auto_config() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  fake_zizmor_bin "${CASE_BIN}"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME
  printf '# fixture config\nrules:\n  artipacked:\n    ignore:\n      - ci.yml:7\n' \
    > "${root}/zizmor.yml"
  export FAKE_ZIZMOR_LOG="${CASE_HOME}/argv.log"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  check_rc 0 "$?" "fixture config keeps the scan clean"
  check_contains "${CASE_HOME}/argv.log" \
    "--config ./zizmor.yml ." \
    "--config auto-passed with the scanned dir last"
  mv "${root}/zizmor.yml" "${CASE_HOME}/zizmor.yml.bak"
  : > "${CASE_HOME}/argv.log"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  check_rc 0 "$?" "run without the config file keeps passing"
  check_not_contains "${CASE_HOME}/argv.log" "--config" \
    "no --config when zizmor.yml is absent"
  finish_case
}

case_workflows_lint_download_cache() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 1
  local os arch asset pin cache_file
  case "$(uname -s)" in
    Darwin) os=apple-darwin ;;
    *) os=unknown-linux-gnu ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=aarch64 ;;
  esac
  asset="zizmor-${arch}-${os}"
  pin="$(zizmor_release_pin "${asset}")"
  if [ -z "${pin}" ]; then
    echo "  FAIL: no embedded sha256 pin found for ${asset}" >&2
    CASE_FAILED=1
    finish_case
  fi
  # The fake download payload IS a zizmor stand-in: run 1 verifies the
  # checksum, caches the tarball and execs the unpacked binary (which
  # reports the planted finding); run 2 must reuse the cached tarball
  # without curling again.
  make_fake_zizmor "${CASE_HOME}/staging/zizmor"
  tar -czf "${CASE_HOME}/zizmor.payload" -C "${CASE_HOME}/staging" zizmor
  chmod 0644 "${CASE_HOME}/zizmor.payload"
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
cat "${CASE_HOME}/zizmor.payload"
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<FAKE
#!/usr/bin/env bash
echo "${pin}"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export ZIZMOR_CACHE_DIR="${CASE_HOME}/cache"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  . "${ROOT}/versions.env"
  cache_file="${ZIZMOR_CACHE_DIR}/factory/zizmor/${ZIZMOR_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 1 "${rc}" "downloaded binary reports the planted finding"
  check_contains "${CASE_HOME}/out.log" \
    "ci.yml:7:25 error[template-injection]: fake workflow finding" \
    "downloaded zizmor stand-in relays the finding"
  check_contains "${CASE_HOME}/curl.log" "${asset}.tar.gz" \
    "curl fetched the pinned release asset"
  [ -f "${cache_file}" ] || {
    echo "  FAIL: verified tarball not cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out2.log" 2> "${CASE_HOME}/err2.log"
  check_rc 1 "$?" "run 2 reuses the cache and still reports findings"
  [ "$(wc -l < "${CASE_HOME}/curl.log")" -eq 1 ] || {
    echo "  FAIL: run 2 downloaded again: $(wc -l < "${CASE_HOME}/curl.log") curl lines" >&2
    CASE_FAILED=1
  }
  finish_case
}

case_workflows_lint_checksum_mismatch() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 1
  local os arch asset cache_file
  case "$(uname -s)" in
    Darwin) os=apple-darwin ;;
    *) os=unknown-linux-gnu ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=aarch64 ;;
  esac
  asset="zizmor-${arch}-${os}"
  cat > "${CASE_BIN}/curl" <<FAKE
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${CASE_HOME}/curl.log"
printf 'downloaded-bytes\n'
FAKE
  chmod 0755 "${CASE_BIN}/curl"
  cat > "${CASE_BIN}/sha256sum" <<'FAKE'
#!/usr/bin/env bash
echo "0000000000000000000000000000000000000000000000000000000000000000"
FAKE
  chmod 0755 "${CASE_BIN}/sha256sum"
  export ZIZMOR_CACHE_DIR="${CASE_HOME}/cache"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME
  . "${ROOT}/versions.env"
  cache_file="${ZIZMOR_CACHE_DIR}/factory/zizmor/${ZIZMOR_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 2 "${rc}" "checksum mismatch is a hard error"
  check_contains "${CASE_HOME}/err.log" "checksum mismatch for ${asset}" \
    "mismatch names the asset"
  check_empty "${CASE_HOME}/out.log" "no findings before the binary is trusted"
  [ ! -e "${cache_file}" ] || {
    echo "  FAIL: unverified download must not be cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  finish_case
}

# The download leg's egress failure (issue #689): the pinned release fetch
# fails, so the stage warns on stderr and exits 0 — no scan ran, so this is
# a skip, not a pass; CI's workflows job gates the lint. Also pins that
# no verified tarball ever reaches the cache and sha256sum is never reached.
case_workflows_lint_download_unavailable() {
  new_case
  local root="${CASE_HOME}/repo"
  workflows_lint_fixture "${root}" 0
  local os arch asset
  case "$(uname -s)" in
    Darwin) os=apple-darwin ;;
    *) os=unknown-linux-gnu ;;
  esac
  case "$(uname -m)" in
    x86_64) arch=x86_64 ;;
    *) arch=aarch64 ;;
  esac
  asset="zizmor-${arch}-${os}"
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
  export ZIZMOR_CACHE_DIR="${CASE_HOME}/cache"
  unset ZIZMOR_BIN ZIZMOR_VERSION XDG_CACHE_HOME FAKE_ZIZMOR_RC FAKE_ZIZMOR_LOG
  . "${ROOT}/versions.env"
  local cache_file="${ZIZMOR_CACHE_DIR}/factory/zizmor/${ZIZMOR_VERSION}-${asset}.tar.gz"
  ( cd "${root}" && ./lint-workflows . ) \
    > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"
  local rc=$?
  check_rc 0 "${rc}" "failed download degrades to a skip with exit 0"
  check_contains "${CASE_HOME}/err.log" "download failed:" \
    "the failure names the release URL"
  check_contains "${CASE_HOME}/err.log" "releases/download" \
    "the warning carries the pinned URL"
  check_contains "${CASE_HOME}/err.log" "skipping the workflows lint" \
    "the skip warning names CI's gate"
  check_empty "${CASE_HOME}/out.log" "no findings output on the skip path"
  [ ! -e "${cache_file}" ] || {
    echo "  FAIL: failed download must not be cached: ${cache_file}" >&2
    CASE_FAILED=1
  }
  if [ -e "${CASE_HOME}/sha.log" ]; then
    echo "  FAIL: checksum verification must not run on a failed fetch" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_workflows_lint_versions_env() {
  new_case
  unset ZIZMOR_VERSION
  export ZIZMOR_VERSION=9.9.9
  ( . "${ROOT}/versions.env" && printf '%s\n' "${ZIZMOR_VERSION}" ) \
    > "${CASE_HOME}/out.log"
  check_contains "${CASE_HOME}/out.log" "9.9.9" \
    "environment override wins over the file"
  unset ZIZMOR_VERSION
  ( . "${ROOT}/versions.env" && printf '%s\n' "${ZIZMOR_VERSION}" ) \
    > "${CASE_HOME}/out2.log"
  check_contains "${CASE_HOME}/out2.log" "1.33.1" \
    "versions.env carries the zizmor pin"
  finish_case
}
