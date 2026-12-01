# syntax=docker.io/docker/dockerfile:1
ARG BASE_IMAGE=docker.io/library/debian:trixie-slim
ARG DOCKER_IMAGE=docker.io/library/docker:29-cli
ARG SYSTEM=debian
ARG TOOLCHAIN_BASE=base

FROM --platform=$BUILDPLATFORM docker.io/library/alpine:3.24 AS tools

ARG TARGETARCH
ARG BUILDARCH
ARG BUILDER_GO_VERSION
ARG BUILDER_GO_SHA256_AMD64
ARG BUILDER_GO_SHA256_ARM64
ARG GOBUILDCACHE_VERSION
ARG GOLANGCI_LINT_VERSION
ARG GOLANGCI_LINT_SHA256_AMD64
ARG GOLANGCI_LINT_SHA256_ARM64
ARG GOVULNCHECK_VERSION

RUN apk add --no-cache curl patch

WORKDIR /downloads
COPY patches /patches
RUN set -eu && \
    case $BUILDARCH in \
    amd64) go=$BUILDER_GO_SHA256_AMD64 ;; \
    arm64) go=$BUILDER_GO_SHA256_ARM64 ;; \
    esac && \
    case $TARGETARCH in \
    amd64) lint=$GOLANGCI_LINT_SHA256_AMD64 ;; \
    arm64) lint=$GOLANGCI_LINT_SHA256_ARM64 ;; \
    esac && \
    download() { curl -fsSL --retry 5 --retry-all-errors -o "$1" "$2" && echo "${3#sha256:}  $1" | sha256sum -c -s; } && \
    download go.tar.gz "https://dl.google.com/go/go$BUILDER_GO_VERSION.linux-$BUILDARCH.tar.gz" "$go" && \
    download golangci-lint.tar.gz "https://github.com/golangci/golangci-lint/releases/download/v$GOLANGCI_LINT_VERSION/golangci-lint-$GOLANGCI_LINT_VERSION-linux-$TARGETARCH.tar.gz" "$lint" && \
    tar -xzf go.tar.gz -C /usr/local && \
    tar -xzf golangci-lint.tar.gz && \
    mkdir /out && \
    gobuildcache="github.com/richardartoul/gobuildcache@v$GOBUILDCACHE_VERSION" && \
    GOTOOLCHAIN=local /usr/local/go/bin/go mod download "$gobuildcache" && \
    cp -R "$(/usr/local/go/bin/go env GOMODCACHE)/$gobuildcache" gobuildcache && \
    chmod -R u+w gobuildcache && \
    (cd gobuildcache && \
    patch -p1 -i /patches/gobuildcache.patch && \
    CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOFLAGS=-trimpath GOTOOLCHAIN=local /usr/local/go/bin/go build -ldflags='-s -w' -o /out/gobuildcache .) && \
    CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOFLAGS=-trimpath GOTOOLCHAIN=local /usr/local/go/bin/go install -ldflags='-s -w' "golang.org/x/vuln/cmd/govulncheck@v$GOVULNCHECK_VERSION" && \
    find /root/go/bin -type f -exec mv {} /out/ \; && \
    mv "golangci-lint-$GOLANGCI_LINT_VERSION-linux-$TARGETARCH/golangci-lint" /out/

FROM --platform=$BUILDPLATFORM docker.io/library/alpine:3.24 AS go

ARG TARGETARCH
ARG GO_VERSION
ARG GO_SHA256_AMD64
ARG GO_SHA256_ARM64

RUN apk add --no-cache curl

WORKDIR /downloads
RUN set -eu && \
    case $TARGETARCH in \
    amd64) go=$GO_SHA256_AMD64 ;; \
    arm64) go=$GO_SHA256_ARM64 ;; \
    esac && \
    download() { curl -fsSL --retry 5 --retry-all-errors -o "$1" "$2" && echo "${3#sha256:}  $1" | sha256sum -c -s; } && \
    download go.tar.gz "https://dl.google.com/go/go$GO_VERSION.linux-$TARGETARCH.tar.gz" "$go" && \
    tar -xzf go.tar.gz -C /usr/local

FROM ${DOCKER_IMAGE} AS docker

FROM ${BASE_IMAGE} AS alpine

RUN apk add --no-cache \
    build-base \
    ca-certificates \
    curl \
    git \
    openssh-client \
    pkgconf

FROM ${BASE_IMAGE} AS debian

RUN apt-get update && \
    apt-get install -y --no-install-recommends \
    build-essential \
    ca-certificates \
    curl \
    git \
    openssh-client \
    pkg-config && \
    rm -rf /var/lib/apt/lists/*

FROM ${SYSTEM} AS base

COPY --from=tools /out/ /usr/local/bin/
COPY --from=docker /usr/local/bin/docker /usr/local/bin/docker
COPY --from=docker /usr/local/libexec/docker/cli-plugins/docker-buildx /usr/local/libexec/docker/cli-plugins/docker-buildx
COPY --from=docker /usr/local/libexec/docker/cli-plugins/docker-compose /usr/local/libexec/docker/cli-plugins/docker-compose

ARG BASE_FINGERPRINT

LABEL net.panascais.docker.ci-go.base-fingerprint=$BASE_FINGERPRINT

FROM ${TOOLCHAIN_BASE} AS toolchain

ARG GO_VERSION

ENV GOLANG_VERSION=$GO_VERSION \
    GOPATH=/go \
    GOTOOLCHAIN=local \
    PATH=/go/bin:/usr/local/go/bin:$PATH

COPY --from=go /usr/local/go /usr/local/go

RUN mkdir -p /go/bin /go/src && \
    chmod -R 1777 /go

# smoke tests
RUN go version && \
    docker --version && \
    docker buildx version && \
    docker compose version && \
    gobuildcache -h 2>&1 | grep -q -- -max-concurrent-puts && \
    golangci-lint version && \
    govulncheck -version

FROM toolchain AS smoke

WORKDIR /smoke
COPY smoke ./
RUN set -eu && \
    test -z "$(gofmt -l .)" && \
    go vet ./... && \
    golangci-lint fmt --diff ./... && \
    golangci-lint run ./... && \
    govulncheck ./... && \
    go test ./... && \
    CGO_ENABLED=0 go build -o /tmp/smoke . && \
    if readelf -l /tmp/smoke | grep -q INTERP; then echo "smoke binary is dynamically linked" >&2; exit 1; fi && \
    /tmp/smoke && \
    CGO_ENABLED=1 go build -o /tmp/smoke-cgo ./cgo && \
    /tmp/smoke-cgo && \
    go test -race ./... && \
    case "$(uname -m)" in x86_64) cross=arm64 machine=AArch64 ;; aarch64) cross=amd64 machine=X86-64 ;; esac && \
    GOARCH=$cross go build -o /tmp/smoke-cross . && \
    { readelf -h /tmp/smoke-cross | grep -q "Machine:.*$machine" || { echo "cross smoke binary is not $cross" >&2; exit 1; }; } && \
    if readelf -l /tmp/smoke-cross | grep -q INTERP; then echo "cross smoke binary is dynamically linked" >&2; exit 1; fi && \
    GOCACHEPROG=gobuildcache GOBUILDCACHE_CACHE_DIR=/tmp/gobuildcache go build -o /tmp/smoke . && \
    go clean -cache && \
    GOCACHEPROG=gobuildcache GOBUILDCACHE_CACHE_DIR=/tmp/gobuildcache GOBUILDCACHE_PRINT_STATS=true go build -o /tmp/smoke . 2> /tmp/gobuildcache-stats && \
    grep -Eq 'GET operations: [0-9]+ \(hits: [1-9]' /tmp/gobuildcache-stats

FROM toolchain AS image

ARG BUILD_DATE
ARG DESCRIPTION
ARG GO_VERSION
ARG VCS_REF

LABEL org.label-schema.vcs-url="https://github.com/panascais-docker/ci-go.git" \
    org.label-schema.build-date=$BUILD_DATE \
    org.label-schema.vcs-ref=$VCS_REF \
    org.label-schema.name="Go CI Image" \
    org.label-schema.description="$DESCRIPTION" \
    org.label-schema.vendor="Panascais ehf." \
    org.label-schema.schema-version="1.0.0" \
    org.opencontainers.image.created=$BUILD_DATE \
    org.opencontainers.image.revision=$VCS_REF \
    org.opencontainers.image.version=$GO_VERSION \
    org.opencontainers.image.title="Go CI Image" \
    org.opencontainers.image.description="$DESCRIPTION" \
    org.opencontainers.image.url=https://go.dev \
    org.opencontainers.image.documentation="https://github.com/panascais-docker/ci-go" \
    org.opencontainers.image.vendor="Panascais ehf." \
    org.opencontainers.image.licenses=MIT \
    org.opencontainers.image.source="https://github.com/panascais-docker/ci-go" \
    maintainer="Panascais Open Source <oss@panascais.net>"
