#!/bin/zsh
set -eu
cd "${0:A:h}"
echo 'Local simulation only. No models, GPU calls or charges.'
./bin/weightlink-v2 rehearse
./bin/weightlink-v2 soak
echo 'Done. These figures measure the protocol only.'
read -r 'answer?Press Return to close.'
