FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder
WORKDIR /src
COPY src/go.mod src/go.sum ./
RUN go mod download
COPY src/cmd/ cmd/
COPY src/internal/ internal/
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /webchat ./cmd/webchat

FROM alpine:3.23
RUN apk add --no-cache su-exec tini tzdata ca-certificates
COPY --from=builder /webchat /usr/local/bin/webchat
COPY --chmod=755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENV HOST=0.0.0.0 PORT=5000 DATA_DIR=/data PUID=1000 PGID=1000 UMASK=002 TZ=UTC
EXPOSE 5000
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD wget -qO- "http://127.0.0.1:${PORT:-5000}/healthz" || exit 1
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/docker-entrypoint.sh"]
