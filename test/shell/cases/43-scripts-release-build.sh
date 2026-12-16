# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- scripts/release-build.sh -------------------------------------------------
#
# The release pipeline's six-pair matrix (issue #842): every GOOS/GOARCH
# build runs CGO_ENABLED=0 with -trimpath and stamps the tag through the
# #841 ldflags variable (-X main.version=<tag>), then packages the pinned
# factory-<version>-<os>-<arch>.tar.gz assets — binary at the archive root
# as `factory`, windows as `factory.exe` — and emits one SHA256SUMS in the
# fixed pair order. The stub `go` records every invocation and writes the
# -o payload, so the CI `test` job — no Go toolchain — still asserts the
# exact matrix; tar + sha256sum stay real because packaging is the
# under-test logic. The release-built binary's own --version stamp is
# asserted out-of-band on a Go host.

release_stub_go() {
  # stub go — log argv plus the cross-compile env release-build.sh sets,
  # and write a per-pair marker to the -o destination so every archive's
  # binary is verifiable after extraction.
  cat > "${CASE_BIN}/go" <<'EOF'
#!/bin/bash
printf 'go CGO_ENABLED=%s GOOS=%s GOARCH=%s\n' \
  "${CGO_ENABLED:-unset}" "${GOOS:-unset}" "${GOARCH:-unset}" >> "$STUB_LOG"
printf 'go %s\n' "$*" >> "$STUB_LOG"
prev=""
for arg in "$@"; do
  if [ "${prev}" = "-o" ]; then
    printf 'stub-go %s-%s\n' "${GOOS:-unset}" "${GOARCH:-unset}" > "${arg}"
    chmod 755 "${arg}"
  fi
  prev="${arg}"
done
EOF
  chmod +x "${CASE_BIN}/go"
}

case_release_build_six_pairs() {
  new_case
  release_stub_go
  bash "${ROOT}/scripts/release-build.sh" v0.1.2 "${CASE_HOME}/dist" \
    > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc 0 "${rc}" "six-pair build exits 0"

  # The stub log records the cross-compile env of every invocation; the
  # fixed pair order means the six lines appear in the contract's order.
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=linux GOARCH=amd64" "linux/amd64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=linux GOARCH=arm64" "linux/arm64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=darwin GOARCH=amd64" "darwin/amd64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=darwin GOARCH=arm64" "darwin/arm64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=windows GOARCH=amd64" "windows/amd64 cross-compiled"
  check_contains "${STUB_LOG}" \
    "CGO_ENABLED=0 GOOS=windows GOARCH=arm64" "windows/arm64 cross-compiled"
  check_not_contains "${STUB_LOG}" "CGO_ENABLED=1" "no pair builds with cgo"

  local builds
  builds="$(grep -c '^go build -trimpath' "${STUB_LOG}" || true)"
  if [ "${builds}" != "6" ]; then
    echo "  FAIL: exactly six go builds (got ${builds})" >&2
    CASE_FAILED=1
  fi
  check_contains "${STUB_LOG}" "go build -trimpath -ldflags -X main.version=v0.1.2" \
    "the build stamps the tag per the #841 mechanism"
  local cmd_targets
  cmd_targets="$(grep -cF ' ./cmd/factory' "${STUB_LOG}" || true)"
  if [ "${cmd_targets}" != "6" ]; then
    echo "  FAIL: six builds target ./cmd/factory (got ${cmd_targets})" >&2
    CASE_FAILED=1
  fi

  # The pinned assets: six archives + one checksum file, nothing else.
  local dist="${CASE_HOME}/dist"
  local entries
  entries="$(ls -A "${dist}" 2>/dev/null || true)"
  if [ "$(printf '%s\n' "${entries}" | wc -l | tr -d ' ')" != "7" ]; then
    echo "  FAIL: dist holds seven files, got ${entries}" >&2
    CASE_FAILED=1
  fi

  # Per-pair archive: exact name, exactly one entry (the binary at the
  # archive root), and that entry carries the stub marker for its pair —
  # proving the -o payload landed inside the archive.
  local spec os arch exe want tar_list extract content
  for spec in "linux:amd64:factory" "linux:arm64:factory" \
    "darwin:amd64:factory" "darwin:arm64:factory" \
    "windows:amd64:factory.exe" "windows:arm64:factory.exe"; do
    IFS=: read -r os arch exe <<< "${spec}"
    want="factory-v0.1.2-${os}-${arch}.tar.gz"
    if [ ! -f "${dist}/${want}" ]; then
      echo "  FAIL: expected asset missing: ${want}" >&2
      CASE_FAILED=1
      continue
    fi
    tar_list="$(tar tzf "${dist}/${want}")"
    if [ "${tar_list}" != "${exe}" ]; then
      echo "  FAIL: ${want} entry (want '${exe}', got '${tar_list}')" >&2
      CASE_FAILED=1
    fi
    extract="${CASE_HOME}/extract-${os}-${arch}"
    mkdir -p "${extract}"
    tar xzf "${dist}/${want}" -C "${extract}"
    if [ ! -f "${extract}/${exe}" ]; then
      echo "  FAIL: ${want} carries no ${exe}" >&2
      CASE_FAILED=1
      continue
    fi
    check_mode 755 "${extract}/${exe}" "${want}: binary executable"
    content="$(cat "${extract}/${exe}")"
    if [ "${content}" != "stub-go ${os}-${arch}" ]; then
      echo "  FAIL: ${want} binary payload (want 'stub-go ${os}-${arch}', got '${content}')" >&2
      CASE_FAILED=1
    fi
  done

  # One SHA256SUMS, sha256sum line format, six lines, fixed pair order,
  # and self-verifying in the dist dir.
  local sums="${dist}/SHA256SUMS"
  local hex_lines
  hex_lines="$(grep -cE '^[0-9a-f]{64}  [^ ]+$' "${sums}" || true)"
  if [ "${hex_lines}" != "6" ]; then
    echo "  FAIL: SHA256SUMS holds six sha256sum lines (got ${hex_lines})" >&2
    CASE_FAILED=1
  fi
  local names
  names="$(awk '{print $2}' "${sums}")"
  if [ "${names}" != "$(printf '%s\n' \
    "factory-v0.1.2-linux-amd64.tar.gz" \
    "factory-v0.1.2-linux-arm64.tar.gz" \
    "factory-v0.1.2-darwin-amd64.tar.gz" \
    "factory-v0.1.2-darwin-arm64.tar.gz" \
    "factory-v0.1.2-windows-amd64.tar.gz" \
    "factory-v0.1.2-windows-arm64.tar.gz" \
  )" ]; then
    echo "  FAIL: SHA256SUMS names/order outside the pinned contract" >&2
    CASE_FAILED=1
  fi
  (cd "${dist}" && sha256sum -c SHA256SUMS) \
    > "${CASE_HOME}/sums-check.log" 2>&1
  rc=$?
  check_rc 0 "${rc}" "SHA256SUMS -c verifies all six archives"
  local oks
  oks="$(grep -c ': OK$' "${CASE_HOME}/sums-check.log" || true)"
  if [ "${oks}" != "6" ]; then
    echo "  FAIL: six OK checksums expected (got ${oks})" >&2
    CASE_FAILED=1
  fi
  finish_case
}

case_release_build_guards() {
  new_case
  release_stub_go

  # A non-semver tag is refused before anything is built or written.
  bash "${ROOT}/scripts/release-build.sh" v1.2 "${CASE_HOME}/dist" \
    > "${CASE_HOME}/out.log" 2>&1
  local rc=$?
  check_rc_nonzero "${rc}" "a non-semver tag fails"
  check_contains "${CASE_HOME}/out.log" "not a semver tag: 'v1.2'" \
    "the error names the rejected tag"
  check_not_contains "${STUB_LOG}" "go build" "no build for a rejected tag"
  if [ -e "${CASE_HOME}/dist" ]; then
    echo "  FAIL: no dist created for a rejected tag" >&2
    CASE_FAILED=1
  fi

  # A missing go toolchain — genuinely off PATH, not just shadowed — is
  # refused before any work, pointing at the pinned install.
  local bash_bin
  bash_bin="$(command -v bash)"
  PATH="$(path_without go)" "${bash_bin}" "${ROOT}/scripts/release-build.sh" \
    v0.1.2 "${CASE_HOME}/dist2" > "${CASE_HOME}/out2.log" 2>&1
  local rc2=$?
  check_rc_nonzero "${rc2}" "a missing go toolchain fails"
  check_contains "${CASE_HOME}/out2.log" "no 'go' on PATH" \
    "the error names the missing toolchain"
  check_not_contains "${STUB_LOG}" "build -trimpath" \
    "no build reached the stub without a toolchain"

  # Trailing-slash typos must not bypass the dangerous-dist guard: the
  # roots are matched exactly, so "/…/" and "/…//" must normalize onto
  # the same rejection. A copy of the script inside CASE_HOME stands in
  # for the checkout — a broken guard here deletes only the throwaway
  # copy, never the real tree being tested.
  local sentinel
  sentinel="${CASE_HOME}/fake/cmd/factory/main.go"
  mkdir -p "${CASE_HOME}/fake/scripts" "${CASE_HOME}/fake/cmd/factory"
  : > "${sentinel}"
  cp "${ROOT}/scripts/release-build.sh" \
    "${CASE_HOME}/fake/scripts/release-build.sh"

  bash "${CASE_HOME}/fake/scripts/release-build.sh" \
    v0.1.0 "${CASE_HOME}/fake/" > "${CASE_HOME}/out3.log" 2>&1
  local rc3=$?
  check_rc_nonzero "${rc3}" "a trailing-slash dist fails"
  check_contains "${CASE_HOME}/out3.log" "refusing dangerous dist dir" \
    "the guard names the dangerous dist"
  check_not_contains "${STUB_LOG}" "go build" "no build for a rejected dist"
  if [ ! -f "${sentinel}" ]; then
    echo "  FAIL: the guard deleted its stand-in checkout" >&2
    CASE_FAILED=1
  fi

  bash "${CASE_HOME}/fake/scripts/release-build.sh" \
    v0.1.0 "${CASE_HOME}/fake//" > "${CASE_HOME}/out4.log" 2>&1
  local rc4=$?
  check_rc_nonzero "${rc4}" "a double-slash dist fails"
  check_contains "${CASE_HOME}/out4.log" "refusing dangerous dist dir" \
    "the guard fires again with two trailing slashes"
  if [ ! -f "${sentinel}" ]; then
    echo "  FAIL: the guard deleted its stand-in checkout (second run)" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "release-build-six-pairs" case_release_build_six_pairs
run_case "release-build-guards" case_release_build_guards
