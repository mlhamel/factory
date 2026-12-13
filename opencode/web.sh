#!/usr/bin/env bash
set -euo pipefail

# @help-begin
# web.sh — run the opencode web UI on this machine, reached from the laptop
# over Tailscale. The UI is the same server that powers the TUI
# (dev.opencode.ai/docs/cli/web): `opencode serve` in the foreground,
# bound to this machine's Tailscale IPv4, port 4096, password-protected.
# Plain HTTP — it must only ever listen on the tailnet, never on a public
# interface. Do not run the managed background service (`opencode service
# start`, port 49374) alongside it: one server per machine.
#
#   opencode/web.sh run        serve in the foreground
#   opencode/web.sh install    install the systemd user unit + enable/start it
#   opencode/web.sh status     unit state + HTTP probe (report, always exits 0)
#   opencode/web.sh uninstall  disable + remove the unit (keeps the password file)
#   opencode/web.sh --help     this help
#
# Knobs (env): OPENCODE_WEB_HOST overrides the bind address (skips the
# Tailscale lookup); OPENCODE_WEB_PORT overrides the port (default 4096);
# OPENCODE_WEB_ENV_FILE overrides the password file (default
# ~/.config/factory/opencode-web.env); OPENCODE_WEB_WAIT_SECONDS caps how
# long `run` waits for a Tailscale IP (default 30, 0 = no wait).
# The password file holds one line, OPENCODE_PASSWORD=<password>, mode 600;
# `install` generates it when missing and prints it once. `run` also honors
# an OPENCODE_PASSWORD already in the environment. With no password anywhere
# the server generates a new one on every start — see the warning it prints.
# @help-end

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SERVICE_TEMPLATE="${ROOT}/opencode/opencode-web.service"
UNIT_NAME="opencode-web.service"
UNIT_DIR="${HOME}/.config/systemd/user"
ENV_FILE="${OPENCODE_WEB_ENV_FILE:-${HOME}/.config/factory/opencode-web.env}"
WEB_PORT="${OPENCODE_WEB_PORT:-4096}"
WEB_WAIT_SECONDS="${OPENCODE_WEB_WAIT_SECONDS:-30}"

# The systemd user unit runs this script with the manager's PATH, which
# lacks ~/.opencode/bin — the default location of `opencode/install.sh`.
# Prepend it when present so run/install work under systemd, not only in
# the interactive shell.
if [ -d "${HOME}/.opencode/bin" ]; then
  PATH="${HOME}/.opencode/bin${PATH:+:${PATH}}"
  export PATH
fi

# The "factory" sign: shared cosmetic header (banner.sh at the repo root).
# show_banner renders only on an interactive TTY (never under NO_COLOR).
if [ -f "${ROOT}/banner.sh" ]; then
  . "${ROOT}/banner.sh"; show_banner
fi

usage() {
  awk '/^# @help-begin/{on=1;next} /^# @help-end/{on=0} on' "${BASH_SOURCE[0]}"
}

# resolve_host prints the bind address: the OPENCODE_WEB_HOST override,
# else the Tailscale IPv4 (waited for up to WEB_WAIT_SECONDS when it is
# still coming up), else 127.0.0.1 for a local-only test when there is no
# tailscale at all. Exits 1 when tailscale is present but never yields an
# IP — the systemd unit restarts and retries.
resolve_host() {
  if [ -n "${OPENCODE_WEB_HOST:-}" ]; then
    printf '%s\n' "${OPENCODE_WEB_HOST}"
    return 0
  fi
  if ! command -v tailscale >/dev/null 2>&1; then
    printf 'web.sh: tailscale not found — binding 127.0.0.1 (local only)\n' >&2
    printf '127.0.0.1\n'
    return 0
  fi
  local waited=0 ip=""
  while [ "${waited}" -le "${WEB_WAIT_SECONDS}" ]; do
    ip="$(tailscale ip -4 2>/dev/null | head -1 || true)"
    if [ -n "${ip}" ]; then
      printf '%s\n' "${ip}"
      return 0
    fi
    if [ "${waited}" -ge "${WEB_WAIT_SECONDS}" ]; then
      break
    fi
    sleep 1
    waited=$((waited + 1))
  done
  printf 'web.sh: no Tailscale IPv4 after %ss — is tailscaled up and logged in?\n' "${WEB_WAIT_SECONDS}" >&2
  return 1
}

# load_password exports OPENCODE_PASSWORD from the env file when the
# environment does not already carry one. The file is parsed, never
# executed: only the OPENCODE_PASSWORD= line is read.
load_password() {
  if [ -n "${OPENCODE_PASSWORD:-}" ]; then
    return 0
  fi
  if [ -f "${ENV_FILE}" ]; then
    local from_file=""
    from_file="$(grep '^OPENCODE_PASSWORD=' "${ENV_FILE}" | tail -n 1 | cut -d= -f2- || true)"
    if [ -n "${from_file}" ]; then
      export OPENCODE_PASSWORD="${from_file}"
    fi
  fi
}

cmd_run() {
  if ! command -v opencode >/dev/null 2>&1; then
    printf 'web.sh: opencode not installed — re-run: opencode/install.sh\n' >&2
    return 1
  fi
  local host=""
  host="$(resolve_host)" || return 1
  load_password
  if [ -z "${OPENCODE_PASSWORD:-}" ]; then
    printf 'web.sh: no password configured — the server generates a new one on every start\n' >&2
    printf 'web.sh: run opencode/web.sh install once to create %s\n' "${ENV_FILE}" >&2
  fi
  printf 'web.sh: serving the web UI on http://%s:%s\n' "${host}" "${WEB_PORT}"
  exec opencode serve --hostname "${host}" --port "${WEB_PORT}"
}

# generate_password prints 32 alphanumeric characters from /dev/urandom.
# The pipeline runs to EOF naturally (nothing closes it early), so no
# command dies of SIGPIPE under pipefail; the shell truncates to 32.
generate_password() {
  local raw=""
  raw="$(head -c 32 /dev/urandom | base64 | tr -d '/+=\n')"
  printf '%s\n' "${raw:0:32}"
}

cmd_install() {
  if ! command -v opencode >/dev/null 2>&1; then
    printf 'web.sh: opencode not installed — re-run: opencode/install.sh\n' >&2
    return 1
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    printf 'web.sh: systemctl not found — copy %s to ~/.config/systemd/user/ by hand\n' "${SERVICE_TEMPLATE}" >&2
    return 1
  fi
  mkdir -p "${UNIT_DIR}" "$(dirname "${ENV_FILE}")"
  local fresh_password=""
  if [ ! -f "${ENV_FILE}" ]; then
    fresh_password="$(generate_password)"
    printf 'OPENCODE_PASSWORD=%s\n' "${fresh_password}" > "${ENV_FILE}"
    chmod 600 "${ENV_FILE}"
  else
    chmod 600 "${ENV_FILE}"
  fi
  local root_escaped="${ROOT//&/\\&}"
  sed "s|@FACTORY_ROOT@|${root_escaped}|g" "${SERVICE_TEMPLATE}" > "${UNIT_DIR}/${UNIT_NAME}"
  systemctl --user daemon-reload
  systemctl --user enable --now "${UNIT_NAME}"
  local host=""
  host="$(OPENCODE_WEB_HOST="" resolve_host 2>/dev/null || true)"
  printf 'web.sh: opencode-web installed and started\n'
  if [ -n "${host}" ]; then
    printf 'web.sh: open http://%s:%s from the laptop and sign in with the server password\n' "${host}" "${WEB_PORT}"
  fi
  if [ -n "${fresh_password}" ]; then
    printf 'web.sh: password (generated, saved in %s — shown once): %s\n' "${ENV_FILE}" "${fresh_password}"
  else
    printf 'web.sh: keeping the existing password in %s\n' "${ENV_FILE}"
  fi
  local linger=""
  linger="$(loginctl show-user "${USER:-$(id -un)}" -p Linger 2>/dev/null || true)"
  if [ "${linger}" != "Linger=yes" ]; then
    printf 'web.sh: note — enable linger so the service survives logout on this always-on PC:\n' >&2
    printf 'web.sh:   sudo loginctl enable-linger "%s"\n' "${USER:-$(id -un)}" >&2
  fi
}

# probe_url prints the HTTP status code of the web UI's /api/info endpoint.
# Any 3-digit code means the server is up: a healthy password-protected
# server answers 401 without credentials. curl's -w prints 000 itself when
# there is no response, so the fallback only swallows the exit code.
probe_url() {
  local host="$1"
  curl -s -m 3 -o /dev/null -w '%{http_code}' "http://${host}:${WEB_PORT}/api/info" 2>/dev/null || true
}

cmd_status() {
  local host=""
  host="$(resolve_host 2>/dev/null || true)"
  local unit_state="unknown"
  if command -v systemctl >/dev/null 2>&1; then
    unit_state="$(systemctl --user is-active "${UNIT_NAME}" 2>/dev/null || true)"
    unit_state="${unit_state:-unknown}"
  fi
  local code="000"
  if [ -n "${host}" ]; then
    code="$(probe_url "${host}")"
  fi
  local up=0
  # 000 is curl's "no response", not a status: it must not count as up.
  case "${code}" in
    000) ;;
    [0-9][0-9][0-9]) up=1 ;;
  esac
  if [ -n "${host}" ]; then
    printf 'web UI: http://%s:%s\n' "${host}" "${WEB_PORT}"
  else
    printf 'web UI: no bind address (Tailscale unavailable)\n'
  fi
  printf 'web UI: unit %s, HTTP %s\n' "${unit_state}" "${code}"
  if [ "${unit_state}" = "active" ] && [ "${up}" = "1" ]; then
    printf 'web UI: running\n'
  elif [ "${up}" = "1" ]; then
    printf 'web UI: answering, but the unit is %s — re-run: opencode/web.sh install\n' "${unit_state}"
  else
    printf 'web UI: not answering — re-run: opencode/web.sh install, or: opencode/web.sh run\n'
  fi
  return 0
}

cmd_uninstall() {
  if command -v systemctl >/dev/null 2>&1; then
    systemctl --user disable --now "${UNIT_NAME}" 2>/dev/null || true
    rm -f "${UNIT_DIR}/${UNIT_NAME}"
    systemctl --user daemon-reload 2>/dev/null || true
  else
    rm -f "${UNIT_DIR}/${UNIT_NAME}"
  fi
  printf 'web.sh: opencode-web removed (password file kept: %s)\n' "${ENV_FILE}"
}

case "${1:-}" in
  run) cmd_run ;;
  install) cmd_install ;;
  status) cmd_status ;;
  uninstall) cmd_uninstall ;;
  -h|--help|"")
    usage
    if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
      exit 0
    fi
    exit 2
    ;;
  *)
    printf 'usage: %s {run|install|status|uninstall} [--help]\n' "$0" >&2
    exit 2
    ;;
esac
