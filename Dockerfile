# One static binary on distroless, non-root. Cross-compiles on the build machine's own
# architecture (no emulation): docker buildx build --platform linux/arm64,linux/amd64 .
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/wa-readonly-mcp ./cmd/wa-readonly-mcp
# An empty /data owned by nonroot, so a new named volume starts with the right owner.
RUN mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/wa-readonly-mcp /usr/local/bin/wa-readonly-mcp
COPY --from=build --chown=65532:65532 /out/data /data
# Inside the container the admin listens on all interfaces; publish it to 127.0.0.1 only.
ENV WAMCP_DATA=/data WAMCP_MCP_ADDR=:8080 WAMCP_ADMIN_ADDR=0.0.0.0:8081
VOLUME /data
EXPOSE 8080 8081
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD ["/usr/local/bin/wa-readonly-mcp", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/wa-readonly-mcp"]
CMD ["serve"]
