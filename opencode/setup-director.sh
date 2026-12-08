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
# (see header there). Note the installer script is fetched from the
# mlhamel/director fork, but the script itself downloads its binary from
# colinsurprenant/director releases — the fork has no releases of its own,
# so the pin in versions.env is an upstream tag. Override with
# DIRECTOR_VERSION=vX.Y.Z.

DIRECTOR_INSTALL_DIR="${HOME}/.local/bin"
DIRECTOR_REPO="mlhamel/director"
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

if command -v director >/dev/null 2>&1 && director doctor >/dev/null 2>&1; then
  installed_ver="$(director version 2>/dev/null || echo unknown)"
  echo "Director already installed and healthy: $(command -v director) (${installed_ver})"
  if [ "${FORCE_DIRECTOR:-0}" = "1" ]; then
    echo "FORCE_DIRECTOR=1 — reinstalling pinned ${DIRECTOR_VERSION}..."
  else
    case "${installed_ver}" in
      *"${DIRECTOR_VERSION}"*) ;;
      *) echo "NOTE installed version differs from pinned ${DIRECTOR_VERSION} — FORCE_DIRECTOR=1 to align, or remove $(command -v director) and re-run" >&2 ;;
    esac
    exit 0
  fi
fi

echo "Installing Director ${DIRECTOR_VERSION} from github.com/${DIRECTOR_REPO}..."
curl -fsSL "https://raw.githubusercontent.com/${DIRECTOR_REPO}/main/install.sh" | sh -s -- --version "${DIRECTOR_VERSION}"

if ! command -v director >/dev/null 2>&1; then
  export PATH="${DIRECTOR_INSTALL_DIR}:${PATH}"
fi

command -v director >/dev/null 2>&1 || {
  echo "Error: director binary not found on PATH after install (expected ${DIRECTOR_INSTALL_DIR})" >&2
  exit 1
}

# The opencode side is repo-owned (plugins/director.js is the guarded V2
# stopgap port; commands/director-*.md are the slash commands). Never run
# the upstream wiring: its managed artifacts would clobber the maintained
# copies.

echo "Verifying..."
director doctor || exit 1

echo "Director is set up: binary on PATH, hub at ~/.director (opencode plugin ships with the repo)"
