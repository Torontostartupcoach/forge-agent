# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG TARGETOS
ARG TARGETARCH
ARG FORGE_VERSION=0.1.0-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY scripts/collect-licenses.sh ./scripts/collect-licenses.sh
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X github.com/Torontostartupcoach/forge-agent/internal/cli.Version=$FORGE_VERSION" -o /out/forge ./cmd/forge \
    && ./scripts/collect-licenses.sh /out/forge /out/licenses

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 forge && useradd --uid 10001 --gid 10001 --no-create-home --home-dir /tmp --shell /usr/sbin/nologin forge \
    && install -d -m 0700 -o forge -g forge /data /sources /run/forge/lane1 /run/forge/lane2 /run/forge/lane /work
ENV HOME=/tmp FORGE_DATA_DIR=/data FORGE_SOURCE_ROOT=/sources FORGE_LISTEN_ADDR=127.0.0.1:8090
WORKDIR /tmp

# Keep the worker tooling independent of application revisions. Rebuilding
# Forge should not download and unpack OpenCode again.
FROM runtime AS worker-tools
RUN apt-get update && apt-get install -y --no-install-recommends curl python3 && rm -rf /var/lib/apt/lists/*
COPY scripts/install-opencode.sh /opt/forge/scripts/install-opencode.sh
COPY internal/toolchain/opencode.version internal/toolchain/opencode.sha256 /opt/forge/internal/toolchain/
RUN FORGE_TOOL_DIR=/opt/forge/tools /opt/forge/scripts/install-opencode.sh \
    && chown -R forge:forge /opt/forge \
    && chmod -R a-w /opt/forge/tools
COPY LICENSES/opencode-2.6.7.txt /usr/share/licenses/forge/opencode-2.6.7.txt

FROM runtime AS controller
COPY --from=build /out/forge /usr/local/bin/forge
COPY LICENSE /usr/share/licenses/forge/LICENSE
COPY --from=build /out/licenses /usr/share/licenses/forge/dependencies
ARG FORGE_VERSION=0.1.0-dev
ARG FORGE_REVISION=unknown
LABEL org.opencontainers.image.title="Forge Agent controller" \
      org.opencontainers.image.version="$FORGE_VERSION" \
      org.opencontainers.image.revision="$FORGE_REVISION" \
      org.opencontainers.image.source="https://github.com/Torontostartupcoach/forge-agent" \
      org.opencontainers.image.licenses="MIT"
USER 10001:10001
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/forge"]
CMD ["controller"]

FROM worker-tools AS worker
COPY --from=build /out/forge /usr/local/bin/forge
COPY LICENSE /usr/share/licenses/forge/LICENSE
COPY --from=build /out/licenses /usr/share/licenses/forge/dependencies
ARG FORGE_VERSION=0.1.0-dev
ARG FORGE_REVISION=unknown
LABEL org.opencontainers.image.title="Forge Agent worker" \
      org.opencontainers.image.version="$FORGE_VERSION" \
      org.opencontainers.image.revision="$FORGE_REVISION" \
      org.opencontainers.image.source="https://github.com/Torontostartupcoach/forge-agent" \
      org.opencontainers.image.licenses="MIT"
ENV FORGE_DATA_DIR=/work FORGE_TOOL_DIR=/opt/forge/tools HOME=/work
WORKDIR /work
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/forge"]
CMD ["worker"]
