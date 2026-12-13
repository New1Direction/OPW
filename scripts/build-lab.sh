#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
GOOS=js GOARCH=wasm go build -buildvcs=false -trimpath -ldflags="-s -w -buildid=" -o docs/lab.wasm ./cmd/browserlab
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" docs/wasm_exec.js
chmod 644 docs/lab.wasm docs/wasm_exec.js
