#!/usr/bin/env bash
# Package kbx for Windows, cross-compiled (runs on macOS or Linux): for each
# architecture a per-user installer, a zip of the app folder, the update
# archive in-app updates install, and kbx-mcp on its own.
#
# Usage: scripts/package-windows.sh [version, default dev] [arch ..., default amd64 arm64]
# Output: dist/package/kbx-<version>-windows-<arch>-setup.exe, kbx-<version>-windows-<arch>.zip,
#         kbx-<version>-windows-<arch>-update.zip, kbx-mcp-<version>-windows-<arch>.exe
# Environment:
#   KBX_AGENT_PKG_DIR   use prebuilt agent packages (e.g. from the GitHub release) instead of building them
#   KBX_MCP_DIR         use prebuilt kbx-mcp archives (kbx-mcp_<version>_windows_<arch>.zip) instead of building it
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
TOTAL=$(( 2 + 3 * $(echo "$ARCHS" | wc -w) ))
N=0
T0=$(date +%s)

step() { N=$((N + 1)); STEP_START=$(date +%s); echo "[$N/$TOTAL] ⏳ $1 ..."; }
ok()   { echo "[$N/$TOTAL] ✅ $1  $(( $(date +%s) - STEP_START ))s"; }

NSIS_IMAGE=localhost/kbx-nsis:ubuntu-24.04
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
wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/kbx
[ -d frontend/node_modules ] || (cd frontend && npm ci --no-audit --no-fund)
find frontend/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
(cd frontend && npm run build --silent)
ok "frontend and bindings"

step "agent packages"
if [ -n "${KBX_AGENT_PKG_DIR:-}" ]; then
  mkdir -p "$WORK/agent" && cp "$KBX_AGENT_PKG_DIR"/kbx-agent-"$VERSION"-linux-*.gz "$WORK/agent/"
else
  scripts/build-agent.sh "$VERSION" "$WORK/agent" | sed 's/^/    /'
fi
ls "$WORK"/agent/kbx-agent-"$VERSION"-linux-{amd64,arm64}.gz >/dev/null
ok "agent packages"

for arch in $ARCHS; do
  name="kbx-$VERSION-windows-$arch"
  pkg="$WORK/$name"
  mkdir -p "$pkg/agent"

  step "kbx.exe and kbx-mcp.exe ($arch)"
  # Wails needs no cgo on Windows; rsrc_windows_<arch>.syso, when present, adds the icon and manifest
  CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -tags production -trimpath \
    -ldflags "$LDFLAGS -H windowsgui" -o "$pkg/kbx.exe" ./cmd/kbx
  if [ -n "${KBX_MCP_DIR:-}" ]; then
    unzip -q -o -j "$KBX_MCP_DIR/kbx-mcp_${VERSION}_windows_${arch}.zip" kbx-mcp.exe -d "$pkg"
  else
    CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$pkg/kbx-mcp.exe" ./cmd/kbx-mcp
  fi
  cp "$WORK"/agent/*.gz "$pkg/agent/"
  ok "kbx.exe and kbx-mcp.exe ($arch)"

  step "zip archives ($arch)"
  rm -f "$OUT/$name.zip" "$OUT/$name-update.zip"
  (cd "$WORK" && zip -qr "$OLDPWD/$OUT/$name.zip" "$name")
  # in-app updates: the executable alone, and kbx-mcp to put next to it
  (cd "$pkg" && zip -q "$OLDPWD/$OUT/$name-update.zip" kbx.exe)
  cp "$pkg/kbx-mcp.exe" "$OUT/kbx-mcp-$VERSION-windows-$arch.exe"
  ok "zip archives ($arch)"

  step "installer ($arch)"
  icon=()
  [ -f build/icon/icon.ico ] && icon=(-DICON="$PWD/build/icon/icon.ico")
  makensis -V2 -DVERSION="$VERSION" -DVIVERSION="$VIVERSION" -DARCH="$arch" -DSRC="$pkg" \
    -DOUTFILE="$PWD/$OUT/$name-setup.exe" ${icon[@]+"${icon[@]}"} build/windows/installer.nsi
  ok "installer ($arch): $OUT/$name-setup.exe"
done

echo "total $(( $(date +%s) - T0 ))s"
ls -lh "$OUT"/kbx*-"$VERSION"-windows-*
