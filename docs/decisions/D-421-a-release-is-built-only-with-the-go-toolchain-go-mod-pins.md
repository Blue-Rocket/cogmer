# D-421 — A release is built only with the Go toolchain go.mod pins

**Date:** 2026-12-04 · **Status:** active · **Areas:** release

**Decision.** `scripts/release.sh` builds a release only with the Go toolchain that the commit's
`go.mod` names on its `toolchain` line, which it reads from `go.mod` and sets as `GOTOOLCHAIN`, and
it refuses to build when `go` reports another version and refuses a program that another version
made. `scripts/publish.sh` refuses to publish a program whose embedded Go version is not the
toolchain the commit pins. The hashes in `plugin/checksums.txt` are the only thing that authorizes a
downloaded program to run, so a user or a reviewer checks a release by rebuilding it from its
commit, and a compiler other than the one the commit names makes other bytes.
`TestTheReleaseScriptBuildsOnlyWithThePinnedToolchain` shows the build refused under another
version and the pin overriding `GOTOOLCHAIN=local`, and
`TestThePublishedPluginIsTheCommitsPluginWithItsBuildsAndStagingChangesTwoFiles` shows a program
that no Go toolchain made refused by `publish.sh`.

**Rejected.**
- *Building with whatever `go` the maintainer's environment chooses.* A release built with go1.27.3
  while `go.mod` pinned go1.27.4 (`191e022`) would carry hashes that no rebuild from the commit can
  reproduce.
- *A version written in `release.sh` beside the one in `go.mod`.* The two could name different
  versions, and reading `go.mod` leaves one place to change.

**Limits.** The pin fixes the compiler, and a rebuild makes the same bytes only when nothing else that enters the build differs from the one the checksums came from.

**Revisit when** a release is built somewhere other than a maintainer's machine, such as a CI
runner whose image fixes the toolchain.
