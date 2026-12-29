#!/usr/bin/env bash
set -euo pipefail

# install-prek.sh — provision the pinned prek release binary in a docker
# RUN (docker/projects/factory.Dockerfile, issue #1215). The caller's RUN
# sources versions.env first: this script takes PREK_VERSION plus
# PREK_SHA256_X86_64/PREK_SHA256_AARCH64 from that sourcing and the build
# arch from dpkg (dpkg's arch names map onto the sha256 pin suffixes, the
# source the gh install in docker/base.Dockerfile uses), downloads the
# matching musl release tarball, verifies its sha256 against the pin,
# installs the real binary at /usr/local/libexec/prek (the PATH entry
# /usr/local/bin/prek is docker/prek-wrapper.sh, installed separately) and
# confirms the binary reports its pinned version. Same trust model as
# go/install.sh: the build host is unfenced, the digest pins are the fence.

die() {
  echo "install-prek.sh: $1" >&2
  exit 1
}

: "${PREK_VERSION:?install-prek.sh: PREK_VERSION missing - the RUN must source versions.env first}"
: "${PREK_SHA256_X86_64:?install-prek.sh: PREK_SHA256_X86_64 missing - the RUN must source versions.env first}"
: "${PREK_SHA256_AARCH64:?install-prek.sh: PREK_SHA256_AARCH64 missing - the RUN must source versions.env first}"

arch="$(dpkg --print-architecture 2>/dev/null)" || die "dpkg unavailable - the queue base image is a dpkg distro"
case "${arch}" in
  amd64) asset="prek-x86_64-unknown-linux-musl"; expected_sha="${PREK_SHA256_X86_64}" ;;
  arm64) asset="prek-aarch64-unknown-linux-musl"; expected_sha="${PREK_SHA256_AARCH64}" ;;
  *) die "unsupported dpkg architecture '${arch}' - prek publishes amd64 and arm64 musl builds" ;;
esac

url="https://github.com/j178/prek/releases/download/${PREK_VERSION}/${asset}.tar.gz"
work="$(mktemp -d)"
trap 'rm -rf "${work:?}"' EXIT

echo "[prek] downloading ${url}"
curl -fsSL --retry 3 -o "${work}/prek.tar.gz" "${url}"

actual="$(sha256sum "${work}/prek.tar.gz" | awk '{print $1}')"
if [ "${actual}" != "${expected_sha}" ]; then
  die "prek tarball sha256 mismatch: expected ${expected_sha}, got ${actual} (${url})"
fi

tar -xzf "${work}/prek.tar.gz" -C "${work}"
if [ ! -f "${work}/prek" ]; then
  die "unexpected ${asset}.tar.gz layout: no prek binary at the archive root, re-check the ${PREK_VERSION} release"
fi

install -m 0755 "${work}/prek" /usr/local/libexec/prek

reported="$(/usr/local/libexec/prek --version)"
case "${reported}" in
  *" ${PREK_VERSION#v}"*) echo "[prek] ${reported} installed at /usr/local/libexec/prek for ${arch}" ;;
  *) die "installed prek reports '${reported}', expected ${PREK_VERSION#v}" ;;
esac
