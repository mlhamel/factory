#!/bin/sh
# install.sh — the curl | sh release installer (issue #843).
#
# Fetches the published release asset for this platform, verifies its
# SHA256SUMS line, replaces ~/.local/bin/factory — or installs it fresh —
# and then re-renders the seeded queue units exactly the way `make
# install` does, so an upgrade through the release route cannot
# reintroduce #718 (stale ExecStart after upgrade) through the side door.
#
#	usage: curl -fsSL <raw install.sh url> | sh
#or:	FACTORY_INSTALL_VERSION=v0.4.2 FACTORY_INSTALL_DIR=/usr/local/bin \
#	  sh install.sh
#
# The pinned asset contract is the #842 release pipeline's:
# factory-<version>-<os>-<arch>.tar.gz with <os> in {linux,darwin,windows}
# and <arch> in {amd64,arm64}, the binary alone at the archive root as
# `factory` (windows: `factory.exe`), plus one SHA256SUMS in the sha256sum
# line format. <version> is the release tag verbatim (e.g. v0.1.2).
#
# Environment pins:
#	FACTORY_INSTALL_VERSION	install this tag instead of the latest release
#	FACTORY_INSTALL_DIR	install dir, default ~/.local/bin
#	FACTORY_DIR	WSL2 chain: the factory checkout setup-wsl2.sh runs
#			from, default ~/src/github.com/mlhamel/factory
#			(cloned when missing)
#	FACTORY_WSL_TTY	WSL2 chain: where the bootstrap's stdin is pointed
#			(its prompts read the terminal), default /dev/tty
#
# Honesty posture (the installer must not claim what does not exist):
# Linux is the supported platform (systemd user units, slot flocks,
# gVisor sandboxing). The windows asset is downloadable because the
# release contract covers the pair, but the supported route into
# Windows hardware is WSL2 (issue #801), reached through the chain
# below — not the native .exe. There is no native macOS support yet —
# host-mode support is tracked in issue #713.
#
# WSL2 chain (issue #875): run from inside a WSL2 distro, this
# installer stops after the binary install and launches the in-repo
# setup-wsl2.sh from a factory checkout — the whole-machine bootstrap
# (distro prereqs, systemd, pinned opencode, go, docker + runsc) that
# ends in `factory setup`. It needs git and a checkout, so both are
# provided here (git apt-installed with sudo, the checkout cloned under
# FACTORY_DIR when missing); a step that cannot be completed — no
# terminal to hand the bootstrap, no sudo/apt-get, a failed clone —
# prints the exact hand command instead and returns. The chain's stdin
# is the terminal, never the pipe this script is read from.
#
# Outside WSL2, prerequisites (git, pinned opencode, Docker + runsc,
# the GitHub App credential helper) stay guided, never installed: the
# next-steps output at the end is the whole contract, and nothing is
# fetched or installed beyond the factory binary itself.
#
# Zero external dependencies: POSIX sh + curl or wget + tar + sha256sum
# (shasum -a 256 as the fallback), nothing else — this runs on stdin
# under `curl | sh`, so it never reads stdin itself.

set -u

GH_REPO="https://github.com/mlhamel/factory"

log() {
  printf 'install.sh: %s\n' "$*"
}

warn() {
  printf 'install.sh: %s\n' "$*" >&2
}

die() {
  warn "$*"
  exit 1
}

have() {
  command -v "$1" >/dev/null 2>&1
}

is_wsl2() {
  # The installer's own WSL probe (issue #875): it runs before any
  # checkout exists, so it rides `uname -r` — inside WSL the kernel
  # release names its host. The match is the same case-insensitive
  # microsoft|wsl vocabulary setup-wsl2.sh's #803 probes apply to the
  # /proc files once the repo exists. Prints nothing; the caller logs.
  uname_r="$(uname -r 2>/dev/null || true)"
  printf '%s' "${uname_r}" | tr '[:upper:]' '[:lower:]' | grep -qE 'microsoft|wsl'
}

chain_wsl2() {
  # issue #875's routing decision, executed at the end of the install:
  # inside WSL2 this installer chains — with execution, not print-out —
  # into the in-repo setup-wsl2.sh from a factory checkout. That script
  # owns the whole WSL2 bootstrap after the binary (distro prereqs,
  # systemd, pinned opencode, go, docker + runsc) and ends in
  # `factory setup`, so the guided next-steps route never runs here.
  # The git + checkout preflight exists because setup-wsl2.sh runs from
  # the repo and a bare WSL2 distro may hold neither; every step that
  # cannot be completed here prints its exact hand command instead and
  # returns. The chain's stdin is the terminal — under `curl | sh`
  # stdin is the pipe and is never touched; with no terminal reachable
  # nothing is launched at all.
  repo_dir="${FACTORY_DIR:-${HOME}/src/github.com/mlhamel/factory}"
  tty_dev="${FACTORY_WSL_TTY:-/dev/tty}"

  if ! ( : < "${tty_dev}" ) 2>/dev/null; then
    log "WSL2: no terminal is reachable to hand the bootstrap (sudo and setup-wsl2.sh prompt on it; this installer never reads its own stdin)"
    log "finish the WSL2 bootstrap by hand:"
    if ! have git; then
      log "  1. sudo apt-get install -y git"
      log "  2. git clone ${GH_REPO}.git \"${repo_dir}\""
      log "  3. bash \"${repo_dir}/setup-wsl2.sh\""
    elif [ ! -d "${repo_dir}/.git" ]; then
      log "  1. git clone ${GH_REPO}.git \"${repo_dir}\""
      log "  2. bash \"${repo_dir}/setup-wsl2.sh\""
    else
      log "  bash \"${repo_dir}/setup-wsl2.sh\""
    fi
    return 0
  fi

  if ! have git; then
    if ! have sudo || ! have apt-get; then
      warn "git is missing and with it sudo/apt-get — setup-wsl2.sh runs from a checkout, so the clone needs git; install git by hand, then re-run this installer"
      log "  git clone ${GH_REPO}.git \"${repo_dir}\""
      log "  bash \"${repo_dir}/setup-wsl2.sh\""
      return 0
    fi
    log "git is missing — apt-get installs it (the clone step needs it)"
    DEBIAN_FRONTEND=noninteractive sudo apt-get update || {
      warn "apt-get update failed — install git by hand, then re-run this installer"
      return 0
    }
    DEBIAN_FRONTEND=noninteractive sudo apt-get install -y git || {
      warn "apt-get could not install git — install it by hand, then re-run this installer"
      return 0
    }
  fi

  if [ ! -d "${repo_dir}/.git" ]; then
    log "no factory checkout at ${repo_dir} — cloning it (setup-wsl2.sh runs from the repo)"
    git clone "${GH_REPO}.git" "${repo_dir}" || {
      warn "git clone failed — clone it by hand, then re-run this installer"
      return 0
    }
  else
    log "using the factory checkout at ${repo_dir}"
  fi

  log "chaining into ${repo_dir}/setup-wsl2.sh — the full WSL2 bootstrap (it ends in: factory setup)"
  chain_rc=0
  bash "${repo_dir}/setup-wsl2.sh" < "${tty_dev}" || chain_rc=$?
  case "${chain_rc}" in
    0)
      log "WSL2 bootstrap finished — verify with: factory --version"
      ;;
    2)
      warn "setup-wsl2.sh paused at its manual step (its output is all above) — resume after the restart with: bash \"${repo_dir}/setup-wsl2.sh\" (or this installer again)"
      ;;
    *)
      warn "setup-wsl2.sh exited ${chain_rc} — its output is above; fix it, then re-run this installer to resume the bootstrap"
      ;;
  esac
  return 0
}

# latest_tag — resolve the newest published release tag without a json
# parser: GitHub answers /releases/latest with a 302 whose Location
# header names the tag, readable from curl -I or wget -S headers. Prints
# nothing on failure; the caller falls back to telling the user how to
# pin a version explicitly.
latest_tag() {
  if have curl; then
    # -I: stop at the redirect and read its Location; -f fails the
    # transport, but the redirect itself is a success for both fetchers.
    resp="$(curl -fsSI "${GH_REPO}/releases/latest")" || return 1
  elif have wget; then
    # --spider: headers only; -S prints each hop's response headers,
    # and only the redirect hop carries a Location.
    resp="$(wget -S --spider "${GH_REPO}/releases/latest" 2>&1)" || return 1
  else
    return 1
  fi
  # Only the /releases/tag/<value> tail of the Location survives; an
  # empty result is not an error here — the caller dies with the
  # pin-a-version hint.
  printf '%s\n' "${resp}" | sed -n 's/^[Ll]ocation:[[:space:]].*\/releases\/tag\///p' \
    | tr -d '\r' | tail -n 1
}

main() {
  version="${FACTORY_INSTALL_VERSION:-}"
  if [ -z "${version}" ]; then
    version="$(latest_tag)"
  fi
  if [ -z "${version}" ]; then
    die "could not resolve the latest release tag (curl/wget and github reachable?) — pin one explicitly: FACTORY_INSTALL_VERSION=vX.Y.Z sh install.sh"
  fi
  case "${version}" in
    ''|*[!A-Za-z0-9._-]*)
      die "refusing ${version}: a release tag holds only [A-Za-z0-9._-] (pin a sane FACTORY_INSTALL_VERSION)"
      ;;
  esac

  kernel="$(uname -s)"
  case "${kernel}" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    MINGW*|CYGWIN*|MSYS*)
      os=windows
      warn "uname -s says '${kernel}' — this looks like a windows shell"
      ;;
    *)
      die "no release asset for uname -s '${kernel}' — supported: linux; darwin runs the binary but the supervision is linux-only (#713); windows goes through WSL2 (#801)"
      ;;
  esac
  machine="$(uname -m)"
  case "${machine}" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *)
      die "no release asset for uname -m '${machine}' — the release contract publishes amd64 and arm64 only"
      ;;
  esac

  asset="factory-${version}-${os}-${arch}.tar.gz"
  download_url="${GH_REPO}/releases/download/${version}"
  log "platform: ${os}/${arch} (uname -s '${kernel}', uname -m '${machine}')"
  if [ "${os}" = "linux" ]; then
    log "linux is the supported factory platform"
  elif [ "${os}" = "darwin" ]; then
    warn "the ${asset} binary runs, but native macOS is not supported: factory's supervision (systemd user units, slot flocks, gVisor sandboxing) is linux-only — host-mode support is tracked in issue #713"
  fi

  tmp="$(mktemp -d "${TMPDIR:-/tmp}/factory-install.XXXXXX")" \
    || die "mktemp -d failed — a writable ${TMPDIR:-/tmp} is all the scratch space the installer needs"
  trap 'rm -rf "${tmp}"' EXIT

  fetch() {
    # fetch url dest — curl first, wget as the fallback; both write to
    # dest and fail the command on an http error (curl -f, wget's
    # nonzero exit on 404).
    if have curl; then
      curl -fsSL "$1" -o "$2"
    elif have wget; then
      wget -qO "$2" "$1"
    else
      return 1
    fi
  }
  if ! have curl && ! have wget; then
    die "need curl or wget to download ${download_url}"
  fi
  log "downloading ${download_url}/${asset}"
  fetch "${download_url}/${asset}" "${tmp}/${asset}" \
    || die "download failed: ${download_url}/${asset} (bad version tag? no release published for it yet?)"
  log "downloading ${download_url}/SHA256SUMS"
  fetch "${download_url}/SHA256SUMS" "${tmp}/SHA256SUMS" \
    || die "download failed: ${download_url}/SHA256SUMS"

  # The archive's own line, from the sha256sum line format the contract
  # pins ("64-hex two-space name"). The comparison happens before any
  # extraction, so a mismatch leaves the filesystem untouched.
  want_sum="$(awk -v name="${asset}" \
    '$2 == name { print $1; found = 1; exit } END { if (!found) exit 3 }' \
    "${tmp}/SHA256SUMS")"
  if [ -z "${want_sum}" ]; then
    die "SHA256SUMS has no line for ${asset} — refusing to install an asset the checksum file does not list"
  fi
  if have sha256sum; then
    got_sum="$(sha256sum "${tmp}/${asset}" | awk '{print $1}')"
  elif have shasum; then
    got_sum="$(shasum -a 256 "${tmp}/${asset}" | awk '{print $1}')"
  else
    die "need sha256sum (coreutils) or shasum to verify the checksum"
  fi
  if [ "${got_sum}" != "${want_sum}" ]; then
    die "checksum mismatch for ${asset} — install aborted, nothing was placed:
  expected ${want_sum}
  actual   ${got_sum}"
  fi
  log "checksum verified for ${asset}"

  exe="factory"
  if [ "${os}" = "windows" ]; then
    exe="factory.exe"
  fi
  extract_dir="${tmp}/extract"
  mkdir -p "${extract_dir}" || die "mkdir ${extract_dir} failed"
  tar xzf "${tmp}/${asset}" -C "${extract_dir}" \
    || die "tar xzf ${asset} failed"
  if [ ! -f "${extract_dir}/${exe}" ]; then
    die "${asset} does not carry ${exe} at the archive root — wrong or tampered archive"
  fi

  # The install dir is pinned here as the issue asks: FACTORY_INSTALL_DIR,
  # default ~/.local/bin. Replace-in-place goes through a same-filesystem
  # rename, so an existing binary is replaced atomically — no window with
  # a half-written factory.
  install_dir="${FACTORY_INSTALL_DIR:-${HOME}/.local/bin}"
  mkdir -p "${install_dir}" || die "mkdir -p ${install_dir} failed"
  tmp_bin="${install_dir}/.factory.install.$$"
  cp "${extract_dir}/${exe}" "${tmp_bin}" \
    || die "copying ${exe} into ${install_dir} failed"
  chmod 0755 "${tmp_bin}" || die "chmod 0755 ${tmp_bin} failed"
  mv -f "${tmp_bin}" "${install_dir}/${exe}" \
    || die "moving ${exe} into ${install_dir} failed"
  if [ "${os}" = "windows" ]; then
    log "installed ${install_dir}/${exe}"
    warn "native windows is not a supported factory platform — the supported route is WSL2: install a linux distro in WSL2 and run this installer inside it (issue #801); the .exe is the release contract's windows pair, nothing more"
    log "next steps and platform notes printed above — see the WSL2 line; verify inside WSL2 with: factory --version"
    print_next_steps
    return 0
  fi

  new_bin="${install_dir}/${exe}"
  # The stamp probe reads stdout only: a failing binary's stderr is not
  # a bogus version line.
  version_probe="$("${new_bin}" --version 2>/dev/null | head -n 1)"
  if [ -z "${version_probe}" ]; then
    log "installed ${new_bin}"
  else
    log "installed ${new_bin} — ${version_probe}"
  fi

  # PATH note, matching opencode/install.sh's: the binary is useless until
  # a re-login puts the dir on PATH.
  case ":${PATH}:" in
    *"::"*|*":${install_dir}:"*) : ;;
    *) warn "${install_dir} is not on PATH in this shell; re-login or export PATH=\"${install_dir}:\$PATH\"" ;;
  esac

  # The upgrade path is `make install`'s, in order: a best-effort respond
  # restart with the new binary, then a re-render loop over the seeded
  # queue dirs driving the freshly installed binary's own install path
  # (internal/queue/install.go). Per the #726 rules the round-trip skips
  # comments, empty lines and FACTORY_BIN_STAMP= (the new binary's
  # factory install re-records the stamp from itself), exports every
  # QUEUE_*= line, and defaults QUEUE_SANDBOX= when the file never
  # recorded one. The same skip/warn/counter reporting as the Makefile.
  "${new_bin}" respond restart >/dev/null 2>&1 || true

  seed_root="${HOME}/.local/share/factory/queue"
  systemd_user_dir="${HOME}/.config/systemd/user"
  seeds=0
  ok=0
  bad=0
  skipped=0
  slugs=""
  for dir in "${seed_root}"/*; do
    if [ ! -d "${dir}" ]; then
      continue
    fi
    slug="$(basename "${dir}")"
    seeds=$((seeds + 1))
    envfile="${systemd_user_dir}/opencode-queue@${slug}.env"
    if [ ! -r "${envfile}" ]; then
      skipped=$((skipped + 1))
      warn "queue: ${slug}: no EnvironmentFile (units never installed?); skipping re-render"
      continue
    fi
    if (
      saw_sandbox=0
      while IFS= read -r line; do
        case "${line}" in
          ''|'#'*|'FACTORY_BIN_STAMP='*) : ;;
          'QUEUE_SANDBOX='*)
            # shellcheck disable=SC2163  # "line" is a "KEY=value" pair from the env file; export sets and exports that key
            export "${line}"
            saw_sandbox=1
            ;;
          'QUEUE_'*=*)
            # shellcheck disable=SC2163  # "line" is a "KEY=value" pair from the env file; export sets and exports that key
            export "${line}"
            ;;
        esac
      done < "${envfile}"
      if [ "${saw_sandbox}" -eq 0 ]; then
        # Env file without the key re-installs with an explicit empty
        # export, so the new install re-drops the key instead of
        # adopting a gvisor default the file never recorded (and skips
        # the docker daemon preflight gvisor would demand).
        export QUEUE_SANDBOX=
      fi
      if [ -z "${QUEUE_REPO_DIR:-}" ]; then
        warn "queue: ${slug}: EnvironmentFile records no QUEUE_REPO_DIR; skipping re-render"
        exit 2
      fi
      if [ ! -d "${QUEUE_REPO_DIR}" ]; then
        warn "queue: ${slug}: recorded checkout ${QUEUE_REPO_DIR} is gone; skipping re-render"
        exit 2
      fi
      exec "${new_bin}" install
    ); then
      ok=$((ok + 1))
      slugs="${slugs:+${slugs} }${slug}"
    else
      re_status=$?
      if [ "${re_status}" -eq 2 ]; then
        skipped=$((skipped + 1))
      else
        bad=$((bad + 1))
        warn "queue: ${slug}: re-render failed — run factory install in the repo checkout for the full error"
      fi
    fi
  done

  if [ "${seeds}" -eq 0 ]; then
    log "no seeded repos — nothing to re-render (factory install seeds the first one); verify the install with: factory status"
  elif [ "${ok}" -eq 0 ]; then
    warn "no seeded repo re-rendered — see the queue: warnings above (hand-run: factory install in each checkout), then check: factory status"
  else
    log "re-rendered the drain, rollup and respond units of ${ok} seeded repo(s): ${slugs}"
    log "upgrade note — units re-rendered for the new binary; verify the drainer with: factory status"
    if [ "${bad}" -gt 0 ]; then
      warn "${bad} of ${seeds} seeded repo(s) failed to re-render — see the queue: warnings above"
    fi
    if [ "${skipped}" -gt 0 ]; then
      warn "${skipped} of ${seeds} seeded repo(s) skipped re-render — see the queue: lines above"
    fi
  fi

  # issue #875 — the one-liner's WSL2 half: inside WSL2 the install is
  # the first half of the whole-machine bootstrap, so the chain below
  # runs (prereqs, systemd, opencode, go, docker + runsc, ending in
  # `factory setup`) and the guided next-steps route does not.
  if is_wsl2; then
    warn "WSL2 distro detected (uname -r '${uname_r}') — this install chains into the WSL2 bootstrap (issue #875)"
    chain_wsl2
    return 0
  fi

  print_next_steps
}

# print_next_steps — prerequisites are guided, never installed. Every
# command below is the exact one to run by hand, and none of them needs a
# factory checkout: git and docker stay host prerequisites, and from here
# the binary does the work — `factory setup` provisions the pinned
# opencode and gh, deploys the opencode config home, pairs the GitHub App
# and installs the pinned runsc under an explicit sudo consent (issue
# #937 drops the checkout from the install path). The WSL2 route returns
# before reaching this message: its contract is the setup-wsl2.sh chain
# (issue #875), which installs those prerequisites itself.
print_next_steps() {
  log "next steps — prerequisites are guided, not auto-installed:"
  log "  1. git: factory's queue clones repos with git (git --version to check)"
  log "  2. docker: the press runs jobs in containers (docker version to check — the daemon must be running)"
  log "  3. setup: run factory setup in the repo you want wired in — provisions the pinned opencode and gh into ~/.local/bin, deploys the opencode config home (~/.config/opencode), pairs the GitHub App, and installs the pinned runsc (asks for explicit sudo consent, linux only)"
  log "  4. verify: factory setup --check (the same pass fully read-only)"
}

main
