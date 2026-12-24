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

# In-stage redeclaration of the pre-FROM arg: global-scope ARGs are invisible
# to instructions after a FROM, so the marker guard below must redeclare it
# or ${BASE_IMAGE_TAG} expands to empty in the RUN and the guard fails the
# build (the #1051 CI session job). An in-stage ARG without a default keeps
# the passed value.
ARG BASE_IMAGE_TAG

# The queue-image build marker's inputs (#1051): the pin is BASE_IMAGE_TAG
# (the tag `make docker-build` derives from the versions.env opencode pin),
# GIT_SHA/BUILD_DATE ride along like the base and factory layers. Declared
# without defaults: an unset arg substitutes the empty string and the
# marker layer's guard fails the build, it never stamps the literal
# "unknown".
ARG GIT_SHA
ARG BUILD_DATE

# the rustup install pipes curl through sh; pipefail makes a failed
# download fail the build.
SHELL ["/bin/bash", "-o", "pipefail", "-c"]

ARG RUST_VERSION=1.99.0

# The cargo-nextest pin (#1121) — a versioned image-side pin to match the
# versioned apt gate above: the drained repos' own gate config
# (second-velocity/.config/nextest.toml, auto-discovered, no --config flag)
# requires the binary on PATH but pins no version, so the image chooses the
# release: 0.9.154 is observed good (the 2026-12-23 drains installed it
# in-session, exit 0) and predates no known gate behavior. Bump this one
# literal to ship a newer nextest.
ARG NEXTEST_VERSION=0.9.154

USER root

# The C toolchain the workspace links through: binutils (ld/as) plus gcc
# with the libc dev headers (crt1.o/startfiles) — absent from the slim
# base, which carries only userland plumbing (#998). A session cannot
# install either itself: the egress fence (#649) denies deb.debian.org,
# the session user is not root, so the layer bakes them (#999).
#
# pkg-config + libasound2-dev ride the same layer (#1019): the
# alsa-sys build script that every sv-client build pulls in (via
# cpal/kira, voice feature off included) hard-requires a pkg-config
# probe of `alsa` and panics without a `pkg-config` binary
# and an `alsa.pc` — neither exists on the slim base. The voice feature
# itself stays provisioned-session territory: its build-time native-lib
# downloads (sherpa-onnx, the GitHub release CDN) are unreachable under
# the fence, so the egress-restricted slot keeps never building it.
#
# libwayland-dev, libxkbcommon-dev and libudev-dev ride the same apt
# line (#1024): bevy 0.19 default features route the windowing stack
# through pkg-config build scripts — wayland-sys probes
# `wayland-client`, the xkbcommon sys crate probes `xkbcommon`, and
# default-feature gilrs probes `libudev` — and each aborts with
# "pkg-config could not be found" or a missing .pc without the
# matching -dev package. libudev-dev mirrors the host Aptfile
# provisioning for the same project; the wayland/xkbcommon -devs are
# baked image-side first. The probes are self-enforcing: a missing .pc
# makes pkg-config exit nonzero and the SHELL's pipefail (set above)
# propagates it through the tr pipeline mid-list.
# #219 (second-velocity) extended the install + probe to the x11
# stack bevy's default features link through — x11 xcursor xrandr
# xinerama xi — mirrored here (#1118) so the image agrees with the
# drain prompt's probe unit set.
# DL3008: the layer FROMs the pinned base tag; exact .deb versions would
# churn on every point release and buy nothing over that pin.
# hadolint ignore=DL3008
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        binutils gcc libc6-dev pkg-config \
        libasound2-dev libwayland-dev libxkbcommon-dev libudev-dev \
        libx11-dev libxcursor-dev libxrandr-dev libxinerama-dev libxi-dev \
    && test -x "$(command -v cc)" \
    && test -x "$(command -v pkg-config)" \
    && alsa_version="$(pkg-config --modversion alsa)" \
    && windowing_version="$(pkg-config --modversion wayland-client \
        xkbcommon libudev x11 xcursor xrandr xinerama xi | tr '\n' ' ')" \
    && test -n "${alsa_version}" && test -n "${windowing_version}" \
    && echo "apt layer: $(cc --version | head -n 1); alsa ${alsa_version}" \
    && echo "windowing probe: ${windowing_version}" \
    && rm -rf /var/lib/apt/lists/*

ENV RUSTUP_HOME=/usr/local/rustup \
    CARGO_HOME=/usr/local/cargo

# rustfmt + clippy ride in with the toolchain install (--component), not
# via a later `rustup component add`: RUSTUP_HOME stays root-owned, so
# sessions can read but never write the toolchain and a missing
# component is unfixable in-session (#999) — the image must ship the
# full fmt/clippy gate out of the box, installed at build time.
# CARGO_HOME is chowned so in-session cargo can write its package cache
# and .package-cache lock (a root-owned CARGO_HOME broke cargo in
# sessions, #990 gap 1). The chown's uid is exact by construction: the
# base image's useradd pins agent at uid 1000, and docs/queue-docker.md
# documents the queue host at that same non-root host uid — the one the
# runner passes back as --user. RUSTUP_HOME stays root-owned: sessions
# only read the toolchain.
RUN curl -sSf https://sh.rustup.rs \
      | env RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo sh -s -- \
          -y --profile minimal --default-toolchain "${RUST_VERSION}" --no-modify-path \
          --component rustfmt --component clippy \
    && ln -sf "${CARGO_HOME}/bin/"* /usr/local/bin/ \
    && chown -R agent:agent "${CARGO_HOME}" \
    && installed="$(rustup component list --installed)" \
    && printf '%s\n' "${installed}" | grep -q '^rustfmt-' \
    && printf '%s\n' "${installed}" | grep -q '^clippy-' \
    && rustc --version | grep -q "rustc ${RUST_VERSION}" \
    && cargo --version | grep -q "cargo ${RUST_VERSION}" \
    && rustfmt --version && clippy-driver --version && rustc --version && cargo --version

# cargo-nextest rides preinstalled and version-pinned (#1121): the drained
# repos' `make test` gate is cargo-nextest's, and a cold claim that must
# `cargo install cargo-nextest --locked` itself pays registry egress plus a
# multi-minute compile-heavy build on the tmpfs CARGO_HOME the session then
# forgets at teardown — exactly the in-session provisioning the image exists
# to avoid (mirror of the #998/#1019/#1024 dev-lib reasoning above). The
# versioned shortlink https://get.nexte.st/<pin>/<slug> is nextest-stable's
# documented release URL (a redirect to the cargo-nextest-<pin> GitHub
# release); the gnu slugs are `linux` (x86_64) and `linux-arm` (aarch64) —
# the legs the queue images build for — and dpkg --print-architecture
# selects the slug because docker/build.sh's plain `docker build` carries no
# TARGETARCH while buildx/QEMU emulates the target arch either way. The
# binary lands next to the rustup shims and is symlinked into /usr/local/bin
# the same way: sessions run the runtime CARGO_HOME (the tmpfs switch
# below), so the /usr/local/bin link is the resolvable bare name.
RUN nextest_arch="$(dpkg --print-architecture)" \
    && case "${nextest_arch}" in \
        amd64) nextest_slug=linux ;; \
        arm64) nextest_slug=linux-arm ;; \
        *) echo "nextest layer: no prebuilt cargo-nextest target for ${nextest_arch}" >&2; exit 1 ;; \
    esac \
    && curl -sSfL "https://get.nexte.st/${NEXTEST_VERSION}/${nextest_slug}" \
        | tar -zxf - -C "${CARGO_HOME}/bin" \
    && test -x "${CARGO_HOME}/bin/cargo-nextest" \
    && ln -sf "${CARGO_HOME}/bin/cargo-nextest" /usr/local/bin/cargo-nextest \
    && cargo-nextest --version | grep -q "cargo-nextest ${NEXTEST_VERSION}" \
    && cargo-nextest --version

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

# The runtime CARGO_HOME is where `cargo install` lands its binaries —
# $CARGO_HOME/bin, on the same per-session tmpfs. The build-time ln -sf
# chain above symlinks only the /usr/local/cargo shims, so a freshly
# installed tool was invocable only as ~/.cargo/bin/<tool> by explicit
# path (#1007). The runtime bin dir rides PATH too, behind the runtime
# CARGO_HOME it derives from: a "cargo install foo && foo" workflow
# resolves by bare name, as the crate docs assume.
ENV PATH=/home/agent/.cargo/bin:${PATH}

# The queue-image build marker (#1051): /etc/queue-image-build-<pin>, one
# line pin=<BASE_IMAGE_TAG> sha=<GIT_SHA> built=<UTC BUILD_DATE> — the pin
# this layer inherited FROM plus the same marker args the base stamps with.
# Last root RUN (USER agent follows), so a sha/date change invalidates only
# this layer; the guards fail the build on an empty arg, they never stamp
# the literal "unknown".
RUN set -eu \
    && : "${BASE_IMAGE_TAG:?queue-image marker: BASE_IMAGE_TAG build-arg empty - pass the versions.env opencode pin}" \
    && : "${GIT_SHA:?GIT_SHA build-arg empty - pass --build-arg GIT_SHA=git-rev-parse-HEAD}" \
    && : "${BUILD_DATE:?BUILD_DATE build-arg empty - pass --build-arg BUILD_DATE=date-u-plus-percent-F}" \
    && printf 'pin=%s sha=%s built=%s\n' "${BASE_IMAGE_TAG}" "${GIT_SHA}" "${BUILD_DATE}" \
        > "/etc/queue-image-build-${BASE_IMAGE_TAG}"

# DL3066: the runner launches with --user <host-uid>:<gid>; resolvability
# of that numeric id is what matters, the named agent account only anchors
# the interactive-shell identity.
# hadolint ignore=DL3066
USER agent
WORKDIR /workspace
