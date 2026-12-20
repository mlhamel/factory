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
#
# The issue #875 cases pin the WSL2 half of the one-liner: inside a WSL2
# distro the installer chains — with execution — into setup-wsl2.sh from
# a factory checkout. The tty seam is FACTORY_WSL_TTY (the pipe under
# `curl | sh` is never read), the git/checkout preflight runs before the
# chain, and every unreachable step hands its exact command back.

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
  # stub uname — pins uname -s/-m to the pair a run wants, plus the
  # optional -r release the #875 WSL probe greps for microsoft|wsl.
  # The default release matches neither, which keeps the pre-#875
  # cases on their non-WSL route.
  local kernel="$1" machine="$2" release="${3:-5.15.167-generic}"
  cat > "${CASE_BIN}/uname" <<EOF
#!/bin/sh
case "\$1" in
  -s) printf '%s\n' '${kernel}' ;;
  -m) printf '%s\n' '${machine}' ;;
  -r) printf '%s\n' '${release}' ;;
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

# --- issue #875 fixtures: the WSL2 chain's environment ----------------------

install_fake_checkout() {
  # install_fake_checkout <dir> — a post-clone factory checkout: the
  # .git marker the chain's `! -d "${repo_dir}/.git"` test looks for,
  # and a setup-wsl2.sh that records its run and the stdin it was
  # handed (the chain feeds it the WSL2 tty) then exits with
  # FAKE_WSL_RC — 0 finishes the chain, 2 is its manual-step pause word,
  # anything else is a mid-script failure the chain only reports.
  local dir="$1"
  mkdir -p "${dir}/.git"
  cat > "${dir}/setup-wsl2.sh" <<'WSLEOF'
#!/bin/sh
printf 'setup-wsl2 ran\n' >> "${STUB_LOG:?}"
printf 'setup-wsl2 stdin:\n' >> "${STUB_LOG:?}"
cat >> "${STUB_LOG:?}"
exit "${FAKE_WSL_RC:-0}"
WSLEOF
  chmod +x "${dir}/setup-wsl2.sh"
}

install_stub_git() {
  # install_stub_git <path> — a git stub that logs its argv and answers
  # `clone URL DIR` the way a real one does: it creates DIR's leading
  # dirs (verified on this host: git clone makes them itself) and
  # materializes the FAKE_GIT_TEMPLATE checkout there, so the chain's
  # post-clone path finds a checkout and the network is never touched
  # mid-case.
  local dest="$1"
  mkdir -p "$(dirname "${dest}")"
  cat > "${dest}" <<'GITSTUB'
#!/bin/sh
printf 'git: %s\n' "$*" >> "${STUB_LOG:?}"
if [ "${1:-}" = clone ]; then
  mkdir -p "$(dirname "${3:-}")" 2>/dev/null || :
  cp -a "${FAKE_GIT_TEMPLATE:?}" "${3:-}" || exit 128
  exit "${FAKE_GIT_RC:-0}"
fi
exit 0
GITSTUB
  chmod +x "${dest}"
}

install_stub_sudo_apt() {
  # install_stub_sudo_apt <dir> — sudo + apt-get stubs for the chain's
  # git preflight: sudo logs its argv and execs the command the way root
  # sudo runs; apt-get logs its argv, answers `update` with
  # FAKE_APT_UPDATE_RC, and answers `install -y git` by dropping the
  # staged git stub (FAKE_APT_GIT_SRC) into the PATH-searched
  # FAKE_APT_GIT_DIR — the way a real install puts git on the PATH.
  local dir="$1"
  mkdir -p "${dir}"
  cat > "${dir}/sudo" <<'SUDOSTUB'
#!/bin/sh
printf 'sudo: %s\n' "$*" >> "${STUB_LOG:?}"
exec "$@"
SUDOSTUB
  chmod +x "${dir}/sudo"
  cat > "${dir}/apt-get" <<'APTSTUB'
#!/bin/sh
printf 'apt-get: %s\n' "$*" >> "${STUB_LOG:?}"
case "${1:-}" in
  update) exit "${FAKE_APT_UPDATE_RC:-0}" ;;
  install)
    if [ -n "${FAKE_APT_GIT_SRC:-}" ] && [ -n "${FAKE_APT_GIT_DIR:-}" ]; then
      cp "${FAKE_APT_GIT_SRC}" "${FAKE_APT_GIT_DIR}/git"
    fi
    ;;
esac
exit 0
APTSTUB
  chmod +x "${dir}/apt-get"
}

install_overlay_bin_without() {
  # install_overlay_bin_without <dir> TOOL... — symlink-overlay of
  # /usr/bin minus the named tools, so PATH surgery can hide
  # git/sudo/apt-get mid-case without losing tar/sha256sum/awk — the
  # case-15 overlay idiom. Anything built from it must sit AFTER
  # CASE_BIN in the PATH it lands in: it mirrors the real curl/uname
  # the installer must never see.
  local dir="$1"
  shift
  mkdir -p "${dir}"
  local entry tool skip
  for entry in /usr/bin/*; do
    skip=""
    for tool in "$@"; do
      [ "${entry##*/}" = "${tool}" ] && skip=1
    done
    [ -n "${skip}" ] || ln -s "${entry}" "${dir}/"
  done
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
    "2. docker: the press runs jobs in containers (docker version to check — the daemon must be running)" \
    "next steps route docker, not a clone"
  check_contains "${CASE_HOME}/out1.log" \
    "3. setup: run factory setup in the repo you want wired in — provisions the pinned opencode and gh into ~/.local/bin, deploys the opencode config home (~/.config/opencode), pairs the GitHub App, and installs the pinned runsc (asks for explicit sudo consent, linux only)" \
    "next steps route opencode through the binary's own setup (#937)"
  check_not_contains "${CASE_HOME}/out1.log" "git clone" \
    "next steps never ask for a factory checkout"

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

# --- issue #875: the WSL2 chain ---------------------------------------------
#
# Shared shape: every case stubs uname -r with a WSL2 kernel release so
# is_wsl2 fires, and the sub-runs swap the only run-varying knobs by
# env: the tty device (FACTORY_WSL_TTY), the checkout to look at
# (FACTORY_DIR), and the scripted exits (FAKE_WSL_RC, FAKE_GIT_RC,
# FAKE_APT_*). The sub-run PATHS are fully explicit so the host's real
# git/sudo/apt-get never leak into a case: a dedicated dir holds the
# stub of each tool the chain may use, and the /usr/bin overlay (minus
# git/sudo/apt-get) keeps tar/sha256sum/awk — the case-15 idiom.

case_install_sh_wsl2_launch() {
  new_case
  local tag="v9.9.9"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local repo_dir="${CASE_HOME}/src/github.com/mlhamel/factory"
  local tty_file="${CASE_HOME}/wsl-tty"
  install_stub_uname Linux x86_64 6.6.87-microsoft-standard-WSL2
  install_stub_curl "${tag}" "${asset}" good
  install_fake_checkout "${repo_dir}"
  install_stub_git "${CASE_HOME}/bin-git/git"
  install_overlay_bin_without "${CASE_HOME}/bin-overlay" git sudo apt-get
  printf 'wsl2-tty-stream\n' > "${tty_file}"
  local chain_path="${CASE_BIN}:${CASE_HOME}/bin-git:${CASE_HOME}/bin-overlay"

  # A checkout is already in place: the chain runs its setup-wsl2.sh
  # with the tty as stdin. Three runs differ only in that script's
  # exit — 0 finishes the bootstrap, 2 is the manual-step pause word,
  # anything else is a mid-script failure the chain only reports.
  install_sh_run "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log" \
    PATH="${chain_path}" FACTORY_WSL_TTY="${tty_file}" FAKE_WSL_RC=0
  local rc=$?
  check_rc 0 "${rc}" "the WSL2 launch chain exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "WSL2 distro detected (uname -r '6.6.87-microsoft-standard-WSL2') — this install chains into the WSL2 bootstrap (issue #875)" \
    "the WSL2 detection names the kernel release"
  check_not_contains "${CASE_HOME}/out1.log" "no terminal is reachable" \
    "the tty fixture is reachable, so the no-terminal branch stays out"
  check_contains "${CASE_HOME}/out1.log" "using the factory checkout at ${repo_dir}" \
    "the existing checkout is used, not re-cloned"
  check_contains "${CASE_HOME}/out1.log" \
    "chaining into ${repo_dir}/setup-wsl2.sh — the full WSL2 bootstrap (it ends in: factory setup)" \
    "the chain names the script it hands the tty to"
  check_contains "${CASE_HOME}/stub1.log" "setup-wsl2 ran" \
    "the chain ran the checkout's setup-wsl2.sh"
  check_contains "${CASE_HOME}/stub1.log" "wsl2-tty-stream" \
    "setup-wsl2.sh read the chain's tty as its stdin"
  check_contains "${CASE_HOME}/out1.log" \
    "WSL2 bootstrap finished — verify with: factory --version" \
    "a 0 chain exit closes with the verification note"
  check_line_order "${CASE_HOME}/out1.log" "chaining into" \
    "WSL2 bootstrap finished" "the bootstrap runs after the chain hands over"
  check_not_contains "${CASE_HOME}/out1.log" \
    "factory's queue clones repos with git" \
    "the guided next-steps route never runs in WSL2"

  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log" \
    PATH="${chain_path}" FACTORY_WSL_TTY="${tty_file}" FAKE_WSL_RC=2
  rc=$?
  check_rc 0 "${rc}" "the manual-step pause still exits 0"
  check_contains "${CASE_HOME}/stub2.log" "setup-wsl2 ran" \
    "the pause run chains the same way"
  check_contains "${CASE_HOME}/out2.log" \
    "setup-wsl2.sh paused at its manual step (its output is all above) — resume after the restart with: bash \"${repo_dir}/setup-wsl2.sh\" (or this installer again)" \
    "the pause is worded as a resumable manual step"
  check_not_contains "${CASE_HOME}/out2.log" \
    "factory's queue clones repos with git" \
    "the pause never falls through to next steps"

  install_sh_run "${CASE_HOME}/stub3.log" "${CASE_HOME}/out3.log" \
    PATH="${chain_path}" FACTORY_WSL_TTY="${tty_file}" FAKE_WSL_RC=7
  rc=$?
  check_rc 0 "${rc}" "a mid-bootstrap failure still exits 0"
  check_contains "${CASE_HOME}/out3.log" \
    "setup-wsl2.sh exited 7 — its output is above; fix it, then re-run this installer to resume the bootstrap" \
    "an unknown chain exit is reported as resumable"

  finish_case
}

case_install_sh_wsl2_clone() {
  new_case
  local tag="v9.9.9"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local repo_dir="${CASE_HOME}/src/github.com/mlhamel/factory"
  local failed_dir="${CASE_HOME}/fresh-clone"
  local tty_file="${CASE_HOME}/wsl-tty"
  install_stub_uname Linux x86_64 6.6.87-microsoft-standard-WSL2
  install_stub_curl "${tag}" "${asset}" good
  # The template a clone lands as: .git marker plus the script, so the
  # chain's post-clone probe finds a full checkout to hand the tty to.
  install_fake_checkout "${CASE_HOME}/git-template"
  install_stub_git "${CASE_HOME}/bin-git/git"
  install_overlay_bin_without "${CASE_HOME}/bin-overlay" git sudo apt-get
  printf 'wsl2-tty-stream\n' > "${tty_file}"
  local chain_path="${CASE_BIN}:${CASE_HOME}/bin-git:${CASE_HOME}/bin-overlay"

  # A bare distro: no checkout and no FACTORY_DIR — the chain clones
  # into the default checkout path, then runs the clone's script.
  install_sh_run "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log" \
    PATH="${chain_path}" FACTORY_WSL_TTY="${tty_file}" \
    FAKE_GIT_TEMPLATE="${CASE_HOME}/git-template"
  local rc=$?
  check_rc 0 "${rc}" "the clone-and-chain run exits 0"
  check_contains "${CASE_HOME}/stub1.log" \
    "git: clone https://github.com/mlhamel/factory.git ${repo_dir}" \
    "the clone targets the default checkout path"
  check_contains "${CASE_HOME}/out1.log" \
    "no factory checkout at ${repo_dir} — cloning it (setup-wsl2.sh runs from the repo)" \
    "the absent checkout is announced before cloning"
  check_contains "${CASE_HOME}/stub1.log" "setup-wsl2 ran" \
    "the freshly cloned checkout drives the chain"
  check_contains "${CASE_HOME}/stub1.log" "wsl2-tty-stream" \
    "the chain's tty is the clone's script stdin"
  check_contains "${CASE_HOME}/out1.log" \
    "WSL2 bootstrap finished — verify with: factory --version" \
    "the post-clone bootstrap closes normally"
  check_not_contains "${CASE_HOME}/stub1.log" "sudo" \
    "sudo is never touched when git is present"

  # A failed clone: the chain hands the exact command back and returns,
  # with no bootstrap to finish.
  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log" \
    PATH="${chain_path}" FACTORY_WSL_TTY="${tty_file}" \
    FACTORY_DIR="${failed_dir}" FAKE_GIT_RC=128 \
    FAKE_GIT_TEMPLATE="${CASE_HOME}/git-template"
  rc=$?
  check_rc 0 "${rc}" "a failed clone still exits 0"
  check_contains "${CASE_HOME}/stub2.log" \
    "git: clone https://github.com/mlhamel/factory.git ${failed_dir}" \
    "the retry clone targets the run's FACTORY_DIR"
  check_contains "${CASE_HOME}/out2.log" \
    "git clone failed — clone it by hand, then re-run this installer" \
    "a failed clone hands the command back"
  check_not_contains "${CASE_HOME}/stub2.log" "setup-wsl2 ran" \
    "no bootstrap runs on a failed clone's checkout"
  check_not_contains "${CASE_HOME}/out2.log" "WSL2 bootstrap finished" \
    "a failed clone never reports a finished bootstrap"

  finish_case
}

case_install_sh_wsl2_no_tty() {
  new_case
  local tag="v9.9.9"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local repo_dir="${CASE_HOME}/src/github.com/mlhamel/factory"
  local other_dir="${CASE_HOME}/nowhere/src/github.com/mlhamel/factory"
  local tty_file="${CASE_HOME}/wsl-tty-that-does-not-exist"
  install_stub_uname Linux x86_64 6.6.87-microsoft-standard-WSL2
  install_stub_curl "${tag}" "${asset}" good
  install_fake_checkout "${repo_dir}"
  install_stub_git "${CASE_HOME}/bin-git/git"
  install_overlay_bin_without "${CASE_HOME}/bin-overlay" git sudo apt-get
  local git_path="${CASE_BIN}:${CASE_HOME}/bin-git:${CASE_HOME}/bin-overlay"
  local nogit_path="${CASE_BIN}:${CASE_HOME}/bin-overlay"

  # The no-terminal route hands exact numbered commands and returns —
  # and never touches its own stdin: the sentinel rides the run's
  # stdin and must survive it bytewise, the `curl | sh` contract.
  printf 'pipe-sentinel\n' > "${CASE_HOME}/stdin-sentinel"
  cp "${CASE_HOME}/stdin-sentinel" "${CASE_HOME}/stdin-sentinel.orig"
  install_sh_run "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log" \
    PATH="${git_path}" FACTORY_WSL_TTY="${tty_file}" \
    FACTORY_DIR="${other_dir}" < "${CASE_HOME}/stdin-sentinel"
  local rc=$?
  check_rc 0 "${rc}" "the no-terminal chain exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "WSL2: no terminal is reachable to hand the bootstrap (sudo and setup-wsl2.sh prompt on it; this installer never reads its own stdin)" \
    "the unreachable tty is announced with the pipe contract"
  check_contains "${CASE_HOME}/out1.log" "finish the WSL2 bootstrap by hand:" \
    "the hand route is announced"
  check_contains "${CASE_HOME}/out1.log" \
    "  1. git clone https://github.com/mlhamel/factory.git \"${other_dir}\"" \
    "the two-step route clones the run's FACTORY_DIR first"
  check_contains "${CASE_HOME}/out1.log" \
    "  2. bash \"${other_dir}/setup-wsl2.sh\"" \
    "the two-step route runs the setup after the clone"
  check_not_contains "${CASE_HOME}/out1.log" "  1. sudo apt-get install -y git" \
    "git is on PATH, so the numbered sudo step stays out"
  check_not_contains "${CASE_HOME}/stub1.log" "setup-wsl2 ran" \
    "no bootstrap runs when no terminal is reachable"
  check_not_contains "${CASE_HOME}/stub1.log" "git:" \
    "the hand route executes nothing"
  if cmp -s "${CASE_HOME}/stdin-sentinel" "${CASE_HOME}/stdin-sentinel.orig"; then
    : "the installer never read its own stdin"
  else
    echo "  FAIL: install.sh must not read its own stdin under curl | sh" >&2
    CASE_FAILED=1
  fi

  # git itself missing: three steps, starting from the sudo install.
  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log" \
    PATH="${nogit_path}" FACTORY_WSL_TTY="${tty_file}" \
    FACTORY_DIR="${other_dir}"
  rc=$?
  check_rc 0 "${rc}" "the git-absent no-terminal run exits 0"
  check_contains "${CASE_HOME}/out2.log" "  1. sudo apt-get install -y git" \
    "the three-step route installs git first"
  check_contains "${CASE_HOME}/out2.log" \
    "  2. git clone https://github.com/mlhamel/factory.git \"${other_dir}\"" \
    "the three-step route clones after the install"
  check_contains "${CASE_HOME}/out2.log" \
    "  3. bash \"${other_dir}/setup-wsl2.sh\"" \
    "the three-step route runs the setup last"
  check_not_contains "${CASE_HOME}/stub2.log" "git:" \
    "the git-absent hand route executes nothing"

  # A checkout but no FACTORY_DIR: the single command shrinks the list.
  install_sh_run "${CASE_HOME}/stub3.log" "${CASE_HOME}/out3.log" \
    PATH="${git_path}" FACTORY_WSL_TTY="${tty_file}"
  rc=$?
  check_rc 0 "${rc}" "the one-command no-terminal run exits 0"
  check_contains "${CASE_HOME}/out3.log" \
    "  bash \"${repo_dir}/setup-wsl2.sh\"" \
    "the one-command route runs the existing checkout's script"
  check_not_contains "${CASE_HOME}/out3.log" "  1." \
    "the one-command route prints no numbered steps"

  finish_case
}

case_install_sh_wsl2_git_preflight() {
  new_case
  local tag="v9.9.9"
  local asset="factory-${tag}-linux-amd64.tar.gz"
  local repo_dir="${CASE_HOME}/src/github.com/mlhamel/factory"
  local tty_file="${CASE_HOME}/wsl-tty"
  install_stub_uname Linux x86_64 6.6.87-microsoft-standard-WSL2
  install_stub_curl "${tag}" "${asset}" good
  install_fake_checkout "${CASE_HOME}/git-template"
  install_stub_sudo_apt "${CASE_HOME}/bin-apt"
  install_stub_git "${CASE_HOME}/staged-git"
  install_overlay_bin_without "${CASE_HOME}/bin-overlay" git sudo apt-get
  printf 'wsl2-tty-stream\n' > "${tty_file}"
  local apt_path="${CASE_BIN}:${CASE_HOME}/bin-apt:${CASE_HOME}/apt-git-bin:${CASE_HOME}/bin-overlay"

  # Neither git nor its package path: the chain cannot proceed and
  # hands the exact clone + run commands back.
  install_sh_run "${CASE_HOME}/stub1.log" "${CASE_HOME}/out1.log" \
    PATH="${CASE_BIN}:${CASE_HOME}/bin-overlay" FACTORY_WSL_TTY="${tty_file}"
  local rc=$?
  check_rc 0 "${rc}" "git and sudo apt-get both absent still exits 0"
  check_contains "${CASE_HOME}/out1.log" \
    "git is missing and with it sudo/apt-get — setup-wsl2.sh runs from a checkout, so the clone needs git; install git by hand, then re-run this installer" \
    "the double-absence warn names the checkout dependency"
  check_contains "${CASE_HOME}/out1.log" \
    "  git clone https://github.com/mlhamel/factory.git \"${repo_dir}\"" \
    "the hand command clones into the default checkout path"
  check_contains "${CASE_HOME}/out1.log" \
    "  bash \"${repo_dir}/setup-wsl2.sh\"" \
    "the hand command runs the checkout's script"
  check_not_contains "${CASE_HOME}/stub1.log" "sudo" \
    "nothing runs when git and sudo are both absent"
  check_not_contains "${CASE_HOME}/stub1.log" "git:" \
    "the hand-over route installs nothing itself"
  check_not_contains "${CASE_HOME}/out1.log" \
    "factory's queue clones repos with git" \
    "the guided next-steps route never runs in WSL2"

  # apt-get present but update failing: the preflight stops before the
  # install and hands over.
  install_sh_run "${CASE_HOME}/stub2.log" "${CASE_HOME}/out2.log" \
    PATH="${apt_path}" FACTORY_WSL_TTY="${tty_file}" \
    FACTORY_DIR="${CASE_HOME}/update-fail" FAKE_APT_UPDATE_RC=1
  rc=$?
  check_rc 0 "${rc}" "a failing apt-get update still exits 0"
  check_contains "${CASE_HOME}/out2.log" \
    "git is missing — apt-get installs it (the clone step needs it)" \
    "with apt-get present the chain installs git first"
  check_contains "${CASE_HOME}/stub2.log" "sudo: apt-get update" \
    "the update rode through sudo"
  check_contains "${CASE_HOME}/stub2.log" "apt-get: update" \
    "the update ran through the package path"
  check_not_contains "${CASE_HOME}/stub2.log" "apt-get: install" \
    "a failed update stops before the install"
  check_contains "${CASE_HOME}/out2.log" \
    "apt-get update failed — install git by hand, then re-run this installer" \
    "the failed update hands back"
  check_not_contains "${CASE_HOME}/stub2.log" "git:" \
    "the failed update never proceeds to clone"

  # The success path: apt-get installs the staged git onto the PATH,
  # the chain clones the default path and finishes the bootstrap.
  mkdir -p "${CASE_HOME}/apt-git-bin"
  install_sh_run "${CASE_HOME}/stub3.log" "${CASE_HOME}/out3.log" \
    PATH="${apt_path}" FACTORY_WSL_TTY="${tty_file}" \
    FAKE_APT_GIT_SRC="${CASE_HOME}/staged-git" \
    FAKE_APT_GIT_DIR="${CASE_HOME}/apt-git-bin" \
    FAKE_GIT_TEMPLATE="${CASE_HOME}/git-template"
  rc=$?
  check_rc 0 "${rc}" "the preflight installs git and chains, exits 0"
  check_contains "${CASE_HOME}/stub3.log" "apt-get: install -y git" \
    "the success path installs git before anything else"
  check_contains "${CASE_HOME}/stub3.log" \
    "git: clone https://github.com/mlhamel/factory.git ${repo_dir}" \
    "the freshly installed git performs the clone"
  check_contains "${CASE_HOME}/stub3.log" "setup-wsl2 ran" \
    "the chain reaches the bootstrap script"
  check_contains "${CASE_HOME}/out3.log" \
    "chaining into ${repo_dir}/setup-wsl2.sh — the full WSL2 bootstrap (it ends in: factory setup)" \
    "the chain runs after the preflight"
  check_contains "${CASE_HOME}/out3.log" \
    "WSL2 bootstrap finished — verify with: factory --version" \
    "the preflight success closes with the verification note"

  finish_case
}

run_case "install-sh-os-arch-mapping" case_install_sh_os_arch_mapping
run_case "install-sh-checksum-pass" case_install_sh_checksum_pass
run_case "install-sh-checksum-mismatch-abort" case_install_sh_checksum_mismatch_abort
run_case "install-sh-upgrade-re-render" case_install_sh_upgrade_re_render
run_case "install-sh-wsl2-launch" case_install_sh_wsl2_launch
run_case "install-sh-wsl2-clone" case_install_sh_wsl2_clone
run_case "install-sh-wsl2-no-tty" case_install_sh_wsl2_no_tty
run_case "install-sh-wsl2-git-preflight" case_install_sh_wsl2_git_preflight
