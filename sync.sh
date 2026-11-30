#!/usr/bin/env bash
set -euo pipefail

# sync.sh — bring the machine to the pins in versions.env, one command:
# host opencode, Director, the Agent Canvas, and the opencode web UI when
# it is installed. Reports each component, then fixes only what drifts
# (safe to re-run; skip any component with SKIP_OPENCODE=1 /
# SKIP_DIRECTOR=1 / SKIP_CANVAS=1 / SKIP_WEB=1). --check is report-only:
# exit 1 on any drift, nothing is installed.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=versions.env
. "${ROOT}/versions.env"
OPENCODE_VERSION="${OPENCODE_VERSION:?versions.env did not set OPENCODE_VERSION}"
DIRECTOR_VERSION="${DIRECTOR_VERSION:?versions.env did not set DIRECTOR_VERSION}"
AGENT_CANVAS_VERSION="${AGENT_CANVAS_VERSION:?versions.env did not set AGENT_CANVAS_VERSION}"

# The "factory" sign: shared cosmetic header (banner.sh at the repo root).
if [ -f "${ROOT}/banner.sh" ]; then
  . "${ROOT}/banner.sh"; show_banner
fi

case "${1:-}" in
  ""|--check) ;;
  *) echo "usage: $0 [--check]" >&2; exit 2 ;;
esac

CANVAS_USER="$(id -u)"
CANVAS_GROUP="$(id -g)"
CANVAS_IMAGE="factory/agent-canvas:${AGENT_CANVAS_VERSION}-uid${CANVAS_USER}-gid${CANVAS_GROUP}"

WEB_UNIT_FILE="${HOME}/.config/systemd/user/opencode-web.service"
WEB_TEMPLATE="${ROOT}/opencode/opencode-web.service"

check_opencode() {
  DRIFT_OC=0
  if [ "${SKIP_OPENCODE:-0}" = "1" ]; then
    echo "[opencode] SKIP_OPENCODE=1 — skipping"
    return 0
  fi
  if ! command -v opencode >/dev/null 2>&1; then
    echo "[opencode] drift: not installed (pinned ${OPENCODE_VERSION})"
    DRIFT_OC=1
    return 0
  fi
  oc_ver="$(opencode --version 2>/dev/null | head -1 || true)"
  oc_installed="$(printf '%s' "${oc_ver:-}" | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)"
  if [ "${oc_installed}" = "${OPENCODE_VERSION}" ]; then
    echo "[opencode] aligned: ${oc_installed}"
  else
    echo "[opencode] drift: ${oc_installed:-unknown} differs from pinned ${OPENCODE_VERSION}"
    DRIFT_OC=1
  fi
}

check_director() {
  DRIFT_DIRECTOR=0
  if [ "${SKIP_DIRECTOR:-0}" = "1" ]; then
    echo "[director] SKIP_DIRECTOR=1 — skipping"
    return 0
  fi
  if ! command -v director >/dev/null 2>&1; then
    echo "[director] drift: not installed (pinned ${DIRECTOR_VERSION})"
    DRIFT_DIRECTOR=1
    return 0
  fi
  # Same health gate setup-director.sh installs against: a broken install
  # is drift even when the version string matches.
  if ! director doctor >/dev/null 2>&1; then
    echo "[director] drift: doctor failed (pinned ${DIRECTOR_VERSION})"
    DRIFT_DIRECTOR=1
    return 0
  fi
  installed_ver="$(director version 2>/dev/null || echo unknown)"
  case "${installed_ver}" in
    *"${DIRECTOR_VERSION}"*) echo "[director] aligned: ${installed_ver}" ;;
    *) echo "[director] drift: ${installed_ver} differs from pinned ${DIRECTOR_VERSION}"; DRIFT_DIRECTOR=1 ;;
  esac
}

check_canvas() {
  DRIFT_CANVAS=0
  if [ "${SKIP_CANVAS:-0}" = "1" ]; then
    echo "[canvas] SKIP_CANVAS=1 — skipping"
    return 0
  fi
  if ! command -v docker >/dev/null 2>&1; then
    echo "[canvas] SKIP docker not available — skipping (a broken sync never breaks a session)"
    return 0
  fi
  if ! docker ps -a --format '{{.Names}}' | grep -qx "openhands-canvas"; then
    echo "[canvas] drift: no openhands-canvas container (expected image ${CANVAS_IMAGE})"
    DRIFT_CANVAS=1
    return 0
  fi
  existing="$(docker inspect -f '{{.Config.Image}} {{.Config.User}}' "openhands-canvas" 2>/dev/null || true)"
  if [ "${existing}" = "${CANVAS_IMAGE} ${CANVAS_USER}:${CANVAS_GROUP}" ]; then
    echo "[canvas] aligned: ${existing}"
  else
    echo "[canvas] drift: container is '${existing:-unknown}', expected '${CANVAS_IMAGE} ${CANVAS_USER}:${CANVAS_GROUP}'"
    DRIFT_CANVAS=1
  fi
}

fix_opencode() {
  echo "[opencode] aligning to ${OPENCODE_VERSION} (FORCE_OPENCODE=1; isolated from the other components)..."
  SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 FORCE_OPENCODE=1 bash "${ROOT}/setup.sh"
}

fix_director() {
  echo "[director] aligning to ${DIRECTOR_VERSION} (FORCE_DIRECTOR=1)..."
  SKIP_OPENCODE=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 FORCE_DIRECTOR=1 bash "${ROOT}/setup.sh"
}

fix_canvas() {
  if docker ps -a --format '{{.Names}}' | grep -qx "openhands-canvas"; then
    echo "[canvas] aligning: recreating the container from the pinned image (restart)..."
    bash "${ROOT}/openhands/openhands.sh" restart
  else
    echo "[canvas] aligning: no container, bringing the Canvas up..."
    bash "${ROOT}/openhands/openhands.sh" up
  fi
}

check_web() {
  DRIFT_WEB=0
  if [ "${SKIP_WEB:-0}" = "1" ]; then
    echo "[web] SKIP_WEB=1 — skipping"
    return 0
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "[web] SKIP systemctl not available — skipping (a broken sync never breaks a session)"
    return 0
  fi
  if [ ! -f "${WEB_UNIT_FILE}" ]; then
    echo "[web] SKIP not installed — skipping (run: make web-install)"
    return 0
  fi
  # Same substitution web.sh install applies: the installed unit must
  # match the repo template with @FACTORY_ROOT@ replaced by this repo.
  if ! diff -q <(sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${WEB_TEMPLATE}") "${WEB_UNIT_FILE}" >/dev/null 2>&1; then
    echo "[web] drift: unit differs from the repo template"
    DRIFT_WEB=1
    return 0
  fi
  if [ "$(systemctl --user is-active opencode-web.service 2>/dev/null || true)" != "active" ]; then
    echo "[web] drift: service not running"
    DRIFT_WEB=1
    return 0
  fi
  # The service runs the binary it started with: an opencode realignment
  # leaves it on the old binary until it is restarted.
  if [ "${DRIFT_OC:-0}" = "1" ]; then
    echo "[web] drift: opencode drifted — the service runs the old binary until restarted"
    DRIFT_WEB=1
    return 0
  fi
  echo "[web] aligned: service active"
}

fix_web() {
  # A hand-edited unit is overwritten — the template is the source of
  # truth, same substitution as web.sh install.
  if ! diff -q <(sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${WEB_TEMPLATE}") "${WEB_UNIT_FILE}" >/dev/null 2>&1; then
    echo "[web] aligning: refreshing the unit from the repo template..."
    sed "s|@FACTORY_ROOT@|${ROOT//&/\\&}|g" "${WEB_TEMPLATE}" > "${WEB_UNIT_FILE}"
    systemctl --user daemon-reload
  fi
  echo "[web] aligning: restarting the service..."
  systemctl --user restart opencode-web.service
}

check_all() {
  check_opencode
  check_director
  check_canvas
  check_web
  if [ "${DRIFT_OC}" = "1" ] || [ "${DRIFT_DIRECTOR}" = "1" ] || [ "${DRIFT_CANVAS}" = "1" ] || [ "${DRIFT_WEB}" = "1" ]; then
    return 1
  fi
  return 0
}

if ! check_all; then
  if [ "${1:-}" = "--check" ]; then
    echo "sync --check: drift detected (no fixes applied; re-run make sync to align)" >&2
    exit 1
  fi
  if [ "${DRIFT_OC}" = "1" ]; then fix_opencode; fi
  if [ "${DRIFT_DIRECTOR}" = "1" ]; then fix_director; fi
  if [ "${DRIFT_CANVAS}" = "1" ]; then fix_canvas; fi
  if [ "${DRIFT_WEB}" = "1" ]; then fix_web; fi
  echo "re-checking after the fixes..."
  if ! check_all; then
    echo "sync: components are still drifting after the fixes" >&2
    exit 1
  fi
fi

echo "sync: all components at the pinned versions (open ${OPENCODE_VERSION} / director ${DIRECTOR_VERSION} / canvas ${AGENT_CANVAS_VERSION})"
