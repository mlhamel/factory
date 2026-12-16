# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- install.sh ---------------------------------------------------------------
#
# The curl|sh release installer (issue #843). Cases run it under /bin/sh
# (dash here), not bash: it is the one script that must be POSIX-clean for
# a bare host, so the file-mode regression convention is deliberately
# dropped for it. Downloads are served by a per-case stub curl over a
# real fixture — a real `tar czf` archive whose factory is a stub binary
# carrying the release behavior surface the upgrade path drives
# (--version stamp, respond restart, install env round-trip + stamp
# re-record) — and a real sha256sum-built SHA256SUMS in the #842 line
# format, with one real sum for the requested asset and five decoy lines
# with distinct fake sums so name-based line selection is observable.
# uname is stubbed per run; TMPDIR is pinned at CASE_HOME so the
# installer's mktemp scratch stays inside the case sandbox.

install_stub_factory() {
  # stub factory — the release asset's binary surface: --version prints
  # the baked stamp (the -X main.version contract), `respond restart`
  # logs, and `install` logs the env the Makefile-parity round-trip
  # exported (QUEUE_SANDBOX bracketed, to tell a defaulted '' from an
  # unset var) and re-records FACTORY_BIN_STAMP in the queue env file
  # the way the real stamped binary's factory install does.
  local dest="$1" version="$2"
  cat > "${dest}" <<EOF
#!/bin/sh
version='${version}'
case "\${1:-}" in
  --version)
    printf 'factory version %s\n' "\${version}"
    ;;
  respond)
    printf 'factory respond %s\n' "\${2:-}" >> "\${STUB_LOG:?}"
    ;;
  install)
    {
      printf 'factory install\n'
      [ -n "\${QUEUE_REPO_DIR:-}" ] \
        && printf 'factory install env QUEUE_REPO_DIR=%s\n' "\${QUEUE_REPO_DIR}"
      [ -n "\${QUEUE_MODEL:-}" ] \
        && printf 'factory install env QUEUE_MODEL=%s\n' "\${QUEUE_MODEL}"
      if [ "\${QUEUE_SANDBOX+set}" = set ]; then
        printf 'factory install env QUEUE_SANDBOX=[%s]\n' "\${QUEUE_SANDBOX}"
      else
        printf 'factory install env QUEUE_SANDBOX=UNSET\n'
      fi
      if [ -n "\${QUEUE_REPO_DIR:-}" ]; then
        envfile="\${HOME}/.config/systemd/user/opencode-queue@\$(basename "\${QUEUE_REPO_DIR}").env"
        if [ -f "\${envfile}" ]; then
          grep -v '^FACTORY_BIN_STAMP=' "\${envfile}" > "\${envfile}.new" && mv -f "\${envfile}.new" "\${envfile}"
          printf 'FACTORY_BIN_STAMP=%s\n' "\${version}" >> "\${envfile}"
        fi
      fi
    } >> "\${STUB_LOG:?}"
    ;;
esac
EOF
  chmod +x "${dest}"
}

install_stub_uname() {
  # stub uname — pins uname -s/-m to the pair a run wants.
  local kernel="$1" machine="$2"
  cat > "${CASE_BIN}/uname" <<EOF
#!/bin/sh
case "\$1" in
  -s) printf '%s\n' '${kernel}' ;;
  -m) printf '%s\n' '${machine}' ;;
  *) printf 'stub-uname\n' ;;
esac
EOF
  chmod +x "${CASE_BIN}/uname"
}

install_stub_curl() {
  # stub curl — builds and serves a release fixture: the pinned archive
  # is a real tar with the fixture factory at the archive root (factory
  # .exe for the windows pair, per the #842 contract); SHA256SUMS carries
  # five decoy lines with distinct fake sums and — unless mode is
  # "missing" — the requested asset's real sum. mode bad swaps the asset
  # line's sum for a wrong-but-well-formed one. The latest-tag probe is
  # answered with a GitHub-shaped 302 Location header.
  local tag="$1" asset="$2" mode="$3"
  local fixture="${CASE_HOME}/release-fixture"
  local exe="factory"
  case "${asset}" in
    *-windows-*) exe="factory.exe" ;;
  esac
  mkdir -p "${fixture}/root"
  install_stub_factory "${fixture}/root/${exe}" "${tag}"
  tar czf "${fixture}/${asset}" -C "${fixture}/root" "${exe}"
  local sum
  case "${mode}" in
    bad) sum="$(printf 'b%063d' 5)" ;;
    *) sum="$(sha256sum "${fixture}/${asset}" | cut -d' ' -f1)" ;;
  esac
  {
    [ "factory-${tag}-linux-arm64.tar.gz" != "${asset}" ] \
      && printf 'a%063d  factory-%s-linux-arm64.tar.gz\n' 11 "${tag}"
    [ "factory-${tag}-darwin-amd64.tar.gz" != "${asset}" ] \
      && printf 'c%063d  factory-%s-darwin-amd64.tar.gz\n' 22 "${tag}"
    [ "factory-${tag}-darwin-arm64.tar.gz" != "${asset}" ] \
      && printf 'd%063d  factory-%s-darwin-arm64.tar.gz\n' 33 "${tag}"
    [ "factory-${tag}-windows-amd64.tar.gz" != "${asset}" ] \
      && printf 'e%063d  factory-%s-windows-amd64.tar.gz\n' 44 "${tag}"
    [ "factory-${tag}-windows-arm64.tar.gz" != "${asset}" ] \
      && printf 'f%063d  factory-%s-windows-arm64.tar.gz\n' 55 "${tag}"
    [ "${mode}" != missing ] \
      && printf '%s  %s\n' "${sum}" "${asset}"
  } > "${fixture}/SHA256SUMS"
  cat > "${CASE_BIN}/curl" <<EOF
#!/bin/sh
# stub curl — answers the latest-tag redirect probe from headers and
# serves the baked fixture for every download URL.
prev=""
url=""
dest=""
for arg in "\$@"; do
  case "\${prev}" in
    -o)
      dest="\${arg}"
      ;;
  esac
  case "\${arg}" in
    -o) ;;
    -*) ;;
    *) url="\${arg}" ;;
  esac
  prev="\${arg}"
done
case "\${url}" in
  https://github.com/mlhamel/factory/releases/latest)
    printf 'HTTP/1.1 302 Found\\r\\nLocation: https://github.com/mlhamel/factory/releases/tag/%s\\r\\n\\r\\n' '${tag}'
    ;;
  *)
    base="\${url##*/}"
    if [ ! -f "${fixture}/\${base}" ]; then
      printf 'curl: 404 for %s\n' "\${url}" >&2
      exit 22
    fi
    cat "${fixture}/\${base}" > "\${dest}"
    ;;
esac
EOF
  chmod +x "${CASE_BIN}/curl"
}

install_sh_run() {
  # install_sh_run <stublog> <outfile> [env assignments...] — runs the
  # installer the way a host would: dash, not bash, and TMPDIR pinned
  # inside the case sandbox so mktemp scratch stays hermetic. Trailing
  # args are env assignments (FACTORY_INSTALL_VERSION=...) handed to env:
  # plain prefix words are not re-parsed as assignments when "$@"
  # expands, so a bare 'TMPDIR=... "$@" /bin/sh' turns them into
  # commands — env is the one that parses them.
  local stub="$1" out="$2"
  shift 2
  STUB_LOG="${stub}"
  export STUB_LOG
  touch "${STUB_LOG}"
  env TMPDIR="${CASE_HOME}" "$@" /bin/sh "${ROOT}/install.sh" \
    > "${out}" 2>&1
}

case_install_sh_os_arch_mapping() {
  new_case
  local tag="v9.9.9"
  local install_dir="${CASE_HOME}/.local/bin"

  # linux/amd64 — the supported pair, resolved end to end: latest tag
  # comes from the 302 Location header, the download URL carries the
  # platform mapping verbatim, and the fixture stamp feeds the version
  # probe on the installed line.
  install_stub_uname Linux x86_64
  install_stub_curl "${tag}" "factory-${tag}-linux-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc 0 "${rc}" "linux/amd64 install exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "platform: linux/amd64 (uname -s 'Linux', uname -m 'x86_64')" \
    "the kernel/machine pair maps to linux/amd64"
  check_contains "${CASE_HOME}/out1.log" "linux is the supported factory platform" \
    "linux gets the supported-platform line"
  check_contains "${CASE_HOME}/out1.log" \
    "downloading https://github.com/mlhamel/factory/releases/download/${tag}/factory-${tag}-linux-amd64.tar.gz" \
    "the asset name follows the #842 contract"
  check_contains "${CASE_HOME}/out1.log" "checksum verified for factory-${tag}-linux-amd64.tar.gz" \
    "the real sum passed verification"
  check_contains "${CASE_HOME}/out1.log" \
    "installed ${install_dir}/factory — factory version ${tag}" \
    "the version probe stamps the installed line"
  check_contains "${CASE_HOME}/stub1.log" "factory respond restart" \
    "the best-effort respond restart ran"
  check_contains "${CASE_HOME}/out1.log" \
    "no seeded repos — nothing to re-render (factory install seeds the first one); verify the install with: factory status" \
    "an empty seed root hits the make-parity seeds==0 line"
  check_contains "${CASE_HOME}/out1.log" \
    "2. opencode: git clone https://github.com/mlhamel/factory, then run opencode/install.sh from the checkout — the pinned opencode version lives in versions.env" \
    "next steps guide opencode through the checkout pin"

  # linux/arm64 — the second supported arch on the supported OS.
  install_stub_uname Linux aarch64
  install_stub_curl "${tag}" "factory-${tag}-linux-arm64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log"
  rc=$?
  check_rc 0 "${rc}" "linux/arm64 install exits 0"
  check_contains "${CASE_HOME}/out2.log" \
    "platform: linux/arm64 (uname -s 'Linux', uname -m 'aarch64')" \
    "aarch64 maps to arm64"
  check_contains "${CASE_HOME}/out2.log" \
    "downloading https://github.com/mlhamel/factory/releases/download/${tag}/factory-${tag}-linux-arm64.tar.gz" \
    "the arm64 asset is requested"

  # darwin/amd64 — the binary installs, but the honesty line must not
  # pretend native macOS is supported (#713).
  install_stub_uname Darwin x86_64
  install_stub_curl "${tag}" "factory-${tag}-darwin-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub3.log" "${CASE_HOME}/out3.log"
  rc=$?
  check_rc 0 "${rc}" "darwin/amd64 install exits 0"
  check_contains "${CASE_HOME}/out3.log" \
    "platform: darwin/amd64 (uname -s 'Darwin', uname -m 'x86_64')" \
    "Darwin maps to darwin"
  check_contains "${CASE_HOME}/out3.log" \
    "native macOS is not supported: factory's supervision (systemd user units, slot flocks, gVisor sandboxing) is linux-only — host-mode support is tracked in issue #713" \
    "darwin carries the #713 honesty line"

  # windows/amd64 — a windows-shell uname gets the contract's .exe pair
  # installed, but only with the WSL2 honesty line (#801); the re-render
  # loop is linux-only and must be skipped silently.
  install_stub_uname MINGW64_NT-10.0-22631 x86_64
  install_stub_curl "${tag}" "factory-${tag}-windows-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub4.log" "${CASE_HOME}/out4.log"
  rc=$?
  check_rc 0 "${rc}" "windows-shell uname still installs the .exe pair"
  check_contains "${CASE_HOME}/out4.log" "platform: windows/amd64" \
    "MINGW maps to windows/amd64"
  check_contains "${CASE_HOME}/out4.log" "this looks like a windows shell" \
    "the windows-shell note is printed"
  check_contains "${CASE_HOME}/out4.log" "installed ${install_dir}/factory.exe" \
    "the .exe name reaches the install dir"
  check_contains "${CASE_HOME}/out4.log" \
    "the supported route is WSL2: install a linux distro in WSL2 and run this installer inside it (issue #801)" \
    "windows carries the #801 WSL2 honesty line"
  check_not_contains "${CASE_HOME}/out4.log" "re-rendered" \
    "the windows route never runs the re-render loop"

  # i686 — a machine the contract does not cover dies before any download.
  install_stub_uname Linux i686
  install_stub_curl "${tag}" "factory-${tag}-linux-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub5.log" "${CASE_HOME}/out5.log"
  rc=$?
  check_rc_nonzero "${rc}" "an unsupported arch is a hard abort"
  check_contains "${CASE_HOME}/out5.log" \
    "no release asset for uname -m 'i686' — the release contract publishes amd64 and arm64 only" \
    "the i686 die names the contract's pairs"

  # SunOS — an unknown kernel dies with the platform posture in the message.
  install_stub_uname SunOS sparcv9
  install_stub_curl "${tag}" "factory-${tag}-linux-amd64.tar.gz" good
  install_sh_run "${CASE_HOME}/stub6.log" "${CASE_HOME}/out6.log"
  rc=$?
  check_rc_nonzero "${rc}" "an unknown kernel is a hard abort"
  check_contains "${CASE_HOME}/out6.log" "no release asset for uname -s 'SunOS'" \
    "the kernel die names uname -s"
  check_contains "${CASE_HOME}/out6.log" "supported: linux" \
    "the kernel die carries the platform posture"
  check_not_contains "${CASE_HOME}/out6.log" "installed " \
    "no binary was placed for an unsupported kernel"

  finish_case
}

case_install_sh_checksum_pass() {
  new_case
  local tag="v1.2.3"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local install_dir="${CASE_HOME}/.local/bin"
  install_stub_uname Linux x86_64

  # The pinned-version route (FACTORY_INSTALL_VERSION) with the install
  # dir already on PATH: the sum the installer verifies is the fixture's
  # real archive sum, then the seedless summary and the next-steps block
  # close out the run. PATH is extended first so the not-on-PATH warning
  # must stay absent.
  install_stub_curl "${tag}" "${asset}" good
  export PATH="${install_dir}:${CASE_BIN}:${PATH}"
  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc 0 "${rc}" "a pinned good install exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "downloading https://github.com/mlhamel/factory/releases/download/${tag}/SHA256SUMS" \
    "SHA256SUMS is fetched alongside the asset"
  check_contains "${CASE_HOME}/out1.log" "checksum verified for ${asset}" \
    "the real sum passes verification"
  check_not_contains "${CASE_HOME}/out1.log" "is not on PATH in this shell" \
    "an on-PATH install dir must not warn"
  check_mode 755 "${install_dir}/factory" \
    "the installed binary carries the 0755 stamp"
  check_contains "${CASE_HOME}/stub1.log" "factory respond restart" \
    "respond restart still runs with no seeds"
  check_contains "${CASE_HOME}/out1.log" \
    "no seeded repos — nothing to re-render (factory install seeds the first one); verify the install with: factory status" \
    "the seedless make-parity summary line"
  local version_out
  version_out="$("${install_dir}/factory" --version 2>&1)"
  if [ "${version_out}" = "factory version ${tag}" ]; then
    : "the installed binary stamps exactly one plain version line"
  else
    echo "  FAIL: --version must print 'factory version ${tag}' (got '${version_out}')" >&2
    CASE_FAILED=1
  fi

  # A pinned tag outside [A-Za-z0-9._-] is refused before any network.
  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log" \
    FACTORY_INSTALL_VERSION='bad@tag'
  rc=$?
  check_rc_nonzero "${rc}" "a malformed tag is refused"
  check_contains "${CASE_HOME}/out2.log" "refusing bad@tag: a release tag holds only [A-Za-z0-9._-]" \
    "the refusal names the tag charset"
  check_not_contains "${CASE_HOME}/out2.log" "downloading" \
    "the refusal precedes any network traffic"
  check_empty "${CASE_HOME}/stub2.log" \
    "the stub factory never ran for a refused tag"

  finish_case
}

case_install_sh_checksum_mismatch_abort() {
  new_case
  local tag="v8.8.8"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local install_dir="${CASE_HOME}/.local/bin"
  install_stub_uname Linux x86_64
  mkdir -p "${install_dir}"
  printf '#!/bin/sh\nprintf "old stand-in\\n"\n' > "${install_dir}/factory"
  cp "${install_dir}/factory" "${CASE_HOME}/old-factory"

  # A wrong-but-well-formed sum for the exact asset line aborts before
  # anything is placed: the pre-existing binary survives byte-identical,
  # mode intact, and no half-installed temp file is left behind.
  install_stub_curl "${tag}" "${asset}" bad
  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc_nonzero "${rc}" "a checksum mismatch aborts the install"
  check_contains "${CASE_HOME}/out1.log" "checksum mismatch for ${asset}" \
    "the mismatch names the asset"
  check_contains "${CASE_HOME}/out1.log" "install aborted, nothing was placed:" \
    "the abort promises an untouched filesystem"
  local wrong_sum real_sum
  wrong_sum="$(printf 'b%063d' 5)"
  real_sum="$(sha256sum "${CASE_HOME}/release-fixture/${asset}" | cut -d' ' -f1)"
  check_contains "${CASE_HOME}/out1.log" "expected ${wrong_sum}" \
    "the die carries the expected sum"
  check_contains "${CASE_HOME}/out1.log" "actual   ${real_sum}" \
    "the die carries the downloaded archive's real sum"
  check_not_contains "${CASE_HOME}/out1.log" "install.sh: installed" \
    "nothing reports as installed on a mismatch"
  if cmp -s "${CASE_HOME}/old-factory" "${install_dir}/factory"; then
    : "the pre-existing binary is byte-identical after the abort"
  else
    echo "  FAIL: the aborted install must leave the old binary intact" >&2
    CASE_FAILED=1
  fi
  local entries
  entries="$(find "${install_dir}" -mindepth 1 -maxdepth 1 | wc -l)"
  if [ "${entries}" -eq 1 ]; then
    : "no .factory.install.$$ temp is left in the install dir"
  else
    echo "  FAIL: the abort must leave exactly one entry in ${install_dir} (got ${entries})" >&2
    CASE_FAILED=1
  fi
  check_mode 644 "${install_dir}/factory" \
    "the stand-in's 0644 mode survived (the installer's own stamp is 0755)"

  # A SHA256SUMS without the asset's line at all is the second refusal
  # route: refuse what the checksum file does not list — never install
  # an unlistable asset, even when the archive itself is intact.
  install_stub_curl "${tag}" "${asset}" missing
  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log"
  rc=$?
  check_rc_nonzero "${rc}" "an unlisted asset is refused"
  check_contains "${CASE_HOME}/out2.log" \
    "SHA256SUMS has no line for ${asset} — refusing to install an asset the checksum file does not list" \
    "the no-line die names the missing asset"
  if cmp -s "${CASE_HOME}/old-factory" "${install_dir}/factory"; then
    : "the no-line refusal also leaves the old binary intact"
  else
    echo "  FAIL: the no-line refusal must not touch the install dir" >&2
    CASE_FAILED=1
  fi

  finish_case
}

case_install_sh_upgrade_re_render() {
  new_case
  local tag="v2.1.0"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local install_dir="${CASE_HOME}/.local/bin"
  local seed_root="${CASE_HOME}/.local/share/factory/queue"
  local systemd_dir="${CASE_HOME}/.config/systemd/user"

  # Four seeded repos exercising every make-install branch, plus a plain
  # file in the seed root that the dir loop must not count:
  #   alpha  — full env file; the round-trip exports QUEUE_* (stamp and
  #            comment lines skipped, QUEUE_SANDBOX defaulted ''), execs
  #            the new binary's install, and the stamp is re-recorded
  #   beta   — dir without an EnvironmentFile (units never installed?)
  #   gamma  — env file with no QUEUE_REPO_DIR
  #   delta  — env file whose recorded checkout (outside the seed root,
  #            never created) is gone
  install_stub_uname Linux x86_64
  install_stub_curl "${tag}" "${asset}" good
  local delta_repo="${CASE_HOME}/repos/delta"
  mkdir -p "${seed_root}/alpha" "${seed_root}/beta" "${seed_root}/gamma" \
    "${seed_root}/delta" "${systemd_dir}"
  printf '# comment line\n\nFACTORY_BIN_STAMP=v0.0.1-old\nQUEUE_REPO_DIR=%s/alpha\nQUEUE_MODEL=stub-model\n' \
    "${seed_root}" > "${systemd_dir}/opencode-queue@alpha.env"
  printf 'QUEUE_MODEL=gamma-model\n' > "${systemd_dir}/opencode-queue@gamma.env"
  cp "${systemd_dir}/opencode-queue@gamma.env" "${CASE_HOME}/gamma.env.orig"
  printf 'QUEUE_REPO_DIR=%s\n' "${delta_repo}" > "${systemd_dir}/opencode-queue@delta.env"
  printf 'loose file\n' > "${seed_root}/loose.txt"

  FACTORY_INSTALL_VERSION="${tag}" install_sh_run \
    "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log"
  local rc=$?
  check_rc 0 "${rc}" "the upgrade re-render exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "installed ${install_dir}/factory — factory version ${tag}" \
    "the new binary is installed and probes to the new stamp"
  check_contains "${CASE_HOME}/out1.log" "is not on PATH in this shell" \
    "an off-PATH install dir warns"

  # Alpha's round trip: exactly the QUEUE_* env the Makefile exports,
  # with QUEUE_SANDBOX defaulted to '' because the file never recorded
  # one.
  check_contains "${CASE_HOME}/stub1.log" "factory install" \
    "the new binary's install ran for alpha"
  check_contains "${CASE_HOME}/stub1.log" \
    "factory install env QUEUE_REPO_DIR=${seed_root}/alpha" \
    "QUEUE_REPO_DIR rode through the round-trip"
  check_contains "${CASE_HOME}/stub1.log" "factory install env QUEUE_MODEL=stub-model" \
    "a plain QUEUE_* key rode through the round-trip"
  check_contains "${CASE_HOME}/stub1.log" "factory install env QUEUE_SANDBOX=[]" \
    "a file without the key re-installs with QUEUE_SANDBOX='' (default, not unset)"
  check_not_contains "${CASE_HOME}/stub1.log" "QUEUE_SANDBOX=UNSET" \
    "the defaulting must export the key, not leave it unset"
  check_contains "${CASE_HOME}/stub1.log" "factory respond restart" \
    "respond restart ran before the loop"
  check_line_order "${CASE_HOME}/stub1.log" "factory respond restart" "factory install" \
    "respond restart precedes the re-render loop"

  # The re-recorded stamp: old stamp gone, new stamp recorded, comment
  # and QUEUE_* lines preserved — the #726 round-trip contract.
  if [ "$(grep -c '^FACTORY_BIN_STAMP=' "${systemd_dir}/opencode-queue@alpha.env")" -eq 1 ] \
    && grep -qF "FACTORY_BIN_STAMP=${tag}" "${systemd_dir}/opencode-queue@alpha.env"; then
    : "the env file carries exactly one new stamp"
  else
    echo "  FAIL: the env file must carry exactly one FACTORY_BIN_STAMP=${tag} for alpha" >&2
    CASE_FAILED=1
  fi
  check_not_contains "${systemd_dir}/opencode-queue@alpha.env" "v0.0.1-old" \
    "the old stamp is gone"
  check_contains "${systemd_dir}/opencode-queue@alpha.env" "# comment line" \
    "comments survive the rewrite"
  check_contains "${systemd_dir}/opencode-queue@alpha.env" "QUEUE_MODEL=stub-model" \
    "QUEUE_* lines survive the rewrite"

  # The skip branches, each with the Makefile's exact warn wording and a
  # skipped counter.
  check_contains "${CASE_HOME}/out1.log" \
    "queue: beta: no EnvironmentFile (units never installed?); skipping re-render" \
    "beta: the no-envfile skip branch"
  check_contains "${CASE_HOME}/out1.log" \
    "queue: gamma: EnvironmentFile records no QUEUE_REPO_DIR; skipping re-render" \
    "gamma: the no-QUEUE_REPO_DIR skip branch"
  check_contains "${CASE_HOME}/out1.log" \
    "queue: delta: recorded checkout ${delta_repo} is gone; skipping re-render" \
    "delta: the gone-checkout skip branch"
  if cmp -s "${CASE_HOME}/gamma.env.orig" "${systemd_dir}/opencode-queue@gamma.env"; then
    : "gamma's skip must not rewrite its env file"
  else
    echo "  FAIL: gamma's skip must leave the env file untouched" >&2
    CASE_FAILED=1
  fi

  # The success-branch summary: re-rendered line + upgrade note + the
  # skipped count line — and, with bad=0, no failed count line. The
  # loose seed-root file never entered the counts (4 seeds, not 6).
  check_contains "${CASE_HOME}/out1.log" \
    "re-rendered the drain, rollup and respond units of 1 seeded repo(s): alpha" \
    "the success summary totals one ok seed"
  check_contains "${CASE_HOME}/out1.log" \
    "upgrade note — units re-rendered for the new binary; verify the drainer with: factory status" \
    "the upgrade note verifies the drainer"
  check_contains "${CASE_HOME}/out1.log" \
    "3 of 4 seeded repo(s) skipped re-render — see the queue: lines above" \
    "the skipped count line prints in the success branch"
  check_not_contains "${CASE_HOME}/out1.log" "of 4 seeded repo(s) failed to re-render" \
    "with bad=0 no failed count line prints (make parity)"
  check_not_contains "${CASE_HOME}/out1.log" "no seeded repo" \
    "neither the seeds==0 nor the ok==0 line prints in the success branch"
  check_contains "${CASE_HOME}/out1.log" \
    "1. git: factory's queue clones repos with git (git --version to check)" \
    "next steps stay guided, not auto-installed"

  finish_case
}

run_case "install-sh-os-arch-mapping" case_install_sh_os_arch_mapping
run_case "install-sh-checksum-pass" case_install_sh_checksum_pass
run_case "install-sh-checksum-mismatch-abort" case_install_sh_checksum_mismatch_abort
run_case "install-sh-upgrade-re-render" case_install_sh_upgrade_re_render
