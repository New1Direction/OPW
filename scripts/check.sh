#!/bin/sh
# Uses installed development dependencies. All integration traffic stays on loopback.
set -eu
cd "$(dirname "$0")/.."
npm run build
npm test
./scripts/build-lab.sh
node --test cmd/browserlab/browserlab.test.mjs
node --check nodeui/app.js
python3 -B scripts/test_evidence.py
python3 -B operations/relay-pair/test_pair.py
python3 -B operations/relay-pair/test_check.py
(cd attest/snp && go mod verify && go vet ./... && go test -race -count=1 ./...)
go mod verify
go vet ./...
WEIGHTLINK_TEST_SOCKET=1 go test -race -count=1 ./...
./scripts/build.sh
python3 -B e2e/node.py
python3 -B e2e/adapter.py bin/weightlink-v2
bin/weightlink-v2 rehearse
bin/weightlink-v2 soak
