#!/bin/sh
# Install the verified OpenCode CLI into Forge's tool directory.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
version=$(cat "$root/internal/toolchain/opencode.version")
tool_dir=${FORGE_TOOL_DIR:-"$root/.forge/tools"}
local_archive=
case "${1:-}" in
    "") [ "$#" -eq 0 ] || exit 2 ;;
    --archive) [ "$#" -eq 2 ] || { echo "Usage: $0 [--archive PATH]" >&2; exit 2; }; local_archive=$2 ;;
    -h|--help) echo "Usage: $0 [--archive PATH]"; echo "Set FORGE_TOOL_DIR to choose an installation directory."; exit 0 ;;
    *) echo "Usage: $0 [--archive PATH]" >&2; exit 2 ;;
esac
case "$(uname -s):$(uname -m)" in
    Darwin:arm64) asset=opencode-darwin-arm64.zip ;;
    Darwin:x86_64) asset=opencode-darwin-x64.zip ;;
    Linux:aarch64|Linux:arm64) asset=opencode-linux-arm64.tar.gz ;;
    Linux:x86_64) asset=opencode-linux-x64.tar.gz ;;
    *) echo "No pinned OpenCode release for this platform." >&2; exit 1 ;;
esac
expected=$(awk -v name="$asset" '$2 == name { print $1 }' "$root/internal/toolchain/opencode.sha256")
[ "${#expected}" -eq 64 ] || { echo "Missing trusted checksum for $asset." >&2; exit 1; }

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    else
        shasum -a 256 "$1" | awk '{print $1}'
    fi
}

umask 077
parent="$tool_dir/opencode"
destination="$parent/$version"
mkdir -p "$parent"
lock="$parent/.install-$version.lock"
mkdir "$lock" 2>/dev/null || { echo "An installation already holds $lock." >&2; exit 1; }
stage=
cleanup() {
    if [ -n "$stage" ]; then
        rm -rf -- "$stage"
    fi
    rmdir "$lock"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [ -e "$destination" ]; then
    if [ -x "$destination/opencode" ] && [ -f "$destination/binary.sha256" ] &&
       [ -f "$destination/archive.sha256" ] &&
       [ "$(cat "$destination/archive.sha256")" = "$expected" ] &&
       [ "$(cat "$destination/binary.sha256")" = "$(sha256 "$destination/opencode")" ]; then
        echo "OpenCode $version already installed: $destination/opencode"
        exit 0
    fi
    echo "Existing installation cannot be verified. Choose a different FORGE_TOOL_DIR or inspect it before replacing it." >&2
    exit 1
fi

stage=$(mktemp -d "$parent/.stage-$version.XXXXXX")
archive="$stage/$asset"
if [ -n "$local_archive" ]; then
    archive=$local_archive
else
    curl --fail --silent --show-error --location --retry 2 \
        --proto '=https' --proto-redir '=https' \
        "https://github.com/anomalyco/opencode/releases/download/v$version/$asset" \
        -o "$archive"
fi
[ "$(sha256 "$archive")" = "$expected" ] || {
    echo "OpenCode archive checksum mismatch; installation aborted." >&2
    exit 1
}
mkdir "$stage/install"
case "$asset" in
    *.zip) unzip -p "$archive" opencode > "$stage/install/opencode" ;;
    *.tar.gz) tar -xOzf "$archive" opencode > "$stage/install/opencode" ;;
esac
[ -s "$stage/install/opencode" ] || { echo "Archive did not contain the OpenCode CLI." >&2; exit 1; }
chmod 755 "$stage/install/opencode"
printf '%s\n' "$expected" > "$stage/install/archive.sha256"
sha256 "$stage/install/opencode" > "$stage/install/binary.sha256"
mv "$stage/install" "$destination"
echo "Installed verified OpenCode $version: $destination/opencode"
