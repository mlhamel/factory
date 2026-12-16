# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- go/install.sh + setup.sh go step ---------------------------------------

# Fixture for the go.dev downloads: a fake Go distribution (VERSION file +
# stub tools) and the release-manifest slice pinning its sha256. The digest
# is computed from the real tarball bytes, so go/install.sh's checksum step
# sees a genuine match — and a genuine mismatch when a case doctors the
# JSON. STUB_GO_PLATFORM (default linux-amd64) retargets the filename for
# the Darwin simulation.
go_fixture() {
  STUB_GO_PLATFORM="${STUB_GO_PLATFORM:-linux-amd64}"
  local root="${CASE_HOME}/go-fixture" sha
  mkdir -p "${root}/go/bin"
  printf 'go%s\n' "${GO_PIN}" > "${root}/go/VERSION"
  for tool in go gofmt; do
    printf '#!/bin/sh\necho "fixture-%s $*"\n' "${tool}" > "${root}/go/bin/${tool}"
    chmod +x "${root}/go/bin/${tool}"
  done
  STUB_GO_TARBALL="${CASE_HOME}/go${GO_PIN}.tar.gz"
  tar -C "${root}" -czf "${STUB_GO_TARBALL}" go
  sha="$(sha256sum "${STUB_GO_TARBALL}" | awk '{print $1}')"
  STUB_GO_JSON="${CASE_HOME}/dl.json"
  printf '[{"files":[{"filename":"go%s.%s.tar.gz","sha256":"%s"}]}]\n' \
    "${GO_PIN}" "${STUB_GO_PLATFORM}" "${sha}" > "${STUB_GO_JSON}"
  export STUB_GO_TARBALL STUB_GO_JSON
}

case_go_install_happy() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  # shellcheck disable=SC2153
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "fresh install exits 0"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at ${CASE_HOME}/go" "install reports the prefix"
  check_contains "${CASE_HOME}/out.log" "done: go${GO_PIN} at ${CASE_HOME}/go" "post-install version reads the new tree"
  check_contains "${STUB_LOG}" "go.dev/dl/?mode=json" "release manifest fetched"
  check_contains "${STUB_LOG}" "dl/go${GO_PIN}.linux-amd64.tar.gz" "pinned tarball downloaded"
  check_contains "${CASE_HOME}/go/VERSION" "go${GO_PIN}" "VERSION file carries the pin"
  if [ ! -L "${CASE_HOME}/bin/go" ] || [ ! -L "${CASE_HOME}/bin/gofmt" ]; then
    echo "  FAIL: PATH symlinks created" >&2
    CASE_FAILED=1
  fi
  "${CASE_HOME}/bin/go" version > "${CASE_HOME}/go-version.txt" 2>&1
  check_contains "${CASE_HOME}/go-version.txt" "fixture-go version" "symlink runs the installed go"
  finish_case
}

case_go_install_idempotent_force() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out1.log" 2>&1
  check_rc 0 "$?" "first install exits 0"
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out2.log" 2>&1
  check_rc 0 "$?" "reinstall at the pin exits 0"
  check_contains "${CASE_HOME}/out2.log" "already at go${GO_PIN} — skipping install" "pin version short-circuits"
  check_not_contains "${CASE_HOME}/out2.log" "installed ${GO_PIN} at" "no reinstall at the pin"
  GO_VERSION="${GO_PIN}" FORCE_GO=1 GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out3.log" 2>&1
  check_rc 0 "$?" "FORCE_GO reinstall exits 0"
  check_contains "${CASE_HOME}/out3.log" "replacing go${GO_PIN} with go${GO_PIN}" "FORCE_GO notes the replacement"
  check_contains "${CASE_HOME}/out3.log" "installed ${GO_PIN} at" "FORCE_GO installs again"
  finish_case
}

case_go_install_sha_mismatch() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  printf '[{"files":[{"filename":"go%s.linux-amd64.tar.gz","sha256":"%064d"}]}]\n' "${GO_PIN}" 0 \
    > "${STUB_GO_JSON}"
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "checksum mismatch aborts"
  check_contains "${CASE_HOME}/out.log" "checksum mismatch" "mismatch is reported"
  check_not_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at" "nothing installed"
  if [ -e "${CASE_HOME}/go" ]; then
    echo "  FAIL: no go prefix directory after a failed checksum" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_go_install_dry_run() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" --dry-run > "${CASE_HOME}/out1.log" 2>&1
  check_rc 0 "$?" "dry-run exits 0"
  check_contains "${CASE_HOME}/out1.log" "curl -fsSL --retry 3 -o <tmp>/go${GO_PIN}.linux-amd64.tar.gz" "plan shows the tarball URL"
  check_contains "${CASE_HOME}/out1.log" "sha256 check of <tmp>/go${GO_PIN}.linux-amd64.tar.gz" "plan shows the checksum step"
  check_contains "${CASE_HOME}/out1.log" "ln -sfn ${CASE_HOME}/go/bin/go ${CASE_HOME}/bin/go" "plan shows the PATH symlink"
  check_not_contains "${STUB_LOG}" "go.dev" "dry-run fetches nothing"
  if [ -e "${CASE_HOME}/go" ]; then
    echo "  FAIL: dry-run installed nothing" >&2
    CASE_FAILED=1
  fi
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out2.log" 2>&1
  check_rc 0 "$?" "real install after the dry run exits 0"
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" --dry-run > "${CASE_HOME}/out3.log" 2>&1
  check_rc 0 "$?" "dry-run at the pin exits 0"
  check_contains "${CASE_HOME}/out3.log" "# ${CASE_HOME}/go is go${GO_PIN} — download/install would be skipped" "dry-run reports the skip"
  finish_case
}

case_go_install_darwin() {
  new_case
  stub_curl
  stub_sudo
  stub_uname
  STUB_GO_PLATFORM=darwin-arm64 go_fixture
  GO_VERSION="${GO_PIN}" STUB_UNAME_S=Darwin STUB_UNAME_M=arm64 \
    GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "darwin install exits 0"
  check_contains "${STUB_LOG}" "dl/go${GO_PIN}.darwin-arm64.tar.gz" "darwin tarball name from uname"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at ${CASE_HOME}/go" "darwin install lands the toolchain"
  finish_case
}

case_go_skip_install_symlinks() {
  new_case
  stub_curl
  stub_sudo
  GO_VERSION="${GO_PIN}" GO_SKIP_INSTALL=1 GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out1.log" 2>&1
  check_rc 0 "$?" "GO_SKIP_INSTALL with nothing installed exits 0"
  check_contains "${CASE_HOME}/out1.log" "symlinks only" "missing prefix warns about symlinks only"
  check_not_contains "${STUB_LOG}" "go.dev" "GO_SKIP_INSTALL downloads nothing"
  if [ ! -L "${CASE_HOME}/bin/go" ]; then
    echo "  FAIL: PATH symlink still written with GO_SKIP_INSTALL" >&2
    CASE_FAILED=1
  fi
  mkdir -p "${CASE_HOME}/go"
  printf 'go%s\n' "${GO_PIN}" > "${CASE_HOME}/go/VERSION"
  GO_VERSION="${GO_PIN}" GO_SKIP_INSTALL=1 GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out2.log" 2>&1
  check_rc 0 "$?" "GO_SKIP_INSTALL at the pin exits 0"
  check_not_contains "${CASE_HOME}/out2.log" "WARN" "no warning when the prefix already matches"
  finish_case
}

case_go_bin_dir_none() {
  new_case
  stub_curl
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_BIN_DIR=none GO_PREFIX="${CASE_HOME}/go" \
    bash "${ROOT}/go/install.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "GO_BIN_DIR=none install exits 0"
  check_contains "${CASE_HOME}/out.log" "GO_BIN_DIR=none — skipping PATH symlinks" "none reports the skip"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at" "toolchain still installs"
  if [ -e "${CASE_HOME}/bin" ]; then
    echo "  FAIL: no bin directory with GO_BIN_DIR=none" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_setup_go_toolchain() {
  new_case
  PATH="$(path_without opencode)"
  export PATH
  stub_curl
  stub_dpkg
  stub_sudo
  go_fixture
  GO_VERSION="${GO_PIN}" GO_PREFIX="${CASE_HOME}/go" GO_BIN_DIR="${CASE_HOME}/bin" \
    SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 \
    bash "${ROOT}/setup.sh" > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "bootstrap with the go step exits 0"
  check_contains "${CASE_HOME}/out.log" "installing pinned toolchain go${GO_PIN}" "setup runs the go step"
  check_contains "${CASE_HOME}/out.log" "installed ${GO_PIN} at ${CASE_HOME}/go" "toolchain lands under GO_PREFIX"
  check_contains "${CASE_HOME}/go/VERSION" "go${GO_PIN}" "pinned VERSION installed"
  check_contains "${CASE_HOME}/out.log" "bootstrap complete" "bootstrap completes"
  finish_case
}
