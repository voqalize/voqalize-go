#!/usr/bin/env bash
# Regenerates internal/framespb/frames.pb.go from proto/.
#
# Needs: go (any supported release) and buf at the version below. If `buf`
# on PATH is a different version, the pinned one is run with `go run`.
# protoc-gen-go is not installed separately: buf.gen.yaml runs it with
# `go tool`, at the version go.mod pins.
set -euo pipefail

BUF_VERSION=1.73.0

cd "$(dirname "$0")/.."

buf=(buf)
if ! command -v buf >/dev/null 2>&1 || [ "$(buf --version 2>/dev/null)" != "$BUF_VERSION" ]; then
  buf=(go run "github.com/bufbuild/buf/cmd/buf@v${BUF_VERSION}")
fi

rm -f internal/framespb/*.pb.go
"${buf[@]}" generate
