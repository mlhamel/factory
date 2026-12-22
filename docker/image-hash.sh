#!/usr/bin/env bash
# image-hash.sh — the content hash a docker session-image stamp carries.
# One implementation, two consumers, byte-for-byte the same pipeline on
# both sides: docker/build.sh stamps after a successful build and sync.sh
# reads the stamp back in check_images, and the two only agree when they
# hash the same inputs the same way (#1023) — so this file is sourced,
# never copied.
#
# A layer's content inputs are what `docker build` consumes: the layer's
# Dockerfile (docker/base.Dockerfile or docker/projects/<repo>.Dockerfile),
# the build entrypoint docker/build.sh, and the build-context filter
# .dockerignore. Any change to them lands in the hash without touching the
# versions.env pin, so a merged Dockerfile change marks its layer drifted
# on the next `make sync`. The bytes are hashed under fixed relative
# labels, never absolute paths — a stamp built from one checkout must
# still compare equal when sync runs from the same checkout at a
# different mount point. An absent input contributes its label and no
# bytes: the hash changes again the moment the file exists, exactly like
# the build context it filters. Full sha256 hex (sha256sum, with the
# shasum -a 256 fallback install.sh established).

# image_input_bytes <root> <dockerfile-rel> — the exact byte stream hashed:
# for each input, its relative label on one line, then the file's bytes
# when the file exists.
image_input_bytes() {
  local root="$1" dockerfile="$2" rel=""
  for rel in "${dockerfile}" "docker/build.sh" ".dockerignore"; do
    printf '%s\n' "${rel}"
    if [ -f "${root}/${rel}" ]; then
      cat "${root}/${rel}"
    fi
  done
}

# image_input_hash <root> <dockerfile-rel> — prints the layer's full
# sha256 hex on stdout. <dockerfile-rel> is the layer Dockerfile's path
# relative to <root> (docker/base.Dockerfile or
# docker/projects/<repo>.Dockerfile). Fails (exit 1, message on stderr)
# when no hash tool is available — callers decide whether that drifts or
# downgrades to the pin-only check.
image_input_hash() {
  local root="$1" dockerfile="$2" sum=""
  if command -v sha256sum >/dev/null 2>&1; then
    sum="$(image_input_bytes "${root}" "${dockerfile}" | sha256sum)"
  elif command -v shasum >/dev/null 2>&1; then
    sum="$(image_input_bytes "${root}" "${dockerfile}" | shasum -a 256)"
  else
    echo "image-hash.sh: neither sha256sum nor shasum is available — the layer content hash cannot be computed" >&2
    return 1
  fi
  printf '%s\n' "${sum%% *}"
}
