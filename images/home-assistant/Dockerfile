FROM ghcr.io/home-assistant/home-assistant:2026.12.4@sha256:c3df3045f5b54ba0d889fe0f584284fb0c0feb249e2cfd93c1908e831d6cbfea

ARG UPSTREAM_SHA=
LABEL org.opencontainers.image.source="https://github.com/home-assistant/core" \
      org.opencontainers.image.description="Home Assistant with Alpine packages upgraded at build time" \
      org.opencontainers.image.revision="$UPSTREAM_SHA"

# Upgrade Alpine packages at build time. Upstream 2026.12.4 (Alpine
# 3.24.3) shipped fixed Critical CVEs in ffmpeg and glib. This clears
# them without changing the upstream entrypoint or runtime behaviour.
RUN apk upgrade --no-cache
