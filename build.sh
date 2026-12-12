#!/usr/bin/env bash
# Checks, tests and builds web-ext-lite as a static binary in bin/. Needs only Go.
#
# Usage: ./build.sh
# Cross-compile with GOOS and GOARCH, for example: GOOS=darwin GOARCH=arm64 ./build.sh
#
# On success this script is silent (no stdout/stderr) and exits 0.
# On failure it prints the failing step's output to stderr and exits non-zero.
set -euo pipefail

cd "$(dirname "$0")"

# Run a build step silently; on failure, print its combined output to stderr
# and abort with a non-zero exit code.
run() {
  local output
  if ! output=$("$@" 2>&1); then
    printf 'build.sh: step failed: %s\n' "$*" >&2
    printf '%s\n' "$output" >&2
    exit 1
  fi
}

unformatted=$(gofmt -l .)
if [[ -n $unformatted ]]; then
  echo "build.sh: not formatted with gofmt:" >&2
  echo "$unformatted" >&2
  exit 1
fi

out=bin/web-ext-lite
[[ $(go env GOOS) == windows ]] && out+=.exe
run env CGO_ENABLED=0 go build -trimpath -buildvcs=true -tags netgo -o "$out" .

run go test ./...
run golangci-lint run ./...
