# Building & Testing from Source

All Go backend code and embedded web assets live inside [src/](../src). The multi-stage [Dockerfile](../Dockerfile) compiles a static `CGO_ENABLED=0` binary on Alpine Linux (`linux/amd64` and `linux/arm64`).

## Build the Docker image locally

From the repository root:

```sh
docker build -t web-chat-docker .
```

To build directly via Docker Compose instead of pulling from GHCR, uncomment `build: .` in [docker-compose.yml](../docker-compose.yml) and run:

```sh
docker compose up -d --build
```

## Run tests

Requires Go 1.25+ (and a C compiler for `-race`):

```sh
cd src
go vet ./...
go test -race ./...
```

If Go is not installed on your machine, you can run the exact same checks inside Docker from the repository root:

```sh
docker run --rm -u "$(id -u):$(id -g)" -v "$PWD":/repo -w /repo/src \
  -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath \
  golang:1.25-bookworm sh -c 'go vet ./... && go test -race ./...'
```
