#!/usr/bin/env bash
set -euo pipefail

# gvisor.sh — idempotent provisioning of the gVisor (runsc) runtime, the
# belt-and-suspenders sandbox behind QUEUE_SANDBOX=gvisor. The version pin
# and the sha512 live in versions.env (RUNSC_VERSION / RUNSC_SHA512); this
# script never hardcodes them.
#
#   sudo docker/gvisor.sh    # fetch, verify, install, register, restart
#   docker/gvisor.sh status  # read-only status board (issue #651); the
#                            # operator-side view of pins, installed runsc,
#                            # daemon registration and per-instance sandbox
#                            # knobs. Exits 0 unless --check gates drift.
#
# Safe to re-run: an aligned install (pinned runsc binary on disk, the
# complete-install marker it writes after landing everything including
# the gvisor-bin/ companion sidecar, and the runtime visible to the
# docker daemon) short-circuits. The daemon is restarted only when the
# registration changed and `docker ps -q` is empty
# (FORCE_GVISOR_RESTART=1 overrides the emptiness guard) — the daemon
# carries production containers that want an orderly drain first.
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
INSTALL_MARKER="${BIN_DIR}/.factory-gvisor-installed"

SUDO=()
[ "$(id -u)" != 0 ] && SUDO=(sudo)

GVISOR_URL="https://storage.googleapis.com/gvisor/releases/release/${RUNSC_VERSION:-}/x86_64/gvisor.tar.bz2"

say() { echo "[gvisor] $*"; }
die() { echo "[gvisor] ERROR: $*" >&2; exit 1; }

daemon_runtime_info() {
  docker info 2>/dev/null || true
}

runsc_reports_pinned() {
  [ -x "${RUNSC_BIN}" ] || return 1
  # A versions.env that forgot the pins can never certify an alignment:
  # without this guard the grep below both dies under set -u (the status
  # board must stay alive to report the pin gap) and would greet any
  # reporting binary as "pinned" to an empty pin.
  [ -n "${RUNSC_VERSION:-}" ] || return 1
  local out
  out="$("${RUNSC_BIN}" version 2>/dev/null || true)"
  printf '%s' "${out}" | grep -q "release-${RUNSC_VERSION}"
}

daemon_offers_runsc() {
  printf '%s' "$(daemon_runtime_info)" | grep -q "runsc"
}

# A pinned runsc reporting its version is not proof of a complete
# install: since release-20261207.3 the tarball also carries a
# gvisor-bin/ directory of companion binaries that runsc requires next
# to itself (gvisor_sentry first). Without them every container start
# dies with "sidecar gvisor_sentry not usable" — the docker CLI exits
# 127 — while `runsc version` keeps reporting the pin. The install
# marker below is written only after everything is in place, so a
# half-install (binaries landed, companions missing, exactly the state
# the run of 2026-12-10 left on the queue machine) is never aligned.
install_marker_current() {
  [ -f "${INSTALL_MARKER}" ] || return 1
  # Same pins-absent stance as runsc_reports_pinned: without the pin the
  # marker cannot certify a current install, and the grep below would
  # otherwise abort under set -u inside the status board.
  [ -n "${RUNSC_VERSION:-}" ] || return 1
  grep -qsx "release-${RUNSC_VERSION}" "${INSTALL_MARKER}"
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

# --- status verb (#651): the operator-side, read-only sandbox board ---------

GVISOR_STATUS_DRIFT=0

status_line() {
  local state="$1" text="$2"
  if [ "${state}" = "aligned" ]; then
    printf '[gvisor] aligned %s\n' "${text}"
  else
    GVISOR_STATUS_DRIFT=1
    printf '[gvisor] drift   %s\n' "${text}"
  fi
}

# env_file_value KEY FILE — the value of the first KEY=… line, empty when
# the knob is unset. awk keeps it one command: a sed|head pipeline breaks
# under pipefail when the file carries a single match.
env_file_value() {
  awk -v key="$1" '$0 ~ "^"key"=" {sub("^"key"=", ""); print; exit}' "$2"
}

gvisor_status() {
  local check=0 arg
  for arg in "$@"; do
    case "${arg}" in
      --check) check=1 ;;
      *) die "status: unknown argument ${arg} (supported: status [--check])" ;;
    esac
  done

  # pins: the versions.env pins are the board's reference point. They never
  # drift by themselves — drift here only marks a pin the file forgot.
  if [ -n "${RUNSC_VERSION:-}" ]; then
    status_line aligned "pins: RUNSC_VERSION=${RUNSC_VERSION}"
  else
    status_line drift "pins: RUNSC_VERSION absent from versions.env"
  fi
  if [ -n "${RUNSC_SHA512:-}" ]; then
    status_line aligned "pins: RUNSC_SHA512=${RUNSC_SHA512}"
  else
    status_line drift "pins: RUNSC_SHA512 absent from versions.env"
  fi

  # host: the installed runsc, the completeness marker and PATH presence.
  # report-pinned verdict follows runsc_reports_pinned: a binary reporting
  # some other release is drift, not aligned.
  local ver path_hit
  if [ -x "${RUNSC_BIN}" ]; then
    ver="$("${RUNSC_BIN}" version 2>/dev/null | head -n 1 || true)"
    if runsc_reports_pinned; then
      status_line aligned "host: installed runsc ${ver:-reports nothing} (${RUNSC_BIN})"
    else
      status_line drift "host: installed runsc not at the pin: ${ver:-no output} (${RUNSC_BIN})"
    fi
  else
    status_line drift "host: installed runsc missing (${RUNSC_BIN})"
  fi
  if install_marker_current; then
    status_line aligned "host: complete-install marker at ${INSTALL_MARKER}"
  else
    status_line drift "host: complete-install marker missing or stale (${INSTALL_MARKER})"
  fi
  path_hit="$(command -v runsc 2>/dev/null || true)"
  if [ -n "${path_hit}" ]; then
    status_line aligned "host: runsc on PATH at ${path_hit}"
  else
    status_line drift "host: runsc not on PATH"
  fi

  # daemon: what `docker info` actually lists, then what daemon.json says.
  if daemon_offers_runsc; then
    status_line aligned "daemon: docker info lists the runsc runtime"
  elif docker info >/dev/null 2>&1; then
    status_line drift "daemon: docker info does not list the runsc runtime"
  else
    status_line drift "daemon: docker daemon unreachable (docker info failed)"
  fi

  local json_flat registered
  if [ ! -f "${DAEMON_JSON}" ]; then
    status_line drift "daemon: ${DAEMON_JSON} absent"
  elif [ ! -r "${DAEMON_JSON}" ]; then
    status_line drift "daemon: ${DAEMON_JSON} present but not readable"
  elif command -v jq >/dev/null 2>&1 && ! jq -e . "${DAEMON_JSON}" >/dev/null 2>&1; then
    status_line drift "daemon: ${DAEMON_JSON} is not valid JSON"
  else
    # Present and readable (jq-valid too, when jq is around). The content
    # line is informational truth and never drifts; the registered-path
    # line below carries the verdict. Without jq the check is shallow —
    # the same conservative stance gvisor.sh's install takes.
    if command -v jq >/dev/null 2>&1; then
      json_flat="$(jq -S -c . "${DAEMON_JSON}" 2>/dev/null || true)"
      registered="$(jq -r '.runtimes.runsc.path // empty' "${DAEMON_JSON}" 2>/dev/null || true)"
    else
      json_flat="$(tr '\n\r\t' '   ' <"${DAEMON_JSON}" | tr -s ' ' || true)"
      registered=""
    fi
    status_line aligned "daemon: ${DAEMON_JSON}: ${json_flat:-empty}"
    if command -v jq >/dev/null 2>&1; then
      if [ "${registered}" = "${RUNSC_BIN}" ]; then
        status_line aligned "daemon: ${DAEMON_JSON} registers the pinned runsc"
      else
        status_line drift "daemon: ${DAEMON_JSON} does not register the pinned runsc (path: ${registered:-none})"
      fi
    elif grep -q '"runsc"' "${DAEMON_JSON}"; then
      status_line aligned "daemon: ${DAEMON_JSON} mentions runsc (jq absent: path not verified)"
    else
      status_line drift "daemon: ${DAEMON_JSON} does not mention runsc (jq absent)"
    fi
  fi

  # daemon load: a running-container count, pure observation.
  if docker ps -q >/dev/null 2>&1; then
    status_line aligned "load: $(docker ps -q 2>/dev/null | wc -l || true) running containers"
  else
    status_line aligned "load: 0 running containers (docker ps -q failed; daemon unreachable)"
  fi

  # instances: every queue drainer EnvironmentFile with its sandbox knobs
  # (empty = unset). Unset knobs always align — the instance demands no
  # sandbox. Set knobs align only when the daemon can actually serve the
  # sandbox, the same conjunction gvisor.sh's fast path accepts; they drift
  # while they point at a sandbox the host cannot honour.
  local env_file slug sandbox runtime usable
  if runsc_reports_pinned && install_marker_current && daemon_offers_runsc; then
    usable=1
  else
    usable=0
  fi
  for env_file in "${HOME}/.config/systemd/user/"opencode-queue@*.env; do
    [ -e "${env_file}" ] || continue
    slug="$(basename "${env_file}" .env)"
    slug="${slug#opencode-queue@}"
    if [ ! -r "${env_file}" ]; then
      status_line drift "instances: ${slug} env file not readable"
      continue
    fi
    sandbox="$(env_file_value QUEUE_SANDBOX "${env_file}")"
    runtime="$(env_file_value QUEUE_DOCKER_RUNTIME "${env_file}")"
    if [ "${usable}" = 1 ]; then
      status_line aligned "instances: ${slug} QUEUE_SANDBOX=${sandbox:-unset} QUEUE_DOCKER_RUNTIME=${runtime:-unset}"
    elif [ -n "${sandbox}" ] || [ -n "${runtime}" ]; then
      status_line drift "instances: ${slug} QUEUE_SANDBOX=${sandbox:-unset} QUEUE_DOCKER_RUNTIME=${runtime:-unset} (sandbox demand unmet: runsc missing or unregistered)"
    else
      status_line aligned "instances: ${slug} QUEUE_SANDBOX=unset QUEUE_DOCKER_RUNTIME=unset"
    fi
  done

  # Plain status always exits 0 — the report is the deliverable. --check
  # turns the board into a scriptable gate: any drift line above fails.
  if [ "${check}" = 1 ] && [ "${GVISOR_STATUS_DRIFT}" = 1 ]; then
    return 1
  fi
  return 0
}

if [ "${1:-}" = "status" ]; then
  shift
  if gvisor_status "$@"; then
    exit 0
  else
    exit 1
  fi
fi

if runsc_reports_pinned && install_marker_current && daemon_offers_runsc; then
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
if [ -d "${tmp}/gvisor-bin" ]; then
  "${SUDO[@]}" mkdir -p "${BIN_DIR}/gvisor-bin"
  for companion in "${tmp}/gvisor-bin"/*; do
    [ -f "${companion}" ] || continue
    "${SUDO[@]}" install -m 0755 "${companion}" \
      "${BIN_DIR}/gvisor-bin/$(basename "${companion}")"
  done
  say "installed gvisor-bin/ companions to ${BIN_DIR}/gvisor-bin"
fi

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

# The marker lands only here — binaries, companions and registration all
# settled — so a run that dies anywhere above (a corrupt daemon.json, a
# failed merge) leaves no certificate behind and the next run redoes the
# whole install.
printf 'release-%s\n' "${RUNSC_VERSION}" | \
  "${SUDO[@]}" tee "${INSTALL_MARKER}" >/dev/null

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
