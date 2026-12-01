#!/usr/bin/env bash
# Builds the signing page (D-309, a user's master key is a passkey for their domain's site)
# into the directory given, for the host of cogmer.ai to serve at https://cogmer.ai/sign/.
# The page needs no build step: it is the files of web/sign/ but its test.
#   scripts/build-sign.sh <directory>
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:?usage: scripts/build-sign.sh <directory>}
mkdir -p "$out"
for f in index.html sign.js record.js hosting.js; do
  cp "$root/web/sign/$f" "$out/$f"
done
echo "built the signing page into $out"
