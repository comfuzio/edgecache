# syntax=docker/dockerfile:1
# The build runs on the builder's own platform and cross-compiles, so
# multi-arch images (amd64, arm64) build fast without emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/edgecache ./cmd/edgecache

# distroless static: no shell, no package manager, runs as non-root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/edgecache /edgecache
ENV EC_LISTEN=:8080 \
    EC_ADMIN_LISTEN=:9090
EXPOSE 8080 9090
USER nonroot:nonroot
ENTRYPOINT ["/edgecache"]
