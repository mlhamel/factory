#!/usr/bin/env bash
# release-build.sh — build the six release archives + SHA256SUMS locally.
#
# The release workflow (.github/workflows/release.yml) calls this script
# with the pushed semver tag, so the whole six-pair matrix is rehearsable
# on the box without GitHub (issue #842):
#
#	scripts/release-build.sh v0.1.0 [dist-dir]
#
# Per the pinned asset contract: factory-<version>-<os>-<arch>.tar.gz
# with <os> in {linux,darwin,windows} and <arch> in {amd64,arm64} —
# <version> is the tag verbatim — packing the binary as `factory`
# (windows: `factory.exe`) at the archive root, plus one SHA256SUMS in
# sha256sum line format covering all six archives.
#
# Builds match the Makefile (CGO_ENABLED=0, -trimpath) and stamp the
# tag via the #841 ldflags variable so `factory --version` reports it:
#
#	go build -ldflags "-X main.version=<tag>" ./cmd/factory
#
# Cross-compilation only: CGO is pinned to 0 for every pair.

set -euo pipefail

die() {
  local msg="${1}"
  printf 'release-build: %s\n' "${msg}" >&2
  exit 1
}

# sum256 — the sha256sum line format on any host: GNU coreutils'
# sha256sum where it exists, BSD shasum -a 256 (same `<hash>  <name>`
# line shape) otherwise.
sum256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$@"
  else
    shasum -a 256 "$@"
  fi
}

tag="${1:-}"
dist="${2:-build/release}"

[ -n "${tag}" ] || die "usage: release-build.sh <tag> [dist-dir] (tag: v[0-9]+.[0-9]+.[0-9]+)"
# Pure-bash validation, no external: a stripped-PATH toolchain check must
# reach the go gate below, and grep would 127 before it.
if ! [[ "${tag}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  die "not a semver tag: '${tag}' (expected v<MAJOR>.<MINOR>.<PATCH>, e.g. v0.1.0)"
fi

command -v go >/dev/null 2>&1 \
  || die "no 'go' on PATH — put the pinned toolchain first (go/install.sh; e.g. PATH=/usr/local/go/bin:\$PATH)"
command -v tar >/dev/null 2>&1 || die "no 'tar' on PATH"
command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 \
  || die "no 'sha256sum' (or 'shasum') on PATH"

factory_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[ -f "${factory_root}/cmd/factory/main.go" ] \
  || die "no cmd/factory in '${factory_root}' — run the script out of the repo checkout"

# Dist is user-facing relative to the caller's cwd, so absolutize it
# before moving inside the checkout.
case "${dist}" in
  /*) ;;
  *) dist="$(pwd)/${dist}" ;;
esac

# Strip trailing slashes before the rm -rf hard stops below: the guards
# match the checkout/$HOME exactly, and "/…/" or "//" must not slip past
# them and still delete the same tree.
while [ "${#dist}" -gt 1 ] && [ "${dist%/}" != "${dist}" ]; do
  dist="${dist%/}"
done

# rm -rf hard stops before the archive cleanup: '.' and '..' typos must
# not turn "clean the dist dir" into "delete the checkout or worse".
case "${dist}" in
  /|"${HOME:-/no-home}"|"${factory_root}"|.) die "refusing dangerous dist dir" ;;
esac
case "${dist}" in
  */..|*/../*|*/.) die "refusing '.'/'..' path segments in the dist dir" ;;
esac

# Clean dist per run: a rehearsed rebuild must not mix archives from an
# older tag or hide behind stale SHA256SUMS.
rm -rf "${dist}"
mkdir -p "${dist}"

# Stage under the freshly cleaned dist; the EXIT trap cleans it up on
# every path, and must survive a pre-assignment exit (empty stage var).
build_stage=""
trap 'if [ -n "${build_stage}" ]; then rm -rf "${build_stage}"; fi' EXIT
build_stage="$(mktemp -d "${dist}/.stage.XXXXXX")" \
  || die "mktemp failed for the build stage in '${dist}'"

# Fixed pair order: also the SHA256SUMS line order, so the checksum file
# is byte-stable across hosts.
pairs=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64)

assets=()
for pair in "${pairs[@]}"; do
  os="${pair%%/*}"
  arch="${pair##*/}"
  exe=factory
  [ "${os}" = "windows" ] && exe=factory.exe
  asset="factory-${tag}-${os}-${arch}.tar.gz"

  rm -rf "${build_stage}"
  mkdir -p "${build_stage}"
  CGO_ENABLED=0 GOOS="${os}" GOARCH="${arch}" go build -trimpath \
    -ldflags "-X main.version=${tag}" \
    -o "${build_stage}/${exe}" ./cmd/factory
  tar -czf "${dist}/${asset}" -C "${build_stage}" "${exe}"
  assets+=("${asset}")
done

# One checksum file, in the fixed pair order, referencing bare archive
# filenames so `sha256sum -c SHA256SUMS` verifies in the dist dir.
(cd "${dist}" && sum256 "${assets[@]}" > SHA256SUMS)

printf 'release-build: %s archives + SHA256SUMS in %s\n' "${#assets[@]}" "${dist}"
