# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/edgecache ./cmd/edgecache

# distroless static: no shell, no package manager, runs as non-root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/edgecache /edgecache
ENV EC_LISTEN=:8080 \
    EC_ADMIN_LISTEN=:9090
EXPOSE 8080 9090
USER nonroot:nonroot
ENTRYPOINT ["/edgecache"]
