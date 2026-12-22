# syntax=docker/dockerfile:1

# docker/projects/factory.Dockerfile — thin per-project layer on top of the
# shared queue base image (issue #240 prototype, option B). Build it (base
# first) from the repo root with:
#
#   make docker-build
#
# or raw, passing the base tag the make target derives from the versions.env
# opencode pin plus the build-marker args (no version literal lives in this
# file, #639; the marker layer below fails the build when the args come
# up empty, #1051):
#
#   docker build --build-arg "BASE_IMAGE_TAG=$(. versions.env && echo "$OPENCODE_VERSION")" \
#     --build-arg "GIT_SHA=$(git rev-parse HEAD)" --build-arg "BUILD_DATE=$(date -u +%F)" \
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

# In-stage redeclaration of the pre-FROM arg: an ARG declared before FROM is
# global scope — usable on the FROM line, invisible to every instruction
# after it — so the marker guard below must redeclare it or ${BASE_IMAGE_TAG}
# expands to empty in the RUN and the guard fails the build (the #1051 CI
# session job). An in-stage ARG without a default keeps the passed value.
ARG BASE_IMAGE_TAG

# The queue-image build marker's inputs (#1051): BASE_IMAGE_TAG (the pin
# this layer inherits FROM) plus GIT_SHA/BUILD_DATE stamp
# /etc/queue-image-build-<pin> in the marker layer below. Declared without
# defaults: an unset arg substitutes the empty string and the guard there
# fails the build, it never stamps the literal "unknown".
ARG GIT_SHA
ARG BUILD_DATE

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

# The queue-image build marker (#1051): /etc/queue-image-build-<pin>, one
# line pin=<BASE_IMAGE_TAG> sha=<GIT_SHA> built=<UTC BUILD_DATE> — the pin
# this layer inherited FROM, the arg values docker/build.sh and the CI
# session job pass. Last root RUN, so a sha/date change invalidates only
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
