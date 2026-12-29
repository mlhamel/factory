#!/usr/bin/env bash
set -euo pipefail

# prek-wrapper.sh — the PATH prek of the queue image (issue #1215).
# docker/projects/factory.Dockerfile installs this script at
# /usr/local/bin/prek while the real binary lives at /usr/local/libexec/prek
# next to a store baked at image-build time (/usr/local/share/prek/home,
# prepared for the `.pre-commit-config.yaml` shellcheck hook so `make
# lint-shell` works in slots). The slot rootfs runs --read-only and prek
# opens, locks and creates directories inside its store on every run, so a
# store cannot be used in place: on first use the wrapper hydrates a
# writable copy into ${XDG_CACHE_HOME:-$HOME/.cache}/prek (the slot's
# /home/agent tmpfs) via a staged copy plus an atomic rename — concurrent
# first-run sessions race on one rename and the loser drops its stage and
# proceeds on the winner's store — and rewrites the baked store path out of
# every text file inside it (the baked python venv entry points carry
# absolute shebangs). An explicit PREK_HOME from the caller is honored
# as-is, without seeding.

readonly PREK_REAL="/usr/local/libexec/prek"
readonly PREK_BAKED_STORE="/usr/local/share/prek/home"

if [ -n "${PREK_HOME+x}" ]; then
  exec "${PREK_REAL}" "$@"
fi

if [ -z "${HOME:-}" ]; then
  exec "${PREK_REAL}" "$@"
fi

runtime="${XDG_CACHE_HOME:-${HOME}/.cache}/prek"

if [ ! -e "${runtime}" ] && [ -d "${PREK_BAKED_STORE}" ]; then
  parent="$(dirname "${runtime}")"
  mkdir -p "${parent}"
  stage="$(mktemp -d "${parent}/prek-home-staging-XXXXXX")"
  cp -a "${PREK_BAKED_STORE}/." "${stage}/"
  while IFS= read -r -d '' affected; do
    sed -i "s|${PREK_BAKED_STORE}|${runtime}|g" "${affected}"
  done < <(grep -rlIZ -- "${PREK_BAKED_STORE}" "${stage}" || true)
  if ! mv -T "${stage}" "${runtime}" 2>/dev/null; then
    rm -rf -- "${stage:?prek-wrapper: staging directory unset}"
  fi
fi

export PREK_HOME="${runtime}"
exec "${PREK_REAL}" "$@"
