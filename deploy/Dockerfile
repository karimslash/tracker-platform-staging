# Build stage: static binaries, no libc, no runtime dependencies.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/listener ./cmd/listener \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/simulator ./cmd/simulator

# Run stage: a scratch image with two binaries and the device registry.
FROM alpine:3.20
RUN adduser -D -u 10001 tracker
WORKDIR /app
COPY --from=build /out/listener /app/listener
COPY --from=build /out/simulator /app/simulator
COPY deploy/devices.json /app/deploy/devices.json
USER 10001
EXPOSE 5000 8080
ENTRYPOINT ["/app/listener"]
