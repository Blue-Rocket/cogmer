#!/usr/bin/env bash
# Checks a page a domain serves against the hashes a release published (D-349, each release publishes
# the hashes of a hosted user's page and of the signing pages, which anyone can rebuild to the same
# bytes). It rebuilds the page from the commit named, with that commit's own build script, and
# compares every file with the commit's hashes: a hosted user's page, built by build-hosted.sh, with
# plugin/page-checksums.txt, or with --sign the signing page and the cloud session's page, built by
# build-sign.sh, with plugin/sign-checksums.txt. Given the address the page is served at, such as
# https://<id>.cogmer.ai or https://sign.<domain>/sign/, it also fetches each file the address serves and
# compares it with the same hashes. With --sign it also fetches /i and /r at the address's origin, which
# serve the bytes of link.html (D-404, an invitation link and its reply verify two colleagues over a
# channel they trust, with no call), and compares each with link.html's hash.
#
#   scripts/check-page.sh [--sign] [commit] [page address]     (default HEAD, and no address)
set -euo pipefail
export LC_ALL=C

build=build-hosted.sh
sums=plugin/page-checksums.txt
if [ "${1:-}" = --sign ]; then
  build=build-sign.sh
  sums=plugin/sign-checksums.txt
  shift
fi
root=$(cd "$(dirname "$0")/.." && pwd)
commit=$(git -C "$root" rev-parse --verify "${1:-HEAD}^{commit}")
address=${2:-}
pins=$(git -C "$root" show "$commit:$sums" 2> /dev/null) || {
  echo "$(git -C "$root" rev-parse --short "$commit") holds no $sums, so no release published its page" >&2
  exit 1
}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/src"
git -C "$root" archive "$commit" | tar -x -C "$work/src"
"$work/src/scripts/$build" "$work/page" > /dev/null

sha256() {
  if command -v shasum > /dev/null 2>&1; then shasum -a 256; else sha256sum; fi | awk '{print $1}'
}

fail=0
pinned=""
while read -r sum name; do
  case "$sum" in \#*|"") continue ;; esac
  pinned="$pinned $name"
  got=$(sha256 < "$work/page/$name" 2> /dev/null || true)
  if [ "$got" = "$sum" ]; then
    printf '  built    ok  %s\n' "$name"
  else
    printf '  built    MISMATCH  %s\n' "$name"
    fail=1
  fi
  if [ -n "$address" ]; then
    path=$name
    [ "$name" = index.html ] && path=""
    served=$(curl -fsSL --max-time 60 "${address%/}/$path" | sha256 || true)
    if [ "$served" = "$sum" ]; then
      printf '  served   ok  %s\n' "$name"
    else
      printf '  served   MISMATCH  %s\n' "$name"
      fail=1
    fi
  fi
done <<< "$pins"
if [ -n "$address" ] && [ "$build" = build-sign.sh ]; then
  origin=$(printf '%s' "$address" | sed -E 's|^([a-z]+://[^/]+).*|\1|')
  link=$(awk '$2 == "link.html" {print $1}' <<< "$pins")
  for path in i r; do
    served=$(curl -fsSL --max-time 60 "$origin/$path" | sha256 || true)
    if [ -n "$link" ] && [ "$served" = "$link" ]; then
      printf '  served   ok  /%s as link.html\n' "$path"
    else
      printf '  served   MISMATCH  /%s as link.html\n' "$path"
      fail=1
    fi
  done
fi
for f in $(cd "$work/page" && find . -type f | sed 's|^\./||' | sort); do
  case " $pinned " in *" $f "*) ;; *) printf '  built    UNPINNED  %s\n' "$f"; fail=1 ;; esac
done
if [ "$fail" -ne 0 ]; then
  echo "the page does not match the hashes $(git -C "$root" rev-parse --short "$commit") published" >&2
  exit 1
fi
echo "the page matches the hashes $(git -C "$root" rev-parse --short "$commit") published"
