#!/bin/zsh
set -eu
cd "${0:A:h}"
echo 'Weightlink v2 · connect to a provider'
echo 'Get the full public key from the provider independently.'
echo 'The provider can read your messages. This launcher does not require a hardware verifier.'
read -r 'relay?Relay origin (https://… or wss://…): '
read -r 'provider?Trusted provider public key: '
read -r 'accept?This connection has no hardware attestation. Type YES to continue: '
[[ "$accept" == YES ]] || exit 1
exec ./bin/weightlink-v2 client --allow-unattested --listen 127.0.0.1:0 --relay "$relay" --provider "$provider" --open
