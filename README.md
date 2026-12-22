# images

Containerised tools and utilities, published to GitHub Container Registry.

## Available images

| Image                                                 | Description                                      |
| ----------------------------------------------------- | ------------------------------------------------ |
| [generic-device-plugin](images/generic-device-plugin) | Kubernetes device plugin for host devices        |
| [go-jsonnet](images/go-jsonnet)                       | Go implementation of Jsonnet                     |
| [proton-bridge](images/proton-bridge)                 | Headless Proton Mail Bridge, amd64 only          |
| [proton-mail-mcp](images/proton-mail-mcp)             | Read-only Proton Mail MCP server                 |

## Usage

Pin images by digest. The `latest` tag and each version tag move when an
image is rebuilt, for example for base image or package fixes. Every
build also gets a unique `<version>-<run id>-<run attempt>-<source sha>` tag, and the
source commit is in the `org.opencontainers.image.revision` label.

Find the current digest for a version, then pull by digest:

```bash
docker buildx imagetools inspect ghcr.io/siutsin/images/<name>:<version>
docker pull ghcr.io/siutsin/images/<name>@sha256:<digest>
```

## Licence

MIT
