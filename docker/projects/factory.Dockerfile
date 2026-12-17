# syntax=docker/dockerfile:1

# docker/projects/factory.Dockerfile — thin per-project layer on top of the
# shared queue base image (issue #240 prototype, option B). Build it (base
# first) from the repo root with:
#
#   make docker-build
#
# or raw, passing the base tag the make target derives from the versions.env
# opencode pin (no version literal lives in this file, #639):
#
#   docker build --build-arg "BASE_IMAGE_TAG=$(. versions.env && echo "$OPENCODE_VERSION")" \
#     -f docker/projects/factory.Dockerfile -t factory-queue-factory:<tag> .
#
# This layer adds only the toolchain this repo needs — the pinned Go toolchain
# provisioned by the same go/install.sh + versions.env the host bootstrap uses,
# so image and host pins never drift. Other projects keep their own thin layer
# (docker/projects/<name>.Dockerfile) built FROM the same base.

# BASE_IMAGE names the parent. The local build leaves the default (the
# factory-queue-base:<pin> tag make docker-build produces first), while
# the CI session job points it at ghcr.io/mlhamel/factory-base so the
# published layer (ghcr.io/mlhamel/factory-session) builds against the
# published parent.
ARG BASE_IMAGE=factory-queue-base
# The default tag is a lint placeholder (buildx InvalidDefaultArgInFrom):
# both real callers pass BASE_IMAGE_TAG as a build-arg, so it never builds.
ARG BASE_IMAGE_TAG=latest
FROM ${BASE_IMAGE}:${BASE_IMAGE_TAG}

# the toolchain RUN pipes `go version` into grep; pipefail makes a silent
# miss fail the build.
SHELL ["/bin/bash", "-o", "pipefail", "-c"]

USER root

COPY go/install.sh /tmp/go/install.sh
COPY versions.env /tmp/versions.env
COPY banner.sh /tmp/banner.sh

# go/install.sh sources versions.env from the parent dir itself; the
# verification re-sources the same pin, so no version literal lives in
# this file.
RUN set -eu \
    && . /tmp/versions.env \
    && go_expected="${GO_VERSION}" \
    && /tmp/go/install.sh \
    && rm -rf /tmp/go /tmp/versions.env /tmp/banner.sh \
    && go version | grep -q "go${go_expected}" \
    && go version

RUN chown -R agent:agent /home/agent

# DL3066: the runner launches with --user <host-uid>:<gid>; resolvability
# of that numeric id is what matters, the named agent account only anchors
# the interactive-shell identity.
# hadolint ignore=DL3066
USER agent
WORKDIR /workspace
