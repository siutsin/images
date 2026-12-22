FROM --platform=$BUILDPLATFORM golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS builder

ARG UPSTREAM_REF=v3.27.3
# Resolved commit for UPSTREAM_REF. The workflow always sets it, so the
# build clones that commit even if the tag moves later.
ARG UPSTREAM_SHA=
ARG BUILDARCH
ARG TARGETARCH

# Cross-compile, because Bridge needs cgo and emulated builds are slow.
# Package versions follow the pinned base image.
# hadolint ignore=DL3008
RUN case "$BUILDARCH-$TARGETARCH" in \
      amd64-arm64) gcc="gcc-aarch64-linux-gnu" ;; \
      arm64-amd64) gcc="gcc-x86-64-linux-gnu" ;; \
      *) gcc=gcc ;; \
    esac \
    && dpkg --add-architecture "$TARGETARCH" \
    && apt-get update && apt-get install -y --no-install-recommends \
      dpkg-dev "$gcc" pkg-config \
      "libcbor-dev:$TARGETARCH" "libfido2-dev:$TARGETARCH" "libsecret-1-dev:$TARGETARCH" \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build
RUN REF="${UPSTREAM_SHA:-$UPSTREAM_REF}" \
    && git init -q . \
    && git remote add origin https://github.com/ProtonMail/proton-bridge.git \
    && git fetch -q --depth 1 origin "$REF" \
    && git checkout -q FETCH_HEAD \
    && triple="$(dpkg-architecture -a"$TARGETARCH" -qDEB_HOST_MULTIARCH)" \
    && GOARCH="$TARGETARCH" CC="$triple-gcc" \
      PKG_CONFIG_LIBDIR="/usr/lib/$triple/pkgconfig:/usr/share/pkgconfig" \
      make build-nogui VERSION="$UPSTREAM_REF"

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c

ARG UPSTREAM_SHA=
LABEL org.opencontainers.image.revision="$UPSTREAM_SHA"

# Package versions follow the pinned base image.
# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates gnupg libfido2-1 libsecret-1-0 pass \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /build/bridge /usr/local/bin/bridge
COPY entrypoint.sh /usr/local/bin/entrypoint.sh

RUN mkdir -p /data && chown 1000:1000 /data && chmod 700 /data

ENV HOME=/data
USER 1000:1000
ENTRYPOINT ["sh", "/usr/local/bin/entrypoint.sh"]
CMD ["--noninteractive"]
