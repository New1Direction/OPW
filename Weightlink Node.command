#!/bin/zsh
set -eu
cd "${0:A:h}"
exec ./bin/weightlink-v2 node --open
