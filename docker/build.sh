#!/usr/bin/env bash
# build.sh — build the Docker session images (base + per-project layer).
#
#   make docker-build                        # base + factory layer
#   make docker-build REPO=second-velocity   # base + second-velocity layer
#
# The image tag is the opencode pin from versions.env — the single source
# of truth, never a literal here (#639): bumping the pin re-tags both
# images without touching the Makefile. The base builds first, then the
# per-repo layer takes it as BASE_IMAGE_TAG, so the layer's FROM always
# matches the tag the base was just tagged with.
#
# REPO picks the layer and defaults to factory; it is validated against
# the docker/projects/*.Dockerfile files, so an unknown name fails before
# any docker call with the available layers named.
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
repo_root="$(cd "${script_dir}/.." && pwd)"

usage() {
  echo "usage: make docker-build REPO=<layer>  (layer = a docker/projects/<name>.Dockerfile; default factory)" >&2
}

# The tag follows the versions.env contract: consumers source the file, and
# a pre-set OPENCODE_VERSION override keeps winning over the file. The `!`
# keeps a failed source on the readable path under set -e — otherwise the
# assignment's non-zero status would exit silently before the checks below.
if ! tag="$(. "${repo_root}/versions.env" >/dev/null 2>&1 && printf '%s' "${OPENCODE_VERSION:-}")"; then
  echo "docker-build: could not read versions.env from ${repo_root}" >&2
  exit 1
fi
if [ -z "${tag}" ]; then
  echo "docker-build: no OPENCODE_VERSION pin in versions.env" >&2
  exit 1
fi

repo="${REPO:-factory}"

# Available layers come from the filesystem, so a new
# docker/projects/<name>.Dockerfile is selectable without editing anything.
available=()
for dockerfile in "${repo_root}"/docker/projects/*.Dockerfile; do
  [ -e "${dockerfile}" ] || {
    echo "docker-build: no project layers under ${repo_root}/docker/projects/" >&2
    exit 1
  }
  available+=("$(basename "${dockerfile}" .Dockerfile)")
done

found=""
for name in "${available[@]}"; do
  if [ "${name}" = "${repo}" ]; then
    found="yes"
    break
  fi
done
if [ -z "${found}" ]; then
  echo "docker-build: unknown REPO '${repo}' — available layers: ${available[*]} (docker/projects/<layer>.Dockerfile)" >&2
  usage
  exit 1
fi

base_image="factory-queue-base:${tag}"
image="factory-queue-${repo}:${tag}"

cd "${repo_root}"
docker build -f docker/base.Dockerfile -t "${base_image}" .
docker build --build-arg "BASE_IMAGE_TAG=${tag}" \
  -f "docker/projects/${repo}.Dockerfile" -t "${image}" .
