FROM golang:1.26-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS builder

ARG UPSTREAM_REF=v3.27.3

# Package versions follow the pinned base image.
# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
      gcc libcbor-dev libfido2-dev libsecret-1-dev pkg-config \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build
RUN git clone --depth 1 --branch "$UPSTREAM_REF" \
      https://github.com/ProtonMail/proton-bridge.git . \
    && make build-nogui VERSION="$UPSTREAM_REF"

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c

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
