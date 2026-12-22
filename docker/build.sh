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
# After a successful build each image's tag is stamped under the factory
# state root (${HOME}/.local/share/factory/docker — HOME-derived like the
# queue state base, install.go's stateQueueBase, no XDG override; the
# images are docker-daemon state and machine-global, so the stamp must
# be too, not per-checkout). sync.sh's images component reads those
# stamps to converge the images to the pin without rebuilding (#647).
# Each stamp line reads
#
#   <opencode pin> <content hash>
#
# — the pin from versions.env plus the layer's content hash from
# image-hash.sh: the layer's Dockerfile plus docker/build.sh and
# .dockerignore (#1023). sync.sh's images component converges: pin moved
# → rebuild, pin unchanged + hash unchanged → fast no-op, pin unchanged
# but hash different (a merged Dockerfile change) → rebuild too. The
# write is best-effort: the images are the deliverable, the stamp is
# only provenance, and a failed write just leaves sync reporting the
# layer as never-built (run: make docker-build).
#
# REPO picks the layer and defaults to factory; it is validated against
# the docker/projects/*.Dockerfile files, so an unknown name fails before
# any docker call with the available layers named.
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
repo_root="$(cd "${script_dir}/.." && pwd)"

# The stamp's content hash has one definition: this helper is also what
# sync.sh's check_images sources before reading the stamp back — reader
# and writer only agree when they hash the same inputs the same way
# (#1023), so the file is sourced, never copied.
# shellcheck source=docker/image-hash.sh
. "${script_dir}/image-hash.sh"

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

# The queue-image build marker (#1051): both Dockerfiles stamp
# /etc/queue-image-build-<pin> in their final layer with this checkout's
# sha and the UTC build date, passed as build-args below. The Dockerfiles
# declare the args without defaults and fail the build on an empty value,
# so a caller that skips them never stamps "unknown".
git_sha="$(git -C "${repo_root}" rev-parse HEAD 2>/dev/null)" || {
  echo "docker-build: not a git checkout — the queue-image build marker has no GIT_SHA to stamp" >&2
  exit 1
}
build_date="$(date -u +%F)"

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
docker build --build-arg "GIT_SHA=${git_sha}" --build-arg "BUILD_DATE=${build_date}" \
  -f docker/base.Dockerfile -t "${base_image}" .
docker build --build-arg "BASE_IMAGE_TAG=${tag}" \
  --build-arg "GIT_SHA=${git_sha}" --build-arg "BUILD_DATE=${build_date}" \
  -f "docker/projects/${repo}.Dockerfile" -t "${image}" .

# Stamp both tags after both builds succeeded — the stamp means "these
# images exist for this pin, built from this content" and is
# machine-global state-root state (see the header). Home-local per-layer
# files: base carries the base image, <layer> carries the layer image.
# Each line is "<pin> <content-hash>" (#1023) — the hash comes from
# image-hash.sh over that layer's Dockerfile plus docker/build.sh and
# .dockerignore, so sync detects a merged content change that left the
# pin untouched. sync.sh converges against it.
stamp_dir="${HOME}/.local/share/factory/docker"
if ! base_hash="$(image_input_hash "${repo_root}" "docker/base.Dockerfile")" ||
  ! layer_hash="$(image_input_hash "${repo_root}" "docker/projects/${repo}.Dockerfile")" ||
  [ -z "${base_hash}" ] || [ -z "${layer_hash}" ]; then
  echo "docker-build: could not hash the layer inputs (sha256sum/shasum) — the stamps are not refreshed; sync will report the layers as not built" >&2
else
  if mkdir -p "${stamp_dir}" &&
    printf '%s\n' "${tag} ${base_hash}" > "${stamp_dir}/base.stamp" &&
    printf '%s\n' "${tag} ${layer_hash}" > "${stamp_dir}/${repo}.stamp"; then
    :
  else
    echo "docker-build: could not write the stamp under ${stamp_dir} — sync will report this layer as never built" >&2
  fi
fi
