FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

ARG UPSTREAM_REF=HEAD
# Resolved commit for UPSTREAM_REF. The workflow always sets it, so the
# build clones that commit even if the tag moves later.
ARG UPSTREAM_SHA=

# Keep git unpinned because the base image is digest-pinned, while Alpine
# package revisions can rotate between scheduled rebuilds.
# hadolint ignore=DL3018
RUN apk add --no-cache git

WORKDIR /build

RUN REF="${UPSTREAM_SHA:-$UPSTREAM_REF}"; \
    if [ "$REF" != "HEAD" ]; then \
      git init -q . \
      && git remote add origin https://github.com/google/go-jsonnet.git \
      && git fetch -q --depth 1 origin "$REF" \
      && git checkout -q FETCH_HEAD; \
    else \
      git clone --depth 1 https://github.com/google/go-jsonnet.git .; \
    fi

# Build all binaries with optimisations for minimal size:
# - CGO_ENABLED=0: Disable CGO for static binaries (no external C dependencies)
# - GOOS=linux: Target Linux platform
# - -ldflags="-s -w": Strip debug symbols (-s) and DWARF tables (-w) to reduce binary size
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o jsonnet ./cmd/jsonnet \
    && CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o jsonnetfmt ./cmd/jsonnetfmt \
    && CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o jsonnet-lint ./cmd/jsonnet-lint \
    && CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o jsonnet-deps ./cmd/jsonnet-deps

FROM gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2

ARG UPSTREAM_SHA=
LABEL org.opencontainers.image.revision="$UPSTREAM_SHA"

COPY --from=builder /build/jsonnet* /usr/local/bin/

WORKDIR /workspace

USER 65532

ENTRYPOINT ["/usr/local/bin/jsonnet"]
CMD ["--help"]
