# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/projects/second-velocity.Dockerfile: runtime CARGO_HOME (#1001) --
#
# Sessions launch --read-only with an arbitrary numeric --user
# (docker/session-run.sh), so the Rust layer's build-time CARGO_HOME
# (/usr/local/cargo — where the rustup shims land) is unwritable at runtime
# and every cargo invocation died until the agent exported an override by
# hand. The image cannot be exercised here (docker is stubbed across the
# suite; a real build lives behind CI's hadolint/dockerfiles job and a
# make docker-build probe), so the case pins the ENV contract of the live
# Dockerfile: build-time cargo home /usr/local/cargo, shims symlinked into
# /usr/local/bin, and a runtime ENV CARGO_HOME=/home/agent/.cargo — the
# tmpfs-covered $HOME default — that must be the last CARGO_HOME the file
# sets (no later reset onto the read-only path). #1007 extends the contract
# to the runtime PATH: `cargo install` writes $CARGO_HOME/bin on the
# per-session tmpfs — invisible to the build-time symlink chain — so the
# image must also ENV PATH=/home/agent/.cargo/bin:${PATH} (immediately
# after the runtime CARGO_HOME it derives from) or an installed tool is
# invocable only by its explicit ~/.cargo/bin/<tool> path.

case_second_velocity_runtime_cargo_home() {
  new_case
  local df runtime_ln last_usrl path_ln
  df="${ROOT}/docker/projects/second-velocity.Dockerfile"
  check_contains "${df}" 'ENV CARGO_HOME=/home/agent/.cargo' \
    "the Rust layer points the runtime CARGO_HOME at the writable /home/agent"
  # ...and nothing after it may reset CARGO_HOME onto the read-only
  # /usr/local/cargo: the runtime ENV must be the last cargo-home value.
  runtime_ln="$(grep -n 'ENV CARGO_HOME=/home/agent/.cargo' "${df}" | head -1 | cut -d: -f1)"
  last_usrl="$(grep -n 'CARGO_HOME=/usr/local' "${df}" | tail -1 | cut -d: -f1)"
  if [ -n "${runtime_ln}" ] && [ -n "${last_usrl}" ] \
    && [ "${runtime_ln}" -gt "${last_usrl}" ]; then
    : ;
  else
    echo "  FAIL: the runtime ENV CARGO_HOME must follow every build-time /usr/local/cargo occurrence (no later reset onto the read-only path)" >&2
    CASE_FAILED=1
  fi
  # The build-time home stays /usr/local/cargo so the shim install keeps
  # landing there; the RUN's env prefixes must not inherit a drift.
  check_contains "${df}" \
    'env RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo sh' \
    "the rustup RUN keeps its build-time /usr/local/cargo CARGO_HOME"
  # shellcheck disable=SC2016  # the needle matches the literal Dockerfile ln line, ${CARGO_HOME} must not expand here
  check_contains "${df}" 'ln -sf "${CARGO_HOME}/bin/"* /usr/local/bin/' \
    "the rustup shims stay symlinked into /usr/local/bin regardless of the runtime CARGO_HOME"
  # (#1007) the runtime bin dir rides PATH: cargo install lands its
  # binaries in $CARGO_HOME/bin on the per-session tmpfs, the build-time
  # symlink chain covers only /usr/local/cargo, and without the ENV an
  # installed tool resolves only via its explicit ~/.cargo/bin/<tool>
  # path. Needled literally: ${PATH} must reach the Dockerfile unexpanded.
  # shellcheck disable=SC2016  # the needle matches the literal Dockerfile ENV line, ${PATH} must not expand here
  check_contains "${df}" 'ENV PATH=/home/agent/.cargo/bin:${PATH}' \
    "the Rust layer puts the runtime cargo bin dir on PATH so installed tools resolve by bare name (#1007)"
  # ...and the PATH ENV must follow the runtime CARGO_HOME ENV: the bin
  # dir derives from the runtime cargo home, and nothing after may move it.
  path_ln="$(grep -n 'ENV PATH=/home/agent/.cargo/bin' "${df}" | head -1 | cut -d: -f1)"
  if [ -n "${runtime_ln}" ] && [ -n "${path_ln}" ] \
    && [ "${path_ln}" -gt "${runtime_ln}" ]; then
    : ;
  else
    echo "  FAIL: the PATH ENV must follow the runtime ENV CARGO_HOME (the bin dir derives from the runtime cargo home)" >&2
    CASE_FAILED=1
  fi
  finish_case
}

run_case "docker-second-velocity-runtime-cargo-home-1001" \
  case_second_velocity_runtime_cargo_home
