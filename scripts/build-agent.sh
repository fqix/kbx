#!/usr/bin/env bash
# Build kbx-agent for linux/amd64 and linux/arm64 and package it as kbx-agent-<version>-linux-<arch>.gz
# Usage: scripts/build-agent.sh [version, default dev] [output dir, default dist/agent]
set -euo pipefail
VERSION=${1:-dev}
OUT=${2:-dist/agent}
cd "$(dirname "$0")/.."
mkdir -p "$OUT"
i=0
for arch in amd64 arm64; do
  i=$((i + 1))
  start=$(date +%s)
  echo "[$i/2] ⏳ build linux/$arch ..."
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION" -o "$OUT/kbx-agent.$arch" ./cmd/kbx-agent
  gzip -9 -c "$OUT/kbx-agent.$arch" > "$OUT/kbx-agent-$VERSION-linux-$arch.gz"
  raw=$(wc -c < "$OUT/kbx-agent.$arch" | tr -d ' ')
  gz=$(wc -c < "$OUT/kbx-agent-$VERSION-linux-$arch.gz" | tr -d ' ')
  rm -f "$OUT/kbx-agent.$arch"
  echo "[$i/2] ✅ build linux/$arch  $(( $(date +%s) - start ))s  binary $((raw / 1024 / 1024))MB  gzipped $((gz / 1024 / 1024))MB"
done
echo "📄 output dir: $OUT"
