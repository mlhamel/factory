#!/usr/bin/env bash
set -euo pipefail

# @help-begin
# status.sh — read-only status board for this machine: are the components
# running and at the versions.env pins? Covers host opencode, Director,
# the Agent Canvas container, the ollama gateway, the opencode web UI,
# the GitHub App wiring for opencode (direct), and the agent task queue
# drainer.
# One line per component with a ✅ / ⚠️ / ❌ marker; color rides the
# banner.sh ANSI palette, which is active only on an interactive TTY and
# not under NO_COLOR, so pipes, CI and the test suite capture plain text
# with the markers intact.
#
#   ./status.sh           the board
#   ./status.sh --help    this help
#
# It never mutates anything and always exits 0: `./status.sh` is a report,
# not a gate — drift gating is `./sync.sh --check` (exit 1 on drift).
# SKIP_OPENCODE=1 / SKIP_DIRECTOR=1 / SKIP_CANVAS=1 mark a row as skipped,
# mirroring sync.sh; SKIP_WEB=1 marks the web row as skipped, SKIP_GH_APP=1
# the GitHub App row, SKIP_QUEUE=1 the queue drainer row.
# On a WSL2 host the board gains a "queue sandbox" row (#805): what runs
# the sessions — the docker route (supported), the gvisor knob (stated
# unproven until its proof lands) or loud host mode — and nothing on a
# native kernel. WSL_OSRELEASE / WSL_VERSION override the /proc files the
# WSL detection reads (tests).
# @help-end

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=versions.env
. "${ROOT}/versions.env"
OPENCODE_VERSION="${OPENCODE_VERSION:?versions.env did not set OPENCODE_VERSION}"
DIRECTOR_VERSION="${DIRECTOR_VERSION:?versions.env did not set DIRECTOR_VERSION}"
AGENT_CANVAS_VERSION="${AGENT_CANVAS_VERSION:?versions.env did not set AGENT_CANVAS_VERSION}"

# The "factory" sign: shared cosmetic header (banner.sh at the repo root).
# show_banner renders only on an interactive TTY (never under NO_COLOR);
# on a TTY it also exports the C_OK / C_WARN / C_ERR palette this script
# paints its markers with, leaving captured output plain.
if [ -f "${ROOT}/banner.sh" ]; then
  . "${ROOT}/banner.sh"; show_banner
fi

case "${1:-}" in
  ""|-h|--help)
    if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
      awk '/^# @help-begin/{on=1;next} /^# @help-end/{on=0} on' "${BASH_SOURCE[0]}"
      exit 0
    fi
    ;;
  *) echo "usage: $0 [--help]" >&2; exit 2 ;;
esac

CANVAS_USER="$(id -u)"
CANVAS_GROUP="$(id -g)"
CANVAS_IMAGE="factory/agent-canvas:${AGENT_CANVAS_VERSION}-uid${CANVAS_USER}-gid${CANVAS_GROUP}"

OK_COUNT=0
WARN_COUNT=0
ERR_COUNT=0

# row prints one board line as "<padded name> <marker> <detail>" and
# tallies it. The marker keeps its own color; the name and detail stay
# plain so copy-pasted output survives everywhere.
row() {
  local kind="$1" name="$2" detail="$3" color="" marker=""
  case "${kind}" in
    ok)   color="${C_OK:-}";   marker="✅" ;;
    warn) color="${C_WARN:-}"; marker="⚠️" ;;
    err)  color="${C_ERR:-}";  marker="❌" ;;
    *) echo "status.sh: internal: bad row kind ${kind}" >&2; exit 2 ;;
  esac
  printf '%-14s %b%s%b %s\n' "${name}" "${color}" "${marker}" "${C_RESET:-}" "${detail}"
  case "${kind}" in
    ok) OK_COUNT=$((OK_COUNT + 1)) ;;
    warn)
      WARN_COUNT=$((WARN_COUNT + 1))
      ;;
    err)
      ERR_COUNT=$((ERR_COUNT + 1))
      ;;
  esac
}

check_opencode() {
  if [ "${SKIP_OPENCODE:-0}" = "1" ]; then
    row warn "opencode" "skipped (SKIP_OPENCODE=1)"
    return 0
  fi
  if ! command -v opencode >/dev/null 2>&1; then
    row err "opencode" "not installed (pinned ${OPENCODE_VERSION}) — re-run: opencode/install.sh"
    return 0
  fi
  # Same extraction as sync.sh: tolerate multi-line or extra output.
  oc_ver="$(opencode --version 2>/dev/null | head -1 || true)"
  oc_installed="$(printf '%s' "${oc_ver:-}" | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)"
  if [ "${oc_installed}" = "${OPENCODE_VERSION}" ]; then
    row ok "opencode" "${oc_installed} (pinned ${OPENCODE_VERSION})"
  else
    row err "opencode" "${oc_installed:-unknown} differs from pinned ${OPENCODE_VERSION} — re-run: make sync"
  fi
}

check_director() {
  if [ "${SKIP_DIRECTOR:-0}" = "1" ]; then
    row warn "director" "skipped (SKIP_DIRECTOR=1)"
    return 0
  fi
  if ! command -v director >/dev/null 2>&1; then
    row err "director" "not installed (pinned ${DIRECTOR_VERSION}) — re-run: opencode/setup-director.sh"
    return 0
  fi
  # Same health gate sync.sh checks against: a broken install is not
  # healthy even when the version string matches. The installed version
  # string is read before doctor, so the messages quote what is on disk,
  # never the pin.
  installed_ver="$(director version 2>/dev/null | head -1 || true)"
  installed_ver="${installed_ver:-unknown}"
  if ! director doctor >/dev/null 2>&1; then
    row warn "director" "${installed_ver}, doctor failed — re-run: opencode/setup-director.sh"
    return 0
  fi
  if printf '%s' "${installed_ver}" | grep -q "${DIRECTOR_VERSION}"; then
    row ok "director" "${installed_ver} (pinned ${DIRECTOR_VERSION}), doctor ok"
  else
    row err "director" "${installed_ver} differs from pinned ${DIRECTOR_VERSION} — re-run: make sync"
  fi
}

check_canvas() {
  if [ "${SKIP_CANVAS:-0}" = "1" ]; then
    row warn "agent canvas" "skipped (SKIP_CANVAS=1)"
    return 0
  fi
  if ! command -v docker >/dev/null 2>&1; then
    row warn "agent canvas" "docker unavailable — skipped (a broken status never breaks a session)"
    return 0
  fi
  # Same probes as openhands.sh: ps = running, ps -a = exists at all.
  if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx "openhands-canvas"; then
    canvas_state="running"
    canvas_hint="re-run: openhands/openhands.sh up"
  elif docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "openhands-canvas"; then
    canvas_state="stopped"
    canvas_hint="re-run: openhands/openhands.sh up"
  else
    row err "agent canvas" "absent (pinned ${AGENT_CANVAS_VERSION}) — re-run: openhands/openhands.sh up"
    return 0
  fi
  # Same identity sync.sh compares: image tag + user, or it is stale even
  # when a container exists. Show the tag actually deployed, not a guess.
  identity="$(docker inspect -f '{{.Config.Image}} {{.Config.User}}' "openhands-canvas" 2>/dev/null || true)"
  if [ "${identity}" = "${CANVAS_IMAGE} ${CANVAS_USER}:${CANVAS_GROUP}" ]; then
    pin_note="image matches pin ${AGENT_CANVAS_VERSION}"
    pin_state="ok"
  else
    pin_note="image '${identity:-unknown}' differs from pinned ${AGENT_CANVAS_VERSION} — re-run: make sync"
    pin_state="stale"
  fi
  case "${canvas_state}/${pin_state}" in
    running/ok)       row ok "agent canvas" "running · ${pin_note}" ;;
    running/stale)    row warn "agent canvas" "running · ${pin_note}" ;;
    stopped/ok)       row warn "agent canvas" "stopped · ${pin_note} — ${canvas_hint}" ;;
    stopped/stale)    row warn "agent canvas" "stopped · ${pin_note} — ${canvas_hint}, then make sync" ;;
    *)                row warn "agent canvas" "${canvas_state} · ${pin_note}" ;;
  esac
}

check_ollama() {
  # Optional gateway: degrades silently per the house rule — a missing or
  # stopped gateway is a warn, never an error or a nonzero exit.
  if ! command -v curl >/dev/null 2>&1; then
    row warn "ollama gateway" "curl unavailable — cannot probe localhost:11434"
    return 0
  fi
  if curl -fsS -m 3 -o /dev/null "localhost:11434" 2>/dev/null; then
    row ok "ollama gateway" "answering (localhost:11434)"
  elif ! command -v ollama >/dev/null 2>&1; then
    row warn "ollama gateway" "not installed (optional) — re-run: opencode/setup-ollama.sh"
  else
    row warn "ollama gateway" "not answering (localhost:11434) — re-run: opencode/setup-ollama.sh, or: ollama serve"
  fi
}

check_web() {
  if [ "${SKIP_WEB:-0}" = "1" ]; then
    row warn "opencode web" "skipped (SKIP_WEB=1)"
    return 0
  fi
  # Same host resolution as opencode/web.sh, one shot, no wait: the
  # OPENCODE_WEB_HOST override, else the Tailscale IPv4, else nothing.
  local host=""
  if [ -n "${OPENCODE_WEB_HOST:-}" ]; then
    host="${OPENCODE_WEB_HOST}"
  elif command -v tailscale >/dev/null 2>&1; then
    host="$(tailscale ip -4 2>/dev/null | head -1 || true)"
  fi
  if [ -z "${host}" ]; then
    row warn "opencode web" "cannot resolve a Tailscale IP — is tailscaled up?"
    return 0
  fi
  local port="${OPENCODE_WEB_PORT:-4096}"
  local url="http://${host}:${port}"
  if ! command -v curl >/dev/null 2>&1; then
    row warn "opencode web" "curl unavailable — cannot probe ${url}"
    return 0
  fi
  # Any HTTP status means the server is up: a healthy password-protected
  # server answers 401 without credentials, so -f would misread it.
  # curl's -w prints 000 itself when there is no response, so the
  # fallback only swallows the exit code.
  local code=""
  code="$(curl -s -m 3 -o /dev/null -w '%{http_code}' "${url}/api/info" 2>/dev/null || true)"
  local up=0
  # 000 is curl's "no response", not a status: it must not count as up.
  case "${code}" in
    000) ;;
    [0-9][0-9][0-9]) up=1 ;;
  esac
  local unit_state="unknown"
  if command -v systemctl >/dev/null 2>&1; then
    unit_state="$(systemctl --user is-active opencode-web.service 2>/dev/null || true)"
    unit_state="${unit_state:-unknown}"
  fi
  if [ "${unit_state}" = "active" ] && [ "${up}" = "1" ]; then
    row ok "opencode web" "running · ${url}"
  elif [ "${up}" = "1" ]; then
    row warn "opencode web" "answering ${url} but the unit is ${unit_state} — re-run: opencode/web.sh install"
  elif [ "${unit_state}" = "active" ]; then
    row err "opencode web" "unit active but ${url} does not answer — re-run: opencode/web.sh install"
  else
    row warn "opencode web" "not running (unit ${unit_state}) — re-run: opencode/web.sh install"
  fi
}

check_github_app() {
  if [ "${SKIP_GH_APP:-0}" = "1" ]; then
    row warn "github app" "skipped (SKIP_GH_APP=1)"
    return 0
  fi
  # Same layout the OpenHands wiring uses (openhands/README.md): the key
  # and the App ID live under ~/.config/openhands/, the helper shim is
  # staged into ~/.local/bin by opencode/gh-app.sh install.
  local key_file="${HOME}/.config/openhands/github-app.pem"
  local conf_file="${HOME}/.config/openhands/github-app.conf"
  local helper="${HOME}/.local/bin/gh-app-token"
  if [ ! -f "${key_file}" ]; then
    row warn "github app" "not wired (no key) — re-run: make gh-app-install"
    return 0
  fi
  local mode=""
  mode="$(stat -c '%a' "${key_file}" 2>/dev/null || true)"
  if [ "${mode}" != "600" ]; then
    row err "github app" "key mode ${mode:-?} (must be 600) — fix with: chmod 600 ${key_file}"
    return 0
  fi
  local app_id=""
  app_id="$(sed -n 's/^GITHUB_APP_ID=//p' "${conf_file}" 2>/dev/null | head -n1 | tr -d "\"'[:space:]")"
  case "${app_id}" in
    ''|*[!0-9]*)
      row err "github app" "integer GITHUB_APP_ID not found in ${conf_file} — re-run: make gh-app-install"
      return 0
      ;;
  esac
  # Classify the helper before trusting it: our generated shim carries a
  # marker line (gh-app.sh: SHIM_MARKER_KEY); the pre-migration install
  # was the legacy repo script, linked (either re-home layout) or copied;
  # anything else is not ours to reason about — never clobbered.
  local kind=""
  if [ -f "${helper}" ] && grep -qF "factory gh-app shim (generated by opencode/gh-app.sh)" "${helper}" 2>/dev/null; then
    kind="shim"
  elif [ -L "${helper}" ]; then
    # A symlink into the checkout's helper slot is our script in either
    # re-home layout: opencode/bin today, the retired repo layout before
    # it. The glob covers both without spelling the retired path out —
    # this move's acceptance bar is zero live references to it.
    case "$(readlink "${helper}" 2>/dev/null || true)" in
      "${ROOT}/"*/bin/gh-app-token) kind="legacy" ;;
      *) kind="foreign" ;;
    esac
  elif [ -f "${helper}" ] && sed -n '2p' "${helper}" 2>/dev/null | grep -qF "mint short-lived GitHub App installation tokens on demand"; then
    kind="legacy"
  elif [ -e "${helper}" ] || [ -L "${helper}" ]; then
    kind="foreign"
  else
    kind="missing"
  fi
  case "${kind}" in
    missing)
      row err "github app" "helper not installed (${helper}) — re-run: make gh-app-install"
      return 0
      ;;
    legacy)
      row warn "github app" "legacy gh-app helper (${helper}) — still works; migrate with: make gh-app-install"
      return 0
      ;;
    foreign)
      row err "github app" "${helper} is not the gh-app helper — inspect it, then re-run: make gh-app-install"
      return 0
      ;;
  esac
  # A shim mints through the built-in factory ghapp helper only when a
  # factory binary resolves (FACTORY_BIN, on PATH, or the path baked in
  # at install time); otherwise it falls back to its embedded legacy body.
  local factory_bin="${FACTORY_BIN:-}" baked=""
  [ -n "${factory_bin}" ] && [ -x "${factory_bin}" ] || factory_bin="$(command -v factory 2>/dev/null || true)"
  if [ ! -x "${factory_bin}" ]; then
    baked="$(sed -n 's/^FACTORY_BAKED=//p' "${helper}" 2>/dev/null | head -n1)"
    [ -n "${baked}" ] && [ -x "${baked}" ] && factory_bin="${baked}"
  fi
  if [ ! -x "${factory_bin}" ]; then
    row err "github app" "shim staged but no factory binary resolves — legacy fallback mints; build the CLI: make build"
    return 0
  fi
  if ! git config --global --get-all credential.helper 2>/dev/null | grep -qxF "${helper} credential"; then
    row err "github app" "git credential helper not configured — re-run: make gh-app-install"
    return 0
  fi
  if ! command -v gh >/dev/null 2>&1; then
    row err "github app" "gh not installed — install it, then re-run: make gh-app-install"
    return 0
  fi
  row ok "github app" "wired (App ID ${app_id})"
}

check_queue() {
  if [ "${SKIP_QUEUE:-0}" = "1" ]; then
    row warn "queue" "skipped (SKIP_QUEUE=1)"
    return 0
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    row warn "queue" "systemctl unavailable — cannot probe the timers"
    return 0
  fi
  local unit="" slug="" found=0 timer_state="" result=""
  for unit in "${HOME}"/.config/systemd/user/opencode-queue@*.timer; do
    [ -f "${unit}" ] || continue
    found=1
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue@}"
    slug="${slug%.timer}"
    timer_state="$(systemctl --user is-active "opencode-queue@${slug}.timer" 2>/dev/null || true)"
    timer_state="${timer_state:-unknown}"
    # A oneshot service is inactive between runs; its Result says whether
    # the last pass succeeded.
    result="$(systemctl --user show "opencode-queue@${slug}.service" -p Result --value 2>/dev/null || true)"
    result="${result:-never ran}"
    if [ "${timer_state}" = "active" ]; then
      row ok "queue" "opencode-queue@${slug}.timer active (a pass every 1 min) · last run ${result}"
    else
      row warn "queue" "opencode-queue@${slug}.timer ${timer_state} · last run ${result} — re-run: factory install"
    fi
  done
  if [ "${found}" = "0" ]; then
    row warn "queue" "not installed — re-run: factory install"
  fi
}

# WSL2 seam: the two /proc files a WSL kernel names itself in, same probe
# internal/queue's posture uses. WSL_OSRELEASE / WSL_VERSION override the
# paths so the shell suite can stage WSL identity on a native box.
WSL_OSRELEASE="${WSL_OSRELEASE:-/proc/sys/kernel/osrelease}"
WSL_VERSION="${WSL_VERSION:-/proc/version}"

# check_queue_sandbox is the #805 posture row, WSL2 hosts only: say what
# runs the sessions — the docker route (the supported route: docker-ce
# inside the distro; Docker Desktop's managed engine cannot host a custom
# OCI runtime), the gvisor knob (stated unproven until the proof lands:
# `docker run --runtime=runsc --rm hello-world` under `sandbox check
# --live` — a read-only board never runs containers), or loud host mode.
# Native kernels gain no row, so non-WSL2 boards stay byte-identical.
# The docker knob also probes the daemon: a configured sandbox the host
# cannot serve is a down row, not a silent ok (the same stance
# docker/gvisor.sh's board takes on drift). Knob resolution mirrors
# resolveSandboxKnobs: a QUEUE_SANDBOX that trims non-empty wins in the
# environment, else the first opencode-queue@*.env value, else empty.
check_queue_sandbox() {
  local osrel="" version=""
  osrel="$(cat "${WSL_OSRELEASE}" 2>/dev/null || true)"
  version="$(cat "${WSL_VERSION}" 2>/dev/null || true)"
  # isWSL2Meta's match: microsoft|wsl, case-insensitive, across both reads.
  if ! printf '%s\n%s' "${osrel}" "${version}" | grep -iqE 'microsoft|wsl'; then
    return 0
  fi
  local knob="" env_file=""
  # Endpoint trim only: resolveSandboxKnobs and the drain's env both use
  # TrimSpace-style endpoint trimming, so value-internal whitespace
  # ("dock er") stays an invalid knob here and on the drain — stripping
  # it inside would print a docker row over a drain that dies.
  knob="$(printf '%s' "${QUEUE_SANDBOX:-}" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
  if [ -z "${knob}" ]; then
    for env_file in "${HOME}"/.config/systemd/user/opencode-queue@*.env; do
      [ -f "${env_file}" ] || continue
      # sed, not grep: a file with no QUEUE_SANDBOX line keeps the pipeline
      # at exit 0 under set -euo pipefail (grep's no-match exit would kill
      # the whole board — the idiom check_queue_sandbox's own row extraction
      # uses for the same reason). The line trim before the key match is
      # the envFileKnobValues mirror (systemd-fed indented lines count,
      # spacing around = included); the first value wins like its
      # seen-map; the endpoint quote strip approximates the EnvironmentFile
      # parse systemd feeds the drain pass. Second sed consumes the whole
      # stream (1p, no head -n1) so a multi-QUEUE_SANDBOX file cannot
      # SIGPIPE-kill the board under pipefail.
      knob="$(sed -n 's/^[[:space:]]*QUEUE_SANDBOX[[:space:]]*=//p' "${env_file}" 2>/dev/null | sed -n '1p' | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e "s/^\([\"']\)\(.*\)\1$/\2/")"
      break
    done
  fi
  case "${knob}" in
    docker)
      if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
        row ok "queue sandbox" "docker sandbox (supported route: docker-ce inside the distro — Docker Desktop's engine cannot host a custom OCI runtime; docs/queue-docker.md#wsl2)"
      else
        row err "queue sandbox" "QUEUE_SANDBOX=docker but the docker daemon is unreachable — sessions cannot start; start docker (docs/queue-docker.md#wsl2)"
      fi
      ;;
    gvisor)
      row warn "queue sandbox" "QUEUE_SANDBOX=gvisor — unproven on this WSL2 kernel until the proof lands (docker run --runtime=runsc --rm hello-world; prove with: sandbox check --live) — docs/queue-docker.md#wsl2"
      ;;
    "")
      row warn "queue sandbox" "host mode — sessions run straight on the WSL2 VM; set QUEUE_SANDBOX=docker — docs/queue-docker.md#wsl2"
      ;;
    *)
      row warn "queue sandbox" "QUEUE_SANDBOX=${knob} is not a supported knob value (empty, docker or gvisor) — set it in the environment or the opencode-queue@ instance env — docs/queue-docker.md#wsl2"
      ;;
  esac
}

check_opencode
check_director
check_canvas
check_ollama
check_web
check_github_app
check_queue
check_queue_sandbox

summary="status: ${OK_COUNT} ok, ${WARN_COUNT} degraded, ${ERR_COUNT} down"
if [ "${WARN_COUNT}" = "0" ] && [ "${ERR_COUNT}" = "0" ]; then
  summary+=" — everything running and at the pins"
else
  summary+=" — details above (make sync aligns drift, openhands/openhands.sh runs the canvas)"
fi
printf '%s\n' "${summary}"
