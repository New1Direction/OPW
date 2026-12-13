#!/bin/sh
# Run before publishing a committed release. This contacts the public Go
# vulnerability service and npm advisory registry for dependency checks.
set -eu
cd "$(dirname "$0")/.."
for tool in go govulncheck npm gitleaks; do
  command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done
gitleaks git . --log-opts=--all --redact=100 --no-banner
npm audit --ignore-scripts --registry=https://registry.npmjs.org
# Use the release toolchain even if a scanner was built with an older Go.
GOROOT=$(go env GOROOT)
PATH="$GOROOT/bin:$PATH"
export GOROOT PATH
go version
govulncheck ./...
GOOS=linux GOARCH=amd64 govulncheck ./...
GOOS=js GOARCH=wasm govulncheck ./cmd/browserlab
(
  cd attest/snp
  govulncheck ./...
  GOOS=linux GOARCH=amd64 govulncheck ./...
)
