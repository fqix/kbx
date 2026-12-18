#!/usr/bin/env bash
# Package kbx for Linux: for each architecture a .deb, an .rpm, a tar.gz of
# the app folder, the update archive in-app updates install, and kbx-mcp on
# its own. The .deb and .rpm install to /opt/kbx with /usr/bin/kbx linking to
# it; kbx leaves updating those to the package manager.
#
# Usage: scripts/package-linux.sh [version, default dev] [arch ..., default: this machine's]
# Output: dist/package/kbx-<version>-linux-<arch>.deb, .rpm, .tar.gz, kbx-<version>-linux-<arch>-update.tar.gz,
#         kbx-mcp-<version>-linux-<arch>
# Environment:
#   KBX_AGENT_PKG_DIR   use prebuilt agent packages (e.g. from the GitHub release) instead of building them
#   KBX_MCP_DIR         use prebuilt kbx-mcp archives (kbx-mcp_<version>_linux_<arch>.tar.gz) instead of building it
# Requires: Go, Node.js, wails3. The app needs cgo with GTK 4 and WebKitGTK 6.0: on Linux of the same
# architecture it builds here (libgtk-4-dev libwebkitgtk-6.0-dev); otherwise in an Ubuntu 24.04 podman
# container, emulated for another architecture (slow: count on 10-20 minutes for amd64 on Apple silicon).
set -euo pipefail
VERSION=${1:-dev}
shift || true
HOST_ARCH=$(go env GOHOSTARCH)
ARCHS=${*:-$HOST_ARCH}
cd "$(dirname "$0")/.."
OUT=dist/package
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
TOTAL=$(( 2 + 3 * $(echo "$ARCHS" | wc -w) ))
N=0
T0=$(date +%s)

step() { N=$((N + 1)); STEP_START=$(date +%s); echo "[$N/$TOTAL] ⏳ $1 ..."; }
ok()   { echo "[$N/$TOTAL] ✅ $1  $(( $(date +%s) - STEP_START ))s"; }

command -v wails3 >/dev/null || { echo "❌ wails3 not found"; exit 1; }
# deb and rpm versions must start with a digit
PKG_VERSION=$(printf '%s' "$VERSION" | grep -E '^[0-9]+\.[0-9]+\.[0-9]+' || echo 0.0.0)
LDFLAGS="-s -w -X main.version=$VERSION"
mkdir -p "$OUT"
# macOS tar would store extended attributes that GNU tar warns about
TAR_FLAGS=()
[ "$(uname -s)" = Darwin ] && { export COPYFILE_DISABLE=1; TAR_FLAGS=(--no-xattrs); }

# build_kbx ARCH OUTPUT: the GUI binary, natively when possible, else in a container
build_kbx() {
  local arch=$1 out=$2
  if [ "$(uname -s)" = Linux ] && [ "$arch" = "$HOST_ARCH" ]; then
    CGO_ENABLED=1 go build -tags production -trimpath -ldflags "$LDFLAGS" -o "$out" ./cmd/kbx
    return
  fi
  command -v podman >/dev/null || { echo "❌ building linux/$arch here needs podman"; return 1; }
  local image=localhost/kbx-linux-build:ubuntu-24.04-$arch go_version
  go_version=$(go env GOVERSION | sed 's/^go//; s/\.[0-9]*$//')
  if ! podman image exists "$image"; then
    echo "    building the $image image (once)"
    mkdir -p "$WORK/build-image"
    cat > "$WORK/build-image/Containerfile" <<EOF
FROM docker.io/library/golang:$go_version-trixie AS go
FROM docker.io/library/ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends build-essential pkg-config ca-certificates git \\
      libgtk-4-dev libwebkitgtk-6.0-dev && rm -rf /var/lib/apt/lists/*
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:\$PATH GOTOOLCHAIN=local
EOF
    podman build -q --platform "linux/$arch" -t "$image" "$WORK/build-image" >/dev/null
  fi
  # the host's module cache (already filled by go builds here), and a build cache per architecture
  podman run --rm --platform "linux/$arch" -v "$PWD:$PWD" -v "$WORK:$WORK" -w "$PWD" \
    -v "$(go env GOMODCACHE):/gomodcache" -e GOMODCACHE=/gomodcache -e GOFLAGS=-modcacherw \
    -v "kbx-go-build-$arch:/root/.cache/go-build" -e CGO_ENABLED=1 \
    "$image" go build -tags production -trimpath -ldflags "$LDFLAGS" -o "$out" ./cmd/kbx
}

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
  name="kbx-$VERSION-linux-$arch"
  pkg="$WORK/$name"
  mkdir -p "$pkg/agent"

  step "kbx and kbx-mcp ($arch)"
  build_kbx "$arch" "$pkg/kbx"
  if [ -n "${KBX_MCP_DIR:-}" ]; then
    tar -xzf "$KBX_MCP_DIR/kbx-mcp_${VERSION}_linux_${arch}.tar.gz" -C "$pkg" kbx-mcp
  else
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$pkg/kbx-mcp" ./cmd/kbx-mcp
  fi
  cp "$WORK"/agent/*.gz "$pkg/agent/"
  ok "kbx and kbx-mcp ($arch)"

  step "tar.gz archives ($arch)"
  tar ${TAR_FLAGS[@]+"${TAR_FLAGS[@]}"} -czf "$OUT/$name.tar.gz" -C "$WORK" "$name"
  # in-app updates: the executable alone, and kbx-mcp to put next to it
  tar ${TAR_FLAGS[@]+"${TAR_FLAGS[@]}"} -czf "$OUT/$name-update.tar.gz" -C "$pkg" kbx
  cp "$pkg/kbx-mcp" "$OUT/kbx-mcp-$VERSION-linux-$arch"
  ok "tar.gz archives ($arch)"

  step "deb and rpm ($arch)"
  printf 'deb\n' > "$WORK/packaged-by.deb"
  printf 'rpm\n' > "$WORK/packaged-by.rpm"
  icons=""
  [ -f build/icon/appicon-full.svg ] && icons="$icons
  - src: $PWD/build/icon/appicon-full.svg
    dst: /usr/share/icons/hicolor/scalable/apps/kbx.svg"
  [ -f cmd/kbx/appicon.png ] && icons="$icons
  - src: $PWD/cmd/kbx/appicon.png
    dst: /usr/share/icons/hicolor/512x512/apps/kbx.png"
  cat > "$WORK/nfpm-$arch.yaml" <<EOF
name: kbx
arch: $arch
platform: linux
version: $PKG_VERSION
section: devel
priority: optional
maintainer: kbx authors
description: Desktop app for Kubernetes connections, with an MCP server for Claude Code.
vendor: kbx
homepage: https://github.com/fqix/kbx
contents:
  - src: $pkg/kbx
    dst: /opt/kbx/kbx
    file_info: {mode: 0755}
  - src: $pkg/kbx-mcp
    dst: /opt/kbx/kbx-mcp
    file_info: {mode: 0755}
  - src: $pkg/agent/
    dst: /opt/kbx/agent/
  - src: $WORK/packaged-by.deb
    dst: /opt/kbx/packaged-by
    packager: deb
  - src: $WORK/packaged-by.rpm
    dst: /opt/kbx/packaged-by
    packager: rpm
  - src: /opt/kbx/kbx
    dst: /usr/bin/kbx
    type: symlink
  - src: $PWD/build/linux/kbx.desktop
    dst: /usr/share/applications/kbx.desktop$icons
overrides:
  deb:
    depends: [libgtk-4-1, libwebkitgtk-6.0-4]
  rpm:
    depends: [gtk4, webkitgtk6.0]
EOF
  for format in deb rpm; do
    rm -rf "$WORK/out-$format" && mkdir -p "$WORK/out-$format"
    wails3 tool package -nocolour -format "$format" -name kbx -config "$WORK/nfpm-$arch.yaml" -out "$WORK/out-$format" >/dev/null
    mv "$WORK/out-$format"/*."$format" "$OUT/$name.$format"
  done
  ok "deb and rpm ($arch)"
done

echo "total $(( $(date +%s) - T0 ))s"
ls -lh "$OUT"/kbx*-"$VERSION"-linux-*
