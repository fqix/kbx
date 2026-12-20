#!/usr/bin/env bash
# Regenerate the app icons from build/icon/appicon.svg (macOS tile),
# build/icon/appicon-full.svg (large tile, for Windows, Linux and the web) and
# build/icon/trayicon.svg (macOS menu bar).
# The outputs are committed, so builds don't need this; run it after editing the SVGs.
# Usage: scripts/build-icons.sh
# Requires: macOS (sips, iconutil), Google Chrome (to render the SVGs; override with CHROME=...), wails3.
set -euo pipefail
cd "$(dirname "$0")/.."
CHROME=${CHROME:-"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
TOTAL=4
T0=$(date +%s)

step() { STEP_START=$(date +%s); echo "[$1/$TOTAL] ⏳ $2 ..."; }
ok()   { echo "[$1/$TOTAL] ✅ $2  $(( $(date +%s) - STEP_START ))s"; }

step 1 "render SVGs to 1024 px PNGs"
for f in appicon appicon-full trayicon; do
  url=$(python3 -c 'import pathlib, sys; print(pathlib.Path(sys.argv[1]).resolve().as_uri())' "build/icon/$f.svg")
  "$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
    --default-background-color=00000000 --window-size=1024,1024 --user-data-dir="$TMP/chrome-$f" \
    --screenshot="$TMP/$f.png" "$url" >/dev/null 2>&1 &
  pid=$!
  # headless Chrome can hang (e.g. on a profile lock): give it 60 s
  for _ in $(seq 60); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  [ -s "$TMP/$f.png" ] || { echo "[1/$TOTAL] ❌ Chrome did not render $f.svg"; exit 1; }
done
ok 1 "render SVGs"

step 2 "macOS icon.icns and Windows icon.ico"
# iconutil, not wails3, for the .icns: wails3 leaves out the 16 and 32 px images
SET="$TMP/icon.iconset"
mkdir -p "$SET"
for s in 16 32 128 256 512; do
  sips -z $s $s "$TMP/appicon.png" --out "$SET/icon_${s}x${s}.png" >/dev/null
  sips -z $((s * 2)) $((s * 2)) "$TMP/appicon.png" --out "$SET/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$SET" -o build/icon/icon.icns
wails3 generate icons -input "$TMP/appicon-full.png" -macfilename "$TMP/unused.icns" -windowsfilename build/icon/icon.ico >/dev/null
ok 2 "icon.icns and icon.ico"

step 3 "Windows resources (exe icon and manifest) for cmd/theseus"
for arch in amd64 arm64; do
  wails3 generate syso -arch $arch -icon build/icon/icon.ico -manifest build/windows/theseus.exe.manifest \
    -out cmd/theseus/rsrc_windows_$arch.syso >/dev/null
done
ok 3 "cmd/theseus/rsrc_windows_{amd64,arm64}.syso"

step 4 "window and tray icon PNGs, website icon"
sips -z 512 512 "$TMP/appicon-full.png" --out cmd/theseus/appicon.png >/dev/null
sips -z 512 512 "$TMP/appicon.png" --out cmd/theseus/appicon-macos.png >/dev/null
sips -z 64 64 "$TMP/appicon-full.png" --out cmd/theseus/trayicon.png >/dev/null
sips -z 44 44 "$TMP/trayicon.png" --out cmd/theseus/trayicon-macos.png >/dev/null # 22 pt @2x
cp build/icon/appicon-full.svg site/icon.svg
ok 4 "cmd/theseus/{appicon,trayicon}.png, {appicon,trayicon}-macos.png and site/icon.svg"

echo "total $(( $(date +%s) - T0 ))s"
