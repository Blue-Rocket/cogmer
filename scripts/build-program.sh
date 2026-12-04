#!/usr/bin/env bash
# Build one release program, with everything that enters its bytes fixed by the commit, so that a
# build of the same commit for the same target makes the same bytes in any directory on any
# machine that runs the Go toolchain go.mod pins.
#
# Usage: scripts/build-program.sh <version> <os> <arch> <output>
#
# scripts/release.sh builds each target with this script, after it has checked the toolchain, and
# anyone who rebuilds a release from its commit to compare it with plugin/checksums.txt runs it
# with the release's version under GOTOOLCHAIN set to the toolchain go.mod pins.
set -euo pipefail

version="${1:?usage: scripts/build-program.sh <version> <os> <arch> <output>}"
os="${2:?usage: scripts/build-program.sh <version> <os> <arch> <output>}"
arch="${3:?usage: scripts/build-program.sh <version> <os> <arch> <output>}"
out="${4:?usage: scripts/build-program.sh <version> <os> <arch> <output>}"
case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
cd "$(dirname "$0")/.."

# GOFLAGS and GOEXPERIMENT can each come from the environment or from go env's file, which an empty
# variable does not override, and either changes what is built. The build refuses both, so that
# only the commit decides.
for v in GOFLAGS GOEXPERIMENT; do
  if [ -n "$(go env "$v")" ]; then
    echo "go env $v is '$(go env "$v")', which changes the bytes built; refusing to build a release program" >&2
    exit 1
  fi
done

# -trimpath leaves the directory the source is in out of the program, which otherwise holds the
# absolute path of every source file. -buildvcs=false leaves out the revision and whether the tree
# had changes, which differ between the tree release.sh builds in, before the commit that holds the
# checksums, and that commit checked out. GOAMD64 and GOARM64 are set to their defaults because
# go env's file can choose another instruction set, and a variable set here overrides the file.
# -s -w strip a symbol table and DWARF that nothing here reads and that cost nearly a third of the
# program: for linux/amd64 on 2026-12-02, 26.7 MB becomes 18.3 MB.
CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" GOAMD64=v1 GOARM64=v8.0 \
  go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=${version}" -o "$out" ./cmd/cogmer
