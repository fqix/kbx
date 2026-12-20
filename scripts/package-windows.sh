#!/usr/bin/env bash
# Package Theseus for Windows, cross-compiled (runs on macOS or Linux): for each
# architecture a per-user installer, a zip of the app folder, the update
# archive in-app updates install, and theseus-mcp on its own.
#
# Usage: scripts/package-windows.sh [version, default dev] [arch ..., default amd64 arm64]
# Output: dist/package/theseus-<version>-windows-<arch>-setup.exe, theseus-<version>-windows-<arch>.zip,
#         theseus-<version>-windows-<arch>-update.zip, theseus-mcp-<version>-windows-<arch>.exe
# Environment:
#   THESEUS_MCP_DIR  use prebuilt theseus-mcp archives (theseus-mcp_<version>_windows_<arch>.zip) instead of building it
# Requires: Go, Node.js, wails3, zip, unzip; on Linux makensis (NSIS 3), elsewhere podman,
# which runs Ubuntu's NSIS in a container (Homebrew's makensis 3.13 crashes on recent macOS).
set -euo pipefail
VERSION=${1:-dev}
shift || true
ARCHS=${*:-amd64 arm64}
cd "$(dirname "$0")/.."
OUT=dist/package
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
TOTAL=$(( 1 + 3 * $(echo "$ARCHS" | wc -w) ))
N=0
T0=$(date +%s)

step() { N=$((N + 1)); STEP_START=$(date +%s); echo "[$N/$TOTAL] ⏳ $1 ..."; }
ok()   { echo "[$N/$TOTAL] ✅ $1  $(( $(date +%s) - STEP_START ))s"; }

NSIS_IMAGE=localhost/theseus-nsis:ubuntu-24.04
[ "$(uname -s)" = Linux ] && NSIS_TOOL=makensis || NSIS_TOOL=podman
for tool in "$NSIS_TOOL" zip unzip wails3; do
  command -v "$tool" >/dev/null || { echo "❌ $tool not found"; exit 1; }
done

# makensis ARGS... runs NSIS here on Linux, in a container elsewhere; paths
# must be under the repository or $WORK, which the container sees at the same place.
makensis() {
  if [ "$NSIS_TOOL" = makensis ]; then
    command makensis "$@"
    return
  fi
  if ! podman image exists "$NSIS_IMAGE"; then
    mkdir -p "$WORK/nsis-image"
    printf 'FROM docker.io/library/ubuntu:24.04\nRUN apt-get update && apt-get install -y --no-install-recommends nsis && rm -rf /var/lib/apt/lists/*\n' |
      podman build -q --platform "linux/$(go env GOHOSTARCH)" -t "$NSIS_IMAGE" -f - "$WORK/nsis-image" >/dev/null
  fi
  podman run --rm -v "$PWD:$PWD" -v "$WORK:$WORK" -w "$PWD" "$NSIS_IMAGE" makensis "$@"
}

# the installer's version resource must be four numbers
VIVERSION=$(printf '%s' "$VERSION" | grep -oE '^[0-9]+\.[0-9]+\.[0-9]+' || echo 0.0.0).0
LDFLAGS="-s -w -X main.version=$VERSION"
mkdir -p "$OUT"

step "frontend and bindings"
wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/theseus
[ -d frontend/node_modules ] || (cd frontend && npm ci --no-audit --no-fund)
find frontend/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
(cd frontend && npm run build --silent)
ok "frontend and bindings"

for arch in $ARCHS; do
  name="theseus-$VERSION-windows-$arch"
  pkg="$WORK/$name"
  mkdir -p "$pkg"

  step "theseus.exe and theseus-mcp.exe ($arch)"
  # Wails needs no cgo on Windows; rsrc_windows_<arch>.syso, when present, adds the icon and manifest
  CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -tags production -trimpath \
    -ldflags "$LDFLAGS -H windowsgui" -o "$pkg/theseus.exe" ./cmd/theseus
  if [ -n "${THESEUS_MCP_DIR:-}" ]; then
    unzip -q -o -j "$THESEUS_MCP_DIR/theseus-mcp_${VERSION}_windows_${arch}.zip" theseus-mcp.exe -d "$pkg"
  else
    CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$pkg/theseus-mcp.exe" ./cmd/theseus-mcp
  fi
  ok "theseus.exe and theseus-mcp.exe ($arch)"

  step "zip archives ($arch)"
  rm -f "$OUT/$name.zip" "$OUT/$name-update.zip"
  (cd "$WORK" && zip -qr "$OLDPWD/$OUT/$name.zip" "$name")
  # in-app updates: the executable alone, and theseus-mcp to put next to it
  (cd "$pkg" && zip -q "$OLDPWD/$OUT/$name-update.zip" theseus.exe)
  cp "$pkg/theseus-mcp.exe" "$OUT/theseus-mcp-$VERSION-windows-$arch.exe"
  ok "zip archives ($arch)"

  step "installer ($arch)"
  icon=()
  [ -f build/icon/icon.ico ] && icon=(-DICON="$PWD/build/icon/icon.ico")
  makensis -V2 -DVERSION="$VERSION" -DVIVERSION="$VIVERSION" -DARCH="$arch" -DSRC="$pkg" \
    -DOUTFILE="$PWD/$OUT/$name-setup.exe" ${icon[@]+"${icon[@]}"} build/windows/installer.nsi
  ok "installer ($arch): $OUT/$name-setup.exe"
done

echo "total $(( $(date +%s) - T0 ))s"
ls -lh "$OUT"/theseus*-"$VERSION"-windows-*
