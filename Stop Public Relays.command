#!/bin/zsh
set -eu
cd "${0:A:h}"
exec python3 -B scripts/public.py --stop
