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

# The C link tooling rustc needs on linux-gnu (the cc driver + binutils'
# GNU ld/as) — absent from the slim base. A session cannot install either
# itself: the egress fence (#649) denies deb.debian.org, the session user
# is not root, so the layer bakes them (#999).
# DL3008: the layer FROMs the pinned base tag; exact .deb versions would
# churn on every point release and buy nothing over that pin.
# hadolint ignore=DL3008
RUN apt-get update \
    && apt-get install -y --no-install-recommends binutils gcc \
    && rm -rf /var/lib/apt/lists/*

ENV RUSTUP_HOME=/usr/local/rustup \
    CARGO_HOME=/usr/local/cargo

# rustfmt + clippy ride in with the toolchain install (--component), not
# via a later `rustup component add`: that fetches the component archives
# from static.rust-lang.org, which the session egress fence (#649) denies,
# so a missing component is unworkable in-session (#999) — the image must
# ship the full fmt/clippy gate out of the box.
RUN curl -sSf https://sh.rustup.rs \
      | env RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo sh -s -- \
          -y --profile minimal --default-toolchain "${RUST_VERSION}" --no-modify-path \
          --component rustfmt --component clippy \
    && ln -sf "${CARGO_HOME}/bin/"* /usr/local/bin/ \
    && installed="$(rustup component list --installed)" \
    && printf '%s\n' "${installed}" | grep -q '^rustfmt-' \
    && printf '%s\n' "${installed}" | grep -q '^clippy-' \
    && rustc --version | grep -q "rustc ${RUST_VERSION}" \
    && cargo --version | grep -q "cargo ${RUST_VERSION}" \
    && rustfmt --version && clippy-driver --version && rustc --version && cargo --version

RUN chown -R agent:agent /home/agent

# Sessions run --read-only with an arbitrary numeric --user (#1001), so the
# build-time CARGO_HOME above — /usr/local/cargo, where the rustup shims
# landed (symlinked into /usr/local/bin) — is unwritable at runtime and
# every cargo invocation dies reaching for the registry cache. The runtime
# CARGO_HOME therefore moves to /home/agent/.cargo: /home/agent is a
# per-session tmpfs (mode=1777) in docker/session-run.sh, HOME=/home/agent
# comes from the base image, and $HOME/.cargo is exactly what a
# default-CARGO_HOME assumption resolves to — registry/config/cache writes
# succeed and default-assuming tools work. RUSTUP_HOME stays read-only by
# design: the pinned toolchain under /usr/local/rustup is never updated
# inside a session.
ENV CARGO_HOME=/home/agent/.cargo

# DL3066: the runner launches with --user <host-uid>:<gid>; resolvability
# of that numeric id is what matters, the named agent account only anchors
# the interactive-shell identity.
# hadolint ignore=DL3066
USER agent
WORKDIR /workspace
