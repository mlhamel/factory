#!/usr/bin/env bash
set -euo pipefail

# @help-begin
# gh-app.sh — wire the shared GitHub App for opencode running directly on
# the host (TUI or web UI): the same App, key and conf the OpenHands
# wiring uses, so the agent can push branches and open PRs itself.
#
#   opencode/gh-app.sh install    validate the key + App ID, link the
#                                 gh-app-token helper into ~/.local/bin,
#                                 pin it as the global git credential
#                                 helper for github.com (make gh-app-install)
#   opencode/gh-app.sh status     wiring state (report, always exits 0)
#   opencode/gh-app.sh uninstall  remove the link, restore the previous
#                                 git credential helper when one was
#                                 recorded (keeps the key and the conf)
#   opencode/gh-app.sh --help     this help
#
# The key is the only long-lived credential: ~/.config/openhands/
# github-app.pem (mode 600) + github-app.conf (GITHUB_APP_ID=<integer>).
# Create the App in the GitHub UI first if those files do not exist yet —
# see openhands/README.md ("GitHub App (optional)") and
# docs/github-app-opencode.md. The helper mints 1-hour installation
# tokens on demand and never persists them; `git push` works transparently
# once installed, and `gh-app-token gh pr create …` opens PRs.
# @help-end

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GH_APP_CONF_DIR="${HOME}/.config/openhands"
KEY_FILE="${GH_APP_CONF_DIR}/github-app.pem"
CONF_FILE="${GH_APP_CONF_DIR}/github-app.conf"
HELPER_REPO="${ROOT}/openhands/bin/gh-app-token"
HELPER_LINK="${HOME}/.local/bin/gh-app-token"
HELPER_CMD="${HELPER_LINK} credential"
PREV_HELPER_FILE="${HOME}/.config/factory/gh-app.prev-helper"

# The \"factory\" sign: shared cosmetic header (banner.sh at the repo root).
# show_banner renders only on an interactive TTY (never under NO_COLOR).
if [ -f "${ROOT}/banner.sh" ]; then
  . "${ROOT}/banner.sh"; show_banner
fi

usage() {
  awk '/^# @help-begin/{on=1;next} /^# @help-end/{on=0} on' "${BASH_SOURCE[0]}"
}

die() { printf '%s\n' "gh-app: $*" >&2; exit 1; }

# app_id prints the numeric App ID from the conf (parsed, never sourced),
# or nothing when the conf is missing or has no numeric ID.
app_id() {
  [ -f "${CONF_FILE}" ] || return 0
  sed -n 's/^GITHUB_APP_ID=//p' "${CONF_FILE}" | head -n1 | tr -d "\"'[:space:]"
}

validate_key() {
  [ -f "${KEY_FILE}" ] || die "key missing (${KEY_FILE}) — create the GitHub App first, see openhands/README.md (\"GitHub App (optional)\")"
  local mode=""
  mode="$(stat -c '%a' "${KEY_FILE}" 2>/dev/null || true)"
  if [ "${mode}" != "600" ]; then
    die "key ${KEY_FILE} must be private (mode 600; currently ${mode:-?}). Fix with: chmod 600 ${KEY_FILE}"
  fi
  # Named ACL entries (a leftover container-uid read right, a group entry)
  # widen the key beyond the owner; refuse them the way openhands.sh does.
  if command -v getfacl >/dev/null 2>&1; then
    if getfacl -cpn "${KEY_FILE}" 2>/dev/null | grep -Eq '^(user|group):[^:]+:'; then
      die "key ${KEY_FILE} has extra ACL entries (only the owner may read it). Fix with: setfacl -b ${KEY_FILE} && chmod 600 ${KEY_FILE}"
    fi
  fi
}

cmd_install() {
  validate_key
  [ -f "${CONF_FILE}" ] || die "key present but ${CONF_FILE} missing. Write GITHUB_APP_ID=<integer> into it (see openhands/README.md)"
  local id=""
  id="$(app_id)"
  case "${id}" in
    ''|*[!0-9]*) die "integer GITHUB_APP_ID not found in ${CONF_FILE}" ;;
  esac
  command -v gh >/dev/null 2>&1 || die "gh is not installed (needed for gh pr create). Install it first — Debian: sudo apt install gh — then re-run: $0 install"
  [ -f "${HELPER_REPO}" ] || die "helper not found in the repo (${HELPER_REPO})"
  # The chmod repairs the mode when the file landed 644 (GitHub API pushes
  # do not preserve the executable bit); on a normal clone it is a no-op.
  if [ ! -x "${HELPER_REPO}" ]; then
    chmod +x "${HELPER_REPO}" 2>/dev/null || true
  fi
  mkdir -p "${HOME}/.local/bin"
  ln -sfn "${HELPER_REPO}" "${HELPER_LINK}"
  # Pin the helper as the global git credential helper for github.com
  # (git runs `gh-app-token credential get` on push/pull). The previous
  # value is recorded so uninstall can restore it.
  local prev=""
  prev="$(git config --global --get-all credential.helper 2>/dev/null || true)"
  if [ -n "${prev}" ] && ! printf '%s\n' "${prev}" | grep -qxF "${HELPER_CMD}"; then
    mkdir -p "$(dirname "${PREV_HELPER_FILE}")"
    printf '%s\n' "${prev}" > "${PREV_HELPER_FILE}"
  fi
  git config --global credential.helper "${HELPER_CMD}"
  printf '%s\n' "GitHub App: wired (App ID ${id})"
  printf '%s\n' "  key: ${KEY_FILE} (mode 600)"
  printf '%s\n' "  helper: ${HELPER_LINK} -> ${HELPER_REPO}"
  printf '%s\n' "  git credential helper: ${HELPER_CMD}"
  printf '%s\n' "Verify with: ${HELPER_LINK} token --repo <owner>/<repo> (prints a fresh 1-hour token — do not share it)"
  printf '%s\n' "Then tell the agent: it can push and open PRs itself (see opencode/AGENTS.md, GitHub auth)."
}

cmd_status() {
  if [ ! -f "${KEY_FILE}" ]; then
    printf '%s\n' "GitHub App: not wired (key missing: ${KEY_FILE}) — run: make gh-app-install"
    return 0
  fi
  local mode=""
  mode="$(stat -c '%a' "${KEY_FILE}" 2>/dev/null || true)"
  if [ "${mode}" != "600" ]; then
    printf '%s\n' "GitHub App: key mode ${mode:-?} (must be 600) — fix with: chmod 600 ${KEY_FILE}"
    return 0
  fi
  local id=""
  id="$(app_id)"
  case "${id}" in
    ''|*[!0-9]*)
      printf '%s\n' "GitHub App: integer GITHUB_APP_ID not found in ${CONF_FILE} — run: make gh-app-install"
      return 0
      ;;
  esac
  if [ ! -x "${HELPER_LINK}" ] || [ "$(readlink "${HELPER_LINK}" 2>/dev/null || true)" != "${HELPER_REPO}" ]; then
    printf '%s\n' "GitHub App: helper not installed (${HELPER_LINK}) — run: make gh-app-install"
    return 0
  fi
  if ! git config --global --get-all credential.helper 2>/dev/null | grep -qxF "${HELPER_CMD}"; then
    printf '%s\n' "GitHub App: git credential helper not configured — run: make gh-app-install"
    return 0
  fi
  if ! command -v gh >/dev/null 2>&1; then
    printf '%s\n' "GitHub App: gh not installed — install it, then run: make gh-app-install"
    return 0
  fi
  printf '%s\n' "GitHub App: wired (App ID ${id}, helper ${HELPER_LINK}, git credential helper configured)"
}

cmd_uninstall() {
  if [ -L "${HELPER_LINK}" ]; then
    if [ "$(readlink "${HELPER_LINK}")" = "${HELPER_REPO}" ]; then
      rm "${HELPER_LINK}"
      printf '%s\n' "GitHub App: helper link removed (${HELPER_LINK})"
    else
      printf '%s\n' "GitHub App: ${HELPER_LINK} points elsewhere — left alone"
    fi
  else
    printf '%s\n' "GitHub App: no helper link to remove"
  fi
  local current=""
  current="$(git config --global --get-all credential.helper 2>/dev/null || true)"
  if printf '%s\n' "${current}" | grep -qxF "${HELPER_CMD}"; then
    if [ -s "${PREV_HELPER_FILE}" ]; then
      # Restore the recorded previous helpers, first value then --add.
      local first=1 line=""
      git config --global --unset-all credential.helper 2>/dev/null || true
      while IFS= read -r line; do
        if [ "${first}" = "1" ]; then
          git config --global credential.helper "${line}"
          first=0
        else
          git config --global --add credential.helper "${line}"
        fi
      done < "${PREV_HELPER_FILE}"
      rm -f "${PREV_HELPER_FILE}"
      printf '%s\n' "GitHub App: previous git credential helper restored"
    else
      git config --global --unset credential.helper 2>/dev/null || true
      printf '%s\n' "GitHub App: git credential helper removed (none recorded before)"
    fi
  else
    printf '%s\n' "GitHub App: git credential helper is not ours — left alone"
  fi
  printf '%s\n' "GitHub App: key and conf kept (${GH_APP_CONF_DIR}) — re-run install to re-wire"
}

case "${1:-}" in
  install) cmd_install ;;
  status) cmd_status ;;
  uninstall) cmd_uninstall ;;
  --help|-h|help) usage ;;
  *)
    usage >&2
    exit 2
    ;;
esac
