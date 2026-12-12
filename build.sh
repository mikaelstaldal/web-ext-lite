#!/usr/bin/env bash
# Checks, tests and builds web-ext-lite as a static binary in bin/. Needs only Go.
#
# Usage: ./build.sh [-q]   -q skips the tests
# Cross-compile with GOOS and GOARCH, for example: GOOS=darwin GOARCH=arm64 ./build.sh
set -euo pipefail
cd "$(dirname "$0")"

RUN_TESTS=1
[[ ${1:-} == -q ]] && RUN_TESTS=""

VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}

unformatted=$(gofmt -l .)
if [[ -n $unformatted ]]; then
  echo "build.sh: not formatted with gofmt:" >&2
  echo "$unformatted" >&2
  exit 1
fi
go vet ./...
[[ -n $RUN_TESTS ]] && go test ./...

out=bin/web-ext-lite
[[ $(go env GOOS) == windows ]] && out+=.exe
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$out" .
