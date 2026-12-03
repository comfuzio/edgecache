FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /out/simorigin ./bench/simorigin && \
    CGO_ENABLED=0 go build -o /out/ecbench ./bench/ecbench

FROM gcr.io/distroless/static-debian12:nonroot AS simorigin
COPY --from=build /out/simorigin /simorigin
ENTRYPOINT ["/simorigin"]

FROM gcr.io/distroless/static-debian12 AS ecbench
COPY --from=build /out/ecbench /ecbench
ENTRYPOINT ["/ecbench"]
