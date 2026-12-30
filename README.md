# images

Containerised tools and utilities, published to GitHub Container Registry.

## Available images

| Image                                                 | Description                               |
|-------------------------------------------------------|-------------------------------------------|
| [generic-device-plugin](images/generic-device-plugin) | Kubernetes device plugin for host devices |
| [go-jsonnet](images/go-jsonnet)                       | Go implementation of Jsonnet              |
| [home-assistant](images/home-assistant)               | Home Assistant home automation system     |

## Usage

Pin images by digest. Rebuilds can replace version tags. Each build also gets a unique `<version>-<run id>-<run attempt>-<short source SHA>` tag. The `org.opencontainers.image.revision` label records the source commit.

For go-jsonnet, `latest` follows the highest stable release. For generic-device-plugin, it follows the upstream commit pinned on the default branch. If the branch moves before tagging, start a fresh run at the new tip. For home-assistant, `latest` follows the pinned version in `images/home-assistant/build.yaml`, which Renovate keeps in sync with the digest-pinned upstream image in the `Dockerfile`.

Find the current digest for a version, then pull by digest:

```bash
docker buildx imagetools inspect ghcr.io/siutsin/images/<name>:<version>
docker pull ghcr.io/siutsin/images/<name>@sha256:<digest>
```

## Licence

MIT
