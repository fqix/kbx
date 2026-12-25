#!/usr/bin/env bash
# Builds the image of theseus-relay with podman or docker, for the platform of its virtual machine.
# Usage: scripts/build-relay.sh [version, default dev] [image, default localhost/theseus-relay:<version>]
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION=${1:-dev}
IMAGE=${2:-localhost/theseus-relay:$VERSION}
TOOL=$(command -v podman || command -v docker) || { echo "❌ needs podman or docker" >&2; exit 1; }
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
# podman without a virtual machine has no server
ARCH=$("$TOOL" version --format '{{.Server.OsArch}}' 2>/dev/null || "$TOOL" version --format '{{.Server.Os}}/{{.Server.Arch}}' 2>/dev/null || go env GOARCH)
ARCH=${ARCH#linux/}
echo "[1/2] ⏳ build theseus-relay for linux/$ARCH"
CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -trimpath -ldflags="-s -w" -o "$WORK/linux/$ARCH/theseus-relay" ./cmd/theseus-relay
echo "[2/2] ⏳ build $IMAGE"
"$TOOL" build -q --platform "linux/$ARCH" --build-arg "TARGETARCH=$ARCH" -f build/relay/Containerfile -t "$IMAGE" "$WORK"
echo "✅ $IMAGE"
