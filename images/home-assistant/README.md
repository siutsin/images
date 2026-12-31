# Home Assistant Docker Image

Docker image for [Home
Assistant](https://github.com/home-assistant/core), a home automation
system. Published as `ghcr.io/siutsin/images/home-assistant`.

## Why

Upstream publishes the image
`ghcr.io/home-assistant/home-assistant:2026.12.4` on Alpine 3.24.3.
A Trivy scan of that release found 9 Critical Alpine flaws that
already have fixes: 8 in `ffmpeg`, fixed in Alpine package 8.1.4-r0,
and 1 in `glib`, fixed in Alpine package 2.88.4-r1. The scan also
found 2 Python flaws with no published fix, in `orjson` and
`python-jose`. The build upgrades the Alpine packages, so the fixed
flaws are gone from this image. The unfixed flaws remain because no
fix exists yet. CI runs Trivy without failing the build on unfixed
flaws.

## What is in the image

- The upstream Home Assistant image, pinned by digest in the
  `Dockerfile`.
- One build step, `apk upgrade --no-cache`, which updates the Alpine
  packages in the upstream image at build time.
- OCI labels for the image description and for the source commit
  the workflow built from. The publish workflow also sets the
  `org.opencontainers.image.source` label to this repository.

The wrapper does not change the upstream runtime. It does not set
`ENTRYPOINT`, `CMD`, `USER`, `WORKDIR`, or `ENV`, so the upstream
`s6-overlay` init process at `/init` and all other upstream behaviour
stay as upstream built them.

This wrapper builds on the upstream Alpine image instead of a
distroless base because Home Assistant is not a single static binary.
The upstream image provides the Alpine system and the `s6-overlay`
init process that Home Assistant needs at runtime. A distroless
rebuild would have to recreate that runtime. The thin wrapper keeps
the upstream runtime and only updates its packages.

## Updates

The version in `build.yaml` is pinned to `2026.12.4` to match the
digest-pinned `FROM` line in the `Dockerfile`. Renovate watches both
files and proposes a bump to a new upstream release in a single pull
request. Renovate does not automerge the bump. A human reviews and
merges it.

## Usage

Run the image and make sure that the web interface answers on port
8123:

```bash
docker run -d --rm --name home-assistant -p 8123:8123 \
  ghcr.io/siutsin/images/home-assistant:2026.12.4
curl -fsS --retry 60 --retry-delay 5 --retry-all-errors \
  http://localhost:8123/
docker stop home-assistant
```

The first start takes time because Home Assistant prepares its
configuration on first run.

## Licence

Apache-2.0 (upstream licence).
