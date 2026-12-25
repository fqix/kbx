#!/usr/bin/env bash
# Helper for `wails3 dev` (see build/config.yml). Not meant to be run by hand.
#   scripts/dev.sh build     generate bindings and build bin/Theseus (dev build, no `production` tag) and bin/theseus-tun
#   scripts/dev.sh frontend  run the Vite dev server
#   scripts/dev.sh run       run bin/Theseus
set -euo pipefail
cd "$(dirname "$0")/.."
# macOS: deployment target 13.0, the minimum Go supports since 1.25 (silences ld "built for newer macOS" warnings)
if [ "$(uname -s)" = Darwin ]; then
  export MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
fi
case "${1:-}" in
  build)
    wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/theseus
    [ -d frontend/node_modules ] || (cd frontend && npm ci --no-audit --no-fund)
    # the Dock shows the file name; where case is ignored, an old bin/theseus would keep its name
    ls bin 2>/dev/null | grep -qx Theseus || rm -f bin/theseus
    go build -buildvcs=false -gcflags=all="-l" -o bin/Theseus ./cmd/theseus
    go build -buildvcs=false -o bin/theseus-tun ./cmd/theseus-tun
    ;;
  frontend)
    exec npm --prefix frontend run dev
    ;;
  run)
    exec bin/Theseus
    ;;
  *)
    echo "usage: scripts/dev.sh build|frontend|run" >&2
    exit 2
    ;;
esac
