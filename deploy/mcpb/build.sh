#!/usr/bin/env bash
# Build one MCP Bundle per platform: dist/tafereel-<os>-<arch>.mcpb.
# Packing and validation use the official mcpb CLI, pinned; npm checks the
# package against the registry's integrity hash. dist/mcpb-checksums.txt
# lists every bundle's sha256, published with them.
set -euo pipefail
cd "$(dirname "$0")/../.."
MCPB="npx --yes @anthropic-ai/mcpb@2.1.2"
version=$(git describe --tags --always --dirty | sed 's/^v//')
case "$version" in [0-9]*.[0-9]*.[0-9]*) ;; *) version="0.0.0-dev+$version" ;; esac
out=dist; mkdir -p "$out"
for target in ${TARGETS:-darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64}; do
  goos=${target%/*}; goarch=${target#*/}
  stage=$(mktemp -d "${TMPDIR:-$out}/mcpb.XXXXXX")
  mkdir -p "$stage/server"
  exe=tafereel; [ "$goos" = windows ] && exe=tafereel.exe
  GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$stage/server/$exe" ./cmd/tafereel
  platform=$goos; [ "$goos" = windows ] && platform=win32
  jq --arg v "$version" --arg p "$platform" '.version=$v | .compatibility.platforms=[$p]' deploy/mcpb/manifest.json > "$stage/manifest.json"
  cp LICENSE "$stage/"
  $MCPB validate "$stage/manifest.json"
  $MCPB pack "$stage" "$out/tafereel-$goos-$goarch.mcpb"
  rm -rf "$stage"
done
(cd "$out" && sha256sum tafereel-*.mcpb > mcpb-checksums.txt)
