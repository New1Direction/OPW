#!/bin/sh
# Run after npm run build only when changing browser sources.
set -eu
cd "$(dirname "$0")/.."
mkdir -p bin
go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/weightlink-v2 .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/weightlink-v2-linux-amd64 .
go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/streamcheck ./cmd/streamcheck
go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/payoutsink ./cmd/payoutsink
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/payoutsink-linux-amd64 ./cmd/payoutsink
go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/privatebench ./cmd/privatebench
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/privatebench-linux-amd64 ./cmd/privatebench
(
  cd attest/snp
  go build -buildvcs=false -trimpath -ldflags="-s -w" -o ../../bin/verifier .
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w" -o ../../bin/verifier-linux-amd64 .
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w" -o ../../bin/collect-linux-amd64 ./cmd/collect
)
shasum -a 256 bin/* > SHA256SUMS
