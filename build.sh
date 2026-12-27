#!/bin/bash
# Builds the app for every system into dist/. "./build.sh demo" builds the demo.
set -euo pipefail
cd "$(dirname "$0")"
tags='' name=exam-burner
if [ "${1:-}" = demo ]; then
  tags=demo name=exam-burner-demo
elif [ ! -f internal/config/config.json ]; then
  echo "internal/config/config.json is missing, see docs/SETUP.md" >&2
  exit 1
fi
mkdir -p dist
export CGO_ENABLED=0
for t in darwin/arm64 darwin/amd64 windows/amd64 linux/amd64; do
  export GOOS=${t%/*} GOARCH=${t#*/}
  ext=''; [ "$GOOS" = windows ] && ext=.exe
  go build -trimpath -ldflags="-s -w" -tags "$tags" -o "dist/$name-$GOOS-$GOARCH$ext" ./cmd/exam-burner
  [ -n "$tags" ] || go build -trimpath -ldflags="-s -w" -o "dist/exam-release-$GOOS-$GOARCH$ext" ./cmd/exam-release
done
(cd dist && ls -l)
