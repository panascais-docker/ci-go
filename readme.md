# `panascais/ci-go`

[![GitHub Workflow Status](https://img.shields.io/github/actions/workflow/status/panascais-docker/ci-go/main.yml?branch=master&style=flat-square)](https://github.com/panascais-docker/ci-go/actions?query=workflow%3Amain)
[![Docker Pulls](https://img.shields.io/docker/pulls/panascais/ci-go.svg?style=flat-square)](https://hub.docker.com/r/panascais/ci-go)
[![Docker Stars](https://img.shields.io/docker/stars/panascais/ci-go.svg?style=flat-square)](https://hub.docker.com/r/panascais/ci-go)
[![Docker Image Size](https://img.shields.io/docker/image-size/panascais/ci-go.svg?style=flat-square)](https://hub.docker.com/r/panascais/ci-go)
[![License](https://img.shields.io/github/license/panascais-docker/ci-go.svg?style=flat-square)](https://hub.docker.com/r/panascais/ci-go)

Go CI images for `linux/amd64` and `linux/arm64`. Each image installs the official Go toolchain from [go.dev](https://go.dev/dl/) on Debian trixie or alpine 3.24. They come with [`gobuildcache`](https://github.com/richardartoul/gobuildcache) for a shared build cache, [`golangci-lint`](https://golangci-lint.run) for linting, [`govulncheck`](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) for known vulnerabilities and the [`docker`](https://github.com/docker/cli) client for image builds. `CGO_ENABLED=0 go build` produces a static binary without extra setup.

| **Tag:**    | **Command:**                       | **Go Version:** | **Variants:**      |
| ----------- | ---------------------------------- | --------------- | ------------------ |
| `latest`    | `docker pull panascais/ci-go`      | `1.27.x`        | alpine, **trixie** |
| `1.27`, `1` | `docker pull panascais/ci-go:1.27` | `1.27.x`        | alpine, **trixie** |
| `1.26`      | `docker pull panascais/ci-go:1.26` | `1.26.x`        | alpine, **trixie** |
| `1.25`      | `docker pull panascais/ci-go:1.25` | `1.25.x`        | alpine, **trixie** |
| `1.24`      | `docker pull panascais/ci-go:1.24` | `1.24.x`        | alpine, **trixie** |

Tags are built as `<version>[-<variant>]`:

| **Part:** | **Values:**                                            | **When left out:** |
| --------- | ------------------------------------------------------ | ------------------ |
| version   | `latest`, a major `1`, a line `1.27`, a patch `1.27.4` | always required    |
| variant   | `-alpine`, `-trixie`                                   | trixie             |

For example `1.27` and `1.27-trixie` are Go 1.27 on Debian trixie, `1.27.4-alpine` is Go 1.27.4 on alpine and `latest-alpine` is the newest Go on alpine. The pipeline builds every line from 1.24 on, the first with `GOCACHEPROG`, each in both variants. There are no release candidate images, only stable releases.

## Included tools

| **Name:**       | **Source:**                                                                            |
| --------------- | -------------------------------------------------------------------------------------- |
| `docker`        | [github.com/docker/cli](https://github.com/docker/cli)                                 |
| `gobuildcache`  | [github.com/richardartoul/gobuildcache](https://github.com/richardartoul/gobuildcache) |
| `golangci-lint` | [github.com/golangci/golangci-lint](https://github.com/golangci/golangci-lint)         |
| `govulncheck`   | [golang.org/x/vuln](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck)              |

All four are static binaries in `/usr/local/bin` and present in every image. `gobuildcache` and `govulncheck` are built once from source, `gobuildcache` with [`patches/gobuildcache.patch`](patches/gobuildcache.patch) applied. `golangci-lint` is the official release binary, because building it with another Go than its release can change what it reports. The Go toolchain lives in `/usr/local/go` and is checked against the sha256 published on go.dev. For cgo and `go test -race` there is a C toolchain with `gcc` and `pkg-config`. `git`, `curl` and `openssh-client` cover private modules.

`docker` is the client with the `buildx` and `compose` plugins, without a daemon. A job reaches the daemon of its runner through the Docker socket the runner mounts.

## Usage

```yaml
image: quay.io/panascais/ci-go:1.27

test:
  script:
    - go test ./...
```

The images run as root and have no entrypoint. Like the official `golang` image they set `GOPATH=/go` and `GOLANG_VERSION`, with `/go/bin` and `/usr/local/go/bin` on `PATH`. `GOTOOLCHAIN=local` keeps `go` on the toolchain of the image, so a `go` or `toolchain` line in `go.mod` newer than the image fails instead of downloading another toolchain.

### Static binaries

```sh
CGO_ENABLED=0 go build
```

The result has no dynamic loader and runs in a `FROM scratch` image.

### Cross compiling

```sh
GOARCH=arm64 go build
```

Go cross compiles every pure Go package out of the box, so an amd64 runner builds arm64 binaries and the other way round. Cross builds disable cgo by default, because the images have no C cross compiler.

### gobuildcache

The images leave `GOCACHEPROG` unset, because the default disk backend only helps when CI keeps its directory between jobs. Opt in per project:

```yaml
variables:
  GOCACHEPROG: gobuildcache
  GOBUILDCACHE_CACHE_DIR: $CI_PROJECT_DIR/.gobuildcache

cache:
  paths:
    - .gobuildcache/
```

A remote backend shares the cache between jobs without a CI cache:

```yaml
variables:
  GOCACHEPROG: gobuildcache
  GOBUILDCACHE_BACKEND_TYPE: s3
  GOBUILDCACHE_S3_BUCKET: my-cache-bucket
```

Uploads to the backend run in the background. Upstream allows 128 per CPU in flight, which can overwhelm a small self-hosted S3. The patched build reads `GOBUILDCACHE_MAX_CONCURRENT_PUTS` to lower that limit, drops uploads beyond it since the local cache already holds them, and reports failed and dropped uploads in one warning on exit instead of one per upload.

## Build

```sh
go run ./scripts build 1.27
```

This builds the base images inline, smoke tests every variant of a line for the local architecture and loads the images. The smoke test checks [`smoke/`](smoke), a module without dependencies, with `gofmt`, `go vet`, `golangci-lint fmt` and `golangci-lint run`, scans it with `govulncheck`, runs its tests, builds it as a static binary and with cgo, runs the tests with `-race`, cross builds it for the other architecture and rebuilds it through `gobuildcache` to check for cache hits. Pass `--platform linux/amd64` to run the same on Apple Silicon through emulation.

`configuration/bases.json` pins the alpine and Debian images by digest, `configuration/lines.json` pins the Go version of each line and its sha256 per architecture, and `configuration/tools.json` pins the tool versions, the sha256 of the `golangci-lint` release archive per architecture and the `docker` image the client comes from by digest. `go run ./scripts update` refreshes all three. `gobuildcache` and `govulncheck` are built with the newest line, and the Go checksum database verifies their modules. The `golangci-lint` archive is checked against the sha256 GitHub publishes for the release asset.

## Publish

GitHub Actions builds and publishes with the shared [toolkit](https://github.com/panascais-docker/toolkit), GHCR first:

1. `plan` compares the fingerprints of the bases and of every line with the images published to GHCR and skips bases and lines that did not change. A manual or scheduled run of `main` forces every base and line.
2. `base` builds the four shared bases once on native amd64 and arm64 runners and pushes them to `ghcr.io/panascais-docker/ci-go/base`. These are internal and not meant to be pulled.
3. `build` runs the whole matrix at once, installs the toolchain of each line on top, again natively per architecture, and pushes every variant by digest to GHCR only. It still signs in to every registry, so base image pulls are authenticated.
4. `publish` tags both architectures together on GHCR, so every tag is a manifest list for both platforms.
5. `mirror` copies every tag from GHCR to Docker Hub and Quay by digest, so the images are identical on all three registries. It only reads from GHCR and skips a tag whose digest already matches, which keeps it clear of the Docker Hub pull quota and repairs a previous mirror on the next run.

Registry requests that fail with a transient error, such as a 429 burst, a 5xx response or a timeout, are retried inside the job. Every build pulls Docker Hub images, BuildKit included, through `mirror.gcr.io` with the toolkit's `setup-builder` action, and falls back to Docker Hub only when the mirror has not cached an image yet.

`update` refreshes the pins every 6 hours and builds what changed. Alpine and Debian packages are the only unpinned inputs, so `main` rebuilds everything every Sunday to pick up their security fixes.

## Contributors

- Silas Rech [(silas@panascais.net)](mailto:silas@panascais.net)
- Maximilian Schagginger [(max@panascais.net)](mailto:max@panascais.net)

## Contributing

Interested in contributing to **CI-Go**? Contributions are welcome, and are accepted via pull requests. Please [review these guidelines](contributing.md) before submitting any pull requests.

## License

Code licensed under [MIT](license), documentation under [CC BY 3.0](https://creativecommons.org/licenses/by/3.0/). Go itself is licensed under [BSD-3-Clause](https://go.dev/LICENSE).
