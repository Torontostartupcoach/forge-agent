#!/bin/sh
# Collect license notices from the exact modules linked into the Forge binary.
set -eu
[ "$#" -eq 2 ] || { echo "usage: $0 <forge binary> <output directory>" >&2; exit 2; }
binary=$1
output=$2
mkdir -p "$output/go" "$output/modules"
go version -m "$binary" > "$output/go-build-info.txt"
cp "$(go env GOROOT)/LICENSE" "$(go env GOROOT)/PATENTS" "$output/go/"
awk '$1 == "dep" { print $2 }' "$output/go-build-info.txt" | while IFS= read -r module; do
    directory=$(go list -m -f '{{.Dir}}' "$module")
    [ -n "$directory" ] && [ -d "$directory" ] || exit 1
    target="$output/modules/$module"
    mkdir -p "$target"
    found=0
    for file in "$directory"/LICENSE* "$directory"/COPYING* "$directory"/NOTICE* "$directory"/PATENTS* "$directory"/AUTHORS*; do
        [ -f "$file" ] || continue
        cp "$file" "$target/"
        found=1
    done
    [ "$found" -eq 1 ] || { echo "Missing module license notices: $module" >&2; exit 1; }
done
