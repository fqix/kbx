#!/usr/bin/env bash
# Package kbx for macOS: for each architecture (arm64 for Apple silicon, amd64
# for Intel) a KBX.app with kbx-mcp inside, a .dmg, and the zipped .app that
# in-app updates install.
#
# Usage: scripts/package-macos.sh [version, default dev] [arch ..., default: arm64 amd64]
# Output: dist/package/kbx-<version>-macos-<arch>.dmg, kbx-<version>-macos-<arch>.app.zip,
#         kbx-<version>-macos-<arch>/KBX.app
# Environment:
#   KBX_MCP_DIR  use prebuilt kbx-mcp archives (kbx-mcp_<version>_darwin_<arch>.tar.gz) instead of building it
# Requires: macOS, Go, Node.js, wails3. Either architecture builds on both.
set -euo pipefail
VERSION=${1:-dev}
shift || true
ARCHS=${*:-arm64 amd64}
cd "$(dirname "$0")/.."
OUT=dist/package
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
TOTAL=$(( 1 + 4 * $(echo "$ARCHS" | wc -w) ))
N=0
T0=$(date +%s)
export MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"

step() { N=$((N + 1)); STEP_START=$(date +%s); echo "[$N/$TOTAL] ⏳ $1 ..."; }
ok()   { echo "[$N/$TOTAL] ✅ $1  $(( $(date +%s) - STEP_START ))s"; }

[ "$(uname -s)" = Darwin ] || { echo "❌ macOS only"; exit 1; }
for arch in $ARCHS; do
  case "$arch" in arm64 | amd64) ;; *) echo "❌ unknown architecture $arch: use arm64 or amd64"; exit 1 ;; esac
done

step "frontend and bindings"
wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/kbx
[ -d frontend/node_modules ] || (cd frontend && npm ci --no-audit --no-fund)
find frontend/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
(cd frontend && npm run build --silent)
ok "frontend and bindings"

LDFLAGS="-s -w -X main.version=$VERSION"
# CFBundleShortVersionString and CFBundleVersion must be plain major.minor.patch
PLIST_VERSION=$(printf '%s' "$VERSION" | grep -oE '^[0-9]+\.[0-9]+\.[0-9]+' || echo 0.0.0)

for arch in $ARCHS; do
  name="kbx-$VERSION-macos-$arch"
  APP=$OUT/$name/KBX.app # the Dock and Finder show the file name

  step "kbx and kbx-mcp ($arch)"
  rm -rf "${OUT:?}/$name" && mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
  CGO_ENABLED=1 GOOS=darwin GOARCH=$arch go build -tags production -trimpath -ldflags "$LDFLAGS" -o "$APP/Contents/MacOS/kbx" ./cmd/kbx
  if [ -n "${KBX_MCP_DIR:-}" ]; then
    tar -xzf "$KBX_MCP_DIR/kbx-mcp_${VERSION}_darwin_${arch}.tar.gz" -C "$APP/Contents/Resources" kbx-mcp
  else
    CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$APP/Contents/Resources/kbx-mcp" ./cmd/kbx-mcp
  fi
  ok "kbx and kbx-mcp ($arch)"

  step "assemble and sign KBX.app ($arch)"
  cp build/icon/icon.icns "$APP/Contents/Resources/icon.icns"
  cat > "$APP/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>KBX</string>
  <key>CFBundleDisplayName</key><string>KBX</string>
  <key>CFBundleIdentifier</key><string>io.github.fqix.kbx</string>
  <key>CFBundleExecutable</key><string>kbx</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleIconFile</key><string>icon</string>
  <key>CFBundleShortVersionString</key><string>$PLIST_VERSION</string>
  <key>CFBundleVersion</key><string>$PLIST_VERSION</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
EOF
  # Ad hoc: Apple silicon only runs signed code; without a Developer ID, Gatekeeper still blocks
  # the first launch of a downloaded copy.
  codesign --force -s - "$APP/Contents/Resources/kbx-mcp"
  codesign --force -s - "$APP"
  codesign --verify --strict "$APP"
  ok "assemble and sign KBX.app ($arch)"

  step "dmg ($arch)"
  DMG=$OUT/$name.dmg
  rm -f "$DMG"
  mkdir -p "$WORK/$name" && cp -R "$APP" "$WORK/$name/" && ln -s /Applications "$WORK/$name/Applications"
  hdiutil create -volname "KBX $VERSION" -srcfolder "$WORK/$name" -ov -format UDZO "$DMG" >/dev/null
  ok "dmg ($arch): $DMG ($(( $(wc -c < "$DMG") / 1024 / 1024 ))MB)"

  step "update archive ($arch)"
  # In-app updates replace the installed app with the one in this zip. Extended attributes
  # must stay out: ditto would store them as ._ files, which unpack as extra
  # files in the bundle and break its signature.
  UPD=$OUT/$name.app.zip
  rm -f "$UPD"
  ditto -c -k --norsrc --noextattr --noacl --keepParent "$APP" "$UPD"
  if unzip -Z1 "$UPD" | grep -qE '(^|/)\._'; then echo "❌ $UPD contains AppleDouble files"; exit 1; fi
  ok "update archive ($arch): $UPD"
done
echo "total $(( $(date +%s) - T0 ))s"
for arch in $ARCHS; do
  name="kbx-$VERSION-macos-$arch"
  echo "📄 $OUT/$name/KBX.app"
  echo "📄 $OUT/$name.dmg"
  echo "📄 $OUT/$name.app.zip"
done
