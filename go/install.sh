#!/usr/bin/env bash
set -euo pipefail

# The "factory" sign: shared cosmetic header (banner.sh at the repo root).
_factory_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ -f "${_factory_root}/banner.sh" ]; then . "${_factory_root}/banner.sh"; show_banner; fi

# install.sh — install the pinned Go toolchain (versions.env GO_VERSION).
#
#   sudo ./install.sh            # system install (/usr/local/go, /usr/local/bin)
#   ./install.sh --dry-run       # print the plan, install nothing
#
# Why provisioned instead of GOTOOLCHAIN=auto: go.mod requires >= 1.26.0
# while the distro go is older, and a host GOENV with GOSUMDB=off +
# GOPROXY=direct makes Go's own toolchain auto-download fail opaquely
# (issue #152). The official go.dev tarball is checksummed against the
# release manifest before it lands.
#
# Sudo-less install (also how the tests run this script):
#   GO_PREFIX="$HOME/.local/go" GO_BIN_DIR="$HOME/.local/bin" ./install.sh
#
# Extra knobs:
#   GO_SKIP_INSTALL=1  # only (re)write the go/gofmt symlinks
#   FORCE_GO=1         # replace an existing install even when at the pin
#   GO_BIN_DIR=none    # no go/gofmt on the default PATH at all

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DRY_RUN=0
[ "${1:-}" = "--dry-run" ] && DRY_RUN=1

# shellcheck source=../versions.env
. "${DIR}/../versions.env"
GO_VERSION="${GO_VERSION:?versions.env did not set GO_VERSION}"

GO_PREFIX="${GO_PREFIX:-/usr/local/go}"
GO_BIN_DIR="${GO_BIN_DIR:-/usr/local/bin}"

case "$(uname -s)" in
  Linux)  GOOS=linux ;;
  Darwin) GOOS=darwin ;;
  *) echo "Error: unsupported OS '$(uname -s)' — extend go/install.sh." >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64) GOARCH=amd64 ;;
  aarch64 | arm64) GOARCH=arm64 ;;
  *) echo "Error: unsupported architecture '$(uname -m)' — extend go/install.sh." >&2; exit 1 ;;
esac

TARBALL="go${GO_VERSION}.${GOOS}-${GOARCH}.tar.gz"
DL_JSON_URL="https://go.dev/dl/?mode=json&include=all"
TARBALL_URL="https://go.dev/dl/${TARBALL}"

current_version() {
  if [ -f "${GO_PREFIX}/VERSION" ]; then
    head -n 1 "${GO_PREFIX}/VERSION"
  elif [ -x "${GO_PREFIX}/bin/go" ]; then
    "${GO_PREFIX}/bin/go" env GOVERSION 2>/dev/null || true
  else
    printf 'missing'
  fi
}

# The nearest existing ancestor decides writability: the final parent may
# not exist yet (e.g. GO_PREFIX under a to-be-created ~/.local).
writable_parent() {
  local d="$1"
  while [ "${d}" != "/" ] && [ ! -d "${d}" ]; do
    d="$(dirname "${d}")"
  done
  [ -d "${d}" ] && [ -w "${d}" ]
}

# sudo as needed: only where a write target's tree is not user-writable.
SUDO=""
if [ "$(id -u)" != 0 ]; then
  if ! writable_parent "${GO_PREFIX}" || { [ "${GO_BIN_DIR}" != "none" ] && ! writable_parent "${GO_BIN_DIR}"; }; then
    if command -v sudo >/dev/null 2>&1; then
      SUDO="sudo"
    else
      echo "Error: ${GO_PREFIX} and ${GO_BIN_DIR} are not writable and sudo is unavailable." >&2
      echo "Install without root instead:" >&2
      echo "  GO_PREFIX=\"\$HOME/.local/go\" GO_BIN_DIR=\"\$HOME/.local/bin\" ./install.sh" >&2
      exit 1
    fi
  fi
fi

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# 1. Is the pinned toolchain already where GO_PREFIX wants it?
CURRENT="$(current_version)"
INSTALL_NEEDED=0
SKIP_NOTE=""
if [ "${CURRENT}" = "go${GO_VERSION}" ] && [ "${FORCE_GO:-0}" != "1" ]; then
  echo "[go] ${GO_PREFIX} already at ${CURRENT} — skipping install"
else
  INSTALL_NEEDED=1
  if [ "${CURRENT}" != "missing" ]; then
    SKIP_NOTE="replacing ${CURRENT} with go${GO_VERSION}"
  fi
fi
if [ "${GO_SKIP_INSTALL:-0}" = "1" ] && [ "${INSTALL_NEEDED}" = "1" ]; then
  echo "[go] WARN GO_SKIP_INSTALL=1 and ${GO_PREFIX} is ${CURRENT} (want go${GO_VERSION}) — symlinks only" >&2
  INSTALL_NEEDED=0
fi

# 2. Per-target dry-run plan.
if [ "${DRY_RUN}" = 1 ]; then
  if [ "${INSTALL_NEEDED}" = "1" ]; then
    if [ -n "${SKIP_NOTE}" ]; then echo "# ${SKIP_NOTE}"; fi
    echo "curl -fsSL --retry 3 -o <tmp>/${TARBALL} ${TARBALL_URL}"
    echo "sha256 check of <tmp>/${TARBALL} against ${DL_JSON_URL}"
    echo "tar -C <tmp> -xzf <tmp>/${TARBALL}; rm -rf ${GO_PREFIX}; cp -a <tmp>/go ${GO_PREFIX}"
  else
    echo "# ${GO_PREFIX} is ${CURRENT} — download/install would be skipped"
  fi
  if [ "${GO_BIN_DIR}" != "none" ]; then
    echo "ln -sfn ${GO_PREFIX}/bin/go ${GO_BIN_DIR}/go"
    echo "ln -sfn ${GO_PREFIX}/bin/gofmt ${GO_BIN_DIR}/gofmt"
  else
    echo "# GO_BIN_DIR=none — no PATH symlinks"
  fi
  exit 0
fi

# 3. Download, verify against the go.dev release manifest, install.
if [ "${INSTALL_NEEDED}" = "1" ]; then
  for tool in curl python3 tar; do
    if ! command -v "${tool}" >/dev/null 2>&1; then
      echo "Error: ${tool} is required to install the Go toolchain (packages step installs it)." >&2
      exit 1
    fi
  done
  WORK="$(mktemp -d "${TMPDIR:-/tmp}/factory-go-install.XXXXXX")"
  trap 'rm -rf "${WORK}"' EXIT

  echo "[go] fetching the release manifest for ${TARBALL} checksums..."
  curl -fsSL --retry 3 -o "${WORK}/dl.json" "${DL_JSON_URL}"
  EXPECTED_SHA="$(python3 - "${WORK}/dl.json" "${TARBALL}" <<'PY'
import json, sys
with open(sys.argv[1]) as fh:
    releases = json.load(fh)
for release in releases:
    for entry in release.get("files", []):
        if entry.get("filename") == sys.argv[2]:
            print(entry["sha256"])
            sys.exit(0)
sys.exit(1)
PY
)"
  if [ -z "${EXPECTED_SHA}" ]; then
    echo "Error: ${TARBALL} not in the go.dev release manifest; refusing an unverified install." >&2
    exit 1
  fi

  echo "[go] downloading ${TARBALL_URL} ..."
  curl -fsSL --retry 3 -o "${WORK}/${TARBALL}" "${TARBALL_URL}"
  ACTUAL_SHA="$(sha256_of "${WORK}/${TARBALL}")"
  if [ "${ACTUAL_SHA}" != "${EXPECTED_SHA}" ]; then
    echo "Error: checksum mismatch for ${TARBALL}: expected ${EXPECTED_SHA}, got ${ACTUAL_SHA}" >&2
    exit 1
  fi

  if [ -n "${SKIP_NOTE}" ]; then
    echo "[go] ${SKIP_NOTE}"
  fi
  echo "[go] extracting into ${GO_PREFIX} ..."
  tar -C "${WORK}" -xzf "${WORK}/${TARBALL}"
  if [ -e "${GO_PREFIX}" ] || [ -L "${GO_PREFIX}" ]; then
    ${SUDO} rm -rf "${GO_PREFIX}"
  fi
  ${SUDO} mkdir -p "$(dirname "${GO_PREFIX}")"
  ${SUDO} cp -a "${WORK}/go" "${GO_PREFIX}"
  echo "[go] installed ${GO_VERSION} at ${GO_PREFIX}"
fi

# 4. go + gofmt onto the default PATH.
if [ "${GO_BIN_DIR}" != "none" ]; then
  ${SUDO} mkdir -p "${GO_BIN_DIR}"
  ${SUDO} ln -sfn "${GO_PREFIX}/bin/go" "${GO_BIN_DIR}/go"
  ${SUDO} ln -sfn "${GO_PREFIX}/bin/gofmt" "${GO_BIN_DIR}/gofmt"
  case ":${PATH}:" in
    *":${GO_BIN_DIR}:"*) ;;
    *) echo "[go] NOTE ${GO_BIN_DIR} is not on PATH in this shell; add it to see the new go" >&2 ;;
  esac
else
  echo "[go] GO_BIN_DIR=none — skipping PATH symlinks"
fi

echo "[go] done: $(current_version) at ${GO_PREFIX}, bin at ${GO_BIN_DIR}"
