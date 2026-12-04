#!/usr/bin/env bash
# Build the move release's plugin file, which is sent to each user of a release before 0.11 and is
# published nowhere: no marketplace, no release page (D-391, the move release is sent to its users
# as a plugin file that carries its builds, and is published nowhere).
#
# Usage: scripts/move-file.sh
#
# Runs scripts/release.sh for the move release's version, which builds the five targets into
# dist/builds and writes plugin/checksums.txt and every file that names the version. Commit what it
# rewrote, and run this again on that commit, since the file is built from the commit: the plugin
# and its builds are laid out by scripts/publish.sh --tree, as a released plugin is, with both
# marketplace files renamed cogmer-move, and zipped as dist/cogmer-move-<version>.zip with the
# README beside them. The plugin unpacks the build it carries, checked against checksums.txt, so
# nothing is downloaded.
set -euo pipefail

version=0.10.9
cd "$(dirname "$0")/.."
scripts/release.sh "$version"
if ! git diff --quiet -- plugin; then
  echo "scripts/release.sh rewrote files under plugin/; commit them and run this again, so that the file is built from a commit" >&2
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

(cd "$stage" && zip -qr "cogmer-move-$version.zip" "cogmer-move-$version")
mv "$stage/cogmer-move-$version.zip" dist/
ls -l "dist/cogmer-move-$version.zip"
