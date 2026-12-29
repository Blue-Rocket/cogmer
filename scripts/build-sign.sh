#!/usr/bin/env bash
# Builds the signing page (D-309, a user's master key is a passkey for their domain's site) into the
# directory given, for each domain's host to serve at https://sign.<domain>/sign/, cogmer's at
# https://sign.cogmer.ai/sign/, the one origin whose passkey assertions count (D-411, a passkey's
# assertion counts only when made at sign.<domain>), with the page of a passkey user's cloud session
# beside it at https://sign.<domain>/sign/cloud.html (D-382, a passkey user's cloud session's link opens a page on their
# domain that reads the room and signs the session's joining), and the page an invitation link or its
# reply opens at https://sign.<domain>/sign/link.html, which the domain also serves at /i and /r (D-404, an
# invitation link and its reply verify two colleagues over a channel they trust).
#
# The signing page needs no build step: it is the files of web/sign/ but its tests, with its fonts
# under fonts/. The cloud session's page is the view as scripts/build-hosted.sh builds it, with
# the same policy, and with web/sign/cloud.js at the place the hosted page's own script goes, beside the relay client,
# poll.js, the sign-in of session.js and the reading of the domain's distribution, distribution.js,
# that page uses. The build reads only files of this tree
# and writes only text it copies or fixed lines, so the same commit builds the same bytes on any
# machine, whose hashes release.sh publishes in plugin/sign-checksums.txt (D-349, each release
# publishes the hashes of a hosted user's page and of the signing pages).
#
#   scripts/build-sign.sh <directory>
set -euo pipefail
export LC_ALL=C
root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:?usage: scripts/build-sign.sh <directory>}
mkdir -p "$out"
for f in index.html sign.js record.js hosting.js memory.js cloud.js cloud-join.js cloud-task.js cloud-signin.js link.html link.js link-confirm.js; do
  cp "$root/web/sign/$f" "$out/$f"
done
# The pages' typefaces, served beside them from the same origin, each with its license (D-430, pages
# load the brand's typefaces from their own origin).
mkdir -p "$out/fonts"
for f in quicksand.ttf inter-latin.woff2 OFL-Quicksand.txt OFL-Inter.txt; do
  cp "$root/web/sign/fonts/$f" "$out/fonts/$f"
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
"$root/scripts/build-hosted.sh" "$work/hosted" > /dev/null
hook='<script type="module" src="hosted.js"></script>'
if [ "$(grep -cxF -- "$hook" "$work/hosted/index.html")" != 1 ]; then
  echo "the hosted page does not hold the line $hook exactly once" >&2
  exit 1
fi
awk -v hook="$hook" '$0 == hook { print "<script type=\"module\" src=\"cloud.js\"></script>"; next } { print }' \
  "$work/hosted/index.html" > "$out/cloud.html"
for f in view.css view.js poll.js relay-client.js session.js distribution.js; do
  cp "$work/hosted/$f" "$out/$f"
done
echo "built the signing page and the cloud session's page into $out"
