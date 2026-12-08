# The binary is built on the build platform (Go cross-compilation),
# so arm64 images skip emulation and the build stays fast.
FROM --platform=$BUILDPLATFORM golang:1.23-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /fermo .

FROM scratch
COPY --from=build /fermo /fermo
EXPOSE 8080
ENTRYPOINT ["/fermo"]
