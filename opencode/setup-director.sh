#!/usr/bin/env bash
set -euo pipefail

# setup-director.sh — install the Director binary only. The opencode
# integration (plugins/director.js, commands/director-*.md) ships with the
# repo; the installer wiring (`director install --opencode`) is never run.
# Idempotent: safe to re-run; an existing healthy install is left alone.
# Skip with: SKIP_DIRECTOR=1 (e.g. non-macOS CI boxes, minimal setups).
# Align a drifted install with: FORCE_DIRECTOR=1 (reinstalls the pinned
# version, same as FORCE_OPENCODE in setup.sh).
#
# Version pin: DIRECTOR_VERSION comes from versions.env at the repo root
# (see header there). Single declared source (issue #1200): both the
# installer and the binary come from upstream colinsurprenant/director
# releases — the pin is an upstream tag; the mlhamel/director fork is
# never consulted (no releases of its own, sits behind upstream).
# Override with DIRECTOR_VERSION=vX.Y.Z (an upstream release tag).

DIRECTOR_INSTALL_DIR="${HOME}/.local/bin"
# Upstream: the declared single source for installer and binary (its pin
# state is recorded beside DIRECTOR_VERSION in versions.env).
DIRECTOR_REPO="colinsurprenant/director"
# shellcheck source=../versions.env
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/versions.env"
DIRECTOR_VERSION="${DIRECTOR_VERSION:?versions.env did not set DIRECTOR_VERSION}"

# The "factory" sign: shared cosmetic header (banner.sh at the repo root).
if [ -f "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/banner.sh" ]; then
  . "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/banner.sh"; show_banner
fi

if [ "${SKIP_DIRECTOR:-0}" = "1" ]; then
  echo "SKIP_DIRECTOR=1 — skipping Director setup"
  exit 0
fi

director_version() {
  local output
  output="$("$1" version 2>/dev/null)" || return 1
  output="${output#director }"
  output="${output#version }"
  if [[ "${output}" =~ ^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]]; then
    printf '%s.%s.%s\n' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}"
  else
    return 1
  fi
}

director_older() {
  local old_major old_minor old_patch new_major new_minor new_patch
  IFS=. read -r old_major old_minor old_patch <<< "$1"
  IFS=. read -r new_major new_minor new_patch <<< "$2"
  (( 10#${old_major} < 10#${new_major} ||
     (10#${old_major} == 10#${new_major} && 10#${old_minor} < 10#${new_minor}) ||
     (10#${old_major} == 10#${new_major} && 10#${old_minor} == 10#${new_minor} &&
      10#${old_patch} < 10#${new_patch}) ))
}

canonical="${DIRECTOR_INSTALL_DIR}/director"
legacy="/usr/local/bin/director"
pin="${DIRECTOR_VERSION#v}"
[[ "${pin}" =~ ^[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$ ]] || {
  echo "Error: unsupported Director pin ${DIRECTOR_VERSION}" >&2
  exit 1
}
while IFS= read -r binary; do
  printf 'Director binary: %s (%s)\n' "${binary}" "$(director_version "${binary}" || printf unknown)"
done < <(type -aP director || true)

stale_legacy=0
legacy_version=""
if [ -f "${legacy}" ] && [ -x "${legacy}" ] && ! [ "${legacy}" -ef "${canonical}" ]; then
  legacy_version="$(director_version "${legacy}" || true)"
  if [ -n "${legacy_version}" ] && director_older "${legacy_version}" "${pin}"; then
    stale_legacy=1
    echo "Stale Director binary: ${legacy} (${legacy_version}; pinned ${DIRECTOR_VERSION})"
    if [ "${DIRECTOR_CLEANUP_LEGACY:-0}" != "1" ]; then
      echo "Error: re-run with DIRECTOR_CLEANUP_LEGACY=1 to delete ${legacy} after verifying ${canonical}; no backup is kept." >&2
      exit 1
    fi
  fi
fi

canonical_version="$(director_version "${canonical}" || true)"
if [ "${canonical_version}" = "${pin}" ] &&
   { [ "${stale_legacy}" = "1" ] ||
     { [ "${FORCE_DIRECTOR:-0}" != "1" ] && "${canonical}" doctor >/dev/null 2>&1; }; }; then
  if [ "${stale_legacy}" = "1" ]; then
    echo "Director already installed at the pin, awaiting legacy cleanup: ${canonical} (${canonical_version})"
  else
    echo "Director already installed and healthy: ${canonical} (${canonical_version})"
  fi
else
  if [ "${FORCE_DIRECTOR:-0}" = "1" ]; then
    echo "FORCE_DIRECTOR=1 — reinstalling pinned ${DIRECTOR_VERSION}..."
  fi
  echo "Installing Director ${DIRECTOR_VERSION} from github.com/${DIRECTOR_REPO}..."
  curl -fsSL "https://raw.githubusercontent.com/${DIRECTOR_REPO}/main/install.sh" | sh -s -- --version "${DIRECTOR_VERSION}"
fi

if [ "$(director_version "${canonical}" || true)" != "${pin}" ]; then
  echo "Error: expected pinned Director ${DIRECTOR_VERSION} at ${canonical}; refusing legacy cleanup." >&2
  exit 1
fi

if [ "${stale_legacy}" = "1" ]; then
  if [ "${legacy}" -ef "${canonical}" ] ||
     [ "$(director_version "${legacy}" || true)" != "${legacy_version}" ]; then
    echo "Error: legacy Director changed during setup; refusing cleanup." >&2
    exit 1
  fi
  echo "Deleting stale Director binary: ${legacy} (DIRECTOR_CLEANUP_LEGACY=1; no backup)"
  if [ -w "$(dirname "${legacy}")" ]; then
    rm -- "${legacy}" || {
      echo "Error: could not delete ${legacy}; check directory permissions." >&2
      exit 1
    }
  elif ! command -v sudo >/dev/null 2>&1 || ! sudo rm -- "${legacy}"; then
    echo "Error: could not delete ${legacy}; sudo permission is required." >&2
    exit 1
  fi
  hash -r
fi

if ! command -v director >/dev/null 2>&1; then
  export PATH="${DIRECTOR_INSTALL_DIR}:${PATH}"
fi

resolved="$(command -v director || true)"
if ! [ "${resolved}" -ef "${canonical}" ]; then
  echo "Error: ${resolved:-no binary} shadows ${canonical}; put ${DIRECTOR_INSTALL_DIR} first on PATH and re-run." >&2
  exit 1
fi

# The opencode side is repo-owned (plugins/director.js is the guarded V2
# stopgap port; commands/director-*.md are the slash commands). Never run
# the upstream wiring: its managed artifacts would clobber the maintained
# copies.

echo "Verifying..."
"${canonical}" doctor || exit 1

echo "Director is set up: binary on PATH, hub at ~/.director (opencode plugin ships with the repo)"
