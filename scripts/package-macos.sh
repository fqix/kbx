#!/usr/bin/env bash
# Package kbx for macOS: a universal KBX.app (with kbx-mcp and the agent
# packages inside), a .dmg, and the zipped .app that in-app updates install.
#
# Usage: scripts/package-macos.sh [version, default dev]
# Environment:
#   KBX_AGENT_PKG_DIR   use prebuilt agent packages (e.g. from the GitHub release) instead of building them
#   KBX_MCP_BIN         use a prebuilt universal kbx-mcp instead of building it
#   KBX_SIGN_IDENTITY   "Developer ID Application: ..." to sign for distribution; ad-hoc signing otherwise
#   KBX_NOTARY_PROFILE  notarytool keychain profile; notarizes and staples the dmg (needs KBX_SIGN_IDENTITY)
set -euo pipefail
VERSION=${1:-dev}
cd "$(dirname "$0")/.."
OUT=dist/package
APP=$OUT/KBX.app # the Dock and Finder show the file name
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
TOTAL=8
T0=$(date +%s)
export MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"

step() { STEP_START=$(date +%s); echo "[$1/$TOTAL] ⏳ $2 ..."; }
ok()   { echo "[$1/$TOTAL] ✅ $2  $(( $(date +%s) - STEP_START ))s"; }

[ "$(uname -s)" = Darwin ] || { echo "❌ macOS only"; exit 1; }

step 1 "frontend and bindings"
wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/kbx
[ -d frontend/node_modules ] || (cd frontend && npm ci --no-audit --no-fund)
find frontend/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
(cd frontend && npm run build --silent)
ok 1 "frontend and bindings"

step 2 "agent packages"
if [ -n "${KBX_AGENT_PKG_DIR:-}" ]; then
  mkdir -p "$WORK/agent" && cp "$KBX_AGENT_PKG_DIR"/kbx-agent-"$VERSION"-linux-*.gz "$WORK/agent/"
else
  scripts/build-agent.sh "$VERSION" "$WORK/agent" | sed 's/^/    /'
fi
ls "$WORK"/agent/kbx-agent-"$VERSION"-linux-{amd64,arm64}.gz >/dev/null
ok 2 "agent packages"

LDFLAGS="-s -w -X main.version=$VERSION"
step 3 "kbx-mcp (universal)"
if [ -n "${KBX_MCP_BIN:-}" ]; then
  cp "$KBX_MCP_BIN" "$WORK/kbx-mcp"
else
  for arch in arm64 amd64; do
    CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$WORK/kbx-mcp.$arch" ./cmd/kbx-mcp
  done
  lipo -create -output "$WORK/kbx-mcp" "$WORK/kbx-mcp.arm64" "$WORK/kbx-mcp.amd64"
fi
ok 3 "kbx-mcp (universal)"

step 4 "kbx (universal)"
for arch in arm64 amd64; do
  CGO_ENABLED=1 GOOS=darwin GOARCH=$arch go build -tags production -trimpath -ldflags "$LDFLAGS" -o "$WORK/kbx.$arch" ./cmd/kbx
done
lipo -create -output "$WORK/kbx" "$WORK/kbx.arm64" "$WORK/kbx.amd64"
ok 4 "kbx (universal)"

step 5 "assemble KBX.app"
rm -rf "$APP" && mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources/agent"
cp "$WORK/kbx" "$APP/Contents/MacOS/kbx"
cp "$WORK/kbx-mcp" "$APP/Contents/Resources/kbx-mcp"
cp "$WORK"/agent/*.gz "$APP/Contents/Resources/agent/"
cp build/icon/icon.icns "$APP/Contents/Resources/icon.icns"
# CFBundleShortVersionString and CFBundleVersion must be plain major.minor.patch
PLIST_VERSION=$(printf '%s' "$VERSION" | grep -oE '^[0-9]+\.[0-9]+\.[0-9]+' || echo 0.0.0)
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
ok 5 "assemble KBX.app"

step 6 "sign"
if [ -n "${KBX_SIGN_IDENTITY:-}" ]; then
  codesign --force --options runtime --timestamp -s "$KBX_SIGN_IDENTITY" "$APP/Contents/Resources/kbx-mcp"
  codesign --force --options runtime --timestamp -s "$KBX_SIGN_IDENTITY" "$APP"
  SIGNED="Developer ID"
else
  codesign --force -s - "$APP/Contents/Resources/kbx-mcp"
  codesign --force -s - "$APP"
  SIGNED="ad-hoc (runs on this Mac; Gatekeeper blocks it elsewhere)"
fi
codesign --verify --strict "$APP"
ok 6 "sign: $SIGNED"

step 7 "dmg"
DMG=$OUT/kbx-$VERSION-macos-universal.dmg
rm -f "$DMG"
mkdir -p "$WORK/dmg" && cp -R "$APP" "$WORK/dmg/" && ln -s /Applications "$WORK/dmg/Applications"
hdiutil create -volname "KBX $VERSION" -srcfolder "$WORK/dmg" -ov -format UDZO "$DMG" >/dev/null
if [ -n "${KBX_NOTARY_PROFILE:-}" ] && [ -n "${KBX_SIGN_IDENTITY:-}" ]; then
  codesign --force --timestamp -s "$KBX_SIGN_IDENTITY" "$DMG"
  xcrun notarytool submit "$DMG" --keychain-profile "$KBX_NOTARY_PROFILE" --wait
  xcrun stapler staple "$DMG"
  xcrun stapler staple "$APP" # notarizing the dmg covered the app inside it
fi
ok 7 "dmg: $DMG ($(( $(wc -c < "$DMG") / 1024 / 1024 ))MB)"

step 8 "update archive"
# In-app updates replace the installed app with the one in this zip. Extended attributes
# must stay out: ditto would store them as ._ files, which unpack as extra
# files in the bundle and break its signature.
UPD=$OUT/kbx-$VERSION-macos-universal.app.zip
rm -f "$UPD"
ditto -c -k --norsrc --noextattr --noacl --keepParent "$APP" "$UPD"
if unzip -Z1 "$UPD" | grep -qE '(^|/)\._'; then echo "❌ $UPD contains AppleDouble files"; exit 1; fi
ok 8 "update archive: $UPD"
echo "total $(( $(date +%s) - T0 ))s"
echo "📄 $APP"
echo "📄 $DMG"
echo "📄 $UPD"
