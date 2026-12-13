#!/bin/zsh
set -eu
cd "${0:A:h}"
echo 'Weightlink v2 · private local simulator'
echo 'Keep this window open. Press Control-C to stop the lab.'
exec ./bin/weightlink-v2 lab --open
