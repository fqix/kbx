#!/usr/bin/env bash
# Build the Theseus desktop app: generate bindings, build the frontend, build the Go binary.
# Usage: scripts/build-gui.sh [version, default dev] [output, default dist/theseus]
# Requires: wails3 (go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0), Node.js, npm.
set -euo pipefail
VERSION=${1:-dev}
OUT=${2:-dist/theseus}
cd "$(dirname "$0")/.."
# macOS: deployment target 13.0, the minimum Go supports since 1.25 (silences ld "built for newer macOS" warnings)
if [ "$(uname -s)" = Darwin ]; then
  export MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
fi
TOTAL=4
T0=$(date +%s)

step() { STEP_START=$(date +%s); echo "[$1/$TOTAL] ⏳ $2 ..."; }
ok()   { echo "[$1/$TOTAL] ✅ $2  $(( $(date +%s) - STEP_START ))s"; }

step 1 "generate bindings"
wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/theseus
ok 1 "generate bindings"

step 2 "install frontend dependencies"
if [ ! -d frontend/node_modules ]; then
  (cd frontend && npm ci --no-audit --no-fund)
fi
ok 2 "frontend dependencies ready"

step 3 "build frontend"
# keep dist/.gitkeep (it keeps the Go embed pattern valid), drop the previous build
find frontend/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
(cd frontend && npm run build --silent)
ok 3 "build frontend"

step 4 "go build $OUT"
LDFLAGS="-s -w -X main.version=$VERSION"
# Windows: a GUI subsystem binary, so no console window opens next to the app
[ "$(go env GOOS)" = windows ] && LDFLAGS="$LDFLAGS -H windowsgui"
go build -tags production -trimpath -ldflags "$LDFLAGS" -o "$OUT" ./cmd/theseus
ok 4 "go build $OUT ($(( $(wc -c < "$OUT") / 1024 / 1024 ))MB)"
echo "total $(( $(date +%s) - T0 ))s"
