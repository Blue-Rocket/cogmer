#!/usr/bin/env bash
# Build the move release's plugin file, which is sent to each user of a release before 0.11 and is
# published nowhere: no marketplace, no release page (D-391, the move release is sent to its users
# as a plugin file that carries its builds, and is published nowhere).
#
# Usage: scripts/release.sh 0.10.9, commit what it rewrote, then scripts/move-file.sh
#
# The builds in dist/builds are the ones scripts/release.sh made, whose hashes the commit's
# plugin/checksums.txt holds; scripts/publish.sh --tree checks them against it and lays out the
# plugin as a released plugin is laid out. Both marketplace files are renamed cogmer-move, and the
# whole is zipped as dist/cogmer-move-<version>.zip with the README beside it. The plugin unpacks
# the build it carries, checked against checksums.txt, so nothing is downloaded. A build embeds the
# commit it was made from, so release.sh run again after the commit gives other hashes, and this
# script builds nothing itself.
set -euo pipefail

version=0.10.9
cd "$(dirname "$0")/.."
[ "$(tr -d '[:space:]' < plugin/VERSION)" = "$version" ] || { echo "plugin/VERSION is not $version; run scripts/release.sh $version and commit what it rewrote" >&2; exit 1; }
if ! git diff --quiet HEAD -- plugin; then
  echo "plugin/ differs from the commit; commit what scripts/release.sh rewrote first, so that the file is built from a commit" >&2
  exit 1
fi

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
dir="$stage/cogmer-move-$version"
scripts/publish.sh --tree "$dir" > /dev/null
rm -rf "$dir/.git"
cp README.md "$dir/README.md"

# A marketplace of its own name, so that the user removes it by that name once every user of a
# release before 0.11 has moved, and installs the general plugin from its own marketplace.
sed 's/"name": "blue-rocket"/"name": "cogmer-move"/' .claude-plugin/marketplace.json > "$dir/.claude-plugin/marketplace.json"
sed 's/"name": "blue-rocket"/"name": "cogmer-move"/; s/"displayName": "Blue Rocket"/"displayName": "cogmer move release"/' \
  .agents/plugins/marketplace.json > "$dir/.agents/plugins/marketplace.json"

# zip where the machine has it, and Python's zipfile otherwise, which writes the same layout.
if command -v zip > /dev/null 2>&1; then
  (cd "$stage" && zip -qr "cogmer-move-$version.zip" "cogmer-move-$version")
else
  (cd "$stage" && python3 -m zipfile -c "cogmer-move-$version.zip" "cogmer-move-$version")
fi
mv "$stage/cogmer-move-$version.zip" dist/
ls -l "dist/cogmer-move-$version.zip"
