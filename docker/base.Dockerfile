# syntax=docker/dockerfile:1

# docker/base.Dockerfile — slim shared base image for queue sessions
# (issue #240 prototype, option B: base + per-project layer).
#
# Build the full set (base first, then the per-repo layers) from the repo
# root with:
#
#   make docker-build
#
# or the base alone, raw (the tag is the versions.env opencode pin):
#
#   docker build -f docker/base.Dockerfile -t factory-queue-base:"$(. versions.env && echo "$OPENCODE_VERSION")" .
#
# What belongs here: everything every queue job needs regardless of repo
# toolchain — git, gh, the gh-app-token helper, the pinned opencode
# binary, node for the repo's node --test suites and npx prettier,
# shell tooling. Project toolchains (Go, Rust, …) go in the thin
# per-project layers built FROM this image (docker/projects/*.Dockerfile).

FROM debian:13-slim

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
        bash ca-certificates curl git gh jq make nodejs npm openssl \
        procps ripgrep unzip xz-utils \
    && rm -rf /var/lib/apt/lists/*

# opencode binary, pinned to the versions.env OPENCODE_VERSION pin —
# sourced from the file, never a literal in this file, and verified
# against the installed binary. Same installer line setup.sh runs on the
# host. Sits after the apt layer so a versions.env bump only rebuilds
# here.
COPY versions.env /tmp/versions.env

RUN set -eu \
    && . /tmp/versions.env \
    && curl -fsSL https://opencode.ai/v2/install | bash -s -- --version "${OPENCODE_VERSION}" \
    && mv /root/.opencode/bin/opencode /usr/local/bin/opencode \
    && chmod 755 /usr/local/bin/opencode \
    && opencode --version | grep -q "${OPENCODE_VERSION}" \
    && opencode --version \
    && rm /tmp/versions.env

# gh-app-token — the same script the host drainer and the Canvas wiring
# use. Sessions resolve GITHUB_APP_ID / GITHUB_APP_KEY_FILE at runtime
# (docker run -e + read-only key bind), or fall back to the mounted
# github-app.conf/github-app.pem files exactly like the host.
COPY openhands/bin/gh-app-token /usr/local/bin/gh-app-token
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
# DL3066: the runner launches with --user <host-uid>:<gid>; resolvability
# of that numeric id is what matters, the named agent account only anchors
# the interactive-shell identity.
# hadolint ignore=DL3066
USER agent
WORKDIR /workspace

# Sessions write logs/config under $HOME; HOME is writable in-image.
ENV HOME=/home/agent
