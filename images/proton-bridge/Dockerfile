FROM golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS builder

ARG UPSTREAM_REF=v3.27.3
# Resolved commit for UPSTREAM_REF. The workflow always sets it, so the
# build clones that commit even if the tag moves later.
ARG UPSTREAM_SHA=

# Package versions follow the pinned base image.
# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
      gcc libcbor-dev libfido2-dev libsecret-1-dev pkg-config \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build
RUN REF="${UPSTREAM_SHA:-$UPSTREAM_REF}" \
    && git init -q . \
    && git remote add origin https://github.com/ProtonMail/proton-bridge.git \
    && git fetch -q --depth 1 origin "$REF" \
    && git checkout -q FETCH_HEAD \
    && make build-nogui VERSION="$UPSTREAM_REF"

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c

ARG UPSTREAM_SHA=
LABEL org.opencontainers.image.revision="$UPSTREAM_SHA"

# Package versions follow the pinned base image.
# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates gnupg libfido2-1 libsecret-1-0 openssl pass \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /build/bridge /usr/local/bin/bridge
COPY entrypoint.sh /usr/local/bin/entrypoint.sh

RUN mkdir -p /data && chmod 700 /data

ENV HOME=/data
ENTRYPOINT ["sh", "/usr/local/bin/entrypoint.sh"]
CMD ["--noninteractive"]
