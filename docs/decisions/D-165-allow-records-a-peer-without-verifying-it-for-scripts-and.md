# D-165 — `allow` records a peer without verifying it, for scripts and tests

**Date:** 2026-09-18 · **Status:** active · **Areas:** pairing, commands

**Decision.** `cogmer allow <identifier> [name]` records a known peer without running a
verification, and prints that the peer is UNVERIFIED and that forgetting them and inviting them again by
link verifies them. Given no name, it
records the peer with none, shown by their claim with the end of their key until the user
names them (D-316, a colleague the user has not named is shown by their claim with the end of their key).

**Support.**
- A peer is verified only when the two users confirm an invitation link and its reply, which `allow` does not do. D-451 (a colleague is verified only by an invitation link and its reply).
  `cmd/cogmer/main.go`, `runAllow`.
- Scripts and tests cannot take part in a confirmation that needs a second person and their passkey.
  `cmd/cogmer/ui_test.go`, which records a peer as a script would.

**Rejected.**
- *Removing `allow`.* A script or test would then have no way to record a peer without a
  second person.
- *Printing a fingerprint with advice about a check `allow` does not perform.* The
  output would suggest a comparison that D-451 (a colleague is verified only by an invitation
  link and its reply) does not accept.

**Revisit when** a script or test can run a verification without a second person.
