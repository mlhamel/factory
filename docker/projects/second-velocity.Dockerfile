# syntax=docker/dockerfile:1

# docker/projects/second-velocity.Dockerfile — thin per-project Rust layer on
# top of the shared queue base image (issue #240 prototype, option B). Builds
# from the factory repo root (the base image carries the opencode/git plumbing;
# only the toolchain differs per queue repo):
#
#   make docker-build REPO=second-velocity
#
# (base first, then this layer; the tag is the versions.env opencode pin)

# BASE_IMAGE_TAG pins the base layer: `make docker-build` derives it from the
# versions.env opencode pin and passes it; no version literal lives here (#639).
ARG BASE_IMAGE_TAG
FROM factory-queue-base:${BASE_IMAGE_TAG}

# the rustup install pipes curl through sh; pipefail makes a failed
# download fail the build.
SHELL ["/bin/bash", "-o", "pipefail", "-c"]

ARG RUST_VERSION=1.99.0

USER root

# The C toolchain the workspace links through: binutils (ld/as) plus gcc
# with the libc dev headers (crt1.o/startfiles) — debian:13-slim ships
# none, and the base layer carries only userland plumbing (#998).
# DL3008: the debian:13-slim tag pins the distro; exact .deb versions would
# churn on every point release and buy nothing over the tag.
# hadolint ignore=DL3008
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        binutils gcc libc6-dev \
    && rm -rf /var/lib/apt/lists/*

ENV RUSTUP_HOME=/usr/local/rustup \
    CARGO_HOME=/usr/local/cargo

# rustfmt + clippy are added at build time — component fetches hit
# static.rust-lang.org, which the session egress fence does not allow
# (#990) — and CARGO_HOME is chowned so in-session cargo can write its
# package cache and .package-cache lock (a root-owned CARGO_HOME broke
# cargo in sessions, #990 gap 1). The chown's uid is exact by
# construction: the base image's useradd pins agent at uid 1000, and
# docs/queue-docker.md documents the queue host at that same non-root
# host uid — the one the runner passes back as --user. RUSTUP_HOME
# stays root-owned: sessions only read the toolchain.
RUN curl -sSf https://sh.rustup.rs \
      | env RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo sh -s -- \
          -y --profile minimal --default-toolchain "${RUST_VERSION}" --no-modify-path \
    && "${CARGO_HOME}/bin/rustup" component add rustfmt clippy \
    && ln -sf "${CARGO_HOME}/bin/"* /usr/local/bin/ \
    && chown -R agent:agent "${CARGO_HOME}" \
    && rustc --version | grep -q "rustc ${RUST_VERSION}" \
    && cargo --version | grep -q "cargo ${RUST_VERSION}" \
    && rustfmt --version | grep -qi rustfmt \
    && cargo clippy --version | grep -qi clippy \
    && rustc --version && cargo --version && rustfmt --version && cargo clippy --version

RUN chown -R agent:agent /home/agent

# DL3066: the runner launches with --user <host-uid>:<gid>; resolvability
# of that numeric id is what matters, the named agent account only anchors
# the interactive-shell identity.
# hadolint ignore=DL3066
USER agent
WORKDIR /workspace
