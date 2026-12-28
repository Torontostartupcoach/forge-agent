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

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS campaign-scanner
ARG TARGETOS
ARG TARGETARCH
COPY scripts/collect-licenses.sh /collect-licenses.sh
RUN go mod download -json github.com/zricethezav/gitleaks/v8@v8.30.1 > /tmp/scanner-module.json \
    && grep -F 'h1:PmEvCfVI7ti9dV3s5aMZUY7sS2GxRvG3yzih7E+cS3w=' /tmp/scanner-module.json \
    && cp -a "$(go env GOMODCACHE)/github.com/zricethezav/gitleaks/v8@v8.30.1" /scanner-src \
    && chmod -R u+w /scanner-src
WORKDIR /scanner-src
RUN mkdir /scanner \
    && go mod edit -require=github.com/klauspost/compress@v1.20.2 -require=golang.org/x/crypto@v0.55.0 -require=golang.org/x/text@v0.41.0 \
    && go mod download \
    && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=mod -trimpath -ldflags="-s -w -X=github.com/zricethezav/gitleaks/v8/version.Version=8.30.1" -o /scanner/gitleaks . \
    && cp LICENSE /scanner/LICENSE \
    && /collect-licenses.sh /scanner/gitleaks /scanner/notices

FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 forge && useradd --uid 10001 --gid 10001 --no-create-home --home-dir /tmp --shell /usr/sbin/nologin forge \
    && install -d -m 0700 -o forge -g forge /data /sources /run/forge/lane1 /run/forge/lane2 /run/forge/lane /work
ENV HOME=/tmp FORGE_DATA_DIR=/data FORGE_SOURCE_ROOT=/sources FORGE_LISTEN_ADDR=127.0.0.1:8090
WORKDIR /tmp

# Keep the worker tooling independent of application revisions. Rebuilding
# Forge should not download and unpack OpenCode again.
FROM runtime AS worker-tools
RUN apt-get update && apt-get install -y --no-install-recommends curl python3 chromium chromium-driver && rm -rf /var/lib/apt/lists/*
COPY scripts/install-opencode.sh /opt/forge/scripts/install-opencode.sh
COPY internal/toolchain/opencode.version internal/toolchain/opencode.sha256 /opt/forge/internal/toolchain/
RUN FORGE_TOOL_DIR=/opt/forge/tools /opt/forge/scripts/install-opencode.sh \
    && chown -R forge:forge /opt/forge \
    && chmod -R a-w /opt/forge/tools
COPY LICENSES/opencode-2.6.7.txt /usr/share/licenses/forge/opencode-2.6.7.txt

FROM runtime AS controller
COPY --from=campaign-scanner /scanner/gitleaks /usr/local/bin/gitleaks
COPY --from=campaign-scanner /scanner/LICENSE /usr/share/licenses/forge/gitleaks-LICENSE
COPY --from=campaign-scanner /scanner/notices /usr/share/licenses/forge/gitleaks-dependencies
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
