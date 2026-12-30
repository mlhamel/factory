# syntax=docker/dockerfile:1

# docker/base.Dockerfile — slim shared base image for queue sessions
# (issue #240 prototype, option B: base + per-project layer).
#
# Build the full set (base first, then the per-repo layers) from the repo
# root with:
#
#   make docker-build
#
# or the base alone, raw (the tag is the versions.env opencode pin; the
# GIT_SHA/BUILD_DATE build-args are the /etc/queue-image-build-<pin> build
# marker's inputs, #1051 — the marker layer below fails the build when they
# come up empty):
#
#   docker build --build-arg "GIT_SHA=$(git rev-parse HEAD)" \
#     --build-arg "BUILD_DATE=$(date -u +%F)" \
#     -f docker/base.Dockerfile -t factory-queue-base:"$(. versions.env && echo "$OPENCODE_VERSION")" .
#
# What belongs here: everything every queue job needs regardless of repo
# toolchain — git, the pinned gh and opencode binaries, the gh-app-token
# helper, node for the repo's node --test suites and npx prettier,
# shell tooling. Project toolchains (Go, Rust, …) go in the thin
# per-project layers built FROM this image (docker/projects/*.Dockerfile).

FROM debian:13-slim

# The build marker's inputs (#1051): every real caller (docker/build.sh,
# every build-push step in .github/workflows/base-image.yml) passes both;
# declared without defaults so an unset arg substitutes the empty string
# and the marker layer below fails the build instead of stamping the
# literal "unknown".
ARG GIT_SHA
ARG BUILD_DATE

# curl|bash style RUNs need pipefail so a failed download fails the build;
# bash is an essential package, present in debian:*-slim from the start.
SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# curl fetches opencode + tokens; openssl mints the App JWTs;
# node/npm run the repo's node --test suites and npx prettier.
# DL3008: the debian:13-slim tag pins the distro; exact .deb versions would
# churn on every point release and buy nothing over the tag.
# hadolint ignore=DL3008
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        bash ca-certificates curl git jq make nodejs npm openssl \
        procps ripgrep unzip xz-utils \
    && rm -rf /var/lib/apt/lists/*

# opencode binary, pinned to the versions.env OPENCODE_VERSION pin —
# sourced from the file, never a literal in this file, and verified
# against the installed binary. Same installer line setup.sh runs on the
# host. Sits after the apt layer so a versions.env bump only rebuilds
# here.
COPY versions.env /tmp/versions.env

# gh binary, pinned to the versions.env GH_VERSION pin — apt's floating
# gh drifted past the ecosystem's supported GraphQL surface (issue
# #1052). Sourced from the file, never a literal in this file, verified
# against the sha256 release-asset pins before the install so a
# tampered or re-uploaded tarball fails the build, for both published
# architectures. dpkg's arch names match the release asset names
# directly.
RUN set -eu \
    && . /tmp/versions.env \
    && gh_arch="$(dpkg --print-architecture)" \
    && case "${gh_arch}" in \
        amd64) gh_sha="${GH_SHA256_AMD64}" ;; \
        arm64) gh_sha="${GH_SHA256_ARM64}" ;; \
        *) echo "gh: unsupported architecture: ${gh_arch}" >&2; exit 1 ;; \
    esac \
    && curl -fsSL "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_${gh_arch}.tar.gz" -o /tmp/gh.tar.gz \
    && echo "${gh_sha}  /tmp/gh.tar.gz" | sha256sum -c - \
    && tar -xzf /tmp/gh.tar.gz -C /tmp \
    && mv "/tmp/gh_${GH_VERSION}_linux_${gh_arch}/bin/gh" /usr/local/bin/gh \
    && chmod 755 /usr/local/bin/gh \
    && gh --version | grep -q "${GH_VERSION}" \
    && gh --version \
    && rm -rf /tmp/gh.tar.gz "/tmp/gh_${GH_VERSION}_linux_${gh_arch}"

RUN set -eu \
    && . /tmp/versions.env \
    && curl -fsSL https://opencode.ai/v2/install | bash -s -- --version "${OPENCODE_VERSION}" \
    && mv /root/.opencode/bin/opencode /usr/local/bin/opencode \
    && chmod 755 /usr/local/bin/opencode \
    && opencode --version | grep -q "${OPENCODE_VERSION}" \
    && opencode --version

# gh-app-token — the same helper script the host drainer stages into
# ~/.local/bin. Sessions resolve GITHUB_APP_ID / GITHUB_APP_KEY_FILE at runtime
# (docker run -e + read-only key bind), or fall back to the mounted
# github-app.conf/github-app.pem files exactly like the host.
COPY opencode/bin/gh-app-token /usr/local/bin/gh-app-token
RUN chmod 755 /usr/local/bin/gh-app-token

# Pushes mint App tokens via the credential helper at runtime; identity
# (user.name/email) is never baked in — the per-session runner sets it
# per repo to the bot identity the drainer uses.
RUN git config --system credential.helper "/usr/local/bin/gh-app-token credential" \
    && git config --system init.defaultBranch main

# Non-root session user; the runner keeps host-file ownership by passing
# --user with the host uid/gid (numerically the same account).
RUN useradd -m -u 1000 -s /bin/bash agent \
    && mkdir -p /workspace \
    && chown agent:agent /workspace

# The queue-image build marker (#1051): /etc/queue-image-build-<pin>, one
# line pin=<versions.env OPENCODE_VERSION> sha=<GIT_SHA> built=<UTC
# BUILD_DATE> — the file a session or the CI smoke cats to prove which
# pin/checkout built the image. Sits after every version-dependent layer
# (last root RUN), so a sha/date change invalidates only this layer. The
# /tmp/versions.env removal moved here from the opencode layer: this is
# its last consumer.
RUN set -eu \
    && . /tmp/versions.env \
    && : "${OPENCODE_VERSION:?queue-image marker: no OPENCODE_VERSION pin in /tmp/versions.env}" \
    && : "${GIT_SHA:?GIT_SHA build-arg empty - pass --build-arg GIT_SHA=git-rev-parse-HEAD}" \
    && : "${BUILD_DATE:?BUILD_DATE build-arg empty - pass --build-arg BUILD_DATE=date-u-plus-percent-F}" \
    && printf 'pin=%s sha=%s built=%s\n' "${OPENCODE_VERSION}" "${GIT_SHA}" "${BUILD_DATE}" \
        > "/etc/queue-image-build-${OPENCODE_VERSION}" \
    && rm -f /tmp/versions.env
# DL3066: the runner launches with --user <host-uid>:<gid>; resolvability
# of that numeric id is what matters, the named agent account only anchors
# the interactive-shell identity.
# hadolint ignore=DL3066
USER agent
WORKDIR /workspace

# Sessions write logs/config under $HOME; HOME is writable in-image.
ENV HOME=/home/agent
