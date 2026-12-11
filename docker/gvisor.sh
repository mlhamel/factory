#!/usr/bin/env bash
set -euo pipefail

# gvisor.sh — idempotent provisioning of the gVisor (runsc) runtime, the
# belt-and-suspenders sandbox behind QUEUE_SANDBOX=gvisor. The version pin
# and the sha512 live in versions.env (RUNSC_VERSION / RUNSC_SHA512); this
# script never hardcodes them.
#
#   sudo docker/gvisor.sh    # fetch, verify, install, register, restart
#
# Safe to re-run: an aligned install (pinned runsc binary on disk AND the
# runtime visible to the docker daemon) short-circuits. The daemon is
# restarted only when the registration changed and `docker ps -q` is
# empty (FORCE_GVISOR_RESTART=1 overrides the emptiness guard) — the
# daemon carries production containers that want an orderly drain first.
#
# The install/config paths may be pointed at a sandbox for tests:
#   GVISOR_BIN_DIR (default /usr/local/bin)
#   GVISOR_DAEMON_JSON (default /etc/docker/daemon.json)

_factory_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ -f "${_factory_root}/banner.sh" ]; then . "${_factory_root}/banner.sh"; show_banner; fi

# shellcheck source=versions.env
. "${_factory_root}/versions.env"

BIN_DIR="${GVISOR_BIN_DIR:-/usr/local/bin}"
DAEMON_JSON="${GVISOR_DAEMON_JSON:-/etc/docker/daemon.json}"
RUNSC_BIN="${BIN_DIR}/runsc"

SUDO=()
[ "$(id -u)" != 0 ] && SUDO=(sudo)

GVISOR_URL="https://storage.googleapis.com/gvisor/releases/release/${RUNSC_VERSION}/x86_64/gvisor.tar.bz2"

say() { echo "[gvisor] $*"; }
die() { echo "[gvisor] ERROR: $*" >&2; exit 1; }

daemon_runtime_info() {
  docker info 2>/dev/null || true
}

runsc_reports_pinned() {
  [ -x "${RUNSC_BIN}" ] || return 1
  local out
  out="$("${RUNSC_BIN}" version 2>/dev/null || true)"
  printf '%s' "${out}" | grep -q "release-${RUNSC_VERSION}"
}

daemon_offers_runsc() {
  printf '%s' "$(daemon_runtime_info)" | grep -q "runsc"
}

probe() {
  local i out
  for i in 1 2 3 4 5; do
    if daemon_offers_runsc; then
      say "docker daemon now offers runsc"
      return 0
    fi
    if [ "${i}" != 5 ]; then sleep 2; fi
  done
  die "docker info does not list runsc after the restart; check ${DAEMON_JSON}"
}

if runsc_reports_pinned && daemon_offers_runsc; then
  say "already aligned: runsc release-${RUNSC_VERSION} installed and registered"
  exit 0
fi

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

curl -fsSL "${GVISOR_URL}" -o "${tmp}/gvisor.tar.bz2" \
  || die "fetching ${GVISOR_URL} failed"
echo "${RUNSC_SHA512}  ${tmp}/gvisor.tar.bz2" | sha512sum --check --status - \
  || die "sha512 mismatch for ${GVISOR_URL}; expected ${RUNSC_SHA512}"
tar -xjf "${tmp}/gvisor.tar.bz2" -C "${tmp}"
if [ ! -f "${tmp}/runsc" ]; then
  die "tarball does not contain the runsc binary"
fi
if [ ! -f "${tmp}/containerd-shim-runsc-v1" ]; then
  die "tarball does not contain containerd-shim-runsc-v1"
fi

"${SUDO[@]}" mkdir -p "${BIN_DIR}"
"${SUDO[@]}" install -m 0755 "${tmp}/runsc" "${RUNSC_BIN}"
"${SUDO[@]}" install -m 0755 "${tmp}/containerd-shim-runsc-v1" \
  "${BIN_DIR}/containerd-shim-runsc-v1"
say "installed runsc + containerd-shim-runsc-v1 (release-${RUNSC_VERSION}) to ${BIN_DIR}"

changed=0
if [ ! -f "${DAEMON_JSON}" ]; then
  say "creating ${DAEMON_JSON} with the runsc runtime"
  "${SUDO[@]}" mkdir -p "$(dirname "${DAEMON_JSON}")"
  printf '{\n  "runtimes": {\n    "runsc": {\n      "path": "%s"\n    }\n  }\n}\n' \
    "${RUNSC_BIN}" | "${SUDO[@]}" tee "${DAEMON_JSON}" >/dev/null
  changed=1
elif ! command -v jq >/dev/null 2>&1; then
  die "merging ${DAEMON_JSON} needs jq, which is not on PATH; install jq and re-run"
else
  jq -e . "${DAEMON_JSON}" >/dev/null 2>&1 \
    || die "${DAEMON_JSON} is not valid JSON; fix or remove it, then re-run"
  staged="$(jq --arg path "${RUNSC_BIN}" \
    '.runtimes.runsc = {"path": $path}' "${DAEMON_JSON}" | jq -S .)"
  current="$(jq -S . "${DAEMON_JSON}")"
  if [ "${staged}" = "${current}" ]; then
    say "runsc runtime already registered in ${DAEMON_JSON}"
  else
    printf '%s\n' "${staged}" | "${SUDO[@]}" tee "${DAEMON_JSON}" >/dev/null
    say "registered runsc runtime in ${DAEMON_JSON}"
    changed=1
  fi
fi

needs_restart=0
if [ "${changed}" = 1 ]; then
  needs_restart=1
elif ! daemon_offers_runsc; then
  needs_restart=1
fi
if [ "${needs_restart}" != 1 ]; then
  say "docker daemon already offers runsc"
  exit 0
fi

containers="$(docker ps -q 2>/dev/null || true)"
if [ -n "${containers}" ] && [ "${FORCE_GVISOR_RESTART:-0}" != 1 ]; then
  say "docker daemon carries running containers; skipping the restart"
  say "drain them (or export FORCE_GVISOR_RESTART=1), then re-run to activate runsc"
  exit 0
fi

"${SUDO[@]}" systemctl restart docker
say "restarted docker to activate the runsc runtime"
probe
