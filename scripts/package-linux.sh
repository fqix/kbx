#!/usr/bin/env bash
# Package Theseus for Linux: for each architecture a .deb, an .rpm, a tar.gz of
# the app folder, the update archive in-app updates install, and theseus-mcp and
# theseus-tun on their own. The .deb and .rpm are named theseus-desktop, as Debian and Ubuntu have
# another package and command named theseus. They install to /opt/theseus with
# /usr/bin/theseus-desktop linking to it; Theseus leaves updating those to the
# package manager.
#
# Usage: scripts/package-linux.sh [version, default dev] [arch ..., default: this machine's]
# Output: dist/package/theseus-<version>-linux-<arch>.deb, .rpm, .tar.gz, theseus-<version>-linux-<arch>-update.tar.gz,
#         theseus-mcp-<version>-linux-<arch>, theseus-tun-<version>-linux-<arch>
# Environment:
#   THESEUS_MCP_DIR  use prebuilt theseus-mcp archives (theseus-mcp_<version>_linux_<arch>.tar.gz) instead of building it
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
TOTAL=$(( 1 + 3 * $(echo "$ARCHS" | wc -w) ))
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

# build_theseus ARCH OUTPUT: the GUI binary, natively when possible, else in a container
build_theseus() {
  local arch=$1 out=$2
  if [ "$(uname -s)" = Linux ] && [ "$arch" = "$HOST_ARCH" ]; then
    CGO_ENABLED=1 go build -tags production -trimpath -ldflags "$LDFLAGS" -o "$out" ./cmd/theseus
    return
  fi
  command -v podman >/dev/null || { echo "❌ building linux/$arch here needs podman"; return 1; }
  local image=localhost/theseus-linux-build:ubuntu-24.04-$arch go_version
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
    -v "theseus-go-build-$arch:/root/.cache/go-build" -e CGO_ENABLED=1 \
    "$image" go build -tags production -trimpath -ldflags "$LDFLAGS" -o "$out" ./cmd/theseus
}

step "frontend and bindings"
wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/theseus
[ -d frontend/node_modules ] || (cd frontend && npm ci --no-audit --no-fund)
find frontend/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
(cd frontend && npm run build --silent)
ok "frontend and bindings"

for arch in $ARCHS; do
  name="theseus-$VERSION-linux-$arch"
  pkg="$WORK/$name"
  mkdir -p "$pkg"

  step "Theseus, theseus-mcp and theseus-tun ($arch)"
  build_theseus "$arch" "$pkg/theseus"
  if [ -n "${THESEUS_MCP_DIR:-}" ]; then
    tar -xzf "$THESEUS_MCP_DIR/theseus-mcp_${VERSION}_linux_${arch}.tar.gz" -C "$pkg" theseus-mcp
  else
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$pkg/theseus-mcp" ./cmd/theseus-mcp
  fi
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "$pkg/theseus-tun" ./cmd/theseus-tun
  ok "Theseus, theseus-mcp and theseus-tun ($arch)"

  step "tar.gz archives ($arch)"
  tar ${TAR_FLAGS[@]+"${TAR_FLAGS[@]}"} -czf "$OUT/$name.tar.gz" -C "$WORK" "$name"
  # in-app updates: the executable alone, and the programs to put next to it
  tar ${TAR_FLAGS[@]+"${TAR_FLAGS[@]}"} -czf "$OUT/$name-update.tar.gz" -C "$pkg" theseus
  cp "$pkg/theseus-mcp" "$OUT/theseus-mcp-$VERSION-linux-$arch"
  cp "$pkg/theseus-tun" "$OUT/theseus-tun-$VERSION-linux-$arch"
  ok "tar.gz archives ($arch)"

  step "deb and rpm ($arch)"
  printf 'deb\n' > "$WORK/packaged-by.deb"
  printf 'rpm\n' > "$WORK/packaged-by.rpm"
  icons=""
  [ -f build/icon/appicon-full.svg ] && icons="$icons
  - src: $PWD/build/icon/appicon-full.svg
    dst: /usr/share/icons/hicolor/scalable/apps/theseus-desktop.svg"
  [ -f cmd/theseus/appicon.png ] && icons="$icons
  - src: $PWD/cmd/theseus/appicon.png
    dst: /usr/share/icons/hicolor/512x512/apps/theseus-desktop.png"
  cat > "$WORK/nfpm-$arch.yaml" <<EOF
name: theseus-desktop
arch: $arch
platform: linux
version: $PKG_VERSION
section: devel
priority: optional
maintainer: Theseus authors
description: Desktop app for Kubernetes connections, with an MCP server for Claude Code.
vendor: Theseus
homepage: https://github.com/fqix/theseus
contents:
  # rpm removes only the directories that a package owns; dpkg removes empty ones by itself
  - dst: /opt/theseus
    type: dir
    file_info: {mode: 0755}
    packager: rpm
  - src: $pkg/theseus
    dst: /opt/theseus/theseus
    file_info: {mode: 0755}
  - src: $pkg/theseus-mcp
    dst: /opt/theseus/theseus-mcp
    file_info: {mode: 0755}
  - src: $pkg/theseus-tun
    dst: /opt/theseus/theseus-tun
    file_info: {mode: 0755}
  - src: $WORK/packaged-by.deb
    dst: /opt/theseus/packaged-by
    packager: deb
  - src: $WORK/packaged-by.rpm
    dst: /opt/theseus/packaged-by
    packager: rpm
  - src: $PWD/build/linux/apparmor-theseus-desktop
    dst: /opt/theseus/apparmor-profile
    packager: deb
  - src: /opt/theseus/theseus
    dst: /usr/bin/theseus-desktop
    type: symlink
  - src: $PWD/build/linux/theseus-desktop.desktop
    dst: /usr/share/applications/theseus-desktop.desktop$icons
scripts:
  preremove: $PWD/build/linux/preremove.sh
overrides:
  deb:
    depends: [libgtk-4-1, libwebkitgtk-6.0-4]
    scripts:
      preremove: $PWD/build/linux/preremove.sh
      postinstall: $PWD/build/linux/postinstall-deb.sh
  rpm:
    depends: [gtk4, webkitgtk6.0]
EOF
  for format in deb rpm; do
    rm -rf "$WORK/out-$format" && mkdir -p "$WORK/out-$format"
    wails3 tool package -nocolour -format "$format" -name theseus-desktop -config "$WORK/nfpm-$arch.yaml" -out "$WORK/out-$format" >/dev/null
    mv "$WORK/out-$format"/*."$format" "$OUT/$name.$format"
  done
  ok "deb and rpm ($arch)"
done

echo "total $(( $(date +%s) - T0 ))s"
ls -lh "$OUT"/theseus*-"$VERSION"-linux-*
