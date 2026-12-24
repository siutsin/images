FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

ARG UPSTREAM_REF=dev
ARG TARGETARCH

WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH="$TARGETARCH" go build -trimpath \
      -ldflags="-s -w -X main.version=$UPSTREAM_REF" -o /out/proton-mail-mcp .

FROM gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2

# Source commit in this repo, set by the workflow.
ARG UPSTREAM_SHA=
LABEL org.opencontainers.image.revision="$UPSTREAM_SHA"

COPY --from=builder /out/proton-mail-mcp /proton-mail-mcp
USER 1000:1000
# Attachments pass through memory.
ENV GOMEMLIMIT=100MiB
EXPOSE 8080
ENTRYPOINT ["/proton-mail-mcp"]
