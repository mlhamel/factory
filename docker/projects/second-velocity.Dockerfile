# syntax=docker/dockerfile:1

# docker/projects/second-velocity.Dockerfile — thin per-project Rust layer on
# top of the shared queue base image (issue #240 prototype, option B). Builds
# from the factory repo root (the base image carries the opencode/git plumbing;
# only the toolchain differs per queue repo):
#
#   docker build -f docker/projects/second-velocity.Dockerfile \
#     -t factory-queue-second-velocity:1.99.0 .
#
# second-velocity uses edition 2024 (needs >=1.85) and the host runs 1.99.0,
# so ARG is the single pin knob, same discipline as GO_VERSION in the factory
# layer. Installed system-wide via rustup so the non-root agent user finds
# cargo/rustc on PATH without a HOME-mounted rustup dir.

FROM factory-queue-base:2.4.5

# the rustup install pipes curl through sh; pipefail makes a failed
# download fail the build.
SHELL ["/bin/bash", "-o", "pipefail", "-c"]

ARG RUST_VERSION=1.99.0

USER root

ENV RUSTUP_HOME=/usr/local/rustup \
    CARGO_HOME=/usr/local/cargo

RUN curl -sSf https://sh.rustup.rs \
      | env RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo sh -s -- \
          -y --profile minimal --default-toolchain "${RUST_VERSION}" --no-modify-path \
    && ln -sf "${CARGO_HOME}/bin/"* /usr/local/bin/ \
    && rustc --version | grep -q "rustc ${RUST_VERSION}" \
    && cargo --version | grep -q "cargo ${RUST_VERSION}" \
    && rustc --version && cargo --version

# DL3066: the runner launches with --user <host-uid>:<gid>; resolvability
# of that numeric id is what matters, the named agent account only anchors
# the interactive-shell identity.
# hadolint ignore=DL3066
USER agent
WORKDIR /workspace
