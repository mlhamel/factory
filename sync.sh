#!/usr/bin/env bash
set -euo pipefail

# sync.sh — bring the machine to the pins in versions.env, one command:
# host opencode, Director, the Agent Canvas, the Docker session images,
# the opencode web UI when it is installed, and the queue drainer when
# it is installed. gVisor (runsc) joins the report when it is in scope:
# already provisioned, or opted in by a queue instance's env file
# (QUEUE_SANDBOX=gvisor) — silent otherwise. Reports each component,
# then fixes only what drifts (safe to re-run; skip any component with
# SKIP_OPENCODE=1 / SKIP_DIRECTOR=1 / SKIP_CANVAS=1 / SKIP_IMAGES=1 /
# SKIP_WEB=1 / SKIP_QUEUE=1 / SKIP_GVISOR=1). --check is report-only:
# exit 1 on any drift, nothing is installed.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=versions.env
. "${ROOT}/versions.env"
OPENCODE_VERSION="${OPENCODE_VERSION:?versions.env did not set OPENCODE_VERSION}"
DIRECTOR_VERSION="${DIRECTOR_VERSION:?versions.env did not set DIRECTOR_VERSION}"
AGENT_CANVAS_VERSION="${AGENT_CANVAS_VERSION:?versions.env did not set AGENT_CANVAS_VERSION}"

# The content hash inside an image stamp comes from the same helper
# docker/build.sh stamps with — reader and writer only agree when they
# hash the same inputs the same way (#1023), so the file is sourced,
# never copied. Sourced guarded: sync also runs from copies that ship
# without the docker/ tree (the shell suite's director fixtures stage
# sync.sh alone), and check_images treats a missing helper exactly like
# a missing hash tool — content falls back to unverified, noted. The
# writer has no such tier: docker/build.sh still requires the sibling,
# because a stamp written without the real inputs would be a lie.
# shellcheck source=docker/image-hash.sh
if [ -f "${ROOT}/docker/image-hash.sh" ]; then
  . "${ROOT}/docker/image-hash.sh"
fi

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

# The queue drainer's unit templates are embedded in the factory
# binary; the repo files under internal/queue/templates are the
# source of truth for make sync too (same three-placeholder
# substitution per instance — @FACTORY_ROOT@, @SELF_BIN@ and
# @STATE_ROOT@, below). One instance per repo: opencode-queue@<slug>.
QUEUE_TEMPLATES="${ROOT}/internal/queue/templates"
QUEUE_RESPOND_TEMPLATE="${ROOT}/internal/queue/templates/opencode-queue-respond@.service"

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
  local doctor_output
  if ! doctor_output="$(director doctor 2>&1)"; then
    echo "[director] drift: doctor failed (pinned ${DIRECTOR_VERSION})"
    printf '%s\n' "${doctor_output}"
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
  SKIP_DIRECTOR=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 SKIP_GO=1 FORCE_OPENCODE=1 bash "${ROOT}/setup.sh"
}

fix_director() {
  echo "[director] aligning to ${DIRECTOR_VERSION} (FORCE_DIRECTOR=1)..."
  SKIP_OPENCODE=1 SKIP_PACKAGES=1 SKIP_OLLAMA=1 SKIP_GO=1 FORCE_DIRECTOR=1 bash "${ROOT}/setup.sh"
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

# check_images converges the Docker session images to the versions.env
# pin (issue #647): docker/session-run.sh runs factory-queue-<repo>:<tag>
# with the tag derived from the pin (#644), but building was manual-only
# (make docker-build) — a pin bump used to leave the next drain pass
# failing at docker run with a missing image. docker/build.sh stamps
# every tag it built under the state root (${HOME}/.local/share/factory/
# docker — machine-global, like the images themselves; see that file's
# header), one file per layer: base and this repo's layer (REPO, default
# factory, the same knob docker/build.sh takes). Each stamp line reads
# "<pin> <content-hash>" (#1023): the hash runs over the layer's own
# Dockerfile plus docker/build.sh and .dockerignore — docker/image-hash.sh,
# the same helper the writer sources — so a merged Dockerfile change
# marks exactly its layer drifted even with the pin untouched (base is
# keyed on docker/base.Dockerfile, <repo> on its projects/<repo>.Dockerfile).
# An image is drifted when its stamp's pin differs from the versions.env
# pin (the pin moved since the last build), when the stamp is missing
# (never built for this machine), when the stamp sits at the pin but its
# content hash differs (the layer's content moved, #1023 — pin-only
# stamps from older builds read as hash-less and drift the same way on
# a host with a hash tool, one migration rebuild; on the no-hash
# fallback below they read aligned-unverifiable and stay put until a
# hash-capable sync runs), or when the image is gone while its
# stamp still matches (docker rmi / daemon GC). A stamp at the pin and
# content with the image present is a fast no-op: no docker build call
# anywhere on the unchanged path. A host with no hash tool cannot verify
# content and falls back to the pin-only check (noted, never silent:
# the aligned line says so) — so does a sync.sh copy whose docker/
# sibling tree is absent (the director fixtures ship sync.sh alone), the
# missing-helper tier of the same fallback. Fixing re-runs
# docker/build.sh, which rebuilds and re-stamps.
check_images() {
  DRIFT_IMAGES=0
  if [ "${SKIP_IMAGES:-0}" = "1" ]; then
    echo "[images] SKIP_IMAGES=1 — skipping"
    return 0
  fi
  if ! command -v docker >/dev/null 2>&1; then
    echo "[images] SKIP docker not available — skipping (a broken sync never breaks a session)"
    return 0
  fi
  local stamp_dir="${HOME}/.local/share/factory/docker" name="" stamp="" image="" dockerfile="" want_hash="" stamp_pin="" stamp_hash=""
  for name in base "${REPO:-factory}"; do
    if [ "${name}" = "base" ]; then
      image="factory-queue-base:${OPENCODE_VERSION}"
      dockerfile="docker/base.Dockerfile"
    else
      image="factory-queue-${name}:${OPENCODE_VERSION}"
      dockerfile="docker/projects/${name}.Dockerfile"
    fi
    stamp="$(cat "${stamp_dir}/${name}.stamp" 2>/dev/null || true)"
    want_hash="$(image_input_hash "${ROOT}" "${dockerfile}" 2>/dev/null || true)"
    stamp_pin="${stamp%% *}"
    case "${stamp}" in
      *" "*) stamp_hash="${stamp#* }" ;;
      *) stamp_hash="" ;;
    esac
    if [ -z "${stamp}" ]; then
      echo "[images] drift: no stamp for ${image} — never built for this machine"
      DRIFT_IMAGES=1
    elif [ "${stamp_pin}" != "${OPENCODE_VERSION}" ]; then
      echo "[images] drift: ${image} was stamped ${stamp} — the pinned tag is ${OPENCODE_VERSION}"
      DRIFT_IMAGES=1
    elif [ -n "${want_hash}" ] && [ "${stamp_hash}" != "${want_hash}" ]; then
      echo "[images] drift: ${image} inputs changed since its build — the pin is unchanged but stamp hash ${stamp_hash:-none} differs from the layer hash (#1023)"
      DRIFT_IMAGES=1
    elif ! docker image inspect -f 'ok' "${image}" >/dev/null 2>&1; then
      echo "[images] drift: image ${image} is gone — its stamp still reads ${stamp} (docker rmi or daemon GC?)"
      DRIFT_IMAGES=1
    elif [ -z "${want_hash}" ]; then
      echo "[images] aligned: ${image} — the pin matches, but the content check is unverifiable here (no image-hash helper or no sha256sum/shasum)"
    else
      echo "[images] aligned: ${image}"
    fi
  done
}

fix_images() {
  echo "[images] aligning: building the session images at ${REPO:-factory} (docker/build.sh)..."
  REPO="${REPO:-factory}" bash "${ROOT}/docker/build.sh"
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
    echo "[web] SKIP not installed — skipping (run: opencode/web.sh install)"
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

# render_queue_unit prints one queue unit template with ALL FOUR
# substitutions `factory install` applies (install.go renderUnit):
# @FACTORY_ROOT@ → the repo root, @SELF_BIN@ → the factory binary the
# unit runs, @STATE_ROOT@ → the per-repo state root (the rollup units'
# appended log path; the drain and respond templates carry no
# @STATE_ROOT@, so that substitution is a no-op for them),
# @INTERVAL_MIN@ → the instance's drain-pass cadence in minutes (only
# the drain timer template carries it, the OnCalendar=*:0/<interval>
# line — the other three templates render unchanged). A partial
# substitution re-breaks the drainer (issue #350: raw @SELF_BIN@ in
# ExecStart → status=203/EXEC), so every compare and write of these
# units goes through here.
# https://github.com/mlhamel/factory/issues/350
render_queue_unit() {
  local template="$1" root="$2" self="$3" state="${4:-}" interval="${5:-1}"
  sed -e "s|@FACTORY_ROOT@|${root//&/\\&}|g" -e "s|@SELF_BIN@|${self//&/\\&}|g" -e "s|@STATE_ROOT@|${state//&/\\&}|g" -e "s|@INTERVAL_MIN@|${interval//&/\\&}|g" "${template}"
}

# queue_self_bin prints the factory binary one installed unit actually
# runs: the first token of its own ExecStart= — the path the installer
# rendered into it (absolute, issue #255: the unit runs the installing
# binary). Anything else — unit absent, value empty or relative, or the
# literal borked placeholder — falls back to the canonical install
# location, so fix-mode sync heals a borked unit instead of preserving
# its placeholder.
queue_self_bin() {
  local unit="$1" exec_start=""
  exec_start="$(grep -m1 '^ExecStart=' "${unit}" 2>/dev/null || true)"
  exec_start="${exec_start#ExecStart=}"
  exec_start="${exec_start%%[[:space:]]*}"
  case "${exec_start}" in
    /*) printf '%s\n' "${exec_start}" ;;
    *) printf '%s\n' "${HOME}/.local/bin/factory" ;;
  esac
}

# refresh_drain_unit overwrites one installed queue unit file from
# its repo template when it differs (all four substitutions, rendered
# the same way `factory install` renders it — see
# render_queue_unit; `self` is the binary the installed unit itself
# runs, the optional `state` is the @STATE_ROOT@ value, empty for the
# no-op drain and respond templates, the optional `interval` the
# @INTERVAL_MIN@ value, the built-in 1 when omitted). Prints 1 when
# it changed the file, 0 when the file already matched.
refresh_drain_unit() {
  local template="$1" installed="$2" root="$3" self="$4" state="${5:-}" interval="${6:-1}"
  if diff -q <(render_queue_unit "${template}" "${root}" "${self}" "${state}" "${interval}") "${installed}" >/dev/null 2>&1; then
    printf '0\n'
    return 0
  fi
  render_queue_unit "${template}" "${root}" "${self}" "${state}" "${interval}" > "${installed}"
  printf '1\n'
}

# queue_instance_root prints the repo root one installed instance
# renders against — the QUEUE_REPO_DIR knob in its env file, the
# exact value `factory install` substituted for @FACTORY_ROOT@.
# Empty when the env file is missing or the knob is unset.
queue_instance_root() {
  local slug="$1" root=""
  local env_file="${HOME}/.config/systemd/user/opencode-queue@${slug}.env"
  if [ -f "${env_file}" ]; then
    root="$(grep -m1 '^QUEUE_REPO_DIR=' "${env_file}" 2>/dev/null || true)"
    root="${root#QUEUE_REPO_DIR=}"
  fi
  printf '%s\n' "${root}"
}

# queue_instance_state_root prints the per-repo state root one
# installed instance renders its rollup log path against — the exact
# value `factory install` substitutes for @STATE_ROOT@. The
# queue state base derives from HOME only (install.go stateQueueBase:
# no XDG override), so it is HOME/.local/share/factory/queue/<slug>.
queue_instance_state_root() {
  local slug="$1"
  printf '%s\n' "${HOME}/.local/share/factory/queue/${slug}"
}

# queue_interval_minutes prints the effective drain-pass cadence in
# minutes for one instance — the minutes `factory install` must
# substitute for @INTERVAL_MIN@ in the drain timer's OnCalendar: the
# QUEUE_TIMER_INTERVAL override in the instance env file, else the
# timer_interval key of the repo's factory.toml (the same
# env-beats-file order as Go's timerIntervalMinutes), else the
# built-in 5. A value that is not a whole legal minute — an integer
# from 1 to 30 that divides 60 evenly (config.go validTimerInterval)
# — falls back to the default instead of dying, so garbage can never
# break the render.
queue_interval_minutes() {
  local slug="$1" root="$2" raw=""
  local env_file="${HOME}/.config/systemd/user/opencode-queue@${slug}.env"
  if [ -f "${env_file}" ]; then
    raw="$(grep -m1 '^QUEUE_TIMER_INTERVAL=' "${env_file}" 2>/dev/null || true)"
    raw="${raw#QUEUE_TIMER_INTERVAL=}"
    # Edge-trimmed like Go's strconv.Atoi(strings.TrimSpace(...)).
    raw="${raw#"${raw%%[![:space:]]*}"}"
    raw="${raw%"${raw##*[![:space:]]}"}"
  fi
  if [ -z "${raw}" ]; then
    raw="$(grep -m1 -E '^timer_interval[[:space:]]*=[[:space:]]*"?[0-9]+' "${root}/factory.toml" 2>/dev/null | sed -E 's|^timer_interval[[:space:]]*=[[:space:]]*"?([0-9]+)"?.*$|\1|' || true)"
  fi
  case "${raw}" in
    ''|*[!0-9]*)
      raw="1"
      ;;
    *)
      # Force base 10 so an 08-style leading zero is minutes, not octal.
      raw=$((10#${raw}))
      ;;
  esac
  if [ "${raw}" -ge 1 ] && [ "${raw}" -le 30 ] && [ $((60 % raw)) -eq 0 ]; then
    printf '%s\n' "${raw}"
    return 0
  fi
  printf '1\n'
}

check_queue() {
  DRIFT_QUEUE=0
  if [ "${SKIP_QUEUE:-0}" = "1" ]; then
    echo "[queue] SKIP_QUEUE=1 — skipping"
    return 0
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "[queue] SKIP systemctl not available — skipping (a broken sync never breaks a session)"
    return 0
  fi
  # One instance per repo: opencode-queue@<slug>.{service,timer}.
  # Every installed instance must match its repo template with all
  # four placeholders substituted the way `factory install` renders
  # it: @FACTORY_ROOT@ → that instance's own repo root (sourced from
  # the QUEUE_REPO_DIR knob in its env file), @SELF_BIN@ → the binary
  # the installed unit itself runs (its own ExecStart=),
  # @INTERVAL_MIN@ → its drain-pass cadence (the env file's
  # QUEUE_TIMER_INTERVAL, else its repo's factory.toml, else 1).
  local unit="" slug="" root="" self="" kind="" interval="" found=0
  for unit in "${HOME}"/.config/systemd/user/opencode-queue@*.timer; do
    [ -f "${unit}" ] || continue
    found=1
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue@}"
    slug="${slug%.timer}"
    root="$(queue_instance_root "${slug}")"
    if [ -z "${root}" ]; then
      echo "[queue] drift: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot verify its units (re-run: factory install)"
      DRIFT_QUEUE=1
      continue
    fi
    self="$(queue_self_bin "${HOME}/.config/systemd/user/opencode-queue@${slug}.service")"
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    for kind in service timer; do
      if ! diff -q <(render_queue_unit "${QUEUE_TEMPLATES}/opencode-queue@.${kind}" "${root}" "${self}" "" "${interval}") "${HOME}/.config/systemd/user/opencode-queue@${slug}.${kind}" >/dev/null 2>&1; then
        echo "[queue] drift: opencode-queue@${slug}.${kind} differs from the repo template"
        DRIFT_QUEUE=1
      fi
    done
    if [ "$(systemctl --user is-active "opencode-queue@${slug}.timer" 2>/dev/null || true)" != "active" ]; then
      echo "[queue] drift: opencode-queue@${slug}.timer not running"
      DRIFT_QUEUE=1
    fi
  done
  if [ "${found}" = "0" ]; then
    echo "[queue] SKIP not installed — skipping (run: factory install)"
    return 0
  fi
  # The weekly rollup units (issue #385) share the instance's slug:
  # compare them against their repo templates with the four
  # substitutions the installer applies — the state root comes from
  # the slug itself, and the rollup templates carry no @INTERVAL_MIN@
  # (their OnCalendar is a fixed weekly tick; the cadence is passed
  # anyway, so a template gaining it later renders correctly). Sync
  # stays refresh-only: an install predating
  # the rollup has no units to align, and absence is not drift —
  # only a re-run of `factory install` lays them down.
  local rollup_found=0
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-rollup@*.timer; do
    [ -f "${unit}" ] || continue
    rollup_found=1
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-rollup@}"
    slug="${slug%.timer}"
    root="$(queue_instance_root "${slug}")"
    if [ -z "${root}" ]; then
      echo "[queue] drift: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot verify its rollup units (re-run: factory install)"
      DRIFT_QUEUE=1
      continue
    fi
    self="$(queue_self_bin "${HOME}/.config/systemd/user/opencode-queue-rollup@${slug}.service")"
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    for kind in service timer; do
      if ! diff -q <(render_queue_unit "${QUEUE_TEMPLATES}/opencode-queue-rollup@.${kind}" "${root}" "${self}" "$(queue_instance_state_root "${slug}")" "${interval}") "${HOME}/.config/systemd/user/opencode-queue-rollup@${slug}.${kind}" >/dev/null 2>&1; then
        echo "[queue] drift: opencode-queue-rollup@${slug}.${kind} differs from the repo template"
        DRIFT_QUEUE=1
      fi
    done
    if [ "$(systemctl --user is-active "opencode-queue-rollup@${slug}.timer" 2>/dev/null || true)" != "active" ]; then
      echo "[queue] drift: opencode-queue-rollup@${slug}.timer not running"
      DRIFT_QUEUE=1
    fi
  done
  if [ "${rollup_found}" = "0" ]; then
    echo "[queue] rollup: not installed — re-run: factory install for the weekly spend report"
  fi
  # The weekly token-efficiency units (issue #1201) compare the same
  # way as the rollup pair above — identical substitution story, and
  # absence (a pre-tokens install) is likewise not drift.
  local tokens_found=0
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-tokens@*.timer; do
    [ -f "${unit}" ] || continue
    tokens_found=1
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-tokens@}"
    slug="${slug%.timer}"
    root="$(queue_instance_root "${slug}")"
    if [ -z "${root}" ]; then
      echo "[queue] drift: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot verify its tokens units (re-run: factory install)"
      DRIFT_QUEUE=1
      continue
    fi
    self="$(queue_self_bin "${HOME}/.config/systemd/user/opencode-queue-tokens@${slug}.service")"
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    for kind in service timer; do
      if ! diff -q <(render_queue_unit "${QUEUE_TEMPLATES}/opencode-queue-tokens@.${kind}" "${root}" "${self}" "$(queue_instance_state_root "${slug}")" "${interval}") "${HOME}/.config/systemd/user/opencode-queue-tokens@${slug}.${kind}" >/dev/null 2>&1; then
        echo "[queue] drift: opencode-queue-tokens@${slug}.${kind} differs from the repo template"
        DRIFT_QUEUE=1
      fi
    done
    if [ "$(systemctl --user is-active "opencode-queue-tokens@${slug}.timer" 2>/dev/null || true)" != "active" ]; then
      echo "[queue] drift: opencode-queue-tokens@${slug}.timer not running"
      DRIFT_QUEUE=1
    fi
  done
  if [ "${tokens_found}" = "0" ]; then
    echo "[queue] tokens: not installed — re-run: factory install for the weekly token report"
  fi
  # The agent session runs the binary it started with: an opencode
  # realignment leaves the drainer on the old binary until the timer
  # fires again — same reasoning as the web UI, only the next pass
  # picks the new binary up.
  if [ "${DRIFT_OC:-0}" = "1" ]; then
    echo "[queue] drift: opencode drifted — the next pass runs the old binary until realigned"
    DRIFT_QUEUE=1
    return 0
  fi
  if [ "${DRIFT_QUEUE}" = "0" ]; then
    echo "[queue] aligned: timer active"
  fi
}

# check_queue_respond reports drift for the signal responder, which
# is opt-in (never installed by sync): when nothing is installed there
# is nothing to align, so that is not drift. An instance's slug lives
# in its unit name, so the installed instances are discovered by glob
# and each is compared against the embedded template the same way the
# installer renders it: the shared drainer env's QUEUE_REPO_DIR is the
# repo root, the unit's own ExecStart= is the binary.
check_queue_respond() {
  DRIFT_QUEUE_RESPOND=0
  if [ "${SKIP_QUEUE:-0}" = "1" ]; then
    echo "[queue-respond] SKIP_QUEUE=1 — skipping"
    return 0
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "[queue-respond] SKIP systemctl not available — skipping (a broken sync never breaks a session)"
    return 0
  fi
  local unit="" slug="" root="" self="" interval="" found=0
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-respond@*.service; do
    [ -f "${unit}" ] || continue
    found=1
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-respond@}"
    slug="${slug%.service}"
    root="$(queue_instance_root "${slug}")"
    self="$(queue_self_bin "${unit}")"
    if [ -z "${root}" ]; then
      echo "[queue-respond] drift: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot verify the unit (re-run: factory respond install)"
      DRIFT_QUEUE_RESPOND=1
      continue
    fi
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    if ! diff -q <(render_queue_unit "${QUEUE_RESPOND_TEMPLATE}" "${root}" "${self}" "" "${interval}") "${unit}" >/dev/null 2>&1; then
      echo "[queue-respond] drift: $(basename "${unit}") differs from the repo template"
      DRIFT_QUEUE_RESPOND=1
    fi
  done
  if [ "${found}" = "0" ]; then
    echo "[queue-respond] not installed (opt-in — nothing to align; opt in with: factory respond install)"
    return 0
  fi
  if [ "${DRIFT_QUEUE_RESPOND}" = "0" ]; then
    echo "[queue-respond] aligned"
  fi
}

# fix_queue refreshes every installed drainer instance against its
# own repo root (the QUEUE_REPO_DIR knob in its env file) and then
# restarts every timer — restart also starts a timer that has
# stopped, which heals the not-running drift the check reports. The
# binary stays the one the installed unit itself runs (its own
# ExecStart=); a borked unit — raw @SELF_BIN@, issue #350 — falls
# back to the canonical install location. An instance with a missing
# or knob-less env file cannot be rendered; only a re-run of
# `factory install` heals that one.
fix_queue() {
  local unit="" slug="" root="" self="" kind="" interval="" changed=0
  for unit in "${HOME}"/.config/systemd/user/opencode-queue@*.timer; do
    [ -f "${unit}" ] || continue
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue@}"
    slug="${slug%.timer}"
    root="$(queue_instance_root "${slug}")"
    if [ -z "${root}" ]; then
      echo "[queue] warn: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot refresh its units (re-run: factory install)"
      continue
    fi
    self="$(queue_self_bin "${HOME}/.config/systemd/user/opencode-queue@${slug}.service")"
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    for kind in service timer; do
      if [ "$(refresh_drain_unit "${QUEUE_TEMPLATES}/opencode-queue@.${kind}" "${HOME}/.config/systemd/user/opencode-queue@${slug}.${kind}" "${root}" "${self}" "" "${interval}")" = "1" ]; then
        echo "[queue] aligning: refreshing opencode-queue@${slug}.${kind} from the repo template..."
        changed=1
      fi
    done
  done
  # Rollup units are refreshed only when present — sync never
  # installs them (a pre-rollup install gains them only by a re-run
  # of `factory install`), and a refreshed oneshot does not
  # need a restart; the timer restart below heals a stopped one.
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-rollup@*.timer; do
    [ -f "${unit}" ] || continue
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-rollup@}"
    slug="${slug%.timer}"
    root="$(queue_instance_root "${slug}")"
    if [ -z "${root}" ]; then
      echo "[queue] warn: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot refresh its rollup units (re-run: factory install)"
      continue
    fi
    self="$(queue_self_bin "${HOME}/.config/systemd/user/opencode-queue-rollup@${slug}.service")"
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    for kind in service timer; do
      if [ "$(refresh_drain_unit "${QUEUE_TEMPLATES}/opencode-queue-rollup@.${kind}" "${HOME}/.config/systemd/user/opencode-queue-rollup@${slug}.${kind}" "${root}" "${self}" "$(queue_instance_state_root "${slug}")" "${interval}")" = "1" ]; then
        echo "[queue] aligning: refreshing opencode-queue-rollup@${slug}.${kind} from the repo template..."
        changed=1
      fi
    done
  done
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-tokens@*.timer; do
    [ -f "${unit}" ] || continue
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-tokens@}"
    slug="${slug%.timer}"
    root="$(queue_instance_root "${slug}")"
    if [ -z "${root}" ]; then
      echo "[queue] warn: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot refresh its tokens units (re-run: factory install)"
      continue
    fi
    self="$(queue_self_bin "${HOME}/.config/systemd/user/opencode-queue-tokens@${slug}.service")"
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    for kind in service timer; do
      if [ "$(refresh_drain_unit "${QUEUE_TEMPLATES}/opencode-queue-tokens@.${kind}" "${HOME}/.config/systemd/user/opencode-queue-tokens@${slug}.${kind}" "${root}" "${self}" "$(queue_instance_state_root "${slug}")" "${interval}")" = "1" ]; then
        echo "[queue] aligning: refreshing opencode-queue-tokens@${slug}.${kind} from the repo template..."
        changed=1
      fi
    done
  done
  if [ "${changed}" = "1" ]; then
    systemctl --user daemon-reload
  fi
  for unit in "${HOME}"/.config/systemd/user/opencode-queue@*.timer; do
    [ -f "${unit}" ] || continue
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue@}"
    slug="${slug%.timer}"
    echo "[queue] aligning: restarting opencode-queue@${slug}.timer..."
    systemctl --user restart "opencode-queue@${slug}.timer" || echo "[queue] warn: could not restart opencode-queue@${slug}.timer — it stays stopped until started again"
  done
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-rollup@*.timer; do
    [ -f "${unit}" ] || continue
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-rollup@}"
    slug="${slug%.timer}"
    echo "[queue] aligning: restarting opencode-queue-rollup@${slug}.timer..."
    systemctl --user restart "opencode-queue-rollup@${slug}.timer" || echo "[queue] warn: could not restart opencode-queue-rollup@${slug}.timer — it stays stopped until started again"
  done
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-tokens@*.timer; do
    [ -f "${unit}" ] || continue
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-tokens@}"
    slug="${slug%.timer}"
    echo "[queue] aligning: restarting opencode-queue-tokens@${slug}.timer..."
    systemctl --user restart "opencode-queue-tokens@${slug}.timer" || echo "[queue] warn: could not restart opencode-queue-tokens@${slug}.timer — it stays stopped until started again"
  done
}

# fix_queue_respond refreshes the INSTALLED signal responder
# instances from the embedded template — hand-edited units are
# overwritten, the template is the source of truth. The binary stays
# the one the installed unit itself runs (its own ExecStart=; a
# borked raw @SELF_BIN@ falls back to the canonical install location,
# issue #350). It never installs: syncing the responder stays
# refresh-only, same opt-in rule as the check. A running responder
# keeps the old unit until it restarts, so after a refresh the
# restart touches only instances systemd actively runs (a stopped one
# picks the new unit up on its next start).
fix_queue_respond() {
  local unit="" slug="" root="" self="" interval="" changed=0
  for unit in "${HOME}"/.config/systemd/user/opencode-queue-respond@*.service; do
    [ -f "${unit}" ] || continue
    slug="$(basename "${unit}")"
    slug="${slug#opencode-queue-respond@}"
    slug="${slug%.service}"
    root="$(queue_instance_root "${slug}")"
    self="$(queue_self_bin "${unit}")"
    if [ -z "${root}" ]; then
      echo "[queue-respond] warn: opencode-queue@${slug}.env has no QUEUE_REPO_DIR — cannot refresh the unit (re-run: factory respond install)"
      continue
    fi
    interval="$(queue_interval_minutes "${slug}" "${root}")"
    if [ "$(refresh_drain_unit "${QUEUE_RESPOND_TEMPLATE}" "${unit}" "${root}" "${self}" "" "${interval}")" = "1" ]; then
      echo "[queue-respond] aligning: refreshing $(basename "${unit}") from the repo template..."
      changed=1
    fi
  done
  if [ "${changed}" = "1" ]; then
    systemctl --user daemon-reload
    for unit in "${HOME}"/.config/systemd/user/opencode-queue-respond@*.service; do
      [ -f "${unit}" ] || continue
      if [ "$(systemctl --user is-active "$(basename "${unit}")" 2>/dev/null || true)" = "active" ]; then
        echo "[queue-respond] aligning: restarting $(basename "${unit}")..."
        systemctl --user restart "$(basename "${unit}")" || echo "[queue-respond] warn: could not restart $(basename "${unit}") — it stays on the old unit until it next starts"
      fi
    done
  fi
}

# gvisor_in_scope prints 1 when gVisor is a machine concern for sync:
# either it is already provisioned (a runsc binary in the bin dir, the
# state `make gvisor-install` leaves behind) or a queue instance opts
# in with QUEUE_SANDBOX=gvisor in its env file. Anything else keeps
# gVisor out of sync's report entirely, preserving the classic
# three-pin output on machines without the sandbox.
gvisor_in_scope() {
  local bin_dir="${GVISOR_BIN_DIR:-/usr/local/bin}"
  if [ -e "${bin_dir}/runsc" ] || [ -e "${bin_dir}/containerd-shim-runsc-v1" ]; then
    printf '1\n'
    return 0
  fi
  local env_file=""
  for env_file in "${HOME}"/.config/systemd/user/opencode-queue@*.env; do
    [ -f "${env_file}" ] || continue
    if grep -qsxF 'QUEUE_SANDBOX=gvisor' "${env_file}"; then
      printf '1\n'
      return 0
    fi
  done
  printf '0\n'
}

# check_gvisor verifies the four gvisor.sh layers, mirroring its own
# probes: a pinned runsc binary, the complete-install marker gvisor.sh
# writes after landing everything including the gvisor-bin/ companions,
# the runsc runtime registered in daemon.json, and the live daemon
# actually offering it (a registration the daemon has not picked up yet
# is drift, and the fix pass forces the restart so one sync converges).
check_gvisor() {
  DRIFT_GVISOR=0
  VERIFIED_GVISOR=0
  if [ "${SKIP_GVISOR:-0}" = "1" ]; then
    echo "[gvisor] SKIP_GVISOR=1 — skipping"
    return 0
  fi
  if [ "$(gvisor_in_scope)" != "1" ]; then
    return 0
  fi
  if ! command -v docker >/dev/null 2>&1; then
    echo "[gvisor] SKIP docker not available — skipping (a broken sync never breaks a session)"
    return 0
  fi
  local bin_dir="${GVISOR_BIN_DIR:-/usr/local/bin}"
  local json="${GVISOR_DAEMON_JSON:-/etc/docker/daemon.json}"
  local pin="release-${RUNSC_VERSION}"
  local reports=""
  if [ -x "${bin_dir}/runsc" ]; then
    reports="$("${bin_dir}/runsc" --version 2>/dev/null || true)"
  fi
  if [ ! -x "${bin_dir}/runsc" ]; then
    echo "[gvisor] drift: no runsc binary in ${bin_dir} (pinned ${pin})"
    DRIFT_GVISOR=1
    return 0
  fi
  case "${reports}" in
    *"${pin}"*) ;;
    *)
      echo "[gvisor] drift: runsc '${reports:-unknown}' differs from the pinned ${pin}"
      DRIFT_GVISOR=1
      return 0
      ;;
  esac
  local marker="${bin_dir}/.factory-gvisor-installed"
  if ! grep -qsx "${pin}" "${marker}"; then
    echo "[gvisor] drift: ${marker} missing or stale — the ${pin} install never completed (gvisor-bin/ companions absent)"
    DRIFT_GVISOR=1
    return 0
  fi
  if ! grep -qs '"runsc"' "${json}"; then
    echo "[gvisor] drift: ${json} does not register the runsc runtime"
    DRIFT_GVISOR=1
    return 0
  fi
  if ! docker info 2>/dev/null | grep -qs 'runsc'; then
    echo "[gvisor] drift: the live docker daemon does not offer runsc (restart pending)"
    DRIFT_GVISOR=1
    return 0
  fi
  echo "[gvisor] aligned: runsc ${pin} installed, registered and live"
  VERIFIED_GVISOR=1
}

# fix_gvisor re-runs the gvisor.sh installer with the restart guard
# lifted: the live daemon lacking runsc is exactly what it repairs, and
# waiting for an empty `docker ps -q` on a production machine would
# never converge. The delegation is gated on passwordless sudo:
# gvisor.sh escalates to root internally, and a sync running under
# `set -euo pipefail` must never hang on a hidden password prompt or
# abort at the first sudo refusal. When the escalation is unavailable —
# or the installer itself fails — the drift stays put and the human
# gets the command; a sandbox that is one `make gvisor-install` behind
# must never fail a sync.
fix_gvisor() {
  echo "[gvisor] aligning: running docker/gvisor.sh (FORCE_GVISOR_RESTART=1) to land release-${RUNSC_VERSION}..."
  if ! sudo -n true 2>/dev/null; then
    echo "[gvisor] warning: no passwordless sudo — gVisor not repaired; run 'make gvisor-install' once by hand and re-run make sync" >&2
    return 0
  fi
  if ! sudo -n env FORCE_GVISOR_RESTART=1 bash "${ROOT}/docker/gvisor.sh"; then
    echo "[gvisor] warning: docker/gvisor.sh did not align gVisor (see its output above); run 'make gvisor-install' by hand and re-run make sync" >&2
    return 0
  fi
}

check_all() {
  check_opencode
  check_director
  check_canvas
  check_images
  check_web
  check_queue
  check_queue_respond
  check_gvisor
  if [ "${DRIFT_OC}" = "1" ] || [ "${DRIFT_DIRECTOR}" = "1" ] || [ "${DRIFT_CANVAS}" = "1" ] || [ "${DRIFT_IMAGES}" = "1" ] || [ "${DRIFT_WEB}" = "1" ] || [ "${DRIFT_QUEUE}" = "1" ] || [ "${DRIFT_QUEUE_RESPOND}" = "1" ] || [ "${DRIFT_GVISOR}" = "1" ]; then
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
  if [ "${DRIFT_IMAGES}" = "1" ]; then fix_images; fi
  if [ "${DRIFT_WEB}" = "1" ]; then fix_web; fi
  if [ "${DRIFT_QUEUE}" = "1" ]; then fix_queue; fi
  if [ "${DRIFT_QUEUE_RESPOND}" = "1" ]; then fix_queue_respond; fi
  if [ "${DRIFT_GVISOR}" = "1" ]; then fix_gvisor; fi
  echo "re-checking after the fixes..."
  if ! check_all; then
    if [ "${DRIFT_GVISOR}" = "1" ] && [ "${DRIFT_OC}" = "0" ] && [ "${DRIFT_DIRECTOR}" = "0" ] && [ "${DRIFT_CANVAS}" = "0" ] && [ "${DRIFT_IMAGES}" = "0" ] && [ "${DRIFT_WEB}" = "0" ] && [ "${DRIFT_QUEUE}" = "0" ] && [ "${DRIFT_QUEUE_RESPOND}" = "0" ]; then
      # The three pins are aligned and nothing in a session depends on
      # the sandbox: a gVisor the sync could not repair (no passwordless
      # sudo, installer failure) stays a warning, never a failed sync.
      # The human command is in the fix_gvisor warning above; the
      # success line below simply stops advertising the gvisor pin.
      echo "[gvisor] warning: gVisor is still drifting — run 'make gvisor-install' when convenient; never enough to fail a sync" >&2
      DRIFT_GVISOR=0
    else
      echo "sync: components are still drifting after the fixes" >&2
      exit 1
    fi
  fi
fi

final_line="sync: all components at the pinned versions (open ${OPENCODE_VERSION} / director ${DIRECTOR_VERSION} / canvas ${AGENT_CANVAS_VERSION})"
if [ "${VERIFIED_GVISOR:-0}" = "1" ]; then
  final_line="${final_line} / gvisor ${RUNSC_VERSION}"
fi
echo "${final_line}"
