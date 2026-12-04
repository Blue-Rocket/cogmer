# D-901 — A release is built only with the Go toolchain go.mod pins

**Date:** 2026-12-04 · **Status:** active · **Areas:** release

**Decision.** `scripts/release.sh` builds a release only with the Go toolchain that the commit's
`go.mod` names on its `toolchain` line, which it reads from `go.mod` and sets as `GOTOOLCHAIN`, and
it refuses to build when `go` reports another version and refuses a program that another version
made. `scripts/publish.sh`, which `scripts/move-file.sh` runs to lay out the move release's file,
refuses a program whose embedded Go version is not the toolchain the commit pins. The hashes in
`plugin/checksums.txt` are the only thing that authorizes a program the plugin carries to run, so a
user or a reviewer checks a release by rebuilding it from its commit, and a compiler other than the
one the commit names makes other bytes. `TestTheReleaseScriptBuildsOnlyWithThePinnedToolchain`
shows the build refused under another version and the pin overriding `GOTOOLCHAIN=local`, and
`TestThePublishedPluginIsTheCommitsPluginWithItsBuildsAndStagingChangesTwoFiles` shows a program
that no Go toolchain made refused by `publish.sh`. `release.sh` builds each program with
`scripts/build-program.sh`, which builds with no build tag, with `-trimpath`, so that the program
holds no absolute path of its source, and with `-buildvcs=false`, sets `GOAMD64` and `GOARM64` to
their defaults, and refuses a `GOFLAGS` or a `GOEXPERIMENT` that the environment or go env's file
sets, so that a build of the commit for a target makes the same bytes in any directory and
`release.sh` run again on the commit that holds its hashes makes the programs those hashes name. A
reviewer rebuilds a program by running that script with the release's version under the pinned
toolchain. `TestAReleaseProgramBuiltInTwoDirectoriesHasTheSameBytes` builds linux/amd64 from the
repository and from a copy in another directory with no version control, and compares the bytes.

**Rejected.**
- *Building with whatever `go` the maintainer's environment chooses.* A release built with go1.27.3
  while `go.mod` pinned go1.27.4 (`191e022`) would carry hashes that no rebuild from the commit can
  reproduce.
- *A version written in `release.sh` beside the one in `go.mod`.* The two could name different
  versions, and reading `go.mod` leaves one place to change.
- *Stamping each program with the revision of the tree it was built from, as `go build` does by
  default.* `release.sh` builds before the commit that holds the checksums exists, so the program
  would name the commit before it, and the release's own commit checked out builds other bytes.

**Limits.** As of 2026-12-04, no build made on a machine other than a linux/amd64 one has been
compared with one made there. The number 901 is the move release's own, outside the general
release's sequence, so that no decision the general release adds takes it.

**Revisit when** a release is built somewhere other than a maintainer's machine, such as a CI
runner whose image fixes the toolchain.
